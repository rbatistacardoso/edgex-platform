# device-ascii-stream

EdgeX v4 device service for instruments that talk plain text over TCP: the service sends one command line, the instrument answers with one line. Nothing about a specific instrument is hard-coded. Each device profile says, per resource, which command to send and how to pull the value out of the reply (a regular expression), or how to build a write command (a template).

Protocol name in device definitions: `ascii-tcp`.

A plain-language explanation in Portuguese, with simplified diagrams, is in [COMO-FUNCIONA.md](COMO-FUNCIONA.md).

## Device configuration

| Property | Required | Default | Meaning |
|---|---|---|---|
| `Host` | yes | | Instrument (or serial-to-TCP gateway) address |
| `Port` | yes | | TCP port |
| `Terminator` | no | `CRLF` | Line ending used both ways: `CRLF`, `LF` or `CR` |
| `TimeoutMs` | no | `2000` | How long to wait for a reply, and for a connection attempt |

## Resource attributes

| Attribute | Used for | Meaning |
|---|---|---|
| `readCommand` | read, required | Text sent to the instrument, e.g. `P1` |
| `readRegex` | read, optional | Regular expression applied to the reply. The first capture group is the value; with no group, the whole match; with no regex, the whole line |
| `writeTemplate` | write, required | Command to send. `{value}` is replaced by the value, or use a Go template such as `SET {{printf "%.2e" .}}` |
| `writeAckRegex` | write, optional | The instrument's reply must match it, otherwise the write is reported as failed |

Example from [mks-937a.yaml](../../config-sync/profiles/mks-937a.yaml): `Channel1Pressure` sends `P1`, the gauge answers `1.20E-05`, and `^\s*(\S+)\s*$` keeps that text as the value.

## How a read works

```mermaid
sequenceDiagram
    autonumber
    participant E as EdgeX (schedule or API call)
    participant D as Driver
    participant C as Device connection
    participant I as Instrument

    E->>D: Read these resources of device X
    D->>D: Check device settings (address, port, line ending, timeout)
    D->>D: For each resource, find its command and its regex
    D->>C: Take this device's connection (create it if missing or if settings changed)
    Note over C: Wait for our turn: one conversation at a time per device
    alt Not connected
        alt A connection attempt failed less than 5 s ago
            C-->>D: Fail now, don't retry yet
            D-->>E: Error: device not connected
        else
            C->>I: Try to connect
        end
    end
    loop For each requested resource
        alt This command was already sent in this same request
            D->>D: Reuse the reply already received
        else
            opt The previous command timed out
                C->>C: Throw away any late reply still in the line
            end
            C->>I: Send command + line ending (e.g. "P1\r\n")
            I-->>C: One reply line (e.g. "1.20E-05")
        end
        D->>D: Extract the value with the regex
        D->>D: Convert it to the resource type (number, text, bool...)
    end
    Note over C: Release the turn
    D-->>E: All values, or an error naming the first resource that failed
```

1. EdgeX asks for one or more resources of a device, on a timer (AutoEvent) or from an API call.
2. The driver reads the device's connection settings and stops right away if they are invalid.
3. For each resource it looks up the command to send and the regex to apply. Compiled regexes are kept for reuse.
4. Each device has one long-lived TCP connection. If the device settings changed since it was opened, the old one is closed and a new one is made.
5. Only one conversation at a time can use a device's connection. A second request waits until the first one is done. Without this, two commands could go out together and their replies could be swapped.
6. If the connection is down and the last attempt failed less than 5 seconds ago, the read fails at once instead of waiting for another timeout. This keeps a disconnected instrument from slowing every scheduled read.
7. If several resources use the same command (for example one reply holding all channels), the command is sent once and every resource extracts its own piece of the same reply.
8. If the previous command got no reply in time, its answer may still arrive later. That late data is discarded before sending the next command, so it is never taken as the reply to the new one.
9. Any failure stops the whole request and reports which resource failed.

## How a write works

```mermaid
sequenceDiagram
    participant E as EdgeX (API call)
    participant D as Driver
    participant C as Device connection
    participant I as Instrument

    E->>D: Write value V to resource R
    D->>D: Build the command from writeTemplate and V
    D->>D: Refuse it if it contains a line break
    D->>C: Wait for this device's turn
    C->>I: Send the command
    I-->>C: One reply line (always read)
    opt writeAckRegex is set
        D->>D: Reply must match, otherwise error
    end
    D-->>E: OK or error
```

- A line break in the value or in the built command is refused, so a value cannot sneak a second command onto the wire.
- One reply line is always read, even when nothing checks it, so the next command's reply is not confused with this one.
- Writes are never resent automatically. Resending a command such as "turn relay on" without knowing whether the first one arrived is the caller's decision, not the driver's.

## Connection lifecycle

```mermaid
stateDiagram-v2
    [*] --> Disconnected: device added
    Disconnected --> Disconnected: connection failed, wait 5 s and retry
    Disconnected --> Connected: connection succeeded
    Connected --> Waiting_for_late_reply: no reply within TimeoutMs
    Waiting_for_late_reply --> Connected: next command discards the late data
    Connected --> Disconnected: connection broken (closed, reset, send failed)
    Waiting_for_late_reply --> Disconnected: connection broken
    Disconnected --> [*]: device removed or settings changed
    Connected --> [*]: device removed or settings changed
    Waiting_for_late_reply --> [*]: device removed or settings changed
```

- A background task per device keeps trying to reconnect every 5 seconds while the connection is down, and does nothing while it is up.
- A reply that does not arrive in time does not close the connection. Slow instruments are common, and reconnecting on every slow answer would make things worse. The connection is only marked so that the next command clears out leftover data first.
- The connection is closed and reopened only when it is really broken: the instrument closed it, the network reset it, or sending failed.
- TCP keep-alive probes every 15 seconds detect a connection that died silently.
