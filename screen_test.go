// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParse5250RecognizesQuery(t *testing.T) {
	record := []byte{0x00, 0x11, 0x12, 0xa0, 0, 0, 4, 0, 0, 3, 4, 0xf3, 0, 5, 0xd9, 0x70, 0}
	screen := NewScreen()
	if err := screen.Parse5250(record); err != nil {
		t.Fatalf("Parse5250() = %v", err)
	}
	screen.mu.RLock()
	pending := screen.queryPending
	screen.mu.RUnlock()
	if !pending {
		t.Fatal("query was not marked for response")
	}
}

func TestProcessRecordAutomaticallyAnswersQuery(t *testing.T) {
	query, err := EncodeGDS(0, OPPutGet, []byte{
		CmdESC, CmdWriteStructured, 0x00, 0x05, 0xd9, 0x70, 0x00,
	})
	if err != nil {
		t.Fatal(err)
	}
	wire := screenWire(t, query)
	conn := NewConnection(wire)
	record, err := conn.ReadRecord()
	if err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	if err := screen.processRecord(conn, record, false); err != nil {
		t.Fatal(err)
	}
	reply, err := conn.QueryReply()
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, reply)...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("output = %x, want %x", wire.output.Bytes(), want)
	}
	screen.mu.RLock()
	pending := screen.queryPending
	screen.mu.RUnlock()
	if pending {
		t.Fatal("answered query remained pending")
	}
}

func TestParseMessageIndicators(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(screenRecord(t, OPMessageOn, nil)); err != nil {
		t.Fatal(err)
	}
	if !screen.MessageWaiting() {
		t.Fatal("message on did not set indicator")
	}
	if err := screen.Parse5250(screenRecord(t, OPMessageOff, nil)); err != nil {
		t.Fatal(err)
	}
	if screen.MessageWaiting() {
		t.Fatal("message off did not clear indicator")
	}
	if err := screen.Parse5250(screenRecord(t, OPMessageOn, []byte{1})); err == nil {
		t.Fatal("message record with payload unexpectedly accepted")
	}
}

func TestSaveScreenRequestAndResponse(t *testing.T) {
	request := screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})
	wire := screenWire(t, request)
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	screen.row, screen.col = 24, 80
	screen.resetBuffer()
	screen.buffer[0] = 'A'
	screen.attributes[1] = 0x24
	screen.address = 3
	screen.cursor = 4
	screen.displayed = true
	screen.readPending = true
	screen.invited = true
	screen.readCommand = CmdReadMDT
	screen.keyboardUnlocked = true
	screen.messageWaiting = true
	screen.headerData = []byte{1, 2, 3}
	screen.inputFields = []Field{{
		Row: 1, Col: 2, Length: 4, Value: "DATA", Format1: 0x40,
		inputValue: "DATA", locallyModified: true,
	}}
	before := screen.saveSnapshotForTest()

	if err := screen.processRecord(conn, request, false); err != nil {
		t.Fatal(err)
	}
	outgoing := splitWireRecords(t, wire.output.Bytes())
	if len(outgoing) != 2 {
		t.Fatalf("outgoing records = %d, want negotiation and save response", len(outgoing))
	}
	response, payload, err := DecodeGDS(outgoing[1])
	if err != nil {
		t.Fatal(err)
	}
	if response.Flags != gdsClientFlags || response.OpCode != OPSave || len(payload) <= 2 {
		t.Fatalf("save response = %+v payload %x", response, payload)
	}
	if payload[0] != CmdESC || payload[1] != savedScreenMarker {
		t.Fatalf("save response marker = %x", payload[:2])
	}
	saved, err := decodeSavedState(payload[2:])
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, before) {
		t.Fatalf("saved packet state does not match screen:\n got  %+v\n want %+v", saved, before)
	}
	screen.mu.RLock()
	defer screen.mu.RUnlock()
	after := screenState{
		Row: screen.row, Col: screen.col,
		Buffer:     append([]rune(nil), screen.buffer...),
		Attributes: append([]byte(nil), screen.attributes...),
		HeaderData: append([]byte(nil), screen.headerData...),
		Address:    screen.address, Cursor: screen.cursor,
		Displayed: screen.displayed, ReadPending: screen.readPending, Invited: screen.invited,
		ReadCommand: screen.readCommand, KeyboardUnlocked: screen.keyboardUnlocked,
		InputFields: cloneFields(screen.inputFields),
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatal("save request changed active screen state")
	}
	if len(screen.pendingSave) != 0 {
		t.Fatal("save response remained pending")
	}
}

func TestReadScreenRequestAndResponse(t *testing.T) {
	request := screenRecord(t, OPReadScreen, []byte{CmdESC, CmdReadScreenImmediate})
	wire := screenWire(t, request)
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	screen.row, screen.col = 24, 80
	screen.resetBuffer()
	screen.buffer[0] = 'A'
	screen.buffer[1] = 'B'
	screen.attributes[1] = 0x24
	screen.displayed = true
	screen.readPending = true
	screen.invited = true
	screen.readCommand = CmdReadMDT

	if err := screen.processRecord(conn, request, false); err != nil {
		t.Fatal(err)
	}
	outgoing := bytes.TrimPrefix(wire.output.Bytes(), negotiationResponse)
	response, payload, err := DecodeGDS(outgoing[:len(outgoing)-2])
	if err != nil {
		t.Fatal(err)
	}
	if response.Flags != gdsClientFlags || response.OpCode != OPReadScreen {
		t.Fatalf("read screen response header = %+v", response)
	}
	if len(payload) != screen.row*screen.col {
		t.Fatalf("read screen image = %d bytes, want %d", len(payload), screen.row*screen.col)
	}
	wantPrefix := []byte{0xc1, 0x24, 0x40, 0x40}
	if !bytes.Equal(payload[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("read screen prefix = %x, want %x", payload[:len(wantPrefix)], wantPrefix)
	}
	if len(screen.pendingReadScreen) != 0 {
		t.Fatal("read screen response remained pending")
	}
	if !screen.displayed || !screen.readPending || !screen.invited || screen.readCommand != CmdReadMDT {
		t.Fatal("read screen response changed display or invitation state")
	}
}

func TestReadScreenRequestValidation(t *testing.T) {
	screen := NewScreen()
	for _, payload := range [][]byte{
		nil,
		{CmdESC},
		{CmdWriteDisplay, CmdReadScreenImmediate},
		{CmdESC, CmdReadImmediate},
		{CmdESC, CmdReadScreenImmediate, 0},
	} {
		err := screen.Parse5250(screenRecord(t, OPReadScreen, payload))
		if err == nil || !strings.Contains(err.Error(), "invalid 5250 read screen request") {
			t.Fatalf("read screen payload %x = %v, want validation error", payload, err)
		}
	}
	if len(screen.pendingReadScreen) != 0 {
		t.Fatal("invalid request retained a read screen response")
	}
}

func (s *Screen) saveSnapshotForTest() screenState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return screenState{
		Row: s.row, Col: s.col,
		Buffer:     append([]rune(nil), s.buffer...),
		Attributes: append([]byte(nil), s.attributes...),
		HeaderData: append([]byte(nil), s.headerData...),
		Address:    s.address, Cursor: s.cursor,
		Displayed: s.displayed, ReadPending: s.readPending, Invited: s.invited,
		ReadCommand: s.readCommand, KeyboardUnlocked: s.keyboardUnlocked,
		InputFields: cloneFields(s.inputFields),
	}
}

func TestSaveScreenRequestValidation(t *testing.T) {
	screen := NewScreen()
	for _, payload := range [][]byte{
		nil, {CmdESC}, {CmdWriteDisplay, CmdSaveImmediate},
		{CmdESC, CmdSaveImmediate, 0},
	} {
		record := screenRecord(t, OPSave, payload)
		if err := screen.Parse5250(record); err == nil {
			t.Fatalf("invalid save request %x unexpectedly accepted", payload)
		}
	}
	request := screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})
	for range 11 {
		if err := screen.Parse5250(request); err != nil {
			t.Fatal(err)
		}
		if _, err := decodeSavedState(screen.pendingSave); err != nil {
			t.Fatalf("pending save state: %v", err)
		}
	}
}

func TestDisconnectDiscardsPendingSave(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})); err != nil {
		t.Fatal(err)
	}
	if len(screen.pendingSave) == 0 {
		t.Fatal("save request did not retain a pending response")
	}
	if err := screen.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if len(screen.pendingSave) != 0 {
		t.Fatal("disconnect retained save state")
	}
}

func TestRestoreScreenRestoresSnapshotWithoutInvitation(t *testing.T) {
	screen := NewScreen()
	screen.row, screen.col = 24, 80
	screen.resetBuffer()
	screen.buffer[0] = 'A'
	screen.attributes[1] = 0x24
	screen.address = 3
	screen.cursor = 4
	screen.displayed = true
	screen.readPending = true
	screen.invited = true
	screen.readCommand = CmdReadMDT
	screen.keyboardUnlocked = true
	screen.messageWaiting = true
	screen.headerData = []byte{1, 2, 3}
	screen.inputFields = []Field{{
		Row: 1, Col: 2, Length: 4, Value: "DATA", Format1: 0x40,
		inputValue: "DATA", locallyModified: true,
	}}
	before := screen.saveSnapshotForTest()
	if err := screen.Parse5250(screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})); err != nil {
		t.Fatal(err)
	}
	screen.mu.RLock()
	restorePayload := append([]byte{CmdESC, savedScreenMarker}, screen.pendingSave...)
	screen.mu.RUnlock()

	screen.buffer[0] = 'Z'
	screen.attributes[1] = 0
	screen.row, screen.col = 27, 132
	screen.resetBuffer()
	screen.cursor = 99
	screen.headerData = nil
	screen.inputFields = nil
	screen.displayed = false
	screen.readPending = false
	screen.invited = false
	screen.readCommand = 0
	screen.keyboardUnlocked = false
	screen.messageWaiting = false

	if err := screen.Parse5250(screenRecord(t, OPRestore, restorePayload)); err != nil {
		t.Fatal(err)
	}
	after := screen.saveSnapshotForTest()
	want := before
	want.Invited = false
	if !reflect.DeepEqual(after, want) {
		t.Fatal("restored screen did not match saved state")
	}
	if screen.IsReady() {
		t.Fatal("restore alone marked screen ready")
	}
	if screen.MessageWaiting() {
		t.Fatal("restore incorrectly restored the message-light state")
	}
}

func TestRestoreScreenRejectsInvalidPayloadAtomically(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})); err != nil {
		t.Fatal(err)
	}
	screen.mu.RLock()
	valid := append([]byte{CmdESC, savedScreenMarker}, screen.pendingSave...)
	screen.mu.RUnlock()
	screen.buffer[0] = 'Z'
	before := screen.saveSnapshotForTest()
	corrupt := append([]byte(nil), valid...)
	corrupt[len(corrupt)-1] ^= 0xff
	tests := []struct {
		name    string
		payload []byte
	}{
		{"empty", nil},
		{"short", []byte("short")},
		{"long", bytes.Repeat([]byte{1}, 19)},
		{"marker", append([]byte{CmdESC, 0x13}, bytes.Repeat([]byte{1}, 16)...)},
		{"truncated state", valid[:len(valid)-5]},
		{"corrupt state", corrupt},
		{"trailing state", append(append([]byte(nil), valid...), 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := screen.Parse5250(screenRecord(t, OPRestore, tt.payload))
			if err == nil || !strings.Contains(err.Error(), "restore 5250 screen") {
				t.Fatalf("restore = %v, want restore error", err)
			}
			if got := screen.saveSnapshotForTest(); !reflect.DeepEqual(got, before) {
				t.Fatal("failed restore changed screen state")
			}
		})
	}
}

func TestRestoreThenReadInvitation(t *testing.T) {
	wire := newLiveFixtureConn()
	screen := NewScreen()
	runDone := make(chan error, 1)
	go func() { runDone <- screen.Run(NewConnection(wire)) }()
	t.Cleanup(func() {
		_ = wire.Close()
		<-runDone
	})
	initial := inputScreenRecord(t, OPInvite, CmdReadMDT)
	wire.push(append(append([]byte(nil), negotiation...), screenRecordWire(t, initial)...))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if row, col := screen.Cursor(); row != 1 || col != 2 {
		t.Fatalf("initial cursor = %d,%d, want 1,2", row, col)
	}

	saveRequest := screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})
	wire.push(screenRecordWire(t, saveRequest))
	var restorePayload []byte
	deadline := time.After(time.Second)
	for len(restorePayload) == 0 {
		stream := wire.written()
		if len(stream) > len(negotiationResponse) {
			outgoing := splitWireRecords(t, stream)
			header, payload, err := DecodeGDS(outgoing[len(outgoing)-1])
			if err != nil {
				t.Fatal(err)
			}
			if header.Flags != gdsClientFlags || header.OpCode != OPSave {
				t.Fatalf("save response header = %+v", header)
			}
			restorePayload = append([]byte(nil), payload...)
		}
		select {
		case <-deadline:
			t.Fatal("save state not created")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	result := make(chan error, 1)
	go func() { result <- screen.Send(ctx, AIDF12) }()
	deadline = time.After(time.Second)
	for screen.IsReady() {
		select {
		case <-deadline:
			t.Fatal("F12 did not consume invitation")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	outgoing := splitWireRecords(t, wire.written())
	header, payload, err := DecodeGDS(outgoing[len(outgoing)-1])
	if err != nil {
		t.Fatal(err)
	}
	if header.OpCode != OPPutGet || len(payload) < 3 ||
		payload[0] != 1 || payload[1] != 2 || payload[2] != AIDF12 {
		t.Fatalf("F12 record = %x, want cursor 1,2 and AID F12", payload)
	}
	wire.push(screenRecordWire(t, screenRecord(t, OPRestore, restorePayload)))
	time.Sleep(10 * time.Millisecond)
	if screen.IsReady() {
		t.Fatal("restore marked screen ready without a read invitation")
	}
	wire.push(screenRecordWire(t, inputScreenRecord(t, OPInvite, CmdReadMDT)))
	if row, col := screen.Cursor(); row != 1 || col != 2 {
		t.Fatalf("restored cursor = %d,%d, want 1,2", row, col)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("read invitation after restore not observed")
	}
}

func TestProcessErrorIncludesGDSContext(t *testing.T) {
	wire := screenWire(t)
	conn := NewConnection(wire)
	screen := NewScreen()
	record := screenRecord(t, OPPutGet, []byte{0xc1, 0xc2})
	err := screen.processRecord(conn, record, false)
	if err == nil || !strings.Contains(err.Error(), "GDS Put/Get opcode 0x03") ||
		!strings.Contains(err.Error(), "flow 0x0000") ||
		!strings.Contains(err.Error(), "payload 2 bytes") {
		t.Fatalf("process error = %v", err)
	}
	if strings.Contains(err.Error(), "c1c2") {
		t.Fatal("process error leaked payload")
	}
}

func TestParseClearUnitAlternateAndCapturedControls(t *testing.T) {
	payload := []byte{
		CmdESC, CmdClearUnitAlternate, 0,
		CmdESC, CmdWriteDisplay, 0, 0x20,
		OCSetBufferAddress, 5, 1,
		OCStartField, 0x40, 0x00, 0x24, 0, 4,
	}
	payload = append(payload, displayText(t, "AB  ")...)
	payload = append(payload, CmdESC, CmdReadMDTAlternate, 0, 0)
	screen := NewScreen()
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	rows, cols := screen.Dimensions()
	if rows != 27 || cols != 132 {
		t.Fatalf("dimensions = %dx%d, want 27x132", rows, cols)
	}
	fields := screen.InputFields()
	if len(fields) != 1 || fields[0].Row != 5 || fields[0].Col != 2 || fields[0].Length != 4 {
		t.Fatalf("fields = %+v", fields)
	}
	screen.mu.RLock()
	readCommand := screen.readCommand
	screen.mu.RUnlock()
	if readCommand != CmdReadMDTAlternate {
		t.Fatalf("read command = 0x%02x", readCommand)
	}
}

func TestWriteDisplayFieldMutationControl(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(inputScreenRecord(t, OPPutGet, CmdReadMDT)); err != nil {
		t.Fatal(err)
	}
	if err := screen.SetField(1, 2, "USER"); err != nil {
		t.Fatal(err)
	}
	record := screenRecord(t, OPPutGet, []byte{CmdESC, CmdWriteDisplay, 0xa0, 0})
	if err := screen.Parse5250(record); err != nil {
		t.Fatal(err)
	}
	fields := screen.InputFields()
	if len(fields) != 1 || fields[0].Value != "    " || fields[0].locallyModified {
		t.Fatalf("field after null/reset control = %+v", fields)
	}
}

func TestParse5250AcceptsStartupRecord(t *testing.T) {
	record := []byte{
		0x00, 0x49, 0x12, 0xa0, 0x90, 0x00,
		0x05, 0x60, 0x06, 0x00, 0x20,
		0xc0, 0x00, 0x3d, 0x00, 0x00,
		0xc9, 0xf9, 0xf0, 0xf2,
	}
	for len(record) < 0x49 {
		record = append(record, 0)
	}
	screen := NewScreen()
	screen.displayed = true
	screen.inputFields = []Field{{Row: 1, Col: 2, Length: 1, Value: "A"}}
	rows, cols := screen.Dimensions()
	fields := screen.InputFields()
	text := screen.Read()
	if err := screen.Parse5250(record); err != nil {
		t.Fatalf("Parse5250 startup record = %v", err)
	}
	afterRows, afterCols := screen.Dimensions()
	if afterRows != rows || afterCols != cols || screen.Read() != text ||
		!reflect.DeepEqual(screen.InputFields(), fields) {
		t.Fatal("startup record changed screen state")
	}
}

func TestEncodeEBCDICRejectsUnrepresentableText(t *testing.T) {
	_, err := EncodeEBCDIC("snowman ☃")
	if err == nil {
		t.Fatal("EncodeEBCDIC unexpectedly accepted text outside code page 037")
	}
}

func TestScreenWriteChecksBounds(t *testing.T) {
	screen := NewScreen()
	if err := screen.Write(28, 132, "AB"); err == nil {
		t.Fatal("Write unexpectedly accepted data beyond the screen")
	}
	if err := screen.Write(1, 1, "OK"); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix([]byte(screen.Read()), []byte("OK")) {
		t.Fatal("Write did not update the screen buffer")
	}
	if err := screen.Write(0, 1, "X"); err == nil {
		t.Fatal("Write unexpectedly accepted a zero-based row")
	}
	if err := screen.Write(1, 0, "X"); err == nil {
		t.Fatal("Write unexpectedly accepted a zero-based column")
	}
	if err := screen.Write(27, 132, "X"); err != nil {
		t.Fatalf("Write at last screen position = %v", err)
	}
	if err := screen.Write(27, 132, "XY"); err == nil {
		t.Fatal("Write unexpectedly extended beyond the screen")
	}
	if got := screen.ReadRange(27, 132, 1); got != "X" {
		t.Fatalf("ReadRange at last position = %q, want X", got)
	}
	if got := screen.ReadRange(0, 1, 1); got != "" {
		t.Fatalf("ReadRange at row zero = %q, want empty", got)
	}
	if got := screen.ReadRange(1, 0, 1); got != "" {
		t.Fatalf("ReadRange at column zero = %q, want empty", got)
	}
}

func displayText(t *testing.T, text string) []byte {
	t.Helper()
	data, err := EncodeEBCDIC(text)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func screenRecord(t *testing.T, opcode byte, payload []byte) []byte {
	t.Helper()
	record, err := EncodeGDS(0, opcode, payload)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func screenWire(t *testing.T, records ...[]byte) *fixtureConn {
	t.Helper()
	stream := append([]byte(nil), negotiation...)
	for _, record := range records {
		for _, b := range record {
			stream = append(stream, b)
			if b == TNIAC {
				stream = append(stream, b)
			}
		}
		stream = append(stream, TNIAC, TNEORCmd)
	}
	return &fixtureConn{input: bytes.NewReader(stream)}
}

type liveFixtureConn struct {
	chunks    chan []byte
	closed    chan struct{}
	closeOnce sync.Once
	current   *bytes.Reader
	output    bytes.Buffer
	outputMu  sync.Mutex
}

func newLiveFixtureConn() *liveFixtureConn {
	return &liveFixtureConn{
		chunks: make(chan []byte, 8),
		closed: make(chan struct{}),
	}
}

func (c *liveFixtureConn) Read(p []byte) (int, error) {
	for c.current == nil || c.current.Len() == 0 {
		select {
		case data := <-c.chunks:
			c.current = bytes.NewReader(data)
		case <-c.closed:
			return 0, io.EOF
		}
	}
	return c.current.Read(p)
}

func (c *liveFixtureConn) Write(p []byte) (int, error) {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	return c.output.Write(p)
}

func (c *liveFixtureConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func (c *liveFixtureConn) LocalAddr() net.Addr              { return fixtureAddr("local") }
func (c *liveFixtureConn) RemoteAddr() net.Addr             { return fixtureAddr("remote") }
func (c *liveFixtureConn) SetDeadline(time.Time) error      { return nil }
func (c *liveFixtureConn) SetReadDeadline(time.Time) error  { return nil }
func (c *liveFixtureConn) SetWriteDeadline(time.Time) error { return nil }
func (c *liveFixtureConn) push(data []byte)                 { c.chunks <- data }
func (c *liveFixtureConn) written() []byte {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	return append([]byte(nil), c.output.Bytes()...)
}

func screenRecordWire(t *testing.T, record []byte) []byte {
	t.Helper()
	stream := make([]byte, 0, len(record)+2)
	for _, b := range record {
		stream = append(stream, b)
		if b == TNIAC {
			stream = append(stream, b)
		}
	}
	return append(stream, TNIAC, TNEORCmd)
}

func TestConnectHonorsContextDuringInitialScreenWait(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	address := listener.Addr().(*net.TCPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	screen := NewScreen()
	err = screen.Connect(ctx, address.IP.String(), address.Port)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Connect() = %v, want context deadline exceeded", err)
	}
	if screen.IsReady() {
		t.Fatal("timed-out connection left the screen ready")
	}

	select {
	case conn := <-accepted:
		_ = conn.Close()
	case <-time.After(time.Second):
		t.Fatal("test server did not accept connection")
	}
}

func TestReceiveSignInScreenAcrossRecords(t *testing.T) {
	first := []byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0x18,
		OCStartHeader, 7, 0, 0, 0, 24, 0, 0, 0,
		OCSetBufferAddress, 1, 1}
	first = append(first, displayText(t, "Sign on")...)
	second := []byte{CmdESC, CmdWriteDisplay, 0, 0,
		OCSetBufferAddress, 3, 1, OCStartField, 0x40, 0x20, 0x24, 0, 10}
	second = append(second, displayText(t, "BOB")...)
	second = append(second, OCSetBufferAddress, 4, 1, OCStartField, 0x40, 0, 0x27, 0, 8)
	second = append(second, displayText(t, "SECRET")...)
	second = append(second, OCSetBufferAddress, 5, 1, 0x20)
	second = append(second, displayText(t, "Ready")...)
	second = append(second, CmdESC, CmdReadMDT, 0, 0)
	wire := screenWire(t,
		screenRecord(t, OPOutput, first),
		screenRecord(t, OPOutput, second),
		screenRecord(t, OPInvite, nil),
	)
	conn := NewConnection(wire)
	defer conn.Close()
	screen := NewScreen()
	if err := screen.Receive(conn); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(screen.Read(), "\n"), "\n")
	if screen.row != 24 || screen.col != 80 || len(lines) != 24 {
		t.Fatalf("screen dimensions = %dx%d, printed rows = %d", screen.row, screen.col, len(lines))
	}
	for _, line := range lines {
		if len([]rune(line)) != 80 {
			t.Fatalf("printed row has %d characters, want 80", len([]rune(line)))
		}
	}
	if !strings.HasPrefix(lines[0], "Sign on") || !strings.HasPrefix(lines[2], " BOB") ||
		!strings.HasPrefix(lines[4], " Ready") || strings.TrimSpace(lines[3]) != "" {
		t.Fatalf("unexpected sign-in screen:\n%s", screen.Read())
	}
	fields := screen.InputFields()
	if len(fields) != 2 || fields[0].Row != 3 || fields[0].Col != 2 ||
		fields[1].Row != 4 || fields[1].Col != 2 ||
		fields[0].Length != 10 || fields[1].Value != strings.Repeat(" ", 8) {
		t.Fatalf("fields = %+v", fields)
	}
	if wire.input.Len() != 0 {
		t.Fatal("Receive returned before the invitation record")
	}
	if !bytes.Equal(wire.output.Bytes(), negotiationResponse) {
		t.Fatalf("unexpected user input or protocol replies: %x", wire.output.Bytes())
	}
}

func TestDisplayRepeatIncludesEndpointAndWraps(t *testing.T) {
	screen := NewScreen()
	payload := []byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0,
		OCSetBufferAddress, 24, 79, OCRepeatAddress, 24, 80, 0xc1, 0xc2}
	if err := screen.Parse5250(screenRecord(t, OPOutput, payload)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ReadRange(24, 79, 2); got != "AA" {
		t.Fatalf("repeat end = %q, want AA", got)
	}
	if got := screen.ReadRange(1, 1, 1); got != "B" {
		t.Fatalf("wrapped text = %q, want B", got)
	}
}

func TestDisplayEraseToAddress(t *testing.T) {
	tests := []struct {
		name           string
		rows, cols     int
		startRow       byte
		startCol       byte
		endRow, endCol byte
		want           string
	}{
		{"range", 24, 80, 1, 2, 1, 4, "A   GF"},
		{"to screen end", 24, 80, 24, 78, 24, 80, ""},
		{"alternate screen", 27, 132, 27, 130, 27, 132, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen()
			payload := []byte{CmdESC}
			if tt.rows == 27 {
				payload = append(payload, CmdClearUnitAlternate, 0)
			} else {
				payload = append(payload, CmdClearUnit)
			}
			payload = append(payload, CmdESC, CmdWriteDisplay, 0, 0,
				OCSetBufferAddress, 1, 1)
			payload = append(payload, displayText(t, "ABCDEF")...)
			payload = append(payload,
				OCSetBufferAddress, tt.startRow, tt.startCol,
				OCEraseAddress, tt.endRow, tt.endCol, 2, 0xff,
			)
			payload = append(payload, 0xc7)
			if err := screen.Parse5250(screenRecord(t, OPOutput, payload)); err != nil {
				t.Fatal(err)
			}
			got := screen.ReadRange(1, 1, 6)
			if tt.name != "range" {
				selectionStart := (int(tt.startRow)-1)*tt.cols + int(tt.startCol) - 1
				limit := tt.rows * tt.cols
				for i := selectionStart; i < limit-1; i++ {
					row, col := i/tt.cols+1, i%tt.cols+1
					if value := screen.ReadRange(row, col, 1); value != " " {
						t.Fatalf("erased position (%d,%d) = %q", row, col, value)
					}
				}
				if got := screen.ReadRange(tt.rows, tt.cols, 1); got != " " {
					t.Fatalf("last erased position = %q", got)
				}
			} else if got != tt.want {
				t.Fatalf("screen prefix = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDisplayEraseToAddressWrapsNextAddress(t *testing.T) {
	screen := NewScreen()
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCSetBufferAddress, 24, 80,
		OCEraseAddress, 24, 80, 2, 0xff,
		0xc1,
	}
	if err := screen.Parse5250(screenRecord(t, OPOutput, payload)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ReadRange(1, 1, 1); got != "A" {
		t.Fatalf("wrapped character = %q, want A", got)
	}
}

func TestDisplayEraseToAddressCaptureSequence(t *testing.T) {
	screen := NewScreen()
	screenText := []byte{
		CmdESC, CmdWriteDisplay, 0, 0x20,
		OCSetBufferAddress, 1, 1,
	}
	screenText = append(screenText, displayText(t, "before")...)
	screenText = append(screenText,
		OCSetBufferAddress, 1, 2,
		OCEraseAddress, 27, 132, 2, 0xff,
		OCSetBufferAddress, 3, 132,
		OCEraseAddress, 21, 132, 2, 0xff,
		OCSetBufferAddress, 21, 132,
		0xc1,
	)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, screenText)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ReadRange(21, 132, 1); got != "A" {
		t.Fatalf("text after erase sequences = %q, want A", got)
	}
}

func TestPopupSaveRestoreLifecycle(t *testing.T) {
	wire := newLiveFixtureConn()
	screen := NewScreen()
	runDone := make(chan error, 1)
	go func() { runDone <- screen.Run(NewConnection(wire)) }()
	t.Cleanup(func() {
		_ = wire.Close()
		<-runDone
	})

	initial := popupBaseRecord(t)
	wire.push(append(append([]byte(nil), negotiation...), screenRecordWire(t, initial)...))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if got := screen.ReadRange(2, 2, 10); got != "BACKGROUND" {
		t.Fatalf("initial screen = %q", got)
	}

	f4Result := make(chan error, 1)
	go func() { f4Result <- screen.Send(ctx, AIDF4) }()
	for screen.IsReady() {
		select {
		case <-ctx.Done():
			t.Fatal("F4 did not consume invitation")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	wire.push(screenRecordWire(t, screenRecord(t, OPSave, []byte{CmdESC, CmdSaveImmediate})))
	var savePayload []byte
	for len(savePayload) == 0 {
		records := splitWireRecords(t, wire.written())
		if len(records) >= 3 {
			header, payload, err := DecodeGDS(records[len(records)-1])
			if err != nil {
				t.Fatal(err)
			}
			if header.OpCode != OPSave || header.Flags != gdsClientFlags {
				t.Fatalf("save response header = %+v", header)
			}
			savePayload = append([]byte(nil), payload...)
		}
		select {
		case <-ctx.Done():
			t.Fatal("save response not sent")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	wire.push(screenRecordWire(t, popupWindowRecord(t)))
	select {
	case err := <-f4Result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("popup invitation not received")
	}
	if rows, cols := screen.Dimensions(); rows != 27 || cols != 132 {
		t.Fatalf("popup dimensions = %dx%d", rows, cols)
	}
	if got := screen.ReadRange(4, 4, 6); got != "SELECT" {
		t.Fatalf("popup text = %q", got)
	}
	fields := screen.InputFields()
	if len(fields) != 1 || fields[0].Row != 5 || fields[0].Col != 4 {
		t.Fatalf("popup fields = %+v", fields)
	}

	f12Result := make(chan error, 1)
	go func() { f12Result <- screen.Send(ctx, AIDF12) }()
	for screen.IsReady() {
		select {
		case <-ctx.Done():
			t.Fatal("F12 did not consume invitation")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	restore := screenRecord(t, OPRestore, savePayload)
	returnDisplay := []byte{CmdESC, CmdWriteDisplay, 0, 0x28,
		OCSetBufferAddress, 2, 2}
	returnDisplay = append(returnDisplay, displayText(t, "BACKGROUND")...)
	returnDisplay = append(returnDisplay, CmdESC, CmdReadMDT, 0, 0)
	closeStream := append(screenRecordWire(t, screenRecord(t, OPOutput, []byte{CmdESC, CmdClearUnit})), screenRecordWire(t, restore)...)
	closeStream = append(closeStream, screenRecordWire(t, screenRecord(t, OPInvite, returnDisplay))...)
	wire.push(closeStream)
	select {
	case err := <-f12Result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("screen was not ready after restore")
	}
	if rows, cols := screen.Dimensions(); rows != 24 || cols != 80 {
		t.Fatalf("restored dimensions = %dx%d", rows, cols)
	}
	if got := screen.ReadRange(2, 2, 10); got != "BACKGROUND" {
		t.Fatalf("restored screen = %q", got)
	}
	if len(screen.InputFields()) != 1 {
		t.Fatalf("restored fields = %+v", screen.InputFields())
	}

	outgoing := splitWireRecords(t, wire.written())
	aid, payload, err := DecodeGDS(outgoing[1])
	if err != nil {
		t.Fatal(err)
	}
	if aid.OpCode != OPPutGet || len(payload) < 3 || payload[2] != AIDF4 {
		t.Fatalf("F4 request = %+v payload %x", aid, payload)
	}
	aid, payload, err = DecodeGDS(outgoing[len(outgoing)-1])
	if err != nil {
		t.Fatal(err)
	}
	if aid.OpCode != OPPutGet || len(payload) < 3 || payload[2] != AIDF12 {
		t.Fatalf("F12 request = %+v payload %x", aid, payload)
	}
}

func popupBaseRecord(t *testing.T) []byte {
	t.Helper()
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0x20,
		OCInsertCursor, 2, 2,
		OCSetBufferAddress, 2, 2,
	}
	payload = append(payload, displayText(t, "BACKGROUND")...)
	payload = append(payload,
		OCSetBufferAddress, 3, 2,
		OCStartField, 0x40, 0x20, 0x24, 0, 4,
	)
	payload = append(payload, displayText(t, "BASE")...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	return screenRecord(t, OPInvite, payload)
}

func popupWindowRecord(t *testing.T) []byte {
	t.Helper()
	payload := []byte{
		CmdESC, CmdClearUnitAlternate, 0,
		CmdESC, CmdWriteDisplay, 0, 0x20,
		OCStartHeader, 0,
		OCSetBufferAddress, 2, 4,
		OCWriteDisplayField, 0, 22,
		0xd9, 0x51, 0x80, 0, 0, 8, 24,
		0x0d, 0x01, 0x80, 0x29, 0x29,
		0x40, 0x40, 0x40, 0x40, 0x40, 0x40, 0x40, 0x40,
		OCSetBufferAddress, 4, 4,
	}
	payload = append(payload, displayText(t, "SELECT")...)
	payload = append(payload,
		OCSetBufferAddress, 5, 3,
		OCStartField, 0x40, 0x20, 0x24, 0, 8,
	)
	payload = append(payload, displayText(t, "CHOICE  ")...)
	payload = append(payload, OCMoveCursor, 5, 4, CmdESC, CmdReadMDT, 0, 0)
	return screenRecord(t, OPInvite, payload)
}

func TestParseDisplayFailureIsAtomic(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"missing command", []byte{CmdESC}, io.ErrUnexpectedEOF},
		{"missing controls", []byte{CmdESC, CmdWriteDisplay, 0}, io.ErrUnexpectedEOF},
		{"truncated write error", []byte{CmdESC, CmdWriteError, 0x40}, io.ErrUnexpectedEOF},
		{"truncated address", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCSetBufferAddress, 1}, io.ErrUnexpectedEOF},
		{"zero address", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCSetBufferAddress, 0, 1}, nil},
		{"oversized address", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCSetBufferAddress, 25, 1}, nil},
		{"backwards repeat", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCSetBufferAddress, 2, 1, OCRepeatAddress, 1, 1, 0}, nil},
		{"truncated header", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartHeader, 7, 0}, io.ErrUnexpectedEOF},
		{"oversized header", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartHeader, 8}, nil},
		{"truncated field", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40}, io.ErrUnexpectedEOF},
		{"oversized field", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x20, 0xff, 0xff}, nil},
		{"overlapping field attributes", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x27, 0x07, 0x7f}, nil},
		{"unknown order", []byte{CmdESC, CmdWriteDisplay, 0, 0, 0x05}, ErrUnsupported5250Operation},
		{"truncated erase address", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCEraseAddress, 1}, io.ErrUnexpectedEOF},
		{"truncated erase selectors", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCEraseAddress, 1, 1, 2}, io.ErrUnexpectedEOF},
		{"zero erase address", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCEraseAddress, 0, 1, 2, 0xff}, nil},
		{"backwards erase", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCSetBufferAddress, 2, 1, OCEraseAddress, 1, 1, 2, 0xff}, nil},
		{"invalid erase length", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCEraseAddress, 1, 1, 1, 0xff}, nil},
		{"selective erase", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCEraseAddress, 1, 1, 2, 1}, ErrUnsupported5250Operation},
		{"truncated field control word", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x82}, io.ErrUnexpectedEOF},
		{"unknown field control word", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x83}, ErrUnsupported5250Operation},
		{"truncated write display field", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCWriteDisplayField, 0}, io.ErrUnexpectedEOF},
		{"short write display field", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCWriteDisplayField, 0, 3, 0xd9, 0x51}, nil},
		{"invalid write display field class", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCWriteDisplayField, 0, 9, 0xd8, 0x51, 0, 0, 0, 1, 1}, ErrUnsupported5250Operation},
		{"invalid write display field type", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCWriteDisplayField, 0, 9, 0xd9, 0x50, 0, 0, 0, 1, 1}, ErrUnsupported5250Operation},
		{"short create window field", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCWriteDisplayField, 0, 5, 0xd9, 0x51, 0}, nil},
		{"command after read", []byte{CmdESC, CmdReadMDT, 0, 0, CmdESC, CmdClearUnit}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen()
			initial := []byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0,
				OCStartField, 0x40, 0, 0x24, 0, 3, 0xc1}
			if err := screen.Parse5250(screenRecord(t, OPOutput, initial)); err != nil {
				t.Fatal(err)
			}
			before, fields := screen.Read(), append([]Field(nil), screen.InputFields()...)
			payload := append([]byte{CmdESC, CmdClearUnit}, tt.data...)
			err := screen.Parse5250(screenRecord(t, OPPutGet, payload))
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("Parse5250() = %v, want %v", err, tt.want)
			}
			if screen.Read() != before || !reflect.DeepEqual(screen.InputFields(), fields) {
				t.Fatal("failed record changed the screen")
			}
		})
	}
}

func TestParseWriteErrorAndContinueRead(t *testing.T) {
	screen := NewScreen()
	initial := []byte{
		CmdESC, CmdClearUnitAlternate, 0,
		CmdESC, CmdWriteDisplay, 0, 0x28,
		OCInsertCursor, 3, 13,
		OCSetBufferAddress, 2, 2,
	}
	initial = append(initial, displayText(t, "CURRENT")...)
	initial = append(initial,
		OCSetBufferAddress, 3, 2,
		OCStartField, 0x40, 0x20, 0x24, 0, 4,
	)
	initial = append(initial, displayText(t, "BASE")...)
	initial = append(initial, CmdESC, CmdReadMDT, 0, 0)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, initial)); err != nil {
		t.Fatal(err)
	}

	message := "Roll up or down past the first or last record in file."
	errorLine := make([]byte, screen.col)
	errorLine[0] = 0x22
	copy(errorLine[1:], mustEncodeEBCDIC(t, message))
	for i := 1 + len(message); i < len(errorLine); i++ {
		errorLine[i] = 0x40
	}
	errorLine[len(errorLine)-1] = 0x20
	payload := append([]byte{CmdESC, CmdWriteError}, errorLine...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ErrorLine(); !strings.Contains(got, message) {
		t.Fatalf("ErrorLine() = %q, want message %q", got, message)
	}
	if got := screen.ReadRange(2, 2, 7); got != "CURRENT" {
		t.Fatalf("screen text = %q, want CURRENT", got)
	}
	if got := len(screen.InputFields()); got != 1 {
		t.Fatalf("input fields = %d, want 1", got)
	}
	if row, col := screen.Cursor(); row != 3 || col != 13 {
		t.Fatalf("cursor = %d,%d, want 3,13", row, col)
	}
	if !screen.invited || !screen.readPending || screen.readCommand != CmdReadMDT {
		t.Fatal("write-error record did not establish a read invitation")
	}

	next := []byte{CmdESC, CmdWriteDisplay, 0, 0x28,
		OCSetBufferAddress, 1, 1}
	next = append(next, displayText(t, "NEXT")...)
	next = append(next, CmdESC, CmdReadMDT, 0, 0)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, next)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ErrorLine(); got != "" {
		t.Fatalf("normal display retained error line %q", got)
	}
}

func TestParseWriteErrorUsesActiveScreenWidth(t *testing.T) {
	screen := NewScreen()
	line := append(make([]byte, 0, screen.col), 0x22)
	line = append(line, mustEncodeEBCDIC(t, "WIDE")...)
	line = append(line, bytes.Repeat([]byte{0x40}, screen.col-len(line))...)
	payload := append([]byte{CmdESC, CmdWriteError}, line...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ErrorLine(); len(got) != 132 || !strings.HasPrefix(got, " WIDE") {
		t.Fatalf("27x132 ErrorLine() = len %d %q", len(got), got)
	}

	line = make([]byte, 80)
	line[0] = 0x22
	copy(line[1:], mustEncodeEBCDIC(t, "NARROW"))
	for i := 7; i < len(line); i++ {
		line[i] = 0x40
	}
	payload = append([]byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteError}, line...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	if got := screen.ErrorLine(); len(got) != 80 || !strings.HasPrefix(got, " NARROW") {
		t.Fatalf("24x80 ErrorLine() = len %d %q", len(got), got)
	}
}

func TestInvalidWriteErrorIsAtomic(t *testing.T) {
	screen := NewScreen()
	line := bytes.Repeat([]byte{0x40}, screen.col)
	line[0] = 0x22
	copy(line[1:], mustEncodeEBCDIC(t, "OLD"))
	payload := append([]byte{CmdESC, CmdWriteError}, line...)
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	beforeScreen := screen.Read()
	beforeError := screen.ErrorLine()

	line[10] = 0x05
	payload = append([]byte{CmdESC, CmdWriteError}, line...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	err := screen.Parse5250(screenRecord(t, OPPutGet, payload))
	if !errors.Is(err, ErrUnsupported5250Operation) {
		t.Fatalf("Parse5250() = %v, want ErrUnsupported5250Operation", err)
	}
	if got := screen.Read(); got != beforeScreen {
		t.Fatal("invalid write-error line changed the screen")
	}
	if got := screen.ErrorLine(); got != beforeError {
		t.Fatalf("invalid write-error line changed ErrorLine(): %q", got)
	}
}

func TestReceiveRequiresFreshDisplayAndReadInvitation(t *testing.T) {
	display := []byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0, 0xc1}
	read := []byte{CmdESC, CmdReadInput, 0, 0}
	tests := []struct {
		name    string
		records [][]byte
	}{
		{"display without read", [][]byte{screenRecord(t, OPPutGet, display)}},
		{"read without display", [][]byte{screenRecord(t, OPPutGet, read)}},
		{"no invitation", [][]byte{screenRecord(t, OPOutput, append(append([]byte(nil), display...), read...))}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen()
			if err := screen.Parse5250(screenRecord(t, OPOutput, display)); err != nil {
				t.Fatal(err)
			}
			wire := screenWire(t, tt.records...)
			conn := NewConnection(wire)
			defer conn.Close()
			if err := screen.Receive(conn); !errors.Is(err, io.EOF) {
				t.Fatalf("Receive() = %v, want incomplete screen error", err)
			}
		})
	}
}

func TestReceiveDeadlineBeforeReadInvitation(t *testing.T) {
	record := screenRecord(t, OPOutput, []byte{
		CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0, 0xc1,
	})
	stream := screenWire(t, record).input
	client, server := net.Pipe()
	defer server.Close()
	conn := NewConnection(client)
	defer conn.Close()
	if err := client.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := server.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	writeDone := make(chan error, 1)
	go func() {
		response := make([]byte, len(negotiationResponse))
		_, err := io.ReadFull(server, response)
		if err == nil && !bytes.Equal(response, negotiationResponse) {
			err = errors.New("unexpected negotiation response")
		}
		readDone <- err
	}()
	go func() {
		_, err := io.Copy(server, stream)
		writeDone <- err
	}()
	screen := NewScreen()
	if err := screen.Receive(conn); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Receive() = %v, want deadline error, not partial-screen success", err)
	}
	if err := <-readDone; err != nil {
		t.Fatal(err)
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	if !conn.closed.Load() {
		t.Fatal("connection was not closed after timeout")
	}
}

func inputScreenRecord(t *testing.T, opcode byte, readCommand byte) []byte {
	t.Helper()
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCInsertCursor, 1, 2,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x40, 0x20, 0x24, 0, 4,
	}
	payload = append(payload, displayText(t, "OLD ")...)
	payload = append(payload, CmdESC, readCommand, 0, 0)
	return screenRecord(t, opcode, payload)
}

func TestSetFieldOnlyUpdatesParsedInputFields(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(inputScreenRecord(t, OPPutGet, CmdReadMDT)); err != nil {
		t.Fatal(err)
	}
	if err := screen.SetField(1, 2, "USER"); err != nil {
		t.Fatal(err)
	}
	if got := screen.ReadRange(1, 2, 4); got != "USER" {
		t.Fatalf("field text = %q, want USER", got)
	}
	if got := screen.InputFields()[0].Value; got != "USER" {
		t.Fatalf("field value = %q, want USER", got)
	}
	for _, test := range []struct {
		row, col int
		value    string
	}{
		{1, 1, "X"},
		{2, 1, "X"},
		{1, 2, "TOOLONG"},
		{1, 2, "☃"},
	} {
		if err := screen.SetField(test.row, test.col, test.value); err == nil {
			t.Errorf("SetField(%d, %d, %q) unexpectedly succeeded", test.row, test.col, test.value)
		}
	}
}

func TestAIDKeyCodesAndValidation(t *testing.T) {
	keys := []struct {
		key  byte
		want byte
	}{
		{AIDClear, 0xBD}, {AIDEnter, 0xF1}, {AIDHelp, 0xF3},
		{AIDRollDown, 0xF4}, {AIDRollUp, 0xF5},
		{AIDRollLeft, 0xD9}, {AIDRollRight, 0xDA}, {AIDPrint, 0xF6},
		{AIDPageUp, 0xF4}, {AIDPageDown, 0xF5},
		{AIDF1, 0x31}, {AIDF2, 0x32}, {AIDF3, 0x33}, {AIDF4, 0x34},
		{AIDF5, 0x35}, {AIDF6, 0x36}, {AIDF7, 0x37}, {AIDF8, 0x38},
		{AIDF9, 0x39}, {AIDF10, 0x3A}, {AIDF11, 0x3B}, {AIDF12, 0x3C},
		{AIDF13, 0xB1}, {AIDF14, 0xB2}, {AIDF15, 0xB3}, {AIDF16, 0xB4},
		{AIDF17, 0xB5}, {AIDF18, 0xB6}, {AIDF19, 0xB7}, {AIDF20, 0xB8},
		{AIDF21, 0xB9}, {AIDF22, 0xBA}, {AIDF23, 0xBB}, {AIDF24, 0xBC},
	}
	var valid [256]bool
	for _, key := range keys {
		if key.key != key.want {
			t.Errorf("AID code = 0x%02x, want 0x%02x", key.key, key.want)
		}
		valid[key.want] = true
	}
	for i, want := range valid {
		if got := validAIDKey(byte(i)); got != want {
			t.Errorf("validAIDKey(0x%02x) = %t, want %t", i, got, want)
		}
	}
	if err := NewScreen().Send(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "unknown 5250 AID key") {
		t.Errorf("Send with invalid AID = %v, want unknown AID error", err)
	}
}

func TestAIDMnemonics(t *testing.T) {
	tests := map[string]byte{
		"@C": AIDClear, "@E": AIDEnter, "@H": AIDHelp, "@P": AIDPrint,
		"@1": AIDF1, "@9": AIDF9, "@a": AIDF10, "@o": AIDF24,
		"@u": AIDPageUp, "@v": AIDPageDown,
		"@A@u": AIDRollUp, "@A@v": AIDRollDown,
	}
	for mnemonic, want := range tests {
		got, ok := GetAID(mnemonic)
		if !ok || got != want {
			t.Errorf("GetAID(%q) = 0x%02x, %t; want 0x%02x, true",
				mnemonic, got, ok, want)
		}
	}
	for _, mnemonic := range []string{"@L", "@U", "@V", "@Z", "@B", "@A", "@u ", "@E@"} {
		if aid, ok := GetAID(mnemonic); ok {
			t.Errorf("GetAID(%q) = 0x%02x, true; want unknown", mnemonic, aid)
		}
	}
}

func TestPageMnemonicsSendExpectedAIDs(t *testing.T) {
	for _, tt := range []struct {
		mnemonic string
		want     byte
	}{
		{"@u", 0xF4},
		{"@v", 0xF5},
		{"@A@u", 0xF5},
		{"@A@v", 0xF4},
	} {
		t.Run(tt.mnemonic, func(t *testing.T) {
			screen := NewScreen()
			if err := screen.Parse5250(inputScreenRecord(t, OPPutGet, CmdReadMDT)); err != nil {
				t.Fatal(err)
			}
			wire := newLiveFixtureConn()
			conn := NewConnection(wire)
			t.Cleanup(func() { _ = conn.Close() })
			conn.local[TNBinary] = true
			conn.remote[TNBinary] = true
			conn.local[TNEOR] = true
			conn.remote[TNEOR] = true
			conn.local[TNTerminalType] = true
			conn.terminalSent = true
			screen.mu.Lock()
			screen.connection = conn
			screen.running = true
			screen.mu.Unlock()

			aid, ok := GetAID(tt.mnemonic)
			if !ok {
				t.Fatalf("GetAID(%q) did not resolve", tt.mnemonic)
			}
			if err := screen.send(aid); err != nil {
				t.Fatal(err)
			}
			stream := append(append([]byte(nil), negotiationResponse...), wire.written()...)
			outgoing := splitWireRecords(t, stream)
			_, payload, err := DecodeGDS(outgoing[len(outgoing)-1])
			if err != nil {
				t.Fatal(err)
			}
			if len(payload) < 3 || payload[2] != tt.want {
				t.Fatalf("%s payload = %x, want AID 0x%02x", tt.mnemonic, payload, tt.want)
			}
		})
	}
}

func TestPageAIDIncludesModifiedFieldData(t *testing.T) {
	screen := NewScreen()
	if err := screen.Parse5250(inputScreenRecord(t, OPPutGet, CmdReadMDT)); err != nil {
		t.Fatal(err)
	}
	if err := screen.SetField(1, 2, "X"); err != nil {
		t.Fatal(err)
	}

	wire := newLiveFixtureConn()
	conn := NewConnection(wire)
	t.Cleanup(func() { _ = conn.Close() })
	conn.local[TNBinary] = true
	conn.remote[TNBinary] = true
	conn.local[TNEOR] = true
	conn.remote[TNEOR] = true
	conn.local[TNTerminalType] = true
	conn.terminalSent = true
	screen.mu.Lock()
	screen.connection = conn
	screen.running = true
	screen.mu.Unlock()

	if err := screen.sendAt(3, 13, AIDPageUp); err != nil {
		t.Fatal(err)
	}
	stream := append(append([]byte(nil), negotiationResponse...), wire.written()...)
	outgoing := splitWireRecords(t, stream)
	_, payload, err := DecodeGDS(outgoing[len(outgoing)-1])
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{3, 13, AIDPageUp, OCSetBufferAddress, 1, 2, 0xE7}
	if !bytes.Equal(payload, want) {
		t.Fatalf("Page Up payload = %x, want %x", payload, want)
	}
}

func TestAIDFunctionKeyMasks(t *testing.T) {
	keys := []byte{
		AIDF1, AIDF2, AIDF3, AIDF4, AIDF5, AIDF6, AIDF7, AIDF8,
		AIDF9, AIDF10, AIDF11, AIDF12, AIDF13, AIDF14, AIDF15, AIDF16,
		AIDF17, AIDF18, AIDF19, AIDF20, AIDF21, AIDF22, AIDF23, AIDF24,
	}
	for slot, key := range keys {
		header := make([]byte, 7)
		header[6-slot/8] = 1 << (slot % 8)
		if aidSendsFieldData(key, header) {
			t.Errorf("AID 0x%02x sent field data despite its mask", key)
		}
		for otherSlot, otherKey := range keys {
			if otherSlot != slot && !aidSendsFieldData(otherKey, header) {
				t.Errorf("mask for AID 0x%02x suppressed AID 0x%02x", key, otherKey)
			}
		}
		if !aidSendsFieldData(key, header[:6]) {
			t.Errorf("AID 0x%02x was suppressed with a short header", key)
		}
		if !aidSendsFieldData(AIDEnter, header) {
			t.Error("function-key mask suppressed Enter")
		}
	}
}

func TestSendAtRejectsOutOfRangeCoordinates(t *testing.T) {
	screen := NewScreen()
	screen.cursor = 7
	for _, tt := range []struct{ row, col int }{
		{0, 1}, {1, 0}, {1, screen.col + 1}, {screen.row + 1, 1}, {2, 1 - screen.col},
	} {
		if err := screen.SendAt(context.Background(), tt.row, tt.col, AIDEnter); err == nil || !strings.Contains(err.Error(), "cursor position out of range") {
			t.Errorf("SendAt(%d, %d) = %v, want out-of-range error", tt.row, tt.col, err)
		}
		if screen.cursor != 7 {
			t.Fatalf("invalid position changed cursor to %d", screen.cursor)
		}
	}
}

func TestReadMDTAddressesFirstDataPosition(t *testing.T) {
	tests := []struct {
		name                       string
		attributeRow, attributeCol byte
		dataRow, dataCol           byte
	}{
		{"first row", 1, 1, 1, 2},
		{"last column", 1, 79, 1, 80},
		{"next row", 1, 80, 2, 1},
		{"last screen position", 24, 79, 24, 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := screenWire(t, screenRecord(t, OPNone, nil))
			conn := NewConnection(wire)
			if _, err := conn.ReadRecord(); err != nil {
				t.Fatal(err)
			}
			screen := NewScreen()
			if err := screen.start(conn); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = screen.Disconnect() })

			payload := []byte{
				CmdESC, CmdClearUnit,
				CmdESC, CmdWriteDisplay, 0, 0,
				OCInsertCursor, 3, 7,
				OCSetBufferAddress, tt.attributeRow, tt.attributeCol,
				OCStartField, 0x40, 0, 0x20, 0, 1,
				CmdESC, CmdReadMDT, 0, 0,
			}
			if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
				t.Fatal(err)
			}
			fields := screen.InputFields()
			if len(fields) != 1 || fields[0].Row != int(tt.dataRow) || fields[0].Col != int(tt.dataCol) {
				t.Fatalf("input fields = %+v, want first data position (%d, %d)", fields, tt.dataRow, tt.dataCol)
			}
			if err := screen.SetField(int(tt.dataRow), int(tt.dataCol), "A"); err != nil {
				t.Fatal(err)
			}
			if got := screen.ReadRange(int(tt.dataRow), int(tt.dataCol), 1); got != "A" {
				t.Fatalf("field data = %q, want A", got)
			}
			if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
				t.Fatal(err)
			}
			cursorRow, cursorCol := byte(3), byte(7)
			if tt.name == "next row" {
				cursorRow, cursorCol = 2, 1
				if err := screen.sendAt(int(cursorRow), int(cursorCol), AIDEnter); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := screen.send(AIDEnter); err != nil {
					t.Fatal(err)
				}
			}
			record, err := EncodeGDS(gdsClientFlags, OPPutGet, []byte{cursorRow, cursorCol, AIDEnter, OCSetBufferAddress, tt.dataRow, tt.dataCol, 0xC1})
			if err != nil {
				t.Fatal(err)
			}
			want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
			if !bytes.Equal(wire.output.Bytes(), want) {
				t.Fatalf("outgoing bytes = %x, want %x", wire.output.Bytes(), want)
			}
		})
	}
}

func TestSendRequiresInvitationAndEncodesModifiedFields(t *testing.T) {
	wire := screenWire(t, screenRecord(t, OPNone, nil))
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	if err := screen.start(conn); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if screen.IsReady() {
		t.Fatal("an invite without a host read command marked the session ready")
	}
	if err := screen.Send(context.Background(), AIDEnter); !errors.Is(err, ErrHostNotInvited) {
		t.Fatalf("Send before host invitation = %v, want ErrHostNotInvited", err)
	}
	if err := screen.Parse5250(inputScreenRecord(t, OPPutGet, CmdReadMDT)); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if !screen.IsReady() {
		t.Fatal("screen did not become ready after the host read invitation")
	}
	if err := screen.SetField(1, 2, "A"); err != nil {
		t.Fatal(err)
	}
	if err := screen.Write(1, 2, "Z"); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if err := screen.send(AIDEnter); err != nil {
		t.Fatal(err)
	}
	if screen.IsReady() {
		t.Fatal("successful Send did not consume the host invitation")
	}

	payload := []byte{1, 2, AIDEnter, OCSetBufferAddress, 1, 2, 0xC1}
	record, err := EncodeGDS(gdsClientFlags, OPPutGet, payload)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("outgoing bytes = %x, want %x", wire.output.Bytes(), want)
	}
	_ = screen.Disconnect()
}

func TestSendReadInputIncludesEveryInputFieldWithoutSBA(t *testing.T) {
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCMoveCursor, 1, 2,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x40, 0x20, 0x24, 0, 2,
	}
	payload = append(payload, displayText(t, "A ")...)
	payload = append(payload,
		OCSetBufferAddress, 1, 5,
		OCStartField, 0x40, 0x20, 0x24, 0, 2)
	payload = append(payload, displayText(t, "B ")...)
	payload = append(payload, CmdESC, CmdReadInput, 0, 0)

	wire := screenWire(t, screenRecord(t, OPNone, nil))
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	if err := screen.start(conn); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if err := screen.SetField(1, 2, "X"); err != nil {
		t.Fatal(err)
	}

	fields := screen.InputFields()
	fields[0].Row = 2
	fields = append(fields, Field{Row: 3, Col: 1, Length: 1})
	if err := screen.send(AIDEnter); err != nil {
		t.Fatal(err)
	}

	record, err := EncodeGDS(gdsClientFlags, OPPutGet, []byte{1, 2, AIDEnter, 0xE7, 0xC2, 0x40})
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("outgoing bytes = %x, want %x", wire.output.Bytes(), want)
	}
	_ = screen.Disconnect()
}

func TestSendHonorsFunctionKeyFieldDataMask(t *testing.T) {
	payload := []byte{
		CmdESC, CmdClearUnit,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCStartHeader, 7, 0, 0, 0, 0, 0, 0, 1,
		OCInsertCursor, 1, 2,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x40, 0x20, 0x24, 0, 4,
	}
	payload = append(payload, displayText(t, "OLD ")...)
	payload = append(payload, CmdESC, CmdReadMDT, 0, 0)
	wire := screenWire(t, screenRecord(t, OPNone, nil))
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen()
	if err := screen.start(conn); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPPutGet, payload)); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if err := screen.SetField(1, 2, "X"); err != nil {
		t.Fatal(err)
	}
	if err := screen.send(AIDF1); err != nil {
		t.Fatal(err)
	}

	record, err := EncodeGDS(gdsClientFlags, OPPutGet, []byte{1, 2, AIDF1})
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("outgoing bytes = %x, want %x", wire.output.Bytes(), want)
	}
	_ = screen.Disconnect()
}

func TestSendWaitsForInvitation(t *testing.T) {
	tests := []struct {
		name string
		send func(context.Context, *Screen) error
		row  byte
		col  byte
	}{
		{"Send", func(ctx context.Context, s *Screen) error {
			return s.Send(ctx, AIDEnter)
		}, 1, 2},
		{"SendAt", func(ctx context.Context, s *Screen) error {
			return s.SendAt(ctx, 3, 7, AIDEnter)
		}, 3, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := newLiveFixtureConn()
			screen := NewScreen()
			runDone := make(chan error, 1)
			go func() { runDone <- screen.Run(NewConnection(wire)) }()
			t.Cleanup(func() {
				_ = wire.Close()
				<-runDone
			})
			wire.push(append(append([]byte(nil), negotiation...), screenRecordWire(t, inputScreenRecord(t, OPInvite, CmdReadMDT))...))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := screen.WaitReady(ctx); err != nil {
				t.Fatal(err)
			}

			screen.mu.RLock()
			changed := screen.stateChanged
			screen.mu.RUnlock()
			result := make(chan error, 1)
			go func() { result <- tt.send(ctx, screen) }()
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal("send did not complete")
			}
			select {
			case err := <-result:
				t.Fatalf("send returned before another invitation: %v", err)
			default:
			}
			if screen.IsReady() {
				t.Fatal("send did not consume the invitation")
			}
			record, err := EncodeGDS(gdsClientFlags, OPPutGet, []byte{tt.row, tt.col, AIDEnter})
			if err != nil {
				t.Fatal(err)
			}
			want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
			if got := wire.written(); !bytes.Equal(got, want) {
				t.Fatalf("outgoing bytes = %x, want %x", got, want)
			}
			wire.push(screenRecordWire(t, screenRecord(t, OPInvite, []byte{CmdESC, CmdReadMDT, 0, 0})))
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("send did not return after invitation")
			}
		})
	}
}

func TestSendContextAndWaitErrors(t *testing.T) {
	tests := []struct {
		name string
		send func(context.Context, *Screen) error
	}{
		{"Send", func(ctx context.Context, s *Screen) error {
			return s.Send(ctx, AIDEnter)
		}},
		{"SendAt", func(ctx context.Context, s *Screen) error {
			return s.SendAt(ctx, 1, 2, AIDEnter)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen()
			if err := tt.send(nil, screen); err == nil {
				t.Fatal("nil context unexpectedly accepted")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := tt.send(ctx, screen); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled context = %v, want context.Canceled", err)
			}
			if err := tt.send(context.Background(), screen); !errors.Is(err, ErrScreenNotRunning) {
				t.Fatalf("send on inactive screen = %v, want ErrScreenNotRunning", err)
			}

			wire := newLiveFixtureConn()
			runDone := make(chan error, 1)
			go func() { runDone <- screen.Run(NewConnection(wire)) }()
			t.Cleanup(func() {
				_ = wire.Close()
				<-runDone
			})
			wire.push(append(append([]byte(nil), negotiation...), screenRecordWire(t, inputScreenRecord(t, OPInvite, CmdReadMDT))...))
			readyCtx, readyCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer readyCancel()
			if err := screen.WaitReady(readyCtx); err != nil {
				t.Fatal(err)
			}
			screen.mu.RLock()
			changed := screen.stateChanged
			screen.mu.RUnlock()
			waitCtx, waitCancel := context.WithCancel(context.Background())
			defer waitCancel()
			result := make(chan error, 1)
			go func() { result <- tt.send(waitCtx, screen) }()
			select {
			case <-changed:
			case <-readyCtx.Done():
				t.Fatal("send did not complete")
			}
			waitCancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("wait = %v, want context.Canceled", err)
				}
			case <-readyCtx.Done():
				t.Fatal("send did not return after cancellation")
			}
			if screen.IsReady() {
				t.Fatal("cancellation restored consumed invitation")
			}
		})
	}
}

func TestSendTimeoutAfterSend(t *testing.T) {
	tests := []struct {
		name string
		send func(context.Context, *Screen) error
	}{
		{"Send", func(ctx context.Context, s *Screen) error {
			return s.Send(ctx, AIDEnter)
		}},
		{"SendAt", func(ctx context.Context, s *Screen) error {
			return s.SendAt(ctx, 1, 2, AIDEnter)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := screenWire(t, screenRecord(t, OPNone, nil))
			conn := NewConnection(wire)
			if _, err := conn.ReadRecord(); err != nil {
				t.Fatal(err)
			}
			screen := NewScreen()
			if err := screen.start(conn); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = screen.Disconnect() })
			if err := screen.Parse5250(inputScreenRecord(t, OPInvite, CmdReadMDT)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			if err := tt.send(ctx, screen); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wait = %v, want context.DeadlineExceeded", err)
			}
			if screen.IsReady() {
				t.Fatal("timed-out wait restored consumed invitation")
			}
			record, err := EncodeGDS(gdsClientFlags, OPPutGet, []byte{1, 2, AIDEnter})
			if err != nil {
				t.Fatal(err)
			}
			want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
			if got := wire.output.Bytes(); !bytes.Equal(got, want) {
				t.Fatalf("outgoing bytes = %x, want %x", got, want)
			}
		})
	}
}

func TestRunTracksCancelInviteAndReinvitation(t *testing.T) {
	wire := newLiveFixtureConn()
	conn := NewConnection(wire)
	screen := NewScreen()
	done := make(chan error, 1)
	go func() { done <- screen.Run(conn) }()

	invite := inputScreenRecord(t, OPInvite, CmdReadMDT)
	initial := append(append([]byte(nil), negotiation...), screenRecordWire(t, invite)...)
	wire.push(initial)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	screen.mu.RLock()
	changed := screen.stateChanged
	screen.mu.RUnlock()
	wire.push(screenRecordWire(t, screenRecord(t, OPCancelInvite, nil)))
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("Cancel Invite was not processed")
	}
	if screen.IsReady() {
		t.Fatal("Cancel Invite did not revoke readiness")
	}
	if err := screen.Send(context.Background(), AIDEnter); !errors.Is(err, ErrHostNotInvited) {
		t.Fatalf("Send after Cancel Invite = %v, want ErrHostNotInvited", err)
	}

	wire.push(screenRecordWire(t, screenRecord(t, OPInvite, []byte{CmdESC, CmdReadMDT, 0, 0})))
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady after reinvitation = %v", err)
	}
	if !screen.IsReady() {
		t.Fatal("screen did not become ready after a new host read command")
	}

	if err := wire.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil after the connection closed")
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after the connection closed")
	}
	if screen.IsReady() {
		t.Fatal("closed connection still reported host readiness")
	}
	if err := screen.WaitReady(ctx); err == nil {
		t.Fatal("WaitReady succeeded after the connection closed")
	}

	cancelRecord, err := EncodeGDS(0, OPCancelInvite, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantOutput := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, cancelRecord)...)
	if !bytes.Equal(wire.written(), wantOutput) {
		t.Fatalf("session output = %x, want negotiation and Cancel Invite acknowledgement %x", wire.written(), wantOutput)
	}
}
