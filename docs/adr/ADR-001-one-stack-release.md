# ADR-001: One stack release: single production topology, one version

- **Status:** Accepted
- **Date:** 2026-12-05

## Context

The production compose lived in the fleet repository and a hand-maintained `compose.dev.yaml`
lived here, so the smoke test exercised a topology that was not production's. Image versions were
pinned apart from the compose file that runs them (see fleet ADR-003).

## Decision

- `stack/compose.yaml` is the **only** production topology. Per-gateway values enter through
  `.env` only (interface: `stack/gateway.env.example`); required variables use `${VAR:?}` so a
  missing value fails fast. Service config files are static (`stack/config/`); per-gateway values
  are EdgeX environment overrides.
- Each driver is a compose profile named after its EdgeX `serviceName`, with
  `container_name: edgex-<name>`, listed in `stack/manifest.yaml`.
- Development = production + a layer: `docker compose -f stack/compose.yaml -f dev/compose.override.yaml`
  adds `build:`, simulators and a fake plant broker. `make smoke` therefore tests the production topology.
- **One version for everything** in `stack/manifest.yaml`: tag `vX.Y.Z` builds every custom image
  as `X.Y.Z` (`make push`) and the bundle (`make bundle`), which the fleet imports into `stacks/X.Y.Z/`.

## Consequences

- "Lab X runs 2.0.0" fully describes what runs there.
- Upgrading recreates custom containers even if their code did not change (seconds of acquisition
  gap). If that matters, move to per-image tags; the manifest would then list them.
- 2.0.0 is the first release in this layout. It is not compatible with the 1.0.0 deployment layout
  (profiles out of the image, new `.env` interface), hence the major bump.
