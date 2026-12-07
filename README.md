# edgex-platform

Software and reusable device profile catalog for the EdgeX Foundry v4 fleet.

## Contents

- `device-services/device-ethernetip/` — Custom EdgeX v4 device service for Allen-Bradley CompactLogix PLCs via EtherNet/IP CIP (`gologix`).
- `device-services/device-ascii-stream/` — Custom EdgeX v4 general ASCII TCP request/response device service driven declaratively by Go regular expressions in device profiles. See its [README](device-services/device-ascii-stream/README.md) for configuration and how reads, writes and reconnection work.
- `config-sync/` — One-shot idempotent `core-metadata` reconciler (`edgex-config-sync`) with all reusable device `profiles/` baked into the image.
- `simulators/` — Lightweight pure-Go simulators for Modbus TCP (`modbus-sim`), CompactLogix EtherNet/IP (`ethernetip-sim`), and ASCII TCP (`ascii-sim`).
- `compose.dev.yaml` — Local development stack combining official EdgeX v4 images with local service builds and simulators.
- `scripts/smoke_test.sh` — End-to-end read, write, and MQTT export verification for all three connectors.
- `docs/DIAGNOSTICO.md` — Troubleshooting guide (in Portuguese) for when device data stops arriving.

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
