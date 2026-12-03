# edgex-platform

Software and reusable device profile catalog for the EdgeX Foundry v4 fleet.

## Contents

- `device-services/device-ethernetip/` — Custom EdgeX v4 device service for Allen-Bradley CompactLogix PLCs via EtherNet/IP CIP (`gologix`).
- `device-services/device-ascii-stream/` — Custom EdgeX v4 general ASCII TCP request/response device service driven declaratively by Go regular expressions in device profiles.
- `config-sync/` — One-shot idempotent `core-metadata` reconciler (`edgex-config-sync`) with all reusable device `profiles/` baked into the image.
- `simulators/` — Lightweight pure-Go simulators for Modbus TCP (`modbus-sim`), CompactLogix EtherNet/IP (`ethernetip-sim`), and ASCII TCP (`ascii-sim`).
- `compose.dev.yaml` — Local development stack combining official EdgeX v4 images with local service builds and simulators.
- `scripts/smoke_test.sh` — End-to-end read, write, and MQTT export verification for all three connectors.

## Quick Start

Run all unit tests:
```bash
make test
```

Start the local EdgeX v4 dev stack and run the end-to-end smoke test:
```bash
make up
make smoke
make down
```
