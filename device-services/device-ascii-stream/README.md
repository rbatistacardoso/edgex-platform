# device-ascii-stream

EdgeX v4 device service for instruments that talk plain text over TCP: the service sends one command line, the instrument answers with one line. Nothing about a specific instrument is hard-coded. Each device profile says, per resource, which command to send and how to pull the value out of the reply (a regular expression), or how to build a write command (a template).

Protocol name in device definitions: `ascii-tcp`.

This file is the technical reference. For a plain-language explanation in Portuguese, with diagrams of reads, writes and the connection, see [COMO-FUNCIONA.md](COMO-FUNCIONA.md).

## Device configuration

| Property | Required | Default | Meaning |
|---|---|---|---|
| `Host` | yes | | Instrument (or serial-to-TCP gateway) address |
| `Port` | yes | | TCP port |
| `Terminator` | no | `CRLF` | Delimiter used both ways: `CRLF`, `LF`, `CR`, or `SEMICOLON_FF` (literal ASCII `;FF`) |
| `TimeoutMs` | no | `2000` | How long to wait for a reply, and for a connection attempt |

Leave the delimiter out of commands and templates: the driver appends it before sending and strips it from replies before applying a regex. With `SEMICOLON_FF`, `OFF` and `;F` are payload; only the full `;FF` sequence ends a reply.

## Resource attributes

| Attribute | Used for | Meaning |
|---|---|---|
| `readCommand` | read, required | Text sent to the instrument, e.g. `P1` |
| `readRegex` | read, optional | Regular expression applied to the reply. The first capture group is the value; with no group, the whole match; with no regex, the whole line |
| `writeTemplate` | write, required | Command to send. `{value}` is replaced by the value, or use a Go template such as `SET {{printf "%.2e" .}}` |
| `writeAckRegex` | write, optional | The instrument's reply must match it, otherwise the write is reported as failed |

Example from [mks-937a.yaml](../../config-sync/profiles/mks-937a.yaml): `Channel1Pressure` sends `P1`, the gauge answers `1.20E-05`, and `^\s*(\S+)\s*$` keeps that text as the value.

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
- One reply line is always read, even without `writeAckRegex`.
- Writes are never resent automatically; retrying is the caller's decision.

Connection:
- One long-lived TCP connection per device. A background task reconnects every 5 s while it is down; while the last attempt failed less than 5 s ago, requests fail at once instead of waiting for another timeout.
- A reply that does not arrive within `TimeoutMs` closes the connection, and the next request reconnects. A late reply can therefore never be taken as the answer to another command: it would arrive on a connection that no longer exists. The command is not resent.
- The connection is also closed when the instrument closes it, the network resets it, or sending fails.
- TCP keep-alive probes every 15 s detect a connection that died silently.
- Caveat: a serial-to-TCP converter may still hold a late reply on its serial side and deliver it on the new connection, depending on the converter.
