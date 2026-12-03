// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/corylutton/go5250"
)

type config struct {
	address string
	timeout time.Duration
}

func loadConfig() (config, error) {
	cfg := config{address: "pub400.com:992", timeout: 15 * time.Second}
	if address, ok := os.LookupEnv("PUB400_ADDR"); ok {
		cfg.address = address
	}
	host, portText, err := net.SplitHostPort(cfg.address)
	if err != nil {
		return config{}, fmt.Errorf("PUB400_ADDR must be host:port: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if host == "" || err != nil || port < 1 || port > 65535 {
		return config{}, fmt.Errorf("invalid PUB400_ADDR: expected a host and port 1-65535")
	}
	if timeout, ok := os.LookupEnv("PUB400_TIMEOUT"); ok {
		cfg.timeout, err = time.ParseDuration(timeout)
		if err != nil {
			return config{}, fmt.Errorf("invalid PUB400_TIMEOUT: %w", err)
		}
		if cfg.timeout <= 0 {
			return config{}, errors.New("PUB400_TIMEOUT must be positive")
		}
	}
	return cfg, nil
}

func run(cfg config, out io.Writer) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
	defer cancel()
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: go5250.TIMEOUT},
		Config:    &tls.Config{MinVersion: tls.VersionTLS12},
	}
	wire, err := dialer.DialContext(ctx, "tcp", cfg.address)
	if err != nil {
		return fmt.Errorf("connect to %s with verified TLS: %w", cfg.address, err)
	}
	conn := go5250.NewConnection(wire)
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("disconnect: %w", closeErr))
		}
	}()
	deadline, _ := ctx.Deadline()
	if err := wire.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set screen receive deadline: %w", err)
	}
	screen := go5250.NewScreen()
	if err := screen.Receive(conn); err != nil {
		return fmt.Errorf("receive sign-in screen from %s: %w", cfg.address, err)
	}
	if _, err := io.WriteString(out, screen.Read()); err != nil {
		return fmt.Errorf("print sign-in screen: %w", err)
	}
	return nil
}

func main() {
	cfg, err := loadConfig()
	if err == nil {
		err = run(cfg, os.Stdout)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
