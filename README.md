# edgex-platform

The EdgeX edge stack: custom device services, the `edgex-config-sync` reconciler, and the single
production topology every gateway runs. Released as one version (`stack/manifest.yaml`) and
deployed by `edgex-fleet-config`. Decisions: [docs/adr/](docs/adr/README.md).

## Contents

- `stack/`: **the production stack**. `compose.yaml`, static service `config/`, `manifest.yaml`
  (version, drivers shipped), `gateway.env.example` (the per-gateway interface).
- `device-services/device-ethernetip/`: Allen-Bradley CompactLogix via EtherNet/IP CIP (`gologix`).
- `device-services/device-ascii-stream/`: generic ASCII TCP request/response driver, configured by regexes in profiles.
- `config-sync/`: one-shot reconciler (`sync`) and offline checker (`validate`) for profiles and devices.
  No profiles inside: they come from the fleet repository.
- `dev/`: development layer over `stack/` (builds, simulators, fake plant broker) and test fixtures.
- `simulators/`: Modbus TCP, EtherNet/IP and ASCII simulators.

- [TimescaleDB exporter](app-services/app-timescale-export/README.md)
- [Wiki em português](docs/README.md) e [catálogo de perfis](dev/profiles/), incluindo MKS 937A e 937B, R&S SML01 e Keysight 33521A.

## Develop

```bash
make test     # unit tests
make up       # stack/compose.yaml + dev/compose.override.yaml, built from source
make up-remote MQTT_EXPORT_BROKER=tcp://broker.example.com:1883  # alternative to make up
make smoke    # end-to-end: sync, read/write on 3 drivers, MQTT export
make down
```

## Release

1. Bump `version` in `stack/manifest.yaml` (SemVer of the stack interface and behaviour), merge, tag `vX.Y.Z`.
2. `make push` builds and pushes every custom image as `X.Y.Z`; `make bundle` writes `dist/edge-stack-X.Y.Z.tar.gz`.
3. In `edgex-fleet-config`: `python3 tools/import_stack.py <bundle>` and set `stack_version` in `fleet.yml`.

Adding a driver: new compose service with `profiles: [<serviceName>]` and
`container_name: edgex-<serviceName>`, listed in `manifest.yaml`, with its attribute checks in
`config-sync/validate.go` (see ADR-002).
