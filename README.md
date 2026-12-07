# edgex-platform

Software for the EdgeX Foundry v4 fleet (custom device services, `edgex-config-sync`, simulators) and a catalog of device profiles for known OEM instruments.

## Contents

- `device-services/device-ethernetip/` — Custom EdgeX v4 device service for Allen-Bradley CompactLogix PLCs via EtherNet/IP CIP (`gologix`).
- `device-services/device-ascii-stream/` — Custom EdgeX v4 general ASCII TCP request/response device service driven declaratively by Go regular expressions in device profiles. See its [README](device-services/device-ascii-stream/README.md) for configuration and how reads, writes and reconnection work.
- `app-services/app-timescale-export/` — Custom EdgeX v4 application service that writes readings to PostgreSQL/TimescaleDB with a configurable INSERT and store-and-forward. See its [README](app-services/app-timescale-export/README.md).
- `config-sync/` — One-shot idempotent `core-metadata` reconciler (`edgex-config-sync`). Its `profiles/` folder is baked into the image and used by the dev stack (see [Device profiles](#device-profiles)).
- `simulators/` — Lightweight pure-Go simulators for Modbus TCP (`modbus-sim`), CompactLogix EtherNet/IP (`ethernetip-sim`), and ASCII TCP (`ascii-sim`).
- `compose.dev.yaml` — Local development stack combining official EdgeX v4 images with local service builds and simulators.
- `scripts/smoke_test.sh` — End-to-end read, write, and MQTT export verification for all three connectors.
- `docs/` — Plain-language wiki in Portuguese, with diagrams; index at [docs/README.md](docs/README.md). Includes `DIAGNOSTICO.md`, the troubleshooting guide for when device data stops arriving.
- `docs/instruments/` — Reference material used to write OEM profiles (vendor manuals are kept locally, not in git).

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

## MQTT brokers

| Broker | Role | Host address |
|---|---|---|
| `external-mqtt-broker` | Local stand-in for the external broker that `app-mqtt-export` publishes to (`lab-dev/bench-01/gw-01/{profile}/{device}`) | `localhost:1883` |
| `mqtt-broker` | EdgeX internal message bus (`edgex/...`), for debugging | `localhost:1884` |

Both allow anonymous connections without TLS and are bound to `127.0.0.1` only.

`make up` starts the local external broker (compose profile `local-broker`). To export to a real broker instead, without starting the local one:

```bash
make up-remote MQTT_EXPORT_BROKER=tcp://broker.example.com:1883
```

The address is resolved from inside the `app-mqtt-export` container, so `localhost` does not point at your machine. In this mode `make smoke` skips the MQTT export check. Run `make down` before switching between the two modes so the export address is not reused from the previous run.

## Device profiles

`config-sync/profiles/` holds two kinds of profiles:

- **OEM catalog** (e.g. `mks-937a.yaml`, `rs-sml01.yaml`, `agilent-33521a.yaml`, `ascii-instrument.yaml`, `sample-power-meter.yaml`): profiles for known instruments, offered as templates for anyone using these device services. Nobody is required to use them.
- **Simulator profiles** (`compactlogix-plc.yaml`, `eip-mytest.yaml`): match the tags of `ethernetip-sim` for the dev stack and the smoke test.

Production does not use these files. The profiles that create devices in production live in `edgex-fleet-config` (copied from this catalog when useful, and free to diverge from it); PLC profiles, which belong to one device only, exist only there.

## Releasing images

The fleet pins exact image tags, and a published tag is never rebuilt: a gateway that already has a tag never pulls it again, so a rebuilt tag would silently run old code. From a clean, committed tree:

```bash
make release VERSION=1.1.0
```

This builds and pushes `device-ethernetip`, `device-ascii-stream`, `edgex-config-sync` and `app-timescale-export` with that version to `REGISTRY` (default `registry.local/edgex`) and creates the git tag `v1.1.0`. Then push the tag and bump the tags in `edgex-fleet-config/compose.yaml`.
