package go5250

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"testing"
	"time"
)

type fixtureAddr string

func (a fixtureAddr) Network() string { return "fixture" }
func (a fixtureAddr) String() string  { return string(a) }

type fixtureConn struct {
	input  *bytes.Reader
	output bytes.Buffer
	closed bool
}

func (c *fixtureConn) Read(p []byte) (int, error)       { return c.input.Read(p) }
func (c *fixtureConn) Write(p []byte) (int, error)      { return c.output.Write(p) }
func (c *fixtureConn) Close() error                     { c.closed = true; return nil }
func (c *fixtureConn) LocalAddr() net.Addr              { return fixtureAddr("local") }
func (c *fixtureConn) RemoteAddr() net.Addr             { return fixtureAddr("remote") }
func (c *fixtureConn) SetDeadline(time.Time) error      { return nil }
func (c *fixtureConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fixtureConn) SetWriteDeadline(time.Time) error { return nil }

type shortWriteConn struct {
	*fixtureConn
	fail bool
}

func (c *shortWriteConn) Write(p []byte) (int, error) {
	if c.fail {
		return 0, nil
	}
	return c.fixtureConn.Write(p)
}

var negotiation = []byte{
	TNIAC, TNDO, TNTerminalType,
	TNIAC, TNSB, TNTerminalType, TNTerminalTypeSend, TNIAC, TNSE,
	TNIAC, TNDO, TNEOR,
	TNIAC, TNWILL, TNEOR,
	TNIAC, TNDO, TNBinary,
	TNIAC, TNWILL, TNBinary,
}

var negotiationResponse = append(
	append([]byte{TNIAC, TNWILL, TNTerminalType, TNIAC, TNSB, TNTerminalType, TNTerminalTypeIS}, []byte(terminalType)...),
	TNIAC, TNSE, TNIAC, TNWILL, TNEOR, TNIAC, TNDO, TNEOR,
	TNIAC, TNWILL, TNBinary, TNIAC, TNDO, TNBinary,
)

func TestRecordFramingAndNegotiation(t *testing.T) {
	stream := append([]byte{}, negotiation...)
	stream = append(stream,
		TNIAC, TNDO, TNBinary, // duplicate, no response
		TNIAC, TNWILL, TNTerminalType, // unsupported direction
		0x12, TNIAC, TNIAC, 0x34, TNIAC, TNEORCmd,
		0x56, TNIAC, TNEORCmd,
	)
	wire := &fixtureConn{input: bytes.NewReader(stream)}
	c := NewConnection(wire)
	first, err := c.ReadRecord()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, []byte{0x12, TNIAC, 0x34}) {
		t.Fatalf("first record = %x", first)
	}
	second, err := c.ReadRecord()
	if err != nil || !bytes.Equal(second, []byte{0x56}) {
		t.Fatalf("second record = %x, %v", second, err)
	}
	if err := c.WriteRecord([]byte{0x11, TNIAC, 0x22}); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{}, negotiationResponse...)
	want = append(want, TNIAC, TNDONT, TNTerminalType, 0x11, TNIAC, TNIAC, 0x22, TNIAC, TNEORCmd)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("output = %x, want %x", wire.output.Bytes(), want)
	}
}

func TestFragmentedNegotiationAndRecord(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	_ = server.SetDeadline(time.Now().Add(2 * time.Second))
	c := NewConnection(client)
	defer c.Close()
	serverDone := make(chan error, 1)
	go func() {
		exchange := func(request, response []byte) error {
			for _, b := range request {
				if _, err := server.Write([]byte{b}); err != nil {
					return err
				}
			}
			got := make([]byte, len(response))
			if _, err := io.ReadFull(server, got); err != nil {
				return err
			}
			if !bytes.Equal(got, response) {
				return fmt.Errorf("response %x, want %x", got, response)
			}
			return nil
		}
		steps := []struct{ request, response []byte }{
			{[]byte{TNIAC, TNDO, TNTerminalType}, []byte{TNIAC, TNWILL, TNTerminalType}},
			{[]byte{TNIAC, TNSB, TNTerminalType, TNTerminalTypeSend, TNIAC, TNSE}, append(append([]byte{TNIAC, TNSB, TNTerminalType, TNTerminalTypeIS}, terminalType...), TNIAC, TNSE)},
			{[]byte{TNIAC, TNDO, TNEOR}, []byte{TNIAC, TNWILL, TNEOR}},
			{[]byte{TNIAC, TNWILL, TNEOR}, []byte{TNIAC, TNDO, TNEOR}},
			{[]byte{TNIAC, TNDO, TNBinary}, []byte{TNIAC, TNWILL, TNBinary}},
			{[]byte{TNIAC, TNWILL, TNBinary}, []byte{TNIAC, TNDO, TNBinary}},
		}
		for _, step := range steps {
			if err := exchange(step.request, step.response); err != nil {
				serverDone <- err
				return
			}
		}
		for _, b := range []byte{1, TNIAC, TNIAC, 2, TNIAC, TNEORCmd} {
			if _, err := server.Write([]byte{b}); err != nil {
				serverDone <- err
				return
			}
		}
		want := []byte{3, TNIAC, TNIAC, 4, TNIAC, TNEORCmd}
		got := make([]byte, len(want))
		if _, err := io.ReadFull(server, got); err != nil {
			serverDone <- err
			return
		}
		if !bytes.Equal(got, want) {
			serverDone <- fmt.Errorf("record %x, want %x", got, want)
			return
		}
		serverDone <- nil
	}()
	got, err := c.ReadRecord()
	if err != nil || !bytes.Equal(got, []byte{1, TNIAC, 2}) {
		t.Fatalf("record = %x, %v", got, err)
	}
	if err := c.WriteRecord([]byte{3, TNIAC, 4}); err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestGDSRecordAcrossTelnet(t *testing.T) {
	record, err := EncodeGDS(0, OPPutGet, []byte{0x04, TNIAC})
	if err != nil {
		t.Fatal(err)
	}
	stream := append([]byte{}, negotiation...)
	for _, b := range record {
		stream = append(stream, b)
		if b == TNIAC {
			stream = append(stream, b)
		}
	}
	stream = append(stream, TNIAC, TNEORCmd)
	wire := &fixtureConn{input: bytes.NewReader(stream)}
	c := NewConnection(wire)
	got, err := c.ReadRecord()
	if err != nil {
		t.Fatal(err)
	}
	header, payload, err := DecodeGDS(got)
	if err != nil || header.LRL != uint16(len(record)) || !bytes.Equal(payload, []byte{0x04, TNIAC}) {
		t.Fatalf("DecodeGDS() = %+v, %x, %v", header, payload, err)
	}
	if err := c.WriteRecord(record); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{}, negotiationResponse...)
	want = append(want, stream[len(negotiation):]...)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("outgoing record = %x, want %x", wire.output.Bytes(), want)
	}
}

func TestNegotiationDisableAndReject(t *testing.T) {
	stream := append([]byte{}, negotiation...)
	stream = append(stream,
		TNIAC, TNDONT, TNBinary, TNIAC, TNDONT, TNBinary,
		TNIAC, TNWONT, TNEOR, TNIAC, TNWONT, TNEOR,
		TNIAC, TNDO, TNNewEnv, TNIAC, TNWILL, TNNewEnv,
		TNIAC, TNEORCmd,
	)
	wire := &fixtureConn{input: bytes.NewReader(stream)}
	c := NewConnection(wire)
	if _, err := c.ReadRecord(); err == nil {
		t.Fatal("accepted a record after required options were disabled")
	}
	want := append([]byte{}, negotiationResponse...)
	want = append(want, TNIAC, TNWONT, TNBinary, TNIAC, TNDONT, TNEOR,
		TNIAC, TNWONT, TNNewEnv, TNIAC, TNDONT, TNNewEnv)
	if !bytes.Equal(wire.output.Bytes(), want) {
		t.Fatalf("output = %x, want %x", wire.output.Bytes(), want)
	}
	if !wire.closed {
		t.Fatal("connection not closed on read failure")
	}
	if _, err := c.ReadRecord(); !errors.Is(err, errConnectionClosed) {
		t.Fatalf("read after failure = %v, want closed connection", err)
	}
}

func TestReadRecordRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"partial record", []byte{1, 2}, io.ErrUnexpectedEOF},
		{"empty EOF", nil, io.EOF},
		{"partial command", []byte{TNIAC}, io.ErrUnexpectedEOF},
		{"partial option", []byte{TNIAC, TNDO}, io.ErrUnexpectedEOF},
		{"partial subnegotiation", []byte{TNIAC, TNSB, TNTerminalType, 1, TNIAC}, io.ErrUnexpectedEOF},
		{"unnegotiated eor", []byte{TNIAC, TNEORCmd}, nil},
		{"unnegotiated terminal type", []byte{TNIAC, TNSB, TNTerminalType, TNTerminalTypeSend, TNIAC, TNSE}, nil},
		{"invalid subnegotiation escape", []byte{TNIAC, TNSB, TNTerminalType, TNIAC, TNDO}, nil},
		{"oversized record", bytes.Repeat([]byte{1}, maxRecordSize+1), nil},
		{"oversized subnegotiation", append([]byte{TNIAC, TNSB, TNTerminalType}, bytes.Repeat([]byte{1}, maxSubnegotiationSize+1)...), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := &fixtureConn{input: bytes.NewReader(tt.data)}
			got, err := NewConnection(wire).ReadRecord()
			if err == nil || got != nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("ReadRecord() = %x, %v; want error %v", got, err, tt.want)
			}
			if !wire.closed {
				t.Fatal("connection not closed")
			}
		})
	}
}

func TestReadTimeoutIsErrorAndClosesConnection(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	c := NewConnection(client)
	_ = client.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	sent := make(chan error, 1)
	go func() { _, err := server.Write([]byte{1}); sent <- err }()
	got, err := c.ReadRecord()
	var netErr net.Error
	if got != nil || !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("ReadRecord() = %x, %v, want timeout", got, err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte{1}); err == nil {
		t.Fatal("connection remains open after timeout")
	}
}

func TestWriteRecordRequiresNegotiationAndBounds(t *testing.T) {
	wire := &fixtureConn{input: bytes.NewReader(nil)}
	c := NewConnection(wire)
	for _, data := range [][]byte{{1}, make([]byte, maxRecordSize+1)} {
		if err := c.WriteRecord(data); err == nil {
			t.Fatal("WriteRecord unexpectedly succeeded")
		}
	}
	if !reflect.DeepEqual(wire.output.Bytes(), []byte(nil)) {
		t.Fatalf("unexpected output %x", wire.output.Bytes())
	}
}

func TestWriteRecordClosesAfterShortWrite(t *testing.T) {
	stream := append([]byte{}, negotiation...)
	stream = append(stream, 1, TNIAC, TNEORCmd)
	wire := &shortWriteConn{fixtureConn: &fixtureConn{input: bytes.NewReader(stream)}}
	c := NewConnection(wire)
	if _, err := c.ReadRecord(); err != nil {
		t.Fatal(err)
	}
	wire.fail = true
	if err := c.WriteRecord([]byte{1}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("WriteRecord() = %v, want short write", err)
	}
	if !wire.closed {
		t.Fatal("connection not closed on write failure")
	}
}

func TestCloseUnblocksRead(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	c := NewConnection(client)
	done := make(chan error, 1)
	go func() {
		_, err := c.ReadRecord()
		done <- err
	}()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read unexpectedly succeeded after close")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock read")
	}
}
