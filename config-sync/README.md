# edgex-config-sync

One-shot validation and reconciliation tool for EdgeX v4 device profiles and devices (see [ADR-002](../docs/adr/ADR-002-config-sync-owns-the-contract.md)).

## Modes

```bash
edgex-config-sync validate   # Offline check of PROFILES_DIR and DEVICES_FILE (never contacts EdgeX)
edgex-config-sync sync       # (default) Validate, wait for EdgeX, upload used profiles, reconcile devices
```

## Environment variables

| Variable | Default | Used in | Description |
|---|---|---|---|
| `PROFILES_DIR` | `/profiles` | `validate`, `sync` | Profile catalog directory (searched recursively for `*.yaml` / `*.yml`) |
| `DEVICES_FILE` | `/config/devices.yaml` | `validate`, `sync` | Gateway device list (`deviceList:`) |
| `CORE_METADATA_URL` | `http://edgex-core-metadata:59881` | `sync` | Base URL of EdgeX `core-metadata` |
| `WAIT_TIMEOUT_SECONDS` | `120` | `sync` | Max wait for `core-metadata` and referenced device services (see [Waiting for drivers](#waiting-for-drivers)) |
| `ALLOWED_SERVICES` | *(empty = any)* | `validate`, `sync` | Comma-separated list of allowed `serviceName` values |
| `OT_NETWORKS` | *(empty = any)* | `validate`, `sync` | Comma-separated CIDRs that literal device IPs must fall inside |
| `ALLOW_EMPTY_DEVICE_LIST` | `false` | `validate`, `sync` | Set `"true"` to allow an empty `devices.yaml` (deletes all `fleet-managed` devices) |

## What `validate` checks

- Profile structure: non-empty `deviceResources`, valid `readWrite` (`R`/`W`/`RW`/`WR`), unquoted YAML numeric properties (`minimum`, `maximum`, `scale`, `offset`, `base`, `mask`, `shift`), unique resource/command names, non-empty `deviceCommands.resourceOperations` referencing known resources.
- Driver contracts:
  - `device-modbus`: `primaryTable`, `startingAddress` (`0-65535` with optional bit index `0-15`), `modbus-tcp`/`modbus-rtu` protocol fields.
  - `device-ethernetip`: `tagName`, supported `valueType` (`Bool`, `Int16`, `Int32`, `Float32`), `ethernetip` protocol fields (`Host`, `Port`, `Slot` `0-255`, `TimeoutMs`).
  - `device-ascii-stream`: `readCommand`, optional compilable `readRegex`, `writeTemplate` (`{value}`, Go `text/template`, or literal command), optional `writeAckRegex` for the final reply, `writePendingRegex` for an interim reply, paired `writeVerifyCommand` and `writeVerifyRegex` for a follow-up query, and `ascii-tcp` protocol fields (`Host`, `Port`, `Terminator`, `TimeoutMs`, `RequestTimeoutMs`).
- Device list: unique names, known `profileName`, allowed `serviceName`, `OT_NETWORKS` CIDR check, positive `autoEvents` intervals referencing only read-only (`R`) resources or commands. With `onChange: true`, an optional finite, non-negative `onChangeThreshold` sets the minimum variation for numeric readings. The device SDK emits the event when the absolute change exceeds the threshold. Omitting it uses zero.

During `sync`, only profiles referenced by `devices.yaml` are structurally validated and uploaded, so an unrelated catalog edit cannot block a gateway. Devices created or updated receive the `fleet-managed` label; removing an entry from `devices.yaml` deletes only `fleet-managed` devices.

## Waiting for drivers

Before creating devices, `sync` waits until each referenced device service can receive them. A device-sdk-go v4 driver subscribes to core-metadata's "device added" events and opens its HTTP port before it loads its profile cache, and its core-metadata record survives restarts. A device created in that gap made the driver panic in `profileCache.ForName` and restart once. So `sync` reads the record's `baseAddress`, pings the driver there, and, if the ping failed at any point (the driver was starting), waits until the record's `modified` time is later than that failure. The driver re-registers only after loading its cache. A driver that answers on the first try was already running and is used at once.

## Tests

```bash
go test -race -v ./...
```
