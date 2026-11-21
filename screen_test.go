package go5250

import (
	"bytes"
	"errors"
	"testing"
)

func TestParse5250RejectsUnsupportedQuery(t *testing.T) {
	// RFC 1205 section 4.1: Write Structured Field Query.
	record := []byte{0x00, 0x11, 0x12, 0xa0, 0, 0, 4, 0, 0, 3, 4, 0xf3, 0, 5, 0xd9, 0x70, 0}
	screen := NewScreen("localhost", 23)
	if err := screen.Parse5250(record); !errors.Is(err, ErrUnsupported5250Operation) {
		t.Fatalf("Parse5250() = %v, want unsupported operation", err)
	}
}

func TestEncodeEBCDICRejectsUnrepresentableText(t *testing.T) {
	_, err := EncodeEBCDIC("snowman ☃")
	if err == nil {
		t.Fatal("EncodeEBCDIC unexpectedly accepted text outside code page 037")
	}
}

func TestScreenWriteChecksBounds(t *testing.T) {
	screen := NewScreen("localhost", 23)
	if err := screen.Write(27, 131, "AB"); err == nil {
		t.Fatal("Write unexpectedly accepted data beyond the screen")
	}
	if err := screen.Write(0, 0, "OK"); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix([]byte(screen.Read()), []byte("OK")) {
		t.Fatal("Write did not update the screen buffer")
	}
}
