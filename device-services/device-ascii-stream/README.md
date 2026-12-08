# device-ascii-stream

EdgeX v4 device service for instruments that talk plain text over TCP: the service sends a command and reads the instrument’s delimited reply. A profile can also describe an interim acknowledgement or a follow-up query. Nothing about a specific instrument is hard-coded. Each device profile says, per resource, which command to send and how to pull the value out of the reply (a regular expression), or how to build a write command (a template).

Protocol name in device definitions: `ascii-tcp`.

This file is the technical reference. For a plain-language explanation in Portuguese, with diagrams of reads, writes and the connection, see [COMO-FUNCIONA.md](COMO-FUNCIONA.md).

## Device configuration

| Property | Required | Default | Meaning |
|---|---|---|---|
| `Host` | yes | | Instrument (or serial-to-TCP gateway) address |
| `Port` | yes | | TCP port |
| `Terminator` | no | `CRLF` | Delimiter used both ways: `CRLF`, `LF`, `CR`, or `SEMICOLON_FF` (literal ASCII `;FF`) |
| `TimeoutMs` | no | `2000` | Time limit for one connection attempt or one exchange, including any interim reply |
| `RequestTimeoutMs` | no | Greater of `30000` and `TimeoutMs` | Total budget in milliseconds shared by session wait, dialing and all exchanges in the EdgeX request |
| `Address` | no | | Instrument address on a shared line (RS-485). Replaces `{address}` in profile attributes. Letters, digits, `.`, `_` and `-` only |

One profile serves every unit of a model: the profile writes `{address}` where the address goes (for example `readCommand: "@{address}PRZ?"` and `readRegex: '^@{address}ACK(.*)$'`) and each device sets its own `Address`. The driver replaces `{address}` in `readCommand`, `readRegex`, `writeTemplate`, `writeAckRegex`, `writePendingRegex`, `writeVerifyCommand` and `writeVerifyRegex`; inside a regex the address matches literally. A resource that uses `{address}` on a device without `Address` fails before anything is sent. Instruments without an address simply do not use the placeholder. See the [MKS 937B profile](../../dev/profiles/mks-937b.yaml).

Leave the delimiter out of commands and templates: the driver appends it before sending and strips it from replies before applying a regex. With `SEMICOLON_FF`, `OFF` and `;F` are payload; only the full `;FF` sequence ends a reply.

## Resource attributes

| Attribute | Used for | Meaning |
|---|---|---|
| `readCommand` | read, required | Text sent to the instrument, e.g. `P1` |
| `readRegex` | read, optional | Regular expression applied to the reply. The first capture group is the value; with no group, the whole match; with no regex, the whole line |
| `writeTemplate` | write, required | Command to send. `{value}` is replaced by the value, or use a Go template such as `SET {{printf "%.2e" .}}` |
| `writeAckRegex` | write, optional | Pattern for a successful terminal reply. Omitting this accepts any complete reply line |
| `writePendingRegex` | write, optional | An interim reply matching this pattern tells the driver to read one more line on the same socket. Requires `writeAckRegex` |
| `writeVerifyCommand` | write, optional | Literal query sent after acknowledgement while the driver still owns the session |
| `writeVerifyRegex` | write, required with `writeVerifyCommand` | Pattern for a successful response to the verification query |

The MKS 937A profile sends `P1` for `Channel1Pressure`. Its expression accepts a pressure such as `1.20E-05` and documented channel states such as `NOGAUGE!`. A stray `OK` fails the read. [MKS 937A profile](../../dev/profiles/mks-937a.yaml)

## Value or status: use String

Some instruments answer a reading with either a number or a status text. The MKS 937A, for example, answers `P1` with a pressure such as `1.2E-05`, or with `HV_OFF!` when the gauge is off. Type such resources as `String`, with a regex that keeps the whole token, and let the consumer parse the number. A numeric type would fail the read on every status reply, and a failed resource fails the whole read request it belongs to (for example every resource of an AutoEvent command).

Use a numeric type (`Float32`, `Int32`, ...) only when the reply is always a number.

## Behavior

Reads:
- One conversation per device at a time: a second request for the same device waits until the first is done, so replies are never mixed up. Different devices are served in parallel.
- Resources of the same request that share a `readCommand` send it once and each extracts its value from the same reply.
- The first resource that fails stops the request, and the error names it.

Writes:
- A value or a built command containing CR, LF, or the configured delimiter is refused, so a value cannot inject a second command.
- An interim reply and its terminal acknowledgement share one exchange deadline. A missing terminal reply closes the socket and leaves the write outcome unknown.
- A verification query uses the remaining request budget, capped by `TimeoutMs`. The SML01 and 33521A profiles query `:SYST:ERR?` after `*OPC?` and require error code zero. This consumes one entry from the instrument’s error queue, which may include errors from earlier commands.
- When a batch fails, the error names the failing resource and counts the completed and skipped operations. Earlier writes may already have taken effect.
- Writes are never resent automatically; retrying is the caller's decision.

Connection:
- At debug level, `session wait` measures time waiting for exclusive access and `exchange duration` measures time spent sending a command and receiving its reply. A request that expires in the queue sends no command.
- One long-lived TCP connection per device. A background task reconnects every 5 s while it is down; while the last attempt failed less than 5 s ago, requests fail at once instead of waiting for another timeout.
- A reply that does not arrive within `TimeoutMs` closes the connection, and the next request reconnects. A late reply can therefore never be taken as the answer to another command: it would arrive on a connection that no longer exists. The command is not resent.
- The connection is also closed when the instrument closes it, the network resets it, or sending fails.
- TCP keep-alive probes every 15 s detect a connection that died silently.
- Caveat: a serial-to-TCP converter may still hold a late reply on its serial side and deliver it on the new connection, depending on the converter. The pre-send check below discards it only if it arrives before the next command.

Pre-send check (before every command, about 1 ms, see [COMO-FUNCIONA.md](COMO-FUNCIONA.md#antes-de-cada-envio)):
- Bytes already waiting on the connection cannot answer a command that has not been sent. They are discarded and logged as a warning (`discarded N unexpected bytes ...`), so an extra line, an echo or a greeting never shifts later replies onto the wrong command. The warning usually means the profile does not describe everything the instrument sends.
- A connection the instrument or network already closed (for example after an instrument reboot) is replaced once before sending. This is safe for writes too, because nothing has been sent. If the new connection is also unusable, the request fails with `command not sent`.
- More than 64 KiB of unsolicited data closes the connection instead of discarding forever.
- Limit: bytes that arrive after the command was sent are still read as its reply.
