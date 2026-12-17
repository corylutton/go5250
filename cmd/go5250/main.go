// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/corylutton/go5250"
)

var (
	argSystem      = flag.String("system", "", "The system to connect to as host:port")
	argPort        = flag.Int("port", 4000, "Port number to listen on")
	argDelay       = flag.Int("delay", 25, "Milliseconds of delay between actions")
	argIdleTimeout = flag.Duration("idle-timeout", 5*time.Minute, "Disconnect clients after this much inactivity")
	argDebug       = flag.Bool("debug", false, "Enable debug logging")
	argVersion     = flag.Bool("version", false, "Print version and exit")
)

var version = "dev"

const HEADER = `
Go5250 TCP Server
===============================================================================
Upon client connection, the server will attempt to connect to a screen session

Commands:

	GET row col length\n
	SET row col text\n
	SEND row col aid_code\n
	QUIT\n

Enter and Function keys are represented as @E and @1-9 through @a-o respectively as
defined in the IBM documentation at the following location:

https://www.ibm.com/docs/en/personal-communications/16.0.0?topic=mnemonics-general

===============================================================================
`

var aidmap = map[string]byte{
	"@E": go5250.AIDEnter,
	"@1": go5250.AIDF1,
	"@2": go5250.AIDF2,
	"@3": go5250.AIDF3,
	"@4": go5250.AIDF4,
	"@5": go5250.AIDF5,
	"@6": go5250.AIDF6,
	"@7": go5250.AIDF7,
	"@8": go5250.AIDF8,
	"@9": go5250.AIDF9,
	"@a": go5250.AIDF10,
	"@b": go5250.AIDF11,
	"@c": go5250.AIDF12,
	"@d": go5250.AIDF13,
	"@e": go5250.AIDF14,
	"@f": go5250.AIDF15,
	"@g": go5250.AIDF16,
	"@h": go5250.AIDF17,
	"@i": go5250.AIDF18,
	"@j": go5250.AIDF19,
	"@k": go5250.AIDF20,
	"@l": go5250.AIDF21,
	"@m": go5250.AIDF22,
	"@n": go5250.AIDF23,
	"@o": go5250.AIDF24,
}

const aidWaitTimeout = 15 * time.Second

type clientRead struct {
	data string
	err  error
}

func main() {
	flag.Parse()
	if *argVersion {
		fmt.Println(version)
		return
	}
	if *argSystem == "" {
		log.Fatalln("ERROR: -system argument is required")
	}

	host, portText, err := net.SplitHostPort(*argSystem)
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
	if *argDelay < 10 {
		log.Fatalln("ERROR: delay argument must be a positive integer of 10ms or greater")
	}
	if *argIdleTimeout <= 0 {
		log.Fatalln("ERROR: idle-timeout must be positive")
	}

	// Handle Ctrl+C (interrupt signal) to gracefully shut down the server
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	l, err := net.Listen("tcp", ":"+strconv.Itoa(*argPort))
	if err != nil {
		log.Fatalln(err)
	}
	// Close the listener when the context is done (Ctrl+C pressed)
	go func() {
		<-ctx.Done()
		l.Close()
	}()

	log.Printf(HEADER)
	log.Printf("Server listening on port: %d\n", *argPort)

	for {
		// Listen for an incoming connection.
		conn, err := l.Accept()
		if err != nil {
			// If the error is due to the listener being closed, exit the loop gracefully
			if ctx.Err() != nil {
				log.Println("Server shutting down")
				return
			}
			break
		}
		// Handle connection
		go handleConnection(conn, host, port)
	}
}

func handleConnection(c net.Conn, host string, port int) {
	defer c.Close()
	log.Printf("Serving %s\n", c.RemoteAddr().String())

	s := go5250.NewScreen()
	connectCtx, cancel := context.WithTimeout(context.Background(), go5250.TIMEOUT)
	defer cancel()
	if err := s.Connect(connectCtx, host, port); err != nil {
		log.Println("ERROR: failed to connect to host:", err)
		c.Write([]byte("ERROR: failed to connect to host\n"))
		return
	}
	defer s.Disconnect()

	readDone := make(chan struct{})
	defer close(readDone)
	reads := readClientLines(c, readDone)
	sessionDone := s.Done()
	idleTimer := time.NewTimer(*argIdleTimeout)
	defer idleTimer.Stop()

	for {
		if *argDebug {
			log.Println(s.Read())
		}

		var netData string
		select {
		case result := <-reads:
			if result.err != nil {
				log.Println("ERROR: read or disconnect", result.err)
				return
			}
			netData = result.data
		case err := <-sessionDone:
			reportSessionError(c, err)
			return
		case <-idleTimer.C:
			log.Printf("Client %s disconnected after idle timeout\n", c.RemoteAddr())
			if _, err := c.Write([]byte("ERROR: idle timeout\n")); err != nil {
				log.Printf("ERROR: report idle timeout to %s: %v", c.RemoteAddr(), err)
			}
			return
		}

		// Make sure there was no race condition with sessionDone and a read from the client
		select {
		case err := <-sessionDone:
			reportSessionError(c, err)
			return
		default:
		}

		if netData == "" {
			break
		}

		stopTimer(idleTimer)

		data := strings.Split(strings.TrimRight(netData, "\n"), " ")
		if len(data) == 0 {
			log.Printf("ERROR: Invalid command received: %s\n", netData)
			idleTimer.Reset(*argIdleTimeout)
			continue
		}

		cmd := strings.ToUpper(data[0])
		args := data[1:]

		switch cmd {
		case "GET":
			handleGetCommand(c, s, args)
		case "SET":
			handleSetCommand(c, s, args)
		case "SEND":
			handleSendCommand(c, s, args)
		case "QUIT":
			c.Write([]byte("OK: Goodbye\n"))
			return
		default:
			c.Write([]byte("ERROR: Unknown Command\n"))
		}
		idleTimer.Reset(*argIdleTimeout)
	}
}

func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func handleGetCommand(c net.Conn, s *go5250.Screen, args []string) {
	if len(args) < 3 {
		c.Write([]byte("ERROR: wrong arguments\n"))
		return
	}
	row, err := strconv.Atoi(args[0])
	if err != nil || row <= 0 || row > 27 {
		c.Write([]byte("ERROR: incorrect row\n"))
		return
	}
	col, err := strconv.Atoi(args[1])
	if err != nil || col <= 0 || col > 132 {
		c.Write([]byte("ERROR: incorrect col\n"))
		return
	}
	length, err := strconv.Atoi(args[2])
	if err != nil {
		c.Write([]byte("ERROR: incorrect length\n"))
		return
	}
	text := s.ReadRange(row, col, length)
	c.Write([]byte(text + "\n"))
}

func handleSetCommand(c net.Conn, s *go5250.Screen, args []string) {
	if len(args) < 3 {
		c.Write([]byte("ERROR: wrong arguments\n"))
		return
	}
	row, err := strconv.Atoi(args[0])
	if err != nil || row <= 0 || row > 27 {
		c.Write([]byte("ERROR: incorrect row\n"))
		return
	}
	col, err := strconv.Atoi(args[1])
	if err != nil || col <= 0 || col > 132 {
		c.Write([]byte("ERROR: incorrect col\n"))
		return
	}

	text := strings.Join(args[2:], " ")
	if err := s.SetField(row, col, text); err != nil {
		log.Println("ERROR: failed to set field", err)
		c.Write([]byte("ERROR: failed to set field: " + err.Error() + "\n"))
		return
	}
	c.Write([]byte("OK\n"))
}

func handleSendCommand(c net.Conn, s *go5250.Screen, args []string) {
	if len(args) < 3 {
		c.Write([]byte("ERROR: wrong arguments\n"))
		return
	}
	row, err := strconv.Atoi(args[0])
	if err != nil || row < 0 || row > 27 {
		c.Write([]byte("ERROR: incorrect row\n"))
		return
	}
	col, err := strconv.Atoi(args[1])
	if err != nil || col < 0 || col > 132 {
		c.Write([]byte("ERROR: incorrect col\n"))
		return
	}
	aid, ok := aidmap[args[2]]
	if !ok {
		c.Write([]byte("ERROR: unknown AID\n"))
		return
	}

	// Delay before sending the AID code to reduce burden on upstream systems
	time.Sleep(time.Duration(*argDelay) * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), aidWaitTimeout)
	defer cancel()
	if row == 0 || col == 0 {
		err = s.Send(ctx, aid)
	} else {
		err = s.SendAt(ctx, row, col, aid)
	}
	if err != nil {
		log.Println("ERROR: failed to send AID", err)
		c.Write([]byte("ERROR: failed to send AID: " + err.Error() + "\n"))
		return
	}
	c.Write([]byte("OK\n"))
}

func readClientLines(c net.Conn, done <-chan struct{}) <-chan clientRead {
	reads := make(chan clientRead, 1)
	go func() {
		defer close(reads)
		reader := bufio.NewReader(c)
		for {
			data, err := reader.ReadString('\n')
			select {
			case reads <- clientRead{data: data, err: err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return reads
}

func reportSessionError(c net.Conn, err error) {
	if err == nil {
		err = errors.New("unknown reason")
	}
	message := "ERROR: upstream 5250 session ended: " + err.Error() + "\n"
	log.Print(message)
	c.Write([]byte(message))
}
