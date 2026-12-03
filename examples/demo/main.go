// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"strconv"

	"github.com/corylutton/go5250"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./examples/demo host:port")
	}
	host, portText, err := net.SplitHostPort(os.Args[1])
	if err != nil {
		log.Fatalf("address must be host:port: %v", err)
	}
	if host == "" {
		log.Fatal("address must include a host")
	}
	port, parseErr := strconv.Atoi(portText)
	if parseErr != nil {
		log.Fatalf("invalid port: %v", parseErr)
	}

	conn, err := go5250.Dial(host, port)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			log.Printf("disconnect: %v", err)
		}
	}()
	record, err := conn.ReadRecord()
	if err != nil {
		log.Fatal(err)
	}
	header, payload, err := go5250.DecodeGDS(record)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("opcode %02x, flags %04x, payload %x\n", header.OpCode, header.Flags, payload)
}
