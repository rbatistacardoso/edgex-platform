# edgex-platform

This repository contains the software that runs on an industrial gateway, the computer that connects
to equipment on the plant network. The gateway uses EdgeX Foundry to read measurements and send
commands to that equipment. It can publish readings over MQTT so other applications can use them.

For example, suppose you want to read the pressure on channel 1 of an MKS 937A vacuum gauge
controller. EdgeX calls that reading `Channel1Pressure`, but the instrument expects the text
command `P1`. The [device profile for the MKS 937A](dev/profiles/mks-937a.yaml) connects those
two names and describes how to interpret the reply. A driver (called a *device service* in EdgeX)
uses the profile to send the command over TCP and return the reading. The same driver can talk to
another ASCII instrument if you give it a profile with the commands that instrument understands.

## What runs on a gateway?

Every gateway uses the same [Docker Compose definition](stack/compose.yaml). The platform ships
three drivers (enabled by default) plus MQTT export and optional TimescaleDB export and eKuiper
rules (`COMPOSE_PROFILES`). Modbus TCP is available for devices such as power meters. The
[EtherNet/IP driver](device-services/device-ethernetip/) reads and writes tags on Allen-Bradley
CompactLogix controllers using CIP through the `gologix` library. The
[ASCII driver](device-services/device-ascii-stream/) exchanges text commands and replies as in the
pressure example above.

A separate repository, `edgex-fleet-config`, specifies which devices are connected to each gateway,
where to reach them and which profiles to use. It also deploys the platform. The
[configuration tool](config-sync/) has two commands. Use `validate` to check profiles and device
definitions without connecting to a gateway. On the gateway, `sync` checks the configuration,
loads the profiles its devices need into EdgeX and updates the fleet-managed device list.

The [stack directory](stack/) holds the shared service settings and an
[example environment file](stack/gateway.env.example) showing which values can be set per gateway.
For a walkthrough in Portuguese, start with the [wiki](docs/README.md). The
[development profiles](dev/profiles/) include examples for the MKS 937A and 937B, R&S SML01 and
Keysight 33521A. For storing readings in a database, see the
[TimescaleDB exporter](app-services/app-timescale-export/README.md).

## Run the platform locally

You can try the gateway without connecting physical equipment. The [development setup](dev/)
builds the services from source and adds [simulated devices](simulators/) and a local MQTT broker
to the production Compose configuration. Run these commands from the repository root.

```bash
make test
make up
make smoke
```

`make test` runs the unit tests. Once `make up` has started the local services, `make smoke`
checks that the gateway loads its device configuration, reads and writes through all three
drivers and publishes data over MQTT.

To send readings to your own MQTT broker, replace `make up` with the following command and
substitute your broker's address.

```bash
make up-remote MQTT_EXPORT_BROKER=tcp://broker.example.com:1883
```

When you finish, run `make down` to stop the development environment and remove its Compose volumes.

## Release a version for the fleet

One version identifies the Compose configuration, service settings and images that belong
together. The [release manifest](stack/manifest.yaml) records that version and the drivers it
includes.

1. Update `version` in the manifest, run `make test`, and commit the change.
2. Run `make release`. It builds and pushes the custom images (`device-ethernetip`,
   `device-ascii-stream`, `edgex-config-sync`, and `app-timescale-export`) under that tag to this
   project's GitLab registry (`make registry` prints the path) and creates the local Git tag `vX.Y.Z`.
3. Push the tag (`git push origin vX.Y.Z`). In `edgex-fleet-config`, set `STACK_VERSION` in
   `fleet.env` to the new version and copy `compose.yaml`, `app-mqtt-export.yaml`,
   `app-timescale-export.yaml` and `rules.json` from `stack/` if they changed. Commit them together
   and deploy to one gateway first before rolling out to the rest.

## Add a driver

Add the service to [stack/compose.yaml](stack/compose.yaml) with `container_name` set to
`edgex-<serviceName>`, include its EdgeX service name in `ALLOWED_SERVICES` (on `edgex-config-sync`)
and in the [release manifest](stack/manifest.yaml).

Add checks for the attributes your driver expects to [validate.go](config-sync/validate.go)
and include a test in the same change. This lets the fleet catch a misconfigured profile before
deployment. [ADR-002](docs/adr/ADR-002-config-sync-owns-the-contract.md) explains what the
configuration tool checks. Other design decisions are in the [architecture records](docs/adr/README.md).
