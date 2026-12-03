// Copyright 2023-2026 Cory Lutton
// SPDX-License-Identifier: MIT

package main

import (
	"strings"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name, address, timeout string
		wantError              string
	}{
		{"valid", "pub400.com:992", "15s", ""},
		{"IPv6", "[::1]:992", "1s", ""},
		{"missing host", ":992", "15s", "PUB400_ADDR"},
		{"empty address", "", "15s", "PUB400_ADDR"},
		{"invalid port", "pub400.com:0", "15s", "PUB400_ADDR"},
		{"missing port", "pub400.com", "15s", "PUB400_ADDR"},
		{"invalid timeout", "pub400.com:992", "forever", "PUB400_TIMEOUT"},
		{"zero timeout", "pub400.com:992", "0s", "PUB400_TIMEOUT"},
		{"negative timeout", "pub400.com:992", "-1s", "PUB400_TIMEOUT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PUB400_ADDR", tt.address)
			t.Setenv("PUB400_TIMEOUT", tt.timeout)
			cfg, err := loadConfig()
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("loadConfig() error = %v, want %s", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			duration, err := time.ParseDuration(tt.timeout)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.address != tt.address || cfg.timeout != duration {
				t.Fatalf("loadConfig() = %+v", cfg)
			}
		})
	}
}
