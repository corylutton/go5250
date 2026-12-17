// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/encoding/charmap"
)

// 5250 attention identifier (AID) key codes.
const (
	AIDClear     byte = 0xBD
	AIDEnter     byte = 0xF1
	AIDHelp      byte = 0xF3
	AIDRollDown  byte = 0xF4
	AIDRollUp    byte = 0xF5
	AIDRollLeft  byte = 0xD9
	AIDRollRight byte = 0xDA
	AIDPrint     byte = 0xF6
	AIDF1        byte = 0x31
	AIDF2        byte = 0x32
	AIDF3        byte = 0x33
	AIDF4        byte = 0x34
	AIDF5        byte = 0x35
	AIDF6        byte = 0x36
	AIDF7        byte = 0x37
	AIDF8        byte = 0x38
	AIDF9        byte = 0x39
	AIDF10       byte = 0x3A
	AIDF11       byte = 0x3B
	AIDF12       byte = 0x3C
	AIDF13       byte = 0xB1
	AIDF14       byte = 0xB2
	AIDF15       byte = 0xB3
	AIDF16       byte = 0xB4
	AIDF17       byte = 0xB5
	AIDF18       byte = 0xB6
	AIDF19       byte = 0xB7
	AIDF20       byte = 0xB8
	AIDF21       byte = 0xB9
	AIDF22       byte = 0xBA
	AIDF23       byte = 0xBB
	AIDF24       byte = 0xBC

	AIDPageUp   = AIDRollDown
	AIDPageDown = AIDRollUp
)

var aidMnemonics = map[string]byte{
	"@C":   AIDClear,
	"@E":   AIDEnter,
	"@H":   AIDHelp,
	"@P":   AIDPrint,
	"@1":   AIDF1,
	"@2":   AIDF2,
	"@3":   AIDF3,
	"@4":   AIDF4,
	"@5":   AIDF5,
	"@6":   AIDF6,
	"@7":   AIDF7,
	"@8":   AIDF8,
	"@9":   AIDF9,
	"@a":   AIDF10,
	"@b":   AIDF11,
	"@c":   AIDF12,
	"@d":   AIDF13,
	"@e":   AIDF14,
	"@f":   AIDF15,
	"@g":   AIDF16,
	"@h":   AIDF17,
	"@i":   AIDF18,
	"@j":   AIDF19,
	"@k":   AIDF20,
	"@l":   AIDF21,
	"@m":   AIDF22,
	"@n":   AIDF23,
	"@o":   AIDF24,
	"@u":   AIDPageUp,
	"@v":   AIDPageDown,
	"@A@u": AIDRollUp,
	"@A@v": AIDRollDown,
}

// GetAID resolves an IBM mnemonic that produces a 5250 AID byte.
func GetAID(key string) (byte, bool) {
	aid, ok := aidMnemonics[key]
	return aid, ok
}

const (
	OPNone          = 0x00
	OPInvite        = 0x01
	OPOutput        = 0x02
	OPPutGet        = 0x03
	OPSave          = 0x04
	OPRestore       = 0x05
	OPReadImmediate = 0x06
	OPReserved1     = 0x07
	OPReadScreen    = 0x08
	OPReserved2     = 0x09
	OPCancelInvite  = 0x0A
	OPMessageOn     = 0x0B
	OPMessageOff    = 0x0C

	CmdESC                 = 0x04
	CmdClearFormat         = 0x50
	CmdClearUnit           = 0x40
	CmdWriteDisplay        = 0x11
	CmdReadMDT             = 0x52
	CmdSaveImmediate       = 0x02
	CmdReadImmediate       = 0x72
	CmdReadInput           = 0x42
	CmdReadScreenImmediate = 0x62
	CmdRoll                = 0x23
	CmdWriteError          = 0x21
	CmdWriteStructured     = 0xF3

	OCSetBufferAddress  = 0x11
	OCInsertCursor      = 0x13
	OCMoveCursor        = 0x14
	OCRepeatAddress     = 0x02
	OCEraseAddress      = 0x03
	OCStartHeader       = 0x01
	OCTransparentData   = 0x10
	OCWriteAttribute    = 0x12
	OCStartField        = 0x1D
	OCWriteDisplayField = 0x15

	CmdClearUnitAlternate = 0x20
	CmdReadMDTAlternate   = 0x82
	CmdReadImmediateAlt   = 0x83
)

var (
	// ErrScreenNotRunning indicates no active Run or Connect session.
	ErrScreenNotRunning = errors.New("5250 screen session is not running")
	// ErrHostNotInvited indicates the host has not granted a current read invitation.
	ErrHostNotInvited = errors.New("5250 host has not invited the workstation")
)

// Screen represents a 5250 terminal screen.
type Screen struct {
	row int
	col int

	buffer            []rune
	attributes        []byte
	headerData        []byte
	address           int
	cursor            int
	displayed         bool
	readPending       bool
	invited           bool
	readCommand       byte
	keyboardUnlocked  bool
	messageWaiting    bool
	errorLine         []rune
	errorAttributes   []byte
	queryPending      bool
	pendingSave       []byte
	pendingReadScreen []byte

	inputFields  []Field
	mu           sync.RWMutex
	connection   *Connection
	running      bool
	receiving    bool
	runErr       error
	runDone      chan error
	stateChanged chan struct{}
}

const savedScreenMarker = 0x12

type screenState struct {
	Row, Col             int
	Buffer               []rune
	Attributes           []byte
	HeaderData           []byte
	Address, Cursor      int
	Displayed            bool
	ReadPending, Invited bool
	ReadCommand          byte
	KeyboardUnlocked     bool
	InputFields          []Field
}

// NewScreen creates an unconnected screen with 27-by-132 dimensions.
func NewScreen() *Screen {
	s := &Screen{
		row:          27,
		col:          132,
		stateChanged: make(chan struct{}),
	}
	s.resetState()
	return s
}

// Connect opens a plaintext Telnet connection, waits for the initial invited
// screen, then continues processing host records in the background. The
// context bounds connection setup and the initial screen wait.
func (s *Screen) Connect(ctx context.Context, host string, port int) error {
	if ctx == nil {
		return errors.New("5250 connection context is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	conn, err := DialContext(ctx, host, port)
	if err != nil {
		return err
	}
	if err := s.start(conn); err != nil {
		_ = conn.Close()
		return err
	}
	s.mu.RLock()
	done := s.runDone
	s.mu.RUnlock()
	go func() {
		err := s.runLoop(conn)
		done <- err
		close(done)
	}()
	if err := s.waitReadyFor(ctx, true, conn); err != nil {
		_ = s.disconnect(conn)
		return err
	}
	return nil
}

// Disconnect closes the connection and clears the local screen state.
func (s *Screen) Disconnect() error {
	return s.disconnect(nil)
}

// disconnect closes the connection if it matches the expected connection and clears the local screen state.
func (s *Screen) disconnect(expected *Connection) error {
	s.mu.Lock()
	conn := s.connection
	if expected != nil && conn != nil && conn != expected {
		s.mu.Unlock()
		return nil
	}
	if conn == nil {
		s.running = false
		s.runErr = nil
		s.resetState()
		s.pendingSave = nil
		s.pendingReadScreen = nil
		s.signalStateLocked()
		s.mu.Unlock()
		return nil
	}
	s.connection = nil
	s.running = false
	s.runErr = nil
	s.resetState()
	s.pendingSave = nil
	s.pendingReadScreen = nil
	s.signalStateLocked()
	s.mu.Unlock()
	return conn.Close()
}

// Run continuously processes records from conn until the session ends. It
// takes ownership of conn; Disconnect closes it. Call Run in a goroutine when
// the caller also needs to use Send or WaitReady.
func (s *Screen) Run(conn *Connection) error {
	if err := s.start(conn); err != nil {
		return err
	}
	s.mu.RLock()
	done := s.runDone
	s.mu.RUnlock()
	err := s.runLoop(conn)
	done <- err
	close(done)
	return err
}

// Done returns a channel that receives the terminal error when the current
// Run or Connect session ends. It is nil until a session has been started.
func (s *Screen) Done() <-chan error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runDone
}

// IsReady reports whether the active session has an unconsumed host read
// invitation. It does not guarantee that the remote host is still reachable.
func (s *Screen) IsReady() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running && s.connection != nil && s.invited && s.readPending
}

// KeyboardUnlocked reports the keyboard state most recently received in CC2.
func (s *Screen) KeyboardUnlocked() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keyboardUnlocked
}

// MessageWaiting reports the host message-light state.
func (s *Screen) MessageWaiting() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.messageWaiting
}

// ErrorLine returns the most recent host terminal error line. It is cleared
// by normal Write Display output and by a screen reset.
func (s *Screen) ErrorLine() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	attribute := AttributeGreen
	text := append([]rune(nil), s.errorLine...)
	for i, value := range s.errorAttributes {
		if value != 0 {
			attribute = DisplayAttribute(value)
		}
		if attribute.IsNondisplay() {
			text[i] = ' '
		}
	}
	return string(text)
}

// InputFields returns a copy of the parsed input fields, safe to inspect while
// Run or Connect is processing host records.
func (s *Screen) InputFields() []Field {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneFields(s.inputFields)
}

// Dimensions returns the current screen row and column counts.
func (s *Screen) Dimensions() (rows, columns int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.row, s.col
}

// Cursor returns the one-based current cursor position. It returns 0, 0 when
// the screen has no valid cursor address.
func (s *Screen) Cursor() (row, col int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.col <= 0 || s.cursor < 0 || s.cursor >= len(s.buffer) {
		return 0, 0
	}
	return s.cursor/s.col + 1, s.cursor%s.col + 1
}

// SetCursor positions the terminal cursor using one-based screen coordinates.
func (s *Screen) SetCursor(row, col int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setCursorLocked(row, col)
}

// setCursorLocked positions the terminal cursor using one-based screen coordinates.
func (s *Screen) setCursorLocked(row, col int) error {
	if row < 1 || row > s.row || col < 1 || col > s.col {
		return fmt.Errorf("cursor position out of range: row %d, column %d", row, col)
	}
	s.cursor = (row-1)*s.col + col - 1
	return nil
}

// WaitReady waits until the active session receives a host read invitation.
// The invitation may be revoked by a subsequent Cancel Invite record.
func (s *Screen) WaitReady(ctx context.Context) error {
	if ctx == nil {
		return errors.New("5250 readiness context is nil")
	}
	return s.waitReady(ctx, false)
}

// waitReady waits for the screen to become ready, optionally considering whether the initial display has been rendered.
func (s *Screen) waitReady(ctx context.Context, initialScreen bool) error {
	return s.waitReadyFor(ctx, initialScreen, nil)
}

// waitReadyFor waits for the screen to become ready, optionally considering whether the initial display has been rendered and the expected connection.
func (s *Screen) waitReadyFor(ctx context.Context, initialScreen bool, expected *Connection) error {
	for {
		s.mu.RLock()
		if expected != nil && s.connection != expected {
			err := s.runErr
			s.mu.RUnlock()
			if err != nil {
				return fmt.Errorf("5250 session ended before becoming ready: %w", err)
			}
			return ErrScreenNotRunning
		}
		ready := s.running && s.connection != nil && s.invited && s.readPending
		if initialScreen {
			ready = ready && s.displayed
		}
		if ready {
			s.mu.RUnlock()
			return nil
		}
		if !s.running {
			err := s.runErr
			if err != nil {
				s.mu.RUnlock()
				return fmt.Errorf("5250 session ended before becoming ready: %w", err)
			}
			changed := s.stateChanged
			s.mu.RUnlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-changed:
			}
			continue
		}
		changed := s.stateChanged
		s.mu.RUnlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// start initializes the screen with the given connection and prepares it for running.
func (s *Screen) start(conn *Connection) error {
	if conn == nil {
		return errConnectionClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running || s.receiving || s.connection != nil {
		return errors.New("5250 screen is already connected")
	}
	s.resetState()
	s.pendingSave = nil
	s.pendingReadScreen = nil
	s.connection = conn
	s.running = true
	s.runErr = nil
	s.runDone = make(chan error, 1)
	s.signalStateLocked()
	return nil
}

// runLoop continuously reads and processes 5250 screen records from the connection until an error occurs or the connection is closed.
func (s *Screen) runLoop(conn *Connection) error {
	var runErr error
	for {
		data, err := conn.ReadRecord()
		if err != nil {
			runErr = fmt.Errorf("read 5250 screen: %w", err)
			break
		}
		if err := s.processRecord(conn, data, true); err != nil {
			runErr = fmt.Errorf("process 5250 screen: %w", err)
			break
		}
	}
	if runErr != nil {
		_ = conn.Close()
	}
	s.mu.Lock()
	if s.connection == conn {
		s.connection = nil
		s.running = false
		s.invited = false
		s.readPending = false
		s.readCommand = 0
		if s.runErr == nil {
			s.runErr = runErr
		} else {
			runErr = s.runErr
		}
		s.signalStateLocked()
	} else if s.runErr != nil {
		runErr = s.runErr
	}
	s.mu.Unlock()
	return runErr
}

// Read returns the entire screen as rows separated by newlines.
func (s *Screen) Read() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	text := s.visibleBuffer()
	var out strings.Builder
	for row := 0; row < s.row; row++ {
		start := row * s.col
		out.WriteString(string(text[start : start+s.col]))
		out.WriteByte('\n')
	}
	return out.String()
}

// ReadRange returns length characters starting at the 1-based screen position
// row, col.
func (s *Screen) ReadRange(row, col, length int) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if row < 1 || col < 1 || length <= 0 || row > s.row || col > s.col {
		return ""
	}
	start := (row-1)*s.col + col - 1
	end := start + length
	if end < start || end > len(s.buffer) {
		end = len(s.buffer)
	}
	return string(s.visibleBuffer()[start:end])
}

// send transmits the AID key for the current host read invitation, ensuring the screen is locked.
func (s *Screen) send(aidKey byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.sendLocked(aidKey)
}

// sendAt positions the cursor and transmits the AID key for the current host read invitation, ensuring the screen is locked.
func (s *Screen) sendAt(row, col int, aidKey byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.setCursorLocked(row, col); err != nil {
		return err
	}
	return s.sendLocked(aidKey)
}

// Send sends an AID and waits for the next host read invitation.
// The context bounds the wait, not the send; cancellation does not undo a send.
// It requires that the screen be locked and the host have issued a read invitation.
func (s *Screen) Send(ctx context.Context, aidKey byte) error {
	if ctx == nil {
		return errors.New("5250 readiness context is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.send(aidKey); err != nil {
		return err
	}
	return s.WaitReady(ctx)
}

// SendAt positions the cursor, sends an AID, and waits for the next
// host read invitation. The context bounds the wait, not the send.
func (s *Screen) SendAt(ctx context.Context, row, col int, aidKey byte) error {
	if ctx == nil {
		return errors.New("5250 readiness context is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.sendAt(row, col, aidKey); err != nil {
		return err
	}
	return s.WaitReady(ctx)
}

// sendLocked transmits the AID key and input-field data for the current host read
// invitation. Only input fields parsed from the current display are sent.
// The cursor address comes from the screen's Insert/Move Cursor order, or
// from the screen cursor position. Function-key data masks in Start of Header are
// honored for F1 through F24.  It requires that the cursor position be correctly set before sending
// and that the screen has been locked.
func (s *Screen) sendLocked(aidKey byte) error {
	if !validAIDKey(aidKey) {
		return fmt.Errorf("unknown 5250 AID key 0x%02x", aidKey)
	}
	if !s.running || s.connection == nil {
		return ErrScreenNotRunning
	}
	if !s.invited || !s.readPending {
		return ErrHostNotInvited
	}
	if s.readCommand != CmdReadMDT && s.readCommand != CmdReadMDTAlternate && s.readCommand != CmdReadInput {
		return fmt.Errorf("%w: read command 0x%02x", ErrUnsupported5250Operation, s.readCommand)
	}

	if s.cursor < 0 || s.cursor >= len(s.buffer) {
		return fmt.Errorf("5250 cursor address %d is out of bounds", s.cursor)
	}
	// Construct the payload starting with the row, col, and AID key
	payload := []byte{byte(s.cursor/s.col + 1), byte(s.cursor%s.col + 1), aidKey}
	// These should be SBA (Set Buffer Address) sequences for each modified field if this aid key sends field data
	if aidSendsFieldData(aidKey, s.headerData) {
		for _, field := range s.inputFields {
			if field.Row < 1 || field.Col < 1 || field.Row > s.row || field.Col > s.col {
				return fmt.Errorf("input field at row %d column %d has invalid bounds", field.Row, field.Col)
			}
			position := (field.Row-1)*s.col + field.Col - 1
			if field.Length <= 0 || position < 0 || position >= len(s.buffer) ||
				field.Length > len(s.buffer)-position {
				return fmt.Errorf("input field at row %d column %d has invalid bounds", field.Row, field.Col)
			}
			if (s.readCommand == CmdReadMDT || s.readCommand == CmdReadMDTAlternate) && !field.locallyModified {
				continue
			}
			if field.IsTransparent() {
				return fmt.Errorf("%w: transparent field at row %d column %d",
					ErrUnsupported5250Operation, field.Row, field.Col)
			}
			value, err := EncodeEBCDIC(field.inputValue)
			if err != nil {
				return fmt.Errorf("encode input field at row %d column %d: %w", field.Row, field.Col, err)
			}
			if len(value) > field.Length {
				return fmt.Errorf("input field at row %d column %d exceeds %d bytes", field.Row, field.Col, field.Length)
			}
			if s.readCommand == CmdReadMDT || s.readCommand == CmdReadMDTAlternate {
				payload = append(payload, OCSetBufferAddress, byte(field.Row), byte(field.Col))
			}
			payload = append(payload, value...)
		}
	}
	record, err := EncodeGDS(gdsClientFlags, OPPutGet, payload)
	if err != nil {
		return err
	}
	if err := s.connection.WriteRecord(record); err != nil {
		conn := s.connection
		s.connection = nil
		s.running = false
		s.invited = false
		s.readPending = false
		s.readCommand = 0
		s.runErr = err
		s.signalStateLocked()
		_ = conn.Close()
		return fmt.Errorf("send 5250 input: %w", err)
	}
	s.invited = false
	s.readPending = false
	s.readCommand = 0
	for i := range s.inputFields {
		s.inputFields[i].locallyModified = false
	}
	s.signalStateLocked()
	return nil
}

// validAIDKey checks if the given AID key is recognized and supported by the protocol.
func validAIDKey(aidKey byte) bool {
	switch {
	case aidKey >= AIDF1 && aidKey <= AIDF12,
		aidKey >= AIDF13 && aidKey <= AIDF24:
		return true
	}
	switch aidKey {
	case AIDClear, AIDEnter, AIDHelp, AIDRollUp, AIDRollDown,
		AIDRollLeft, AIDRollRight, AIDPrint:
		return true
	default:
		return false
	}
}

// aidSendsFieldData determines if the given AID key sends field data based on the header.
func aidSendsFieldData(aidKey byte, header []byte) bool {
	if len(header) < 7 {
		return true
	}
	var slot int
	switch {
	case aidKey >= AIDF1 && aidKey <= AIDF12:
		// F1-F12
		slot = int(aidKey - AIDF1)
	case aidKey >= AIDF13 && aidKey <= AIDF24:
		// F13-F24
		slot = 12 + int(aidKey-AIDF13)
	default:
		// Other AID keys are assumed to send field data
		return true
	}
	headerByte := 6 - slot/8
	mask := byte(1 << (slot % 8))
	return header[headerByte]&mask == 0
}

// Write updates the local screen buffer at the 1-based screen position row,
// col.
func (s *Screen) Write(row, col int, data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row < 1 || col < 1 || row > s.row || col > s.col {
		return fmt.Errorf("screen position out of range: row %d, column %d", row, col)
	}
	start := (row-1)*s.col + col - 1
	text := []rune(data)
	if start+len(text) > len(s.buffer) {
		return fmt.Errorf("write extends beyond screen buffer")
	}
	copy(s.buffer[start:], text)
	clear(s.attributes[start : start+len(text)])
	return nil
}

// SetField updates a parsed input field and marks it modified for the next
// Read MDT submission. row and col identify the first data position.
func (s *Screen) SetField(row, col int, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.inputFields {
		field := &s.inputFields[i]
		if field.Row != row || field.Col != col {
			continue
		}
		if field.IsBypass() {
			return fmt.Errorf("input field at row %d column %d is a bypass field", row, col)
		}
		if field.IsTransparent() {
			return fmt.Errorf("%w: transparent field at row %d column %d",
				ErrUnsupported5250Operation, row, col)
		}
		encoded, err := EncodeEBCDIC(value)
		if err != nil {
			return fmt.Errorf("encode input field: %w", err)
		}
		if len(encoded) > field.Length {
			return fmt.Errorf("input field at row %d column %d accepts at most %d bytes", row, col, field.Length)
		}
		start := (row-1)*s.col + col - 1
		if field.Length <= 0 || start < 0 || start >= len(s.buffer) || field.Length > len(s.buffer)-start {
			return fmt.Errorf("input field at row %d column %d has invalid bounds", row, col)
		}
		text := []rune(value)
		for i := 0; i < field.Length; i++ {
			s.buffer[start+i] = ' '
			if i < len(text) {
				s.buffer[start+i] = text[i]
			}
		}
		field.Value = string(s.visibleBuffer()[start : start+field.Length])
		field.inputValue = value
		field.locallyModified = true
		return nil
	}
	return fmt.Errorf("no input field starts at row %d column %d", row, col)
}

// Parse5250 applies one unescaped GDS record atomically. It supports the
// sign-in display subset; other operations return ErrUnsupported5250Operation.
func (s *Screen) Parse5250(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parse5250Locked(data)
}

// parse5250Locked applies one unescaped GDS record to the screen while holding the lock. It supports the sign-in display subset; other operations return ErrUnsupported5250Operation.
func (s *Screen) parse5250Locked(data []byte) error {
	gds, payload, err := DecodeGDS(data)
	if err != nil {
		return err
	}
	if gds.FlowType == GDSFlowStartup {
		return nil
	}
	if gds.Flags != 0 {
		return fmt.Errorf("%w: flags 0x%04x", ErrUnsupported5250Operation, gds.Flags)
	}
	switch gds.OpCode {
	case OPSave:
		// RFC 1205 section 4.3 illustrates opcode 04 with payload 04 02
		// (ESC, Save Immediate); the response is sent by processRecord.
		// https://www.rfc-editor.org/rfc/rfc1205#section-4.3
		if len(payload) != 2 || payload[0] != CmdESC || payload[1] != CmdSaveImmediate {
			return fmt.Errorf("invalid 5250 save screen request: got %d payload bytes", len(payload))
		}
		state, err := s.saveScreenLocked()
		if err != nil {
			return fmt.Errorf("save 5250 screen: %w", err)
		}
		s.pendingSave = state
		return nil
	case OPReadScreen:
		if len(payload) != 2 || payload[0] != CmdESC || payload[1] != CmdReadScreenImmediate {
			return fmt.Errorf("invalid 5250 read screen request: got %d payload bytes", len(payload))
		}
		image, err := s.readScreenImageLocked()
		if err != nil {
			return fmt.Errorf("encode 5250 read screen response: %w", err)
		}
		s.pendingReadScreen = image
		return nil
	case OPRestore:
		if err := s.restoreScreenLocked(payload); err != nil {
			return fmt.Errorf("restore 5250 screen: %w", err)
		}
		return nil
	case OPMessageOn:
		if len(payload) != 0 {
			return fmt.Errorf("message-on record must not contain a payload")
		}
		s.messageWaiting = true
		s.signalStateLocked()
		return nil
	case OPMessageOff:
		if len(payload) != 0 {
			return fmt.Errorf("message-off record must not contain a payload")
		}
		s.messageWaiting = false
		s.signalStateLocked()
		return nil
	}
	if gds.OpCode == OPNone && gds.Flags == 0 && len(payload) == 0 {
		return nil
	}
	if gds.OpCode == OPCancelInvite {
		if len(payload) != 0 {
			return fmt.Errorf("cancel invite record must not contain a payload")
		}
		s.invited = false
		s.readPending = false
		s.readCommand = 0
		s.signalStateLocked()
		return nil
	}
	if gds.OpCode != OPOutput && gds.OpCode != OPPutGet && gds.OpCode != OPInvite {
		return fmt.Errorf("%w: opcode 0x%02x", ErrUnsupported5250Operation, gds.OpCode)
	}
	readPending, readCommand := s.readPending, s.readCommand
	if gds.OpCode == OPOutput {
		readPending = false
		readCommand = 0
	}

	// Create a new screen state based on the current state and the GDS record.
	next := &Screen{
		row:              s.row,
		col:              s.col,
		inputFields:      cloneFields(s.inputFields),
		buffer:           append([]rune(nil), s.buffer...),
		attributes:       append([]byte(nil), s.attributes...),
		headerData:       append([]byte(nil), s.headerData...),
		address:          s.address,
		cursor:           s.cursor,
		displayed:        s.displayed,
		readPending:      readPending,
		invited:          gds.OpCode == OPInvite || gds.OpCode == OPPutGet,
		readCommand:      readCommand,
		keyboardUnlocked: s.keyboardUnlocked,
		messageWaiting:   s.messageWaiting,
		errorLine:        append([]rune(nil), s.errorLine...),
		errorAttributes:  append([]byte(nil), s.errorAttributes...),
	}

	// Parse the display payload and update the next screen state accordingly.
	parser := displayParser{screen: next, data: payload}
	if err := parser.parse(); err != nil {
		return err
	}

	// Update the visible buffer and field values based on the parsed display.
	visible := next.visibleBuffer()
	for i := range next.inputFields {
		field := &next.inputFields[i]
		if field.Row < 1 || field.Col < 1 || field.Row > next.row || field.Col > next.col {
			return fmt.Errorf("input field at row %d column %d has invalid bounds", field.Row, field.Col)
		}
		position := (field.Row-1)*next.col + field.Col - 1
		if field.Length <= 0 || position < 0 || position >= len(next.buffer) ||
			field.Length > len(next.buffer)-position {
			return fmt.Errorf("input field at row %d column %d has invalid bounds", field.Row, field.Col)
		}
		end := position + field.Length
		if parser.displayWritten {
			field.inputValue = string(next.buffer[position:end])
		}
		field.Value = string(visible[position:end])
	}
	s.row = next.row
	s.col = next.col
	s.inputFields = next.inputFields
	s.buffer = next.buffer
	s.attributes = next.attributes
	s.headerData = next.headerData
	s.address = next.address
	s.cursor = next.cursor
	s.displayed = next.displayed
	s.readPending = next.readPending
	s.invited = next.invited
	s.readCommand = next.readCommand
	s.keyboardUnlocked = next.keyboardUnlocked
	s.messageWaiting = next.messageWaiting
	s.errorLine = next.errorLine
	s.errorAttributes = next.errorAttributes
	s.queryPending = next.queryPending
	s.signalStateLocked()
	return nil
}

// EncodeEBCDIC converts UTF-8 text to IBM code page 037.
func EncodeEBCDIC(data string) ([]byte, error) {
	encoded, err := charmap.CodePage037.NewEncoder().Bytes([]byte(data))
	if err != nil {
		return nil, fmt.Errorf("encode EBCDIC text: %w", err)
	}
	return encoded, nil
}

// Receive processes records until a display and a host read invitation have
// been received. It borrows conn; the caller owns its deadline and cleanup.
// It acknowledges Cancel Invite records but never sends user input. Unsupported
// operations and incomplete reads fail.
func (s *Screen) Receive(conn *Connection) error {
	if conn == nil {
		return errConnectionClosed
	}
	s.mu.Lock()
	if s.running || s.receiving {
		s.mu.Unlock()
		return errors.New("5250 screen session is already reading")
	}
	s.receiving = true
	s.displayed = false
	s.readPending = false
	s.invited = false
	s.readCommand = 0
	for i := range s.inputFields {
		s.inputFields[i].locallyModified = false
	}
	s.signalStateLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.receiving = false
		s.signalStateLocked()
		s.mu.Unlock()
	}()
	for {
		data, err := conn.ReadRecord()
		if err != nil {
			return fmt.Errorf("read 5250 screen: %w", err)
		}
		if err := s.processRecord(conn, data, false); err != nil {
			return fmt.Errorf("process 5250 screen: %w", err)
		}
		s.mu.RLock()
		complete := s.displayed && s.readPending && s.invited
		s.mu.RUnlock()
		if complete {
			return nil
		}
	}
}

// processRecord handles a single 5250 screen record. If activeSession is true, it requires the screen to be running and locked. It acknowledges Cancel Invite records, sends pending saves and read screen responses, and handles query replies.
func (s *Screen) processRecord(conn *Connection, data []byte, activeSession bool) error {
	if activeSession {
		s.mu.Lock()
		if !s.running || s.connection != conn {
			s.mu.Unlock()
			return ErrScreenNotRunning
		}
		err := s.parse5250Locked(data)
		s.mu.Unlock()
		if err != nil {
			return gdsProcessError(data, err)
		}
	} else if err := s.Parse5250(data); err != nil {
		return gdsProcessError(data, err)
	}
	gds, _, err := DecodeGDS(data)
	if err != nil {
		return err
	}
	if gds.OpCode == OPCancelInvite {
		response, err := EncodeGDS(0, OPCancelInvite, nil)
		if err != nil {
			return err
		}
		if err := conn.WriteRecord(response); err != nil {
			return fmt.Errorf("acknowledge 5250 cancel invite: %w", err)
		}
	}
	s.mu.Lock()
	pendingSave := append([]byte(nil), s.pendingSave...)
	s.mu.Unlock()
	if len(pendingSave) != 0 {
		// The response carries opcode 04, client flags, and payload 04 12
		// followed by the screen image. WriteRecord handles Telnet IAC
		// escaping and appends IAC EOR.
		payload := append([]byte{CmdESC, savedScreenMarker}, pendingSave...)
		response, err := EncodeGDS(gdsClientFlags, OPSave, payload)
		if err != nil {
			return err
		}
		if err := conn.WriteRecord(response); err != nil {
			return fmt.Errorf("save 5250 screen: %w", err)
		}
		s.mu.Lock()
		if bytes.Equal(s.pendingSave, pendingSave) {
			s.pendingSave = nil
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	queryPending := s.queryPending
	s.mu.Unlock()
	if queryPending {
		response, err := conn.QueryReply()
		if err != nil {
			return fmt.Errorf("build 5250 query reply: %w", err)
		}
		if err := conn.WriteRecord(response); err != nil {
			return fmt.Errorf("send 5250 query reply: %w", err)
		}
		s.mu.Lock()
		s.queryPending = false
		s.signalStateLocked()
		s.mu.Unlock()
	}
	s.mu.Lock()
	readScreenImage := append([]byte(nil), s.pendingReadScreen...)
	s.mu.Unlock()
	if len(readScreenImage) != 0 {
		response, err := EncodeGDS(gdsClientFlags, OPReadScreen, readScreenImage)
		if err != nil {
			return fmt.Errorf("encode 5250 read screen response: %w", err)
		}
		if err := conn.WriteRecord(response); err != nil {
			return fmt.Errorf("send 5250 read screen response: %w", err)
		}
		s.mu.Lock()
		if bytes.Equal(s.pendingReadScreen, readScreenImage) {
			s.pendingReadScreen = nil
		}
		s.signalStateLocked()
		s.mu.Unlock()
	}
	return nil
}

// gdsProcessError formats an error message for a failed GDS operation, including the opcode, flow, flags, and payload length.
func gdsProcessError(data []byte, err error) error {
	gds, payload, decodeErr := DecodeGDS(data)
	if decodeErr != nil {
		return err
	}
	return fmt.Errorf("GDS %s opcode 0x%02x, flow 0x%04x, flags 0x%04x, payload %d bytes: %w",
		gdsOpCodeName(gds.OpCode), gds.OpCode, gds.FlowType, gds.Flags, len(payload), err)
}

// saveScreenLocked captures and encodes the current workstation state. It must
// be called with the screen lock held.
func (s *Screen) saveScreenLocked() ([]byte, error) {
	state := screenState{
		Row:              s.row,
		Col:              s.col,
		Buffer:           append([]rune(nil), s.buffer...),
		Attributes:       append([]byte(nil), s.attributes...),
		HeaderData:       append([]byte(nil), s.headerData...),
		Address:          s.address,
		Cursor:           s.cursor,
		Displayed:        s.displayed,
		ReadPending:      s.readPending,
		Invited:          s.invited,
		ReadCommand:      s.readCommand,
		KeyboardUnlocked: s.keyboardUnlocked,
		InputFields:      cloneFields(s.inputFields),
	}
	return encodeSavedState(state)
}

// readScreenImageLocked generates the current screen image in EBCDIC encoding, incorporating attribute bytes. It must be called with the screen lock held.
func (s *Screen) readScreenImageLocked() ([]byte, error) {
	image, err := EncodeEBCDIC(string(s.buffer))
	if err != nil {
		return nil, err
	}
	if len(image) != len(s.attributes) {
		return nil, fmt.Errorf("encoded screen size %d does not match %d cells", len(image), len(s.attributes))
	}
	for i, attribute := range s.attributes {
		if attribute != 0 {
			image[i] = attribute
		}
	}
	return image, nil
}

// restoreScreenLocked restores screen state encoded by a prior Save Screen
// response. It must be called with the screen lock held.
func (s *Screen) restoreScreenLocked(payload []byte) error {
	// RFC 1205 section 4.3 shows opcode 05 carrying the saved 04 12
	// payload, with no reply; a subsequent read command invites input.
	if len(payload) < 2 {
		return fmt.Errorf("invalid save envelope length %d", len(payload))
	}
	if payload[0] != CmdESC || payload[1] != savedScreenMarker {
		return fmt.Errorf("invalid save envelope marker")
	}
	state, err := decodeSavedState(payload[2:])
	if err != nil {
		return err
	}
	s.applyScreenStateLocked(state)
	// A saved invitation is not a new invitation from the host.
	s.invited = false
	s.queryPending = false
	s.pendingSave = nil
	s.pendingReadScreen = nil
	s.signalStateLocked()
	return nil
}

// applyScreenStateLocked applies the given screen state to the current screen. It must be called with the screen lock held.
func (s *Screen) applyScreenStateLocked(state screenState) {
	s.row = state.Row
	s.col = state.Col
	s.buffer = append([]rune(nil), state.Buffer...)
	s.attributes = append([]byte(nil), state.Attributes...)
	s.headerData = append([]byte(nil), state.HeaderData...)
	s.address = state.Address
	s.cursor = state.Cursor
	s.displayed = state.Displayed
	s.readPending = state.ReadPending
	s.invited = state.Invited
	s.readCommand = state.ReadCommand
	s.keyboardUnlocked = state.KeyboardUnlocked
	s.inputFields = cloneFields(state.InputFields)
	s.clearErrorLine()
}

// resetState clears the current screen state, preparing it for a fresh session.
func (s *Screen) resetState() {
	s.inputFields = nil
	s.headerData = nil
	s.address = 0
	s.cursor = 0
	s.displayed = false
	s.readPending = false
	s.invited = false
	s.readCommand = 0
	s.keyboardUnlocked = false
	s.clearErrorLine()
	s.queryPending = false
	s.pendingReadScreen = nil
	s.resetBuffer()
}

// clearErrorLine clears the current error line and its attributes from the screen.
func (s *Screen) clearErrorLine() {
	s.errorLine = nil
	s.errorAttributes = nil
}

// signalStateLocked notifies any listeners that the screen state has changed. It must be called with the screen lock held.
func (s *Screen) signalStateLocked() {
	if s.stateChanged == nil {
		s.stateChanged = make(chan struct{})
		return
	}
	close(s.stateChanged)
	s.stateChanged = make(chan struct{})
}

// resetBuffer clears the screen buffer and attributes, initializing them to default values.
func (s *Screen) resetBuffer() {
	s.buffer = make([]rune, s.row*s.col)
	s.attributes = make([]byte, len(s.buffer))
	for i := range s.buffer {
		s.buffer[i] = ' '
	}
}

// visibleBuffer returns a copy of the screen buffer with display attributes applied, replacing non-display characters with spaces.
func (s *Screen) visibleBuffer() []rune {
	text := append([]rune(nil), s.buffer...)
	attribute := AttributeGreen
	// Display attributes apply circularly until the next attribute cell.
	// This wraps around the buffer, so find the last attribute to override the initial default
	for _, v := range slices.Backward(s.attributes) {
		if v != 0 {
			attribute = DisplayAttribute(v)
			break
		}
	}

	// Apply the display attributes to the text buffer, replacing attributes with spaces
	// and addressing non-display characters with spaces.
	for i := range text {
		if s.attributes[i] != 0 {
			attribute = DisplayAttribute(s.attributes[i])
			text[i] = ' '
		} else if attribute.IsNondisplay() {
			text[i] = ' '
		}
	}
	return text
}
