// Copyright 2023 Cory Lutton
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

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
