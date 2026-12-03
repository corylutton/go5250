// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestProtocolLoginReplay(t *testing.T) {
	startup, err := EncodeGDSFlow(GDSFlowStartup,
		[]byte{0x60, 0x06, 0x00, 0x20},
		[]byte{0xc0, 0x00, 0x3d, 0x00, 0x00},
	)
	if err != nil {
		t.Fatal(err)
	}
	signIn := inputScreenRecord(t, OPPutGet, CmdReadMDT)

	wire := newLiveFixtureConn()
	screen := NewScreen()
	runDone := make(chan error, 1)
	go func() { runDone <- screen.Run(NewConnection(wire)) }()
	t.Cleanup(func() {
		_ = wire.Close()
		<-runDone
	})
	initial := append(append([]byte(nil), negotiation...), screenRecordWire(t, startup)...)
	initial = append(initial, screenRecordWire(t, signIn)...)
	wire.push(initial)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	fields := screen.InputFields()
	if len(fields) != 1 {
		t.Fatalf("sign-in fields = %d, want 1", len(fields))
	}
	if err := screen.SetField(1, 2, "TEST"); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() { result <- screen.SendAtAndWait(ctx, 1, 10, AIDEnter) }()
	deadline := time.After(time.Second)
	for screen.IsReady() {
		select {
		case <-deadline:
			t.Fatal("login send did not consume invitation")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	query := screenRecord(t, OPPutGet, []byte{
		CmdESC, CmdWriteStructured, 0x00, 0x05, 0xd9, 0x70, 0x00,
	})
	postLoginPayload := []byte{
		CmdESC, CmdClearUnitAlternate, 0,
		CmdESC, CmdWriteDisplay, 0, 0x28,
		OCSetBufferAddress, 1, 1,
		OCStartField, 0x40, 0x20, 0x24, 0, 8,
	}
	postLoginPayload = append(postLoginPayload, displayText(t, "READY   ")...)
	postLoginPayload = append(postLoginPayload, CmdESC, CmdReadMDTAlternate, 0, 0)
	reply := screenRecordWire(t, query)
	reply = append(reply, screenRecordWire(t, screenRecord(t, OPMessageOff, nil))...)
	reply = append(reply, screenRecordWire(t, screenRecord(t, OPMessageOn, nil))...)
	reply = append(reply, screenRecordWire(t, screenRecord(t, OPPutGet, postLoginPayload))...)
	wire.push(reply)

	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("login replay did not receive the post-login invitation")
	}
	rows, cols := screen.Dimensions()
	if rows != 27 || cols != 132 {
		t.Fatalf("post-login dimensions = %dx%d, want 27x132", rows, cols)
	}
	if len(screen.InputFields()) != 1 || !screen.KeyboardUnlocked() {
		t.Fatal("post-login field or keyboard state was not applied")
	}
	if !screen.MessageWaiting() {
		t.Fatal("message-on state was not applied")
	}

	outgoing := splitWireRecords(t, wire.written())
	if len(outgoing) != 3 {
		t.Fatalf("outgoing records = %d, want negotiation plus login and query reply", len(outgoing))
	}
	header, loginPayload, err := DecodeGDS(outgoing[1])
	if err != nil {
		t.Fatal(err)
	}
	if header.Flags != gdsClientFlags || header.OpCode != OPPutGet ||
		!bytes.Contains(loginPayload, mustEncodeEBCDIC(t, "TEST")) {
		t.Fatalf("generated login record has unexpected structure: %x", outgoing[1])
	}
	queryReply, err := NewConnection(nil).QueryReply()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(outgoing[2], queryReply) {
		t.Fatalf("query reply = %x, want %x", outgoing[2], queryReply)
	}
}

func TestProtocolF4ReadScreenReplay(t *testing.T) {
	wire := newLiveFixtureConn()
	screen := NewScreen()
	runDone := make(chan error, 1)
	go func() { runDone <- screen.Run(NewConnection(wire)) }()
	t.Cleanup(func() {
		_ = wire.Close()
		<-runDone
	})

	initial := append(append([]byte(nil), negotiation...),
		screenRecordWire(t, inputScreenRecord(t, OPPutGet, CmdReadMDT))...)
	wire.push(initial)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		result <- screen.SendAtAndWait(ctx, 3, 12, AIDF4)
	}()
	deadline := time.After(time.Second)
	for screen.IsReady() {
		select {
		case <-deadline:
			t.Fatal("F4 send did not consume the invitation")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	readScreen := screenRecord(t, OPReadScreen, []byte{CmdESC, CmdReadScreenImmediate})
	nextScreen := inputScreenRecord(t, OPPutGet, CmdReadMDT)
	wire.push(append(screenRecordWire(t, readScreen), screenRecordWire(t, nextScreen)...))

	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("F4 replay did not receive the next invitation")
	}
	if !screen.IsReady() {
		t.Fatal("screen was not ready after the read-screen exchange")
	}

	outgoing := splitWireRecords(t, wire.written())
	if len(outgoing) != 3 {
		t.Fatalf("outgoing records = %d, want negotiation, F4, and read-screen reply", len(outgoing))
	}
	aidHeader, aidPayload, err := DecodeGDS(outgoing[1])
	if err != nil {
		t.Fatal(err)
	}
	if aidHeader.OpCode != OPPutGet || !bytes.Equal(aidPayload[:3], []byte{3, 12, AIDF4}) {
		t.Fatalf("F4 record = header %+v payload %x", aidHeader, aidPayload)
	}
	readHeader, readPayload, err := DecodeGDS(outgoing[2])
	if err != nil {
		t.Fatal(err)
	}
	rows, cols := screen.Dimensions()
	if readHeader.Flags != gdsClientFlags || readHeader.OpCode != OPReadScreen ||
		len(readPayload) != rows*cols {
		t.Fatalf("read-screen reply = header %+v payload %d bytes", readHeader, len(readPayload))
	}
}

func splitWireRecords(t *testing.T, stream []byte) [][]byte {
	t.Helper()
	negotiationRecord := len(negotiationResponse)
	if len(stream) < negotiationRecord || !bytes.Equal(stream[:negotiationRecord], negotiationResponse) {
		t.Fatalf("wire output lacks negotiation response: %x", stream)
	}
	records := make([][]byte, 0, 3)
	records = append(records, stream[:negotiationRecord])
	record := make([]byte, 0)
	for offset := negotiationRecord; offset < len(stream); {
		b := stream[offset]
		offset++
		if b != TNIAC {
			record = append(record, b)
			continue
		}
		if offset >= len(stream) {
			t.Fatal("truncated Telnet command")
		}
		command := stream[offset]
		offset++
		switch command {
		case TNIAC:
			record = append(record, TNIAC)
		case TNEORCmd:
			records = append(records, append([]byte(nil), record...))
			record = nil
		default:
			t.Fatalf("unexpected Telnet command 0x%02x after negotiation", command)
		}
	}
	if len(record) != 0 {
		t.Fatal("trailing partial record")
	}
	return records
}

func mustEncodeEBCDIC(t *testing.T, value string) []byte {
	t.Helper()
	encoded, err := EncodeEBCDIC(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
