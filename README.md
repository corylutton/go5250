# go5250

A Go starting point for IBM 5250 over Telnet. The package currently provides
Telnet option negotiation, bounded record framing, GDS header validation, and a
limited display parser verified against PUB400's sign-in screen, plus an
invitation-gated input sender for the implemented subset. It is not a
general-purpose 5250 emulator.

## TCP command server

`cmd/go5250` exposes a small line-oriented TCP bridge in front of an interactive
5250 session. It is useful for automation that needs to read screen ranges, set
input fields, and send attention keys without using the Go API directly.

Start the server by supplying the upstream IBM 5250 system:

```sh
go run ./cmd/go5250 -system host:port
```

By default, the bridge listens on TCP port 4000. Each client connection creates
its own upstream plaintext Telnet session. The server waits for an initial
display and host input invitation before accepting commands on that client
connection. Upstream connection setup is bounded by the package's default
five-second timeout, and an upstream session failure is reported to the client.

Available flags:

| Flag            | Default | Meaning                                                   |
| --------------- | ------- | --------------------------------------------------------- |
| `-system`       |         | Required upstream IBM 5250 address in `host:port` form    |
| `-port`         | `4000`  | Local TCP port on which to listen                         |
| `-delay`        | `25`    | Milliseconds before sending an AID key; minimum is 10     |
| `-idle-timeout` | `5m`    | Disconnect a client after this much inactivity            |
| `-debug`        | `false` | Log the current 5250 screen before each client command   |

The idle timer resets after each completed client command. It is paused while a
command is being processed, so the host's wait for a new input invitation does
not count as client inactivity. The timeout value must be a positive Go
duration such as `30s`, `5m`, or `1h`.

To build a standalone executable:

```sh
make build
./dist/go5250 -system host:port -port 4000
```

`make build` disables CGO and honors `GOOS` and `GOARCH`, allowing the command
to be cross-compiled without changing the source. Run `make release` to build
Linux archives, Windows executables, and checksums for amd64 and arm64. GitHub
Actions runs the same release packaging automatically when a `v*` library
version tag is pushed, and publishes the artifacts on the matching GitHub
release.

The binary reports its embedded release tag with `go5250 -version`.

### Protocol

Commands and responses are newline-delimited text. Rows and columns are
one-based. `SET` coordinates identify the first data position of a parsed input
field, not the preceding display-attribute position.

| Command | Description | Success response |
| ------- | ----------- | ---------------- |
| `GET row col length` | Read a fixed number of characters from the screen | The requested text, followed by `\n` |
| `SET row col text` | Set an existing writable input field | `OK` |
| `SEND [row col] aid` | Optionally position the cursor, then send an attention mnemonic | `OK` |
| `QUIT` | Close the client session | `OK: Goodbye` |

For example:

```text
SET 3 10 MYUSER
SET 4 10 MYPASSWORD
SEND 0 0 @E
SEND @u
GET 1 1 80
QUIT
```

The supported AID mnemonics are case-sensitive:

| Key | Mnemonic |
| --- | -------- |
| Clear | `@C` |
| Enter | `@E` |
| Help | `@H` |
| Page Up / Roll Down | `@u` |
| Page Down / Roll Up | `@v` |
| PA1-PA3 | `@x`, `@y`, `@z` |
| Print | `@P` |
| F1-F9 | `@1` through `@9` |
| F10-F24 | `@a` through `@o` |

The roll mnemonics `@A@u` (Roll Up) and `@A@v` (Roll Down) are also accepted.
Page Up maps to the Roll Down AID (`0xF4`), and Page Down maps to the Roll Up
AID (`0xF5`).

For AID mnemonics, `SEND` waits up to 15 seconds for the next host read
invitation. The AID is already transmitted
when the wait begins, so a timeout does not mean the host action was rolled
back. A new invitation also does not, by itself, prove that the application
accepted the input. `SEND row col ...` accepts positive one-based coordinates,
or `0 0` to use the current cursor position. The coordinate pair may also be
omitted, as in `SEND @E`, to use the current cursor position directly.

Command errors begin with `ERROR:`. The bridge currently supports the same
limited 5250 display and input subset as the library: arbitrary host screens
or byte-transparent fields may be rejected. Passwords and other sensitive
screen contents may be exposed with `-debug`, so debug logging should only be
used in trusted environments.

The command server uses plaintext Telnet to the upstream host. Do not use it
across an untrusted network when confidentiality is required; use the library
with a TLS-wrapped `Connection` for TLS scenarios.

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

| Variable         | Default          | Meaning                                                                     |
| ---------------- | ---------------- | --------------------------------------------------------------------------- |
| `PUB400_ADDR`    | `pub400.com:992` | TLS server address in `host:port` form                                      |
| `PUB400_TIMEOUT` | `15s`            | Positive Go duration bounding connection, negotiation, and screen reception |

TCP setup is additionally limited to five seconds. TLS uses the system trust
store and verifies the hostname; there is no plaintext or insecure-certificate
fallback. Connection, incomplete-screen, unsupported-command, and output
failures produce an error and a nonzero exit status.

In VS Code, install the Go extension, select **Pub400** in Run and Debug, and
press F5. Output appears in the integrated terminal.
The launch configuration inherits VS Code's environment; optional overrides can
also be placed in its `env` object. There is no need to store credentials in the
workspace or launch configuration.

The harness waits for a Write Display and a host Read MDT, Read MDT Alternate,
or Read Input invitation, potentially across multiple records, rather than
treating the first record or an idle timeout as a complete screen. The printed
screen preserves rows and columns; attributes, null cells, and nondisplay
fields appear as spaces.

Live PUB400 checks are manual and are not run by tests or CI. Run only one
session at a time and respect the host's connection limits.

## Receiving screens

Use `Screen.Receive(conn)` with an existing `Connection`, including one wrapping
a `tls.Conn` via `NewConnection`. The caller owns the connection, its deadlines,
and cleanup. `Receive` does not send user input; it returns an error unless a
fresh display and a read invitation are received, and acknowledges host Cancel
Invite records as required by RFC 1205.

For an interactive session, use `Screen.Run(conn)` in a goroutine or
`Screen.Connect(ctx, host, port)`; both continuously process host records until
the connection ends. `Connect` uses plaintext Telnet and applies `ctx` while
dialing and waiting for the initial screen and invitation; prefer a TLS-wrapped
connection passed to `Run` for secure sessions. `Screen.Done()` reports the
terminal session error. `Screen.Disconnect()` closes the active connection.

`Screen.IsReady()` reports the last observed host invitation, not whether the
remote system is currently healthy. An invitation is established by a host read
command and is revoked by Cancel Invite or after a successful `Send`. Use
`WaitReady(ctx)` to wait for an invitation; if the transport fails, `Done()`
reports the error and `IsReady()` becomes false. Telnet Binary/EOR/Terminal-Type
negotiation is a separate lower-level prerequisite enforced by
`Connection.WriteRecord`; it does not mean the 5250 host has invited input.

`Screen.SetField(row, col, value)` accepts only a parsed input field (the
coordinates are the field's first data position). Input fields may retain any
valid Field Format Word flags, including bypass, shift/edit, mandatory-entry,
and adjustment settings. Bypass and transparent fields cannot currently be
updated with `SetField`; values use IBM code page 037 text. `Field` exposes
`IsInput`, `IsWritable`, `IsBypass`, `IsMandatoryEnter`, `Shift`, `Adjustment`,
and display-attribute helpers. Recognized Field Control Words are retained in
`ControlWords`, but only metadata that does not require byte-transparent input
is currently applied.
`Screen.SetCursor(row, col)` positions the cursor without transmitting data.
Use `GetAID` for mnemonics that produce wire-level 5250 AID bytes.
`Screen.ErrorLine()` returns the current terminal error line received through
the 5250 Write Error command. A subsequent normal display write clears it.
Terminal error lines are kept separate from application screen text and parsed
input fields.
`Screen.Send(ctx, aid)` serializes modified fields for Read MDT or all input
fields for Read Input, sends the AID, and waits for the next read invitation.
Use `AIDEnter`, `AIDF1` through `AIDF24`, and the other `AID` constants to
identify keys. It fails unless the session is active and the host has invited
the workstation. Its cursor address comes from the Insert/Move Cursor order,
defaulting to row 1, column 1 if neither was sent.
`Screen.SendAt(ctx, row, col, aid)` sets the 1-based cursor position before
sending and waiting. For both methods, the context bounds the wait, not the
send; cancellation or timeout does not undo a successful send. A new invitation
does not guarantee a changed screen or application-level success.
Serialize send/wait/edit sequences when sharing a screen across goroutines.
Read MDT responses identify each modified field by its first data position,
not the preceding display-attribute position.
When processing a connection with `Run` or `Receive`, server device Query
commands are answered automatically. The terminal also accepts
startup/configuration flow records and handles Message On/Off, Clear Unit
Alternate (27x132), and the control-character bits needed by that flow.
Function-key data masks in Start of Header are honored for F1 through F24.
Use `InputFields()` for a snapshot of field metadata while a session is running.
`Screen.Write` remains a local screen buffer operation; it does not change input
fields or send data to the host.
There is no application-level success acknowledgment for a sent input record;
the next host record and transport errors determine the outcome.
Save Screen Immediate requests are answered with client GDS flags and a
`04 12`-prefixed, bounded save-state packet. The packet contains the current
screen, display attributes, format table metadata, field values and modification
history, cursor, keyboard, and outstanding-read state; repeated screen bytes are
compressed. The state is self-contained in the packet rather than retained in a
client-side cache. The image encoding is specific to go5250, not defined by the
save/restore example in [RFC 1205 section 4.3](https://www.rfc-editor.org/rfc/rfc1205#section-4.3).
A Restore Screen record must return that packet unchanged from the server; it
is validated and restored atomically. Restore itself does not grant a send
invitation, so a subsequent host Invite/Read record is still required.

`Screen.Write` and `Screen.ReadRange` use 1-based row and column positions.
Parsed `Field.Row` and `Field.Col` coordinates are also 1-based;
`Screen.Dimensions()` reports the current screen dimensions.
When processing a connection with `Run` or `Receive`, Read Screen Immediate
requests are answered automatically with the current row-major screen image
encoded in IBM code page 037, with display attribute cells preserved in their
original positions.

GDS display-flow records and the startup/configuration flow record are decoded
separately; startup records are accepted without mutating display state.
The implemented display subset includes Clear Unit, Write Display, Start of
Header, Set Buffer Address, Insert/Move Cursor, Repeat to Address, Create
Window Write to Display Structured Fields, basic Start Field, terminal Read
MDT/Read MDT Alternate/Read Input commands, Read Screen Immediate, and Cancel
Invite, carried in Output, Put/Get, Invite, Save, Restore, and Read Screen
records. Create Window is accepted as GUI presentation metadata; surrounding
display orders provide the visible screen and input fields. Text uses IBM code
page 037. Malformed
lengths/addresses and unsupported commands fail without committing partial
record changes.

RFC 2877 updates RFC 1205, and RFC 4777 obsoletes RFC 2877.

The official RFC
pages are [854](https://www.rfc-editor.org/rfc/rfc854.html),
[855](https://www.rfc-editor.org/rfc/rfc855.html),
[856](https://www.rfc-editor.org/rfc/rfc856.html),
[885](https://www.rfc-editor.org/rfc/rfc885.html),
[1091](https://www.rfc-editor.org/rfc/rfc1091.html),
[1205](https://www.rfc-editor.org/rfc/rfc1205.html),
[2877](https://www.rfc-editor.org/rfc/rfc2877.html), and
[4777](https://www.rfc-editor.org/rfc/rfc4777.html). See also IBM's
[5494 Functions Reference, SC30-3533](https://bitsavers.org/pdf/ibm/5494/).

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

Run the minimal plaintext interactive-session demo with
`go run ./examples/demo hostname:23`. It connects, waits for an initial display
and read invitation, prints the screen once, and disconnects. It does not submit
an AID or credentials.

`Dial` applies a connection timeout; `DialContext` allows callers to control
connection setup. Reads have no automatic timeout. To control read deadlines,
create a `net.Conn` and pass it to `NewConnection`. Any read failure, including
a deadline or a truncated record, closes the connection; partial records are
never returned as successes. One goroutine may read at a time; writes and
`Close` may run concurrently with a read.

## Limitations

- The client responds to server-initiated Binary, EOR, Terminal-Type and
  NEW-ENVIRON negotiations for an IBM-3477-FC. `NewConnectionWithConfig`
  controls the terminal type and standard/user environment variables. IBM
  `IBMRSEED` request data is echoed as required by the enhanced handshake.
- `Screen.Parse5250`, `Screen.Send`, and `Screen.SendAt` support only the subset
  above. Unsupported extended fields/orders, byte-transparent field input, and
  other unimplemented operations return
  `ErrUnsupported5250Operation`. Hosts requiring those features will fail
  explicitly. The default terminal type is IBM-3477-FC, but its full
  capabilities are not implemented; this is not a general-purpose emulator.
- `IsReady` reflects the most recently processed host invitation. It cannot
  guarantee upstream availability between records; failed reads or writes are
  surfaced as session errors. Screen dimensions and state are private and
  synchronized; use
  `InputFields()`, `Dimensions()`, `Cursor()`, `KeyboardUnlocked()`, and
  `MessageWaiting()` for safe snapshots.
- Local `Screen.Write` does not send input or validate fields. Code page 037
  encoding remains available via `EncodeEBCDIC`.
- Plain Telnet is unencrypted; do not send credentials over an untrusted
  network. The PUB400 harness uses TLS and has been checked against the live
  unauthenticated sign-in flow; authentication and broader interoperability
  remain future work.

## Basic application flow

```mermaid
flowchart TD
    app["Application"]
    app -->|SetField / Send / Read / InputFields| screen["Screen<br/><br/>Terminal state<br/>• screen buffer<br/>• attributes and cursor<br/>• parsed fields<br/>• invitation/read state<br/>• values and MDT flags"]
    screen -->|Incoming record| parser["displayParser<br/><br/>Parses 5250 commands<br/>and orders"]
    parser -->|Commit parsed state| screen
    screen -->|ReadRecord / WriteRecord|connection["Connection<br/><br/>Transport framing<br/>• net.Conn / TLS<br/>• Telnet negotiation<br/>• GDS record framing<br/>• IAC escaping and EOR"]
    connection -->|TCP or TLS| host["Network / host"]
```

`displayParser` is an internal helper rather than a separate long-lived
component. It parses records into temporary screen state so `Screen` can commit
the result atomically after validation succeeds.

## License

This project is licensed under the [MIT License](LICENSE).
