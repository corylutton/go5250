// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/corylutton/go5250"
)

func TestHandleSendCommandRejectsCursorMnemonics(t *testing.T) {
	tests := []struct {
		name       string
		startRow   int
		startCol   int
		args       []string
		wantRow    int
		wantCol    int
		wantOutput string
	}{
		{"unknown mnemonic", 1, 1, []string{"0", "0", "@B"}, 1, 1, "ERROR: unknown AID\n"},
		{"partial position", 1, 1, []string{"0", "4", "@Z"}, 1, 1,
			"ERROR: row and col must both be zero or both be positive\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := go5250.NewScreen()
			if err := screen.SetCursor(tt.startRow, tt.startCol); err != nil {
				t.Fatal(err)
			}
			client, server := net.Pipe()
			t.Cleanup(func() {
				_ = client.Close()
				_ = server.Close()
			})
			if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}

			done := make(chan struct{})
			go func() {
				handleSendCommand(server, screen, tt.args)
				close(done)
			}()
			output, err := bufio.NewReader(client).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if output != tt.wantOutput {
				t.Fatalf("response = %q, want %q", output, tt.wantOutput)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("rejected cursor mnemonic waited for a host AID response")
			}
			row, col := screen.Cursor()
			if row != tt.wantRow || col != tt.wantCol {
				t.Fatalf("cursor = %d,%d, want %d,%d",
					row, col, tt.wantRow, tt.wantCol)
			}
		})
	}
}

func TestHandleSendCommandAcceptsMnemonicOnly(t *testing.T) {
	oldDelay := *argDelay
	*argDelay = 0
	t.Cleanup(func() { *argDelay = oldDelay })

	client, server := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	go handleSendCommand(server, go5250.NewScreen(), []string{"0", "0", "@E"})
	output, err := bufio.NewReader(client).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, go5250.ErrScreenNotRunning.Error()) {
		t.Fatalf("response = %q, want screen-not-running error", output)
	}
}

func TestHandleSendCommandRejectsWrongArgumentCount(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	go handleSendCommand(server, go5250.NewScreen(), []string{"1", "@E"})
	output, err := bufio.NewReader(client).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(output, "ERROR: wrong arguments") {
		t.Fatalf("response = %q, want wrong-arguments error", output)
	}
}

func TestClientIdleTimeoutResetsAfterCommands(t *testing.T) {
	oldIdleTimeout := *argIdleTimeout
	*argIdleTimeout = 500 * time.Millisecond
	t.Cleanup(func() { *argIdleTimeout = oldIdleTimeout })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	upstreamDone := make(chan error, 1)
	go serveInitialScreen(listener, upstreamDone)

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	client, server := net.Pipe()
	handlerDone := make(chan struct{})
	go func() {
		handleConnection(server, host, port)
		close(handlerDone)
	}()
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case <-handlerDone:
		case <-time.After(time.Second):
			t.Error("client handler did not stop")
		}
	})
	if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)

	for range 2 {
		if _, err := fmt.Fprint(client, "GET 1 1 1\n"); err != nil {
			t.Fatal(err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line != "A\n" {
			t.Fatalf("GET response = %q, want %q", line, "A\n")
		}
		time.Sleep(100 * time.Millisecond)
	}

	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if line != "ERROR: idle timeout\n" {
		t.Fatalf("idle response = %q", line)
	}

	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("client handler did not stop after idle timeout")
	}
	select {
	case err := <-upstreamDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("upstream connection remained open after idle timeout")
	}
}

func serveInitialScreen(listener net.Listener, done chan<- error) {
	conn, err := listener.Accept()
	if err != nil {
		done <- err
		return
	}
	defer conn.Close()

	record, err := go5250.EncodeGDS(0, go5250.OPPutGet, []byte{
		go5250.CmdESC, go5250.CmdClearUnit,
		go5250.CmdESC, go5250.CmdWriteDisplay, 0, 0,
		go5250.OCSetBufferAddress, 1, 1, 0xc1,
		go5250.CmdESC, go5250.CmdReadMDT, 0, 0,
	})
	if err != nil {
		done <- err
		return
	}
	wire := []byte{
		go5250.TNIAC, go5250.TNDO, go5250.TNTerminalType,
		go5250.TNIAC, go5250.TNSB, go5250.TNTerminalType, go5250.TNTerminalTypeSend, go5250.TNIAC, go5250.TNSE,
		go5250.TNIAC, go5250.TNDO, go5250.TNEOR,
		go5250.TNIAC, go5250.TNWILL, go5250.TNEOR,
		go5250.TNIAC, go5250.TNDO, go5250.TNBinary,
		go5250.TNIAC, go5250.TNWILL, go5250.TNBinary,
	}
	for _, b := range record {
		wire = append(wire, b)
		if b == go5250.TNIAC {
			wire = append(wire, b)
		}
	}
	wire = append(wire, go5250.TNIAC, go5250.TNEORCmd)
	if _, err := conn.Write(wire); err != nil {
		done <- err
		return
	}
	_, err = io.Copy(io.Discard, conn)
	done <- err
}
