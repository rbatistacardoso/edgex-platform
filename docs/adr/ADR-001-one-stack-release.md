# ADR-001 — Release the gateway software and its configuration together

Accepted on 5 December 2026.

## Why change the release?

The fleet repository used to maintain its own production Compose file separately from the local development file here. A passing smoke test could therefore tell us that the drivers worked together locally while a gateway still started a different combination of services. Tracking image versions separately from the Compose file also made it harder to keep both repositories compatible.

## What a release contains

The [production Compose file](../../stack/compose.yaml) defines the services available to every gateway: the EdgeX core services, the three drivers (`device-modbus`, `device-ethernetip`, `device-ascii-stream`), the one-shot `edgex-config-sync` job (`profiles: ["sync"]`), the MQTT exporter, and the optional TimescaleDB exporter (`profiles: ["timescale"]`) and eKuiper rules engine (`profiles: ["rules"]`). The [release manifest](../../stack/manifest.yaml) records the shared version, shipped drivers, and optional profiles.

Each gateway supplies values through `.env` (formed in `edgex-fleet-config` from `fleet.env` + `sites/<plant>/<area>/<ipc>/site.env`), as shown in the [example environment file](../../stack/gateway.env.example). Required variables (`REGISTRY`, `STACK_VERSION`, `SITE_PLANT`, `SITE_AREA`, `SITE_IPC`) use Compose `${VAR:?}` syntax so a missing value stops startup with an error. Default exporter and rules files travel alongside `compose.yaml` in [stack/](../../stack/).

For development, a [Compose override](../../dev/compose.override.yaml) adds local builds, simulated instruments and a broker that stands in for the plant. This lets the smoke test exercise the same production Compose topology.

The version in the manifest identifies both the custom images published by `make push` and the archive produced by `make bundle`. Running `make release` builds and publishes all custom images, creates `dist/edge-stack-X.Y.Z.tar.gz`, and tags `vX.Y.Z`. In `edgex-fleet-config`, operators run `make import-stack VERSION=X.Y.Z` and commit the imported Compose file, image version and checksum record together. See the [publication guide](../VERSOES.md) for the procedure.

## What this means for operators

Given a gateway's `STACK_VERSION`, an operator can recover the matching Compose file, settings and software versions. Upgrading can recreate custom containers whose code stayed the same, briefly interrupting acquisition. If that interruption becomes significant, recording individual image tags in the manifest is an option to revisit.

[Architecture decisions](README.md)
