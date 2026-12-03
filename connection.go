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

package go5250

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/text/encoding/charmap"
)

const (
	// BUFSIZE is the initial record buffer capacity.
	BUFSIZE = 8192
	// TIMEOUT is the default connection timeout.
	TIMEOUT = 5 * time.Second

	GDSEOR byte = 0xEF

	TNIAC    byte = 0xFF
	TNDO     byte = 0xFD
	TNDONT   byte = 0xFE
	TNWONT   byte = 0xFC
	TNWILL   byte = 0xFB
	TNSE     byte = 0xF0
	TNSB     byte = 0xFA
	TNGA     byte = 0xF9
	TNEL     byte = 0xF8
	TNEC     byte = 0xF7
	TNAYT    byte = 0xF6
	TNAO     byte = 0xF5
	TNIP     byte = 0xF4
	TNBRK    byte = 0xF3
	TNDM     byte = 0xF2
	TNNOP    byte = 0xF1
	TNEORCmd byte = 0xEF
	TNABORT  byte = 0xEE
	TNSUSP   byte = 0xED
	TNEOF    byte = 0xEC

	TNEOR             byte = 0x19
	TNNewEnv          byte = 0x27
	TNTerminalType    byte = 0x18
	TNBinary          byte = 0x00
	TNEcho            byte = 0x01
	TNSuppressGoAhead byte = 0x03

	TNTerminalTypeIS   byte = 0x00
	TNTerminalTypeSend byte = 0x01
	TNNewEnvIS         byte = 0x00
	TNNewEnvSend       byte = 0x01
	TNNewEnvInfo       byte = 0x02
	TNNewEnvVar        byte = 0x00
	TNNewEnvValue      byte = 0x01
	TNNewEnvEsc        byte = 0x02
	TNNewEnvUserVar    byte = 0x03
)

// Descriptive aliases matching the RFC option names.
const (
	TNNewEnviron     = TNNewEnv
	TNTransmitBinary = TNBinary
	TNEndOfRecord    = TNEOR
)

const terminalType = "IBM-3477-FC"

// EnvironmentVariable is a Telnet NEW-ENVIRON variable and value.
type EnvironmentVariable struct {
	Name  string
	Value string
}

// ConnectionConfig describes the terminal advertised during Telnet
// negotiation.
type ConnectionConfig struct {
	TerminalType  string
	DeviceType    string
	DeviceModel   string
	Variables     []EnvironmentVariable
	UserVariables []EnvironmentVariable
}

// DefaultConnectionConfig returns the terminal settings used for an IBM i
// 5250 display session.
func DefaultConnectionConfig() ConnectionConfig {
	return ConnectionConfig{
		TerminalType: terminalType,
		DeviceType:   "3179",
		DeviceModel:  "2",
		UserVariables: []EnvironmentVariable{
			{Name: "DEVNAME"},
			{Name: "KBDTYPE", Value: "USB"},
			{Name: "CODEPAGE", Value: "37"},
			{Name: "CHARSET", Value: "697"},
			{Name: "IBMSENDCONFREC", Value: "YES"},
		},
	}
}

var errConnectionClosed = errors.New("5250 connection is closed")

const maxRecordSize = 65535
const maxSubnegotiationSize = 4096

// Connection handles Telnet negotiation and complete 5250 records.
// One goroutine may call ReadRecord at a time. Writes and Close may run
// concurrently with a read. A read error closes the connection.
type Connection struct {
	conn            net.Conn
	reader          *bufio.Reader
	readMu          sync.Mutex
	writeMu         sync.Mutex
	stateMu         sync.Mutex
	local           [256]bool
	remote          [256]bool
	terminalSent    bool
	environmentSent bool
	config          ConnectionConfig
	closeOnce       sync.Once
	closeErr        error
	closed          atomic.Bool
}

// Dial connects to a Telnet server using the default connection timeout.
func Dial(host string, port int) (*Connection, error) {
	ctx, cancel := context.WithTimeout(context.Background(), TIMEOUT)
	defer cancel()
	return DialContext(ctx, host, port)
}

// DialWithConfig connects to a Telnet server using custom terminal settings.
func DialWithConfig(host string, port int, config ConnectionConfig) (*Connection, error) {
	ctx, cancel := context.WithTimeout(context.Background(), TIMEOUT)
	defer cancel()
	return DialContextWithConfig(ctx, host, port, config)
}

// DialContext connects to a Telnet server using ctx for connection setup.
func DialContext(ctx context.Context, host string, port int) (*Connection, error) {
	return DialContextWithConfig(ctx, host, port, DefaultConnectionConfig())
}

// DialContextWithConfig connects to a Telnet server using ctx and custom
// terminal settings.
func DialContextWithConfig(ctx context.Context, host string, port int, config ConnectionConfig) (*Connection, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("connect to %s:%d: %w", host, port, err)
	}
	return NewConnectionWithConfig(conn, config), nil
}

// NewConnection wraps conn. The Connection owns conn and closes it on read
// failure or Close. Callers may set deadlines on conn before or during a read.
func NewConnection(conn net.Conn) *Connection {
	return NewConnectionWithConfig(conn, DefaultConnectionConfig())
}

// NewConnectionWithConfig wraps conn with custom Telnet terminal settings.
func NewConnectionWithConfig(conn net.Conn, config ConnectionConfig) *Connection {
	config = normalizeConnectionConfig(config)
	return &Connection{conn: conn, reader: bufio.NewReader(conn), config: config}
}

// Close closes the Telnet connection.
func (c *Connection) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.closeErr = c.conn.Close()
	})
	return c.closeErr
}

// ReadRecord returns one unescaped record, excluding the Telnet EOR marker.
// A timeout or truncated record is an error and closes the connection.
func (c *Connection) ReadRecord() (record []byte, err error) {
	if c == nil || c.conn == nil {
		return nil, errConnectionClosed
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.closed.Load() {
		return nil, errConnectionClosed
	}
	defer func() {
		if err != nil {
			_ = c.Close()
		}
	}()

	data := make([]byte, 0, BUFSIZE)
	for {
		if c.closed.Load() {
			return nil, errConnectionClosed
		}
		b, err := c.readByte()
		if err != nil {
			if errors.Is(err, io.EOF) && len(data) > 0 {
				return nil, fmt.Errorf("read incomplete Telnet record: %w", io.ErrUnexpectedEOF)
			}
			return nil, err
		}
		if b != TNIAC {
			data = append(data, b)
		} else {
			cmd, err := c.readRequiredByte("Telnet command")
			if err != nil {
				return nil, err
			}
			switch cmd {
			case TNIAC:
				data = append(data, TNIAC)
			case TNDO, TNDONT, TNWILL, TNWONT:
				opt, err := c.readRequiredByte("Telnet option")
				if err != nil {
					return nil, err
				}
				if err := c.processTelnetOption(cmd, opt); err != nil {
					return nil, err
				}
			case TNSB:
				option, sub, err := c.readSubnegotiation()
				if err != nil {
					return nil, err
				}
				if err := c.processSubnegotiation(option, sub); err != nil {
					return nil, err
				}
			case TNEORCmd:
				if !c.ready() {
					return nil, errors.New("received Telnet EOR before 5250 negotiation completed")
				}
				return data, nil
			case TNNOP, TNGA, TNEL, TNEC, TNAYT, TNAO, TNIP, TNBRK, TNDM:
			default:
				return nil, fmt.Errorf("unsupported Telnet command 0x%02x", cmd)
			}
		}
		if len(data) > maxRecordSize {
			return nil, fmt.Errorf("Telnet record exceeds %d bytes", maxRecordSize)
		}
	}
}

// WriteRecord escapes and sends a complete record with a Telnet EOR marker.
func (c *Connection) WriteRecord(data []byte) error {
	if c == nil || c.conn == nil {
		return errConnectionClosed
	}
	if len(data) > maxRecordSize {
		return fmt.Errorf("Telnet record exceeds %d bytes", maxRecordSize)
	}
	encoded := make([]byte, 0, len(data)+2)
	for _, b := range data {
		encoded = append(encoded, b)
		if b == TNIAC {
			encoded = append(encoded, b)
		}
	}
	encoded = append(encoded, TNIAC, TNEORCmd)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errConnectionClosed
	}
	if !c.ready() {
		return errors.New("cannot send record before 5250 negotiation completed")
	}
	if err := writeAll(c.conn, encoded); err != nil {
		_ = c.Close()
		return fmt.Errorf("write Telnet record: %w", err)
	}
	return nil
}

func (c *Connection) readByte() (byte, error) {
	return c.reader.ReadByte()
}

func (c *Connection) readRequiredByte(what string) (byte, error) {
	b, err := c.readByte()
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", what, err)
	}
	return b, nil
}

func (c *Connection) readSubnegotiation() (byte, []byte, error) {
	option, err := c.readRequiredByte("Telnet subnegotiation option")
	if err != nil {
		return 0, nil, err
	}
	sub := make([]byte, 0, 16)
	for {
		b, err := c.readRequiredByte("Telnet subnegotiation")
		if err != nil {
			return 0, nil, err
		}
		if b == TNIAC {
			next, err := c.readRequiredByte("Telnet subnegotiation terminator")
			if err != nil {
				return 0, nil, err
			}
			if next == TNSE {
				return option, sub, nil
			}
			if next != TNIAC {
				return 0, nil, fmt.Errorf("invalid Telnet subnegotiation escape 0x%02x", next)
			}
		}
		sub = append(sub, b)
		if len(sub) > maxSubnegotiationSize {
			return 0, nil, fmt.Errorf("Telnet subnegotiation exceeds %d bytes", maxSubnegotiationSize)
		}
	}
}

func (c *Connection) processTelnetOption(cmd, opt byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.stateMu.Lock()
	var response byte
	switch cmd {
	case TNDO:
		if opt != TNBinary && opt != TNEOR && opt != TNTerminalType && opt != TNNewEnv {
			response = TNWONT
		} else if !c.local[opt] {
			c.local[opt] = true
			response = TNWILL
		}
	case TNWILL:
		if opt != TNBinary && opt != TNEOR {
			response = TNDONT
		} else if !c.remote[opt] {
			c.remote[opt] = true
			response = TNDO
		}
	case TNDONT:
		if c.local[opt] {
			c.local[opt] = false
			switch opt {
			case TNTerminalType:
				c.terminalSent = false
			case TNNewEnv:
				c.environmentSent = false
			}
			response = TNWONT
		}
	case TNWONT:
		if c.remote[opt] {
			c.remote[opt] = false
			response = TNDONT
		}
	}
	c.stateMu.Unlock()
	if response != 0 {
		if err := writeAll(c.conn, []byte{TNIAC, response, opt}); err != nil {
			return fmt.Errorf("respond to Telnet negotiation: %w", err)
		}
	}
	return nil
}

func (c *Connection) processSubnegotiation(option byte, sub []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.stateMu.Lock()
	enabled := c.local[option]
	c.stateMu.Unlock()
	switch option {
	case TNTerminalType:
		if !enabled || len(sub) != 1 || sub[0] != TNTerminalTypeSend {
			return errors.New("invalid or unnegotiated Telnet terminal-type request")
		}
		response := append([]byte{TNTerminalTypeIS}, c.config.TerminalType...)
		if err := writeAll(c.conn, escapeSubnegotiation(TNTerminalType, response)); err != nil {
			return fmt.Errorf("respond to terminal-type negotiation: %w", err)
		}
		c.stateMu.Lock()
		c.terminalSent = true
		c.stateMu.Unlock()
		return nil
	case TNNewEnv:
		response, err := c.newEnvironResponse(enabled, sub)
		if err != nil {
			return err
		}
		if err := writeAll(c.conn, escapeSubnegotiation(TNNewEnv, response)); err != nil {
			return fmt.Errorf("respond to NEW-ENVIRON negotiation: %w", err)
		}
		c.stateMu.Lock()
		c.environmentSent = true
		c.stateMu.Unlock()
		return nil
	default:
		return fmt.Errorf("unsupported Telnet subnegotiation option 0x%02x", option)
	}
}

func (c *Connection) ready() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.local[TNBinary] && c.remote[TNBinary] &&
		c.local[TNEOR] && c.remote[TNEOR] &&
		c.local[TNTerminalType] && c.terminalSent &&
		(!c.local[TNNewEnv] || c.environmentSent)
}

func normalizeConnectionConfig(config ConnectionConfig) ConnectionConfig {
	config.TerminalType = strings.TrimSpace(config.TerminalType)
	if config.TerminalType == "" {
		config.TerminalType = terminalType
	}
	if config.DeviceType == "" {
		config.DeviceType = "3179"
	}
	if config.DeviceModel == "" {
		config.DeviceModel = "2"
	}
	config.Variables = append([]EnvironmentVariable(nil), config.Variables...)
	config.UserVariables = append([]EnvironmentVariable(nil), config.UserVariables...)
	return config
}

// QueryReply builds the 5250 device capability response advertised for this
// connection.
func (c *Connection) QueryReply() ([]byte, error) {
	payload := make([]byte, 71)
	copy(payload, []byte{
		0x00, 0x00, 0x88, 0x00, 0x44, 0xd9, 0x70, 0x80,
		0x06, 0x00, 0x03, 0x02,
	})
	payload[29] = 0x01
	payload[37] = 0x01
	payload[38] = 0x01
	payload[42] = 0x70
	payload[43] = 0x12
	payload[44] = 0x01
	payload[45] = 0xf4
	payload[49] = 0x7b
	payload[50] = 0x31
	payload[53] = 0x0f
	payload[54] = 0xc8
	deviceType, err := encodeQueryDigits(c.config.DeviceType, 4)
	if err != nil {
		return nil, fmt.Errorf("device type: %w", err)
	}
	deviceModel, err := encodeQueryDigits(c.config.DeviceModel, 3)
	if err != nil {
		return nil, fmt.Errorf("device model: %w", err)
	}
	copy(payload[30:37], append(deviceType, deviceModel...))
	return EncodeGDS(gdsClientFlags, OPPutGet, payload)
}

func encodeQueryDigits(value string, length int) ([]byte, error) {
	if len(value) > length {
		return nil, fmt.Errorf("%q exceeds %d digits", value, length)
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return nil, fmt.Errorf("%q is not numeric", value)
		}
	}
	value = strings.Repeat("0", length-len(value)) + value
	encoded, err := charmap.CodePage037.NewEncoder().Bytes([]byte(value))
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return encoded, nil
}

type environmentRequest struct {
	allVariables     bool
	allUserVariables bool
	variables        map[string]struct{}
	userVariables    map[string]struct{}
	prefix           []byte
}

func (c *Connection) newEnvironResponse(enabled bool, sub []byte) ([]byte, error) {
	if !enabled {
		return nil, errors.New("invalid or unnegotiated Telnet NEW-ENVIRON request")
	}
	request, err := parseEnvironmentRequest(sub)
	if err != nil {
		return nil, err
	}
	response := []byte{TNNewEnvIS}
	response = append(response, request.prefix...)
	if err := appendRequestedEnvironment(&response, TNNewEnvVar, c.config.Variables,
		request.allVariables, request.variables); err != nil {
		return nil, err
	}
	if err := appendRequestedEnvironment(&response, TNNewEnvUserVar, c.config.UserVariables,
		request.allUserVariables, request.userVariables); err != nil {
		return nil, err
	}
	return response, nil
}

func parseEnvironmentRequest(sub []byte) (environmentRequest, error) {
	if len(sub) == 0 || sub[0] != TNNewEnvSend {
		return environmentRequest{}, errors.New("invalid Telnet NEW-ENVIRON request")
	}
	request := environmentRequest{
		variables:     make(map[string]struct{}),
		userVariables: make(map[string]struct{}),
	}
	remaining := sub[1:]
	const seedName = "IBMRSEED"
	const seedLength = 8
	seedEnd := 1 + len(seedName) + seedLength
	if len(remaining) > seedEnd &&
		remaining[0] == TNNewEnvUserVar &&
		string(remaining[1:1+len(seedName)]) == seedName &&
		remaining[seedEnd] == TNNewEnvVar {
		// IBM sends an opaque seed as part of the requested user-variable
		// name. The seed and following VAR marker must be echoed before the
		// normal NEW-ENVIRON values.
		request.prefix = append([]byte(nil), remaining[:seedEnd+1]...)
		remaining = remaining[seedEnd+1:]
	}

	for offset := 0; offset < len(remaining); {
		kind := remaining[offset]
		offset++
		if kind != TNNewEnvVar && kind != TNNewEnvUserVar {
			return environmentRequest{}, fmt.Errorf("invalid Telnet NEW-ENVIRON selector 0x%02x", kind)
		}
		start := offset
		for offset < len(remaining) && remaining[offset] != TNNewEnvVar &&
			remaining[offset] != TNNewEnvUserVar {
			if remaining[offset] == TNNewEnvEsc {
				if offset+1 >= len(remaining) {
					return environmentRequest{}, errors.New("truncated Telnet NEW-ENVIRON escape")
				}
				offset += 2
				continue
			}
			offset++
		}
		name, err := decodeNewEnviron(remaining[start:offset])
		if err != nil {
			return environmentRequest{}, err
		}
		switch {
		case kind == TNNewEnvVar && len(name) == 0:
			request.allVariables = true
		case kind == TNNewEnvUserVar && len(name) == 0:
			request.allUserVariables = true
		case kind == TNNewEnvVar:
			request.variables[name] = struct{}{}
		default:
			request.userVariables[name] = struct{}{}
		}
	}
	return request, nil
}

func decodeNewEnviron(data []byte) (string, error) {
	decoded := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] == TNNewEnvEsc {
			if i+1 >= len(data) {
				return "", errors.New("truncated Telnet NEW-ENVIRON escape")
			}
			i++
		}
		decoded = append(decoded, data[i])
	}
	return string(decoded), nil
}

func appendRequestedEnvironment(response *[]byte, kind byte, variables []EnvironmentVariable,
	all bool, requested map[string]struct{}) error {
	for _, variable := range variables {
		_, wanted := requested[variable.Name]
		if !all && !wanted {
			continue
		}
		if variable.Name == "" {
			return errors.New("Telnet NEW-ENVIRON variable name is empty")
		}
		*response = append(*response, kind)
		*response = appendNewEnvironValue(*response, []byte(variable.Name))
		*response = append(*response, TNNewEnvValue)
		*response = appendNewEnvironValue(*response, []byte(variable.Value))
	}
	return nil
}

func appendNewEnvironValue(dst, value []byte) []byte {
	for _, b := range value {
		if b <= TNNewEnvUserVar {
			dst = append(dst, TNNewEnvEsc)
		}
		dst = append(dst, b)
	}
	return dst
}

func escapeSubnegotiation(option byte, sub []byte) []byte {
	data := []byte{TNIAC, TNSB, option}
	for _, b := range sub {
		data = append(data, b)
		if b == TNIAC {
			data = append(data, TNIAC)
		}
	}
	return append(data, TNIAC, TNSE)
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
