# go5250

A Go starting point for IBM 5250 over Telnet. The package currently provides
Telnet option negotiation, bounded record framing and GDS header encoding and
validation. It does **not** yet provide a working interactive 5250 emulator.

## Records

```go
conn, err := go5250.Dial("hostname", 23)
if err != nil {
	log.Fatal(err)
}
defer conn.Close()

record, err := conn.ReadRecord()
if err != nil {
	log.Fatal(err)
}
header, payload, err := go5250.DecodeGDS(record)
if err != nil {
	log.Fatal(err)
}
fmt.Printf("opcode %02x, payload %x\n", header.OpCode, payload)
```

`ReadRecord` handles server-initiated negotiation and returns one unescaped
record without the Telnet EOR marker. `WriteRecord` escapes IAC bytes and adds
EOR; it requires negotiation to have completed through `ReadRecord`.
`EncodeGDS` builds an unescaped record for `WriteRecord`. The payload returned
by `DecodeGDS` aliases its input.

Run the record-inspection demo with `go run ./examples/demo hostname:23`.

`Dial` applies a connection timeout; `DialContext` allows callers to control
connection setup. Reads have no automatic timeout. To control read deadlines,
create a `net.Conn` and pass it to `NewConnection`. Any read failure, including
a deadline or a truncated record, closes the connection; partial records are
never returned as successes. One goroutine may read at a time; writes and
`Close` may run concurrently with a read.

## Limitations

- The client responds to server-initiated Binary, EOR and Terminal-Type
  negotiations for an IBM-3477-FC. It does not negotiate NEW-ENVIRON.
- `Screen.Parse5250` validates GDS headers but returns
  `ErrUnsupported5250Operation` for display, Query, and other unimplemented
  operations. The previous partial display parser and captured Query reply were
  removed because they produced incorrect results. `Screen.Connect` therefore
  cannot yet load normal host screens; the demo only inspects one GDS record.
- `Screen.Send` is not implemented. Local `Screen.Write` does not send input or
  validate fields. Code page 037 encoding remains available via `EncodeEBCDIC`.
- Plain Telnet is unencrypted; do not send credentials over an untrusted
  network. TLS and real IBM i interoperability testing remain future work.
