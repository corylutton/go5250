// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"context"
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

	s := go5250.NewScreen()
	if err := s.Connect(context.Background(), host, port); err != nil {
		log.Fatal(err)
	}
	defer s.Disconnect()

	fmt.Println(s.Read())
}
