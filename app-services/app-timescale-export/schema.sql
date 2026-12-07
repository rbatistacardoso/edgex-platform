-- Example table matching the default InsertSQL/Columns in cmd/res/configuration.yaml.
-- The real database layout is still to be defined: change this file, InsertSQL and Columns together.
CREATE EXTENSION IF NOT EXISTS timescaledb;

CREATE TABLE IF NOT EXISTS edgex_readings (
    time         TIMESTAMPTZ      NOT NULL,
    plant        TEXT             NOT NULL,
    area         TEXT             NOT NULL,
    ipc          TEXT             NOT NULL,
    device       TEXT             NOT NULL,
    profile      TEXT,
    resource     TEXT             NOT NULL,
    value_type   TEXT,
    value_number DOUBLE PRECISION,
    value_bool   BOOLEAN,
    value_text   TEXT,
    units        TEXT
);

SELECT create_hypertable('edgex_readings', 'time', if_not_exists => TRUE);
CREATE INDEX IF NOT EXISTS edgex_readings_device_resource_time
    ON edgex_readings (device, resource, time DESC);
