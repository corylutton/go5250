package go5250

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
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
	if err := screen.Write(27, 131, "AB"); err == nil {
		t.Fatal("Write unexpectedly accepted data beyond the screen")
	}
	if err := screen.Write(0, 0, "OK"); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix([]byte(screen.Read()), []byte("OK")) {
		t.Fatal("Write did not update the screen buffer")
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
	if len(screen.Fields) != 2 || screen.Fields[0].Row != 2 || screen.Fields[0].Col != 1 ||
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
	if got := screen.ReadRange(23, 78, 2); got != "AA" {
		t.Fatalf("repeat end = %q, want AA", got)
	}
	if got := screen.ReadRange(0, 0, 1); got != "B" {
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
		{"field control word", []byte{CmdESC, CmdWriteDisplay, 0, 0, OCStartField, 0x40, 0, 0x82}, ErrUnsupported5250Operation},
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
