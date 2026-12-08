# ADR-002 — Validate equipment configuration alongside the drivers

Accepted on 5 December 2026. This decision supersedes the earlier approach that packaged production profiles inside the `edgex-config-sync` image.

## Who supplies a profile and who checks it?

The fleet describes the equipment installed at each site. It mounts the profile directory (`PROFILES_DIR`) and the gateway's device file (`DEVICES_FILE`) when it runs `edgex-config-sync`. This allows a site to change an instrument's address or supply a new profile without rebuilding the configuration tool. The tool searches the profile directory recursively.

Fleet linting (`edgex-fleet-config/scripts/lint_fleet.py`) invokes `edgex-config-sync validate` per site. It catches a bad configuration before deployment because the checks live alongside the code that interprets each attribute and protocol. For example, a CompactLogix resource needs a `tagName` and a supported `valueType` (`Bool`, `Int16`, `Int32`, `Float32`), a Modbus resource needs a valid table and starting address (including bit index `0-15`), and an ASCII resource needs a `readCommand` (with optional compilable `readRegex`) and a valid `writeTemplate` (`{value}`, Go `text/template`, or literal command).

Validation also checks resource names, access modes, unquoted YAML numeric properties (`minimum`, `maximum`, `scale`, `offset`, `base`, `mask`, `shift`), duplicate names, non-empty command operations, protocol settings (`ascii-tcp`, `ethernetip`, `modbus-tcp`), and that scheduled `autoEvents` have positive intervals and refer only to read-only resources or commands. A deployment can supply `ALLOWED_SERVICES` to restrict driver names and `OT_NETWORKS` to check device IP addresses.

## What happens on the gateway?

The `sync` command performs the same offline checks before contacting EdgeX. Once validation succeeds, it uploads the profiles the gateway actually uses and applies the device list to the metadata service. It adds the `fleet-managed` label to the devices it creates or updates. That label identifies which records it may remove when a device disappears from the file. The [configuration guide](../CONFIGURACAO.md) follows an example through these steps.

Each run currently sends an update for every existing device in the file. This restarts scheduled readings even when the settings match. Comparing the desired and registered settings before sending an update remains a follow-up.

## When adding a driver or attribute

Include the corresponding check in [validate.go](../../config-sync/validate.go) and a test in the same merge request. This keeps the fleet's offline checks in step with the driver it will deploy.

[Architecture decisions](README.md)
