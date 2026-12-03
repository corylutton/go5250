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

func TestParse5250RejectsUnsupportedQuery(t *testing.T) {
	// RFC 1205 section 4.1: Write Structured Field Query.
	record := []byte{0x00, 0x11, 0x12, 0xa0, 0, 0, 4, 0, 0, 3, 4, 0xf3, 0, 5, 0xd9, 0x70, 0}
	screen := NewScreen("localhost", 23)
	if err := screen.Parse5250(record); !errors.Is(err, ErrUnsupported5250Operation) {
		t.Fatalf("Parse5250() = %v, want unsupported operation", err)
	}
}

func TestEncodeEBCDICRejectsUnrepresentableText(t *testing.T) {
	_, err := EncodeEBCDIC("snowman ☃")
	if err == nil {
		t.Fatal("EncodeEBCDIC unexpectedly accepted text outside code page 037")
	}
}

func TestScreenWriteChecksBounds(t *testing.T) {
	screen := NewScreen("localhost", 23)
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
	screen := NewScreen("", 0)
	if err := screen.Receive(conn); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(screen.Read(), "\n"), "\n")
	if screen.Row != 24 || screen.Col != 80 || len(lines) != 24 {
		t.Fatalf("screen dimensions = %dx%d, printed rows = %d", screen.Row, screen.Col, len(lines))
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
	if len(screen.Fields) != 2 || screen.Fields[0].Row != 3 || screen.Fields[0].Col != 2 ||
		screen.Fields[1].Row != 4 || screen.Fields[1].Col != 2 ||
		screen.Fields[0].Length != 10 || screen.Fields[1].Value != strings.Repeat(" ", 8) {
		t.Fatalf("fields = %+v", screen.Fields)
	}
	if wire.input.Len() != 0 {
		t.Fatal("Receive returned before the invitation record")
	}
	if !bytes.Equal(wire.output.Bytes(), negotiationResponse) {
		t.Fatalf("unexpected user input or protocol replies: %x", wire.output.Bytes())
	}
}

func TestDisplayRepeatIncludesEndpointAndWraps(t *testing.T) {
	screen := NewScreen("", 0)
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

func TestParseDisplayFailureIsAtomic(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"missing command", []byte{CmdESC}, io.ErrUnexpectedEOF},
		{"missing controls", []byte{CmdESC, CmdWriteDisplay, 0}, io.ErrUnexpectedEOF},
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
		{"truncated field control word", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x82}, io.ErrUnexpectedEOF},
		{"unknown field control word", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x83}, ErrUnsupported5250Operation},
		{"field mutation control", []byte{CmdESC, CmdWriteDisplay, 0xa0, 0}, ErrUnsupported5250Operation},
		{"command after read", []byte{CmdESC, CmdReadMDT, 0, 0, CmdESC, CmdClearUnit}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := NewScreen("", 0)
			initial := []byte{CmdESC, CmdClearUnit, CmdESC, CmdWriteDisplay, 0, 0,
				OCStartField, 0x40, 0, 0x24, 0, 3, 0xc1}
			if err := screen.Parse5250(screenRecord(t, OPOutput, initial)); err != nil {
				t.Fatal(err)
			}
			before, fields := screen.Read(), append([]Field(nil), screen.Fields...)
			payload := append([]byte{CmdESC, CmdClearUnit}, tt.data...)
			err := screen.Parse5250(screenRecord(t, OPPutGet, payload))
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("Parse5250() = %v, want %v", err, tt.want)
			}
			if screen.Read() != before || !reflect.DeepEqual(screen.Fields, fields) {
				t.Fatal("failed record changed the screen")
			}
		})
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
			screen := NewScreen("", 0)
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
	screen := NewScreen("", 0)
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
	screen := NewScreen("", 0)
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

func TestSendRequiresInvitationAndEncodesModifiedFields(t *testing.T) {
	wire := screenWire(t, screenRecord(t, OPNone, nil))
	conn := NewConnection(wire)
	if _, err := conn.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	screen := NewScreen("", 0)
	if err := screen.start(conn); err != nil {
		t.Fatal(err)
	}
	if err := screen.Parse5250(screenRecord(t, OPInvite, nil)); err != nil {
		t.Fatal(err)
	}
	if screen.IsReady() {
		t.Fatal("an invite without a host read command marked the session ready")
	}
	if err := screen.Send(AIDKeys["ENTER"]); !errors.Is(err, ErrHostNotInvited) {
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
	if err := screen.Send(AIDKeys["ENTER"]); err != nil {
		t.Fatal(err)
	}
	if screen.IsReady() {
		t.Fatal("successful Send did not consume the host invitation")
	}

	payload := []byte{1, 2, AIDKeys["ENTER"], OCSetBufferAddress, 1, 1, 0xC1, 0x40, 0x40, 0x40}
	record, err := EncodeGDS(0, OPPutGet, payload)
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
	screen := NewScreen("", 0)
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
	screen.Fields[0].Row = 2
	screen.Fields = append(screen.Fields, Field{Row: 3, Col: 1, Length: 1})
	if err := screen.Send(AIDKeys["ENTER"]); err != nil {
		t.Fatal(err)
	}

	record, err := EncodeGDS(0, OPPutGet, []byte{1, 2, AIDKeys["ENTER"], 0xE7, 0x40, 0xC2, 0x40})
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
	screen := NewScreen("", 0)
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
	if err := screen.Send(AIDKeys["F1"]); err != nil {
		t.Fatal(err)
	}

	record, err := EncodeGDS(0, OPPutGet, []byte{1, 2, AIDKeys["F1"]})
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), negotiationResponse...), screenRecordWire(t, record)...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("outgoing bytes = %x, want %x", wire.output.Bytes(), want)
	}
	_ = screen.Disconnect()
}

func TestRunTracksCancelInviteAndReinvitation(t *testing.T) {
	wire := newLiveFixtureConn()
	conn := NewConnection(wire)
	screen := NewScreen("", 0)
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
	if err := screen.Send(AIDKeys["ENTER"]); !errors.Is(err, ErrHostNotInvited) {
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
