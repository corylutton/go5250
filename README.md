# go5250

A Go starting point for IBM 5250 over Telnet. The package currently provides
Telnet option negotiation, bounded record framing, GDS header validation, and a
limited receive-only display parser verified against PUB400's sign-in screen.
It does **not** yet provide a working interactive 5250 emulator.

## PUB400 sign-in screen harness

```sh
go run ./examples/pub400
```

The harness connects to `pub400.com:992` using certificate-verified TLS, receives
the initial **unauthenticated** sign-in screen, prints its text once, and
disconnects. It does not log in, send an Enter/AID key, or request another screen.
No user account, username, or password environment variables are needed.
The host sends the display as part of session startup.

Optional environment variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `PUB400_ADDR` | `pub400.com:992` | TLS server address in `host:port` form |
| `PUB400_TIMEOUT` | `15s` | Positive Go duration bounding connection, negotiation, and screen reception |

TCP setup is additionally limited to five seconds. TLS uses the system trust
store and verifies the hostname; there is no plaintext or insecure-certificate
fallback. Connection, incomplete-screen, unsupported-command, and output
failures produce an error and a nonzero exit status.

In VS Code, install the Go extension, select **PUB400 sign-in screen (no login)**
in Run and Debug, and press F5. Output appears in the integrated terminal.
The launch configuration inherits VS Code's environment; optional overrides can
also be placed in its `env` object. There is no need to store credentials in the
workspace or launch configuration.

The harness waits for a Write Display and a host Read MDT/Read Input invitation,
potentially across multiple records, rather than treating the first record or
an idle timeout as a complete screen. The printed screen preserves rows and
columns; attributes, null cells, and nondisplay fields appear as spaces.

Live PUB400 checks are manual and are not run by tests or CI. Run only one
session at a time and respect the host's connection limits.

## Receiving screens

Use `Screen.Receive(conn)` with an existing `Connection`, including one wrapping
a `tls.Conn` via `NewConnection`. The caller owns the connection, its deadlines,
and cleanup. `Receive` never sends user input and returns an error unless a fresh
display and a read invitation are received. `Screen.Read` returns the rendered
text. `Screen.Connect` uses plaintext Telnet and the same receive path; prefer
the TLS harness for PUB400.

The implemented startup subset is Clear Unit (24x80), Write Display, Start of
Header, Set Buffer Address, Repeat to Address, basic Start Field, and terminal
Read MDT/Read Input commands, carried in Output, Put/Get, and Invite records.
Text uses IBM code page 037. Input fields support format byte `0x40` without
field control words. Only zero CC1 and CC2 alarm/unlock bits are accepted.
Malformed lengths/addresses and unsupported commands fail without committing
partial record changes.

Command references: [RFC 1205](https://www.rfc-editor.org/rfc/rfc1205.html) and
IBM's [5494 Functions Reference, SC30-3533](https://bitsavers.org/pdf/ibm/5494/).

Run offline validation with `go test ./...` and `go vet ./...`.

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
- `Screen.Parse5250` supports only the startup subset above. Query replies,
  alternate screen sizes, extended fields/orders, field-mutating controls,
  save/restore, and other unimplemented operations return
  `ErrUnsupported5250Operation`. Hosts requiring those features will fail
  explicitly. The terminal type remains IBM-3477-FC, but its full capabilities
  are not implemented; this is not a general-purpose emulator.
- `Screen.Send` is not implemented. Local `Screen.Write` does not send input or
  validate fields. Code page 037 encoding remains available via `EncodeEBCDIC`.
- Plain Telnet is unencrypted; do not send credentials over an untrusted
  network. The PUB400 harness uses TLS and has been checked against the live
  unauthenticated sign-in flow; authentication and broader interoperability
  remain future work.
