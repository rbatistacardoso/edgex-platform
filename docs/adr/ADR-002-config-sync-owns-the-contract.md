# ADR-002: config-sync is generic and owns the configuration contract

- **Status:** Accepted
- **Date:** 2026-12-05
- **Supersedes:** the profile-baking part of edgex-infra-architecture ADR-003

## Decision

- The `edgex-config-sync` image carries no profiles. `PROFILES_DIR` (searched recursively) and
  `DEVICES_FILE` are mounted from the fleet repository.
- `edgex-config-sync validate` is an offline check, run by fleet CI with the fleet's stack image:
  - profile structure (resources, commands and their references, `readWrite`, duplicate names);
  - device references (profile exists, `autoEvents.sourceName` exists, interval parses, unique names);
  - optional `ALLOWED_SERVICES` (drivers the stack ships) and `OT_NETWORKS` (device IPs);
  - **driver attribute contracts**, kept in `config-sync/validate.go` next to the drivers:
    `device-modbus` (`primaryTable` per device-modbus-go, `startingAddress`),
    `device-ethernetip` (`tagName`), `device-ascii-stream` (regexes compile, `{value}` in `writeTemplate`).
- `sync` validates first and does not touch core-metadata if validation fails. It then uploads
  only the profiles referenced by the gateway's devices and reconciles devices labelled
  `fleet-managed` (create / patch / delete).

## Rule for driver authors

A new attribute or driver must come with its check in `validate.go` and a test, in the same MR.

## Known follow-up

`sync` PATCHes every managed device on each run, which restarts their AutoEvents. It should patch
only devices whose desired state differs from core-metadata.
