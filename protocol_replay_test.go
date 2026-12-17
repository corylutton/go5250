// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package go5250

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"sort"
	"strings"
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
	go func() { result <- screen.SendAt(ctx, 1, 10, AIDEnter) }()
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
		result <- screen.SendAt(ctx, 3, 12, AIDF4)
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

func TestProtocolPageCaptureReplay(t *testing.T) {
	clientRecords, hostRecords := readPageCaptureRecords(t, "examples/go5250_pageup.pcapng")
	if len(clientRecords) != 10 || len(hostRecords) != 10 {
		t.Fatalf("capture records = %d client and %d host, want 10 and 10",
			len(clientRecords), len(hostRecords))
	}

	wire := newLiveFixtureConn()
	screen := NewScreen()
	runDone := make(chan error, 1)
	go func() { runDone <- screen.Run(NewConnection(wire)) }()
	t.Cleanup(func() {
		_ = wire.Close()
		<-runDone
	})

	initialScreen := screenRecord(t, OPPutGet, []byte{
		CmdESC, CmdClearUnitAlternate, 0,
		CmdESC, CmdWriteDisplay, 0, 0,
		OCInsertCursor, 3, 13,
		CmdESC, CmdReadMDT, 0, 0,
	})
	initial := append(append([]byte(nil), negotiation...),
		screenRecordWire(t, initialScreen)...)
	wire.push(initial)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := screen.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	for i := range clientRecords {
		beforeScreen := screen.Read()
		beforeFields := screen.InputFields()
		result := make(chan error, 1)
		go func(aid byte) {
			result <- screen.SendAt(ctx, 3, 13, aid)
		}(clientRecords[i][len(clientRecords[i])-1])

		deadline := time.Now().Add(time.Second)
		for screen.IsReady() {
			if time.Now().After(deadline) {
				t.Fatalf("page send %d did not consume the invitation", i)
			}
			time.Sleep(time.Millisecond)
		}

		hostWire := screenRecordWire(t, hostRecords[i])
		if len(hostWire) > 1460 {
			// The capture splits large GDS records after 1460 TCP payload bytes.
			const firstSegment = 1460
			wire.push(hostWire[:firstSegment])
			wire.push(hostWire[firstSegment:])
		} else {
			wire.push(hostWire)
		}
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("page send %d failed: %v", i, err)
			}
		case <-ctx.Done():
			t.Fatalf("page send %d did not receive the next invitation", i)
		}

		_, hostPayload, err := DecodeGDS(hostRecords[i])
		if err != nil {
			t.Fatal(err)
		}
		if len(hostPayload) == 138 && hostPayload[0] == CmdESC && hostPayload[1] == CmdWriteError {
			if line := screen.ErrorLine(); !strings.Contains(line,
				"Roll up or down past the first or last record in file.") {
				t.Fatalf("page %d error line = %q", i, line)
			}
			if got := screen.Read(); got != beforeScreen {
				t.Fatalf("page %d error changed the application screen", i)
			}
			if got := screen.InputFields(); !reflect.DeepEqual(got, beforeFields) {
				t.Fatalf("page %d error changed input fields", i)
			}
		} else {
			if line := screen.ErrorLine(); line != "" {
				t.Fatalf("page %d normal display retained error line %q", i, line)
			}
			if len(screen.InputFields()) == 0 {
				t.Fatalf("page %d normal display has no input fields", i)
			}
		}
		if row, col := screen.Cursor(); row != 3 || col != 13 {
			t.Fatalf("page %d cursor = %d,%d, want 3,13", i, row, col)
		}
	}

	outgoing := splitWireRecords(t, wire.written())
	if len(outgoing) != 11 {
		t.Fatalf("outgoing records = %d, want negotiation plus ten page sends", len(outgoing))
	}
	for i := range clientRecords {
		if !bytes.Equal(outgoing[i+1], clientRecords[i]) {
			t.Fatalf("page send %d = %x, capture = %x", i, outgoing[i+1], clientRecords[i])
		}
		_, payload, err := DecodeGDS(outgoing[i+1])
		if err != nil {
			t.Fatal(err)
		}
		if len(payload) != 3 {
			t.Fatalf("page send %d payload = %x, want cursor and AID only", i, payload)
		}
	}
}

type capturePacket struct {
	sequence uint32
	data     []byte
}

func readPageCaptureRecords(t *testing.T, name string) (client, host [][]byte) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	var order binary.ByteOrder = binary.LittleEndian
	var clientPackets, hostPackets []capturePacket
	for offset := 0; offset+12 <= len(data); {
		if bytes.Equal(data[offset:offset+4], []byte{0x0a, 0x0d, 0x0d, 0x0a}) {
			switch {
			case bytes.Equal(data[offset+8:offset+12], []byte{0x4d, 0x3c, 0x2b, 0x1a}):
				order = binary.LittleEndian
			case bytes.Equal(data[offset+8:offset+12], []byte{0x1a, 0x2b, 0x3c, 0x4d}):
				order = binary.BigEndian
			default:
				t.Fatal("capture has an invalid pcapng byte-order magic")
			}
		}
		blockType := order.Uint32(data[offset : offset+4])
		blockLength := int(order.Uint32(data[offset+4 : offset+8]))
		if blockLength < 12 || offset+blockLength > len(data) {
			t.Fatalf("capture block at %d has invalid length %d", offset, blockLength)
		}
		if int(order.Uint32(data[offset+blockLength-4:offset+blockLength])) != blockLength {
			t.Fatalf("capture block at %d has mismatched trailing length", offset)
		}
		body := data[offset+8 : offset+blockLength-4]
		if blockType == 6 && len(body) >= 20 {
			capturedLength := int(order.Uint32(body[12:16]))
			if capturedLength > len(body)-20 {
				t.Fatalf("capture block at %d truncates packet data", offset)
			}
			packet := body[20 : 20+capturedLength]
			sourcePort, destinationPort, sequence, payload, ok := captureTCPPacket(packet)
			if ok && len(payload) != 0 {
				switch {
				case destinationPort == 23:
					clientPackets = append(clientPackets, capturePacket{sequence, payload})
				case sourcePort == 23:
					hostPackets = append(hostPackets, capturePacket{sequence, payload})
				}
			}
		}
		offset += blockLength
	}
	return captureRecords(t, clientPackets), captureRecords(t, hostPackets)
}

func captureTCPPacket(packet []byte) (sourcePort, destinationPort int, sequence uint32, payload []byte, ok bool) {
	if len(packet) < 14 || binary.BigEndian.Uint16(packet[12:14]) != 0x0800 {
		return 0, 0, 0, nil, false
	}
	ip := packet[14:]
	if len(ip) < 20 {
		return 0, 0, 0, nil, false
	}
	ipHeaderLength := int(ip[0]&0x0f) * 4
	totalLength := int(binary.BigEndian.Uint16(ip[2:4]))
	if ip[9] != 6 || ipHeaderLength < 20 || totalLength < ipHeaderLength+20 || len(ip) < totalLength {
		return 0, 0, 0, nil, false
	}
	tcp := ip[ipHeaderLength:totalLength]
	tcpHeaderLength := int(tcp[12]>>4) * 4
	if tcpHeaderLength < 20 || tcpHeaderLength > len(tcp) {
		return 0, 0, 0, nil, false
	}
	return int(binary.BigEndian.Uint16(tcp[0:2])),
		int(binary.BigEndian.Uint16(tcp[2:4])),
		binary.BigEndian.Uint32(tcp[4:8]),
		tcp[tcpHeaderLength:],
		true
}

func captureRecords(t *testing.T, packets []capturePacket) [][]byte {
	t.Helper()
	sort.Slice(packets, func(i, j int) bool { return packets[i].sequence < packets[j].sequence })
	var stream []byte
	var expected uint32
	for i, packet := range packets {
		if i != 0 && packet.sequence != expected {
			t.Fatalf("capture TCP sequence gap: got %d, want %d", packet.sequence, expected)
		}
		stream = append(stream, packet.data...)
		expected = packet.sequence + uint32(len(packet.data))
	}

	var records [][]byte
	record := make([]byte, 0)
	for offset := 0; offset < len(stream); {
		if stream[offset] != TNIAC {
			record = append(record, stream[offset])
			offset++
			continue
		}
		if offset+1 >= len(stream) {
			t.Fatal("capture ends in a truncated Telnet command")
		}
		command := stream[offset+1]
		switch command {
		case TNIAC:
			record = append(record, TNIAC)
		case TNEORCmd:
			records = append(records, append([]byte(nil), record...))
			record = record[:0]
		default:
			t.Fatalf("capture has unexpected Telnet command 0x%02x", command)
		}
		offset += 2
	}
	if len(record) != 0 {
		t.Fatal("capture ends in a partial Telnet record")
	}
	return records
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
