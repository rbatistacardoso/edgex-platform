# app-timescale-export

EdgeX v4 application service that writes every reading published on the message bus to PostgreSQL/TimescaleDB. EdgeX has no upstream SQL exporter, so this is a small custom service built on `app-functions-sdk-go/v4` and `pgx/v5`.

The table layout lives in configuration, not in code: `InsertSQL` is any statement with `$1..$N` placeholders, and `Columns` lists, in order, the reading fields that fill them. One statement runs per reading; all readings of one event go in one transaction.

## Configuration (`TimescaleExport` section)

| Key | Meaning |
|---|---|
| `Host`, `Port`, `Database` | Database address |
| `SSLMode` | libpq `sslmode` (`disable`, `require`, `verify-full`, ...). Default `require` (encrypts transport without verifying server certificates; for production over untrusted networks, use `verify-full` and mount the CA certificate) |
| `SecretName` | Secret holding `username` and `password` (`Writable.InsecureSecrets.<name>` when the secret store is off) |
| `ConnectTimeout` | Connection and write timeout, e.g. `5s` |
| `InsertSQL` | Statement run per reading, with `$1..$N` |
| `Columns` | Comma-separated fields for `$1..$N`. The service refuses to start if a name is unknown or the count differs from the highest placeholder |
| `DeviceNames`, `ResourceNames` | Optional comma-separated filters; empty = everything |

Fields: `time` (reading origin, UTC), `plant`, `area`, `ipc` (from the `SITE_*` environment variables), `device`, `profile`, `source`, `resource`, `value_type`, `value_text` (raw value; JSON for object readings), `value_number` (NULL unless numeric), `value_bool` (NULL unless Bool), `units`, `event_id`, `reading_id`, `tags` (JSON or NULL). Binary readings are skipped.

`schema.sql` is an example table matching the default configuration in `cmd/res/configuration.yaml`.

## Failures and store-and-forward

The service connects on the first write, so it starts and keeps running while the database is down. When a write fails with a transient/connection error it hands the event to the SDK store-and-forward (`Writable.StoreAndForward`): the event is saved in the EdgeX database and retried every `RetryInterval`, at most `MaxRetryCount` times (`0` = forever). Permanent PostgreSQL data/schema errors (`22xxx`, `23xxx`, `42601`, `42703`, `42804`, `42883`) are logged and not retried so they cannot block the queue. With store-and-forward disabled, a failed write is lost.

## Build and test

```bash
go test ./...
docker build -t app-timescale-export:dev .
```

The `Dockerfile` stamps the SDK version (read from `go.mod`) and the app version (`--build-arg VERSION`, set by `make release`). Without the SDK version the store-and-forward table manager sees its own `4.0.0-dev` schema as newer than `0.0.0` and refuses to start, so nothing is exported.

In the fleet, `edgex-fleet-config/app-timescale-export.yaml` is mounted over `/res/configuration.yaml`.
