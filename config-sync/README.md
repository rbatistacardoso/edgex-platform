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
| `WAIT_TIMEOUT_SECONDS` | `120` | `sync` | Max wait for `core-metadata` and referenced device services |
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

## Tests

```bash
go test -race -v ./...
```
