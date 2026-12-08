# device-ethernetip

EdgeX v4 device service for reading and writing tags on Allen-Bradley CompactLogix/ControlLogix PLCs over EtherNet/IP CIP (via `github.com/danomagnum/gologix`).

## Protocol properties (`ethernetip`)

Configure each device under `protocols.ethernetip` in `devices.yaml`:

| Key | Required | Default | Description |
|---|---|---|---|
| `Host` | yes | — | PLC IP address or hostname |
| `Port` | no | `44818` | EtherNet/IP TCP port (`1`–`65535`) |
| `Slot` | no | `0` | Backplane slot number (`0`–`255`) |
| `TimeoutMs` | no | `3000` | Socket timeout in milliseconds |

## Device profile attributes

Each `deviceResource` must declare `attributes.tagName` matching the tag name in the PLC program and one of the supported `properties.valueType` values: `Bool`, `Int16`, `Int32`, or `Float32`.

Non-finite `Float32` values (`NaN`, `Inf`) are rejected on both reads and writes.

## Connection behaviour

- The driver maintains one CIP session per device and reuses it across reads and writes.
- Updating a device whose `ethernetip` settings did not change preserves the existing session.
- Setting a device's `adminState` to `LOCKED` closes and removes its active CIP client.
- If a CIP read or write fails with a transport/session error, the driver disconnects and reconnects on the next command.

## Tests

```bash
go test -race -v ./...
```
