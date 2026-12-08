# Why the gateway works this way

These architecture decision records explain choices that affect every gateway. Both decisions were accepted on 5 December 2026.

- [ADR-001](ADR-001-one-stack-release.md) explains why a release includes the Compose file, settings and images together, and how development exercises the same setup.
- [ADR-002](ADR-002-config-sync-owns-the-contract.md) explains who supplies equipment profiles and where to check that a driver can use them.

For rollout procedures and plant operations, see `README.md` and `docs/DEPLOY.md` in `edgex-fleet-config`. For the operating guides in Portuguese, return to the [platform wiki](../README.md).
