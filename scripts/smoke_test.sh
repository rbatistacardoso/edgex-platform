#!/usr/bin/env bash
set -euo pipefail

export NO_PROXY="127.0.0.1,localhost"
export no_proxy="127.0.0.1,localhost"

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE_FILE="$ROOT_DIR/compose.dev.yaml"
METADATA_URL="http://127.0.0.1:59881"
COMMAND_URL="http://127.0.0.1:59882"
TOPIC_PREFIX="lab-dev/bench-01/gw-01"

echo "[1/5] Waiting for edgex-config-sync to finish with exit code 0..."
for i in $(seq 1 60); do
  STATUS="$(docker inspect -f '{{.State.Status}}' edgex-config-sync 2>/dev/null || echo "missing")"
  if [[ "$STATUS" == "exited" ]]; then
    CODE="$(docker inspect -f '{{.State.ExitCode}}' edgex-config-sync)"
    if [[ "$CODE" != "0" ]]; then
      echo "ERROR: edgex-config-sync exited with code ${CODE}" >&2
      docker logs edgex-config-sync >&2
      exit 1
    fi
    echo "  -> edgex-config-sync exited 0."
    break
  fi
  if [[ "$i" == "60" ]]; then
    echo "ERROR: Timed out waiting for edgex-config-sync (status=${STATUS})" >&2
    docker logs edgex-config-sync >&2 || true
    exit 1
  fi
  sleep 2
done

echo "[2/5] Verifying all 3 devices are registered in core-metadata..."
for dev in Sample-Power-Meter CompactLogix-PLC-01 ASCII-Instrument-01; do
  curl -fsS "${METADATA_URL}/api/v3/device/name/${dev}" >/dev/null
  echo "  -> Verified device: ${dev}"
done

echo "[3/5] Testing READ + WRITE commands for all 3 connectors via core-command..."
# 1. Modbus
curl -fsS "${COMMAND_URL}/api/v3/device/name/Sample-Power-Meter/ElectricalTelemetry" >/dev/null
curl -fsS -X PUT "${COMMAND_URL}/api/v3/device/name/Sample-Power-Meter/PowerSetpoint" \
  -H "Content-Type: application/json" -d '{"PowerLimitSetpoint":"4200"}' >/dev/null
RESP_MODBUS="$(curl -fsS "${COMMAND_URL}/api/v3/device/name/Sample-Power-Meter/PowerSetpoint")"
[[ "$RESP_MODBUS" == *"4200"* ]] || { echo "ERROR: Modbus setpoint mismatch: $RESP_MODBUS" >&2; exit 1; }
echo "  -> Modbus read/write OK (PowerLimitSetpoint=4200)"

# 2. EtherNet/IP
curl -fsS "${COMMAND_URL}/api/v3/device/name/CompactLogix-PLC-01/PlcTelemetry" >/dev/null
curl -fsS -X PUT "${COMMAND_URL}/api/v3/device/name/CompactLogix-PLC-01/SetSpeed" \
  -H "Content-Type: application/json" -d '{"SpeedSetpoint":"1750.5"}' >/dev/null
RESP_EIP="$(curl -fsS "${COMMAND_URL}/api/v3/device/name/CompactLogix-PLC-01/SetSpeed")"
python3 -c 'import sys,json; v=float(json.loads(sys.argv[1])["event"]["readings"][0]["value"]); assert abs(v-1750.5)<0.01, v' "$RESP_EIP"
echo "  -> EtherNet/IP read/write OK (SpeedSetpoint=1750.5)"

# 3. ASCII Stream
curl -fsS "${COMMAND_URL}/api/v3/device/name/ASCII-Instrument-01/InstrumentTelemetry" >/dev/null
curl -fsS -X PUT "${COMMAND_URL}/api/v3/device/name/ASCII-Instrument-01/SetSetpoint" \
  -H "Content-Type: application/json" -d '{"Setpoint":"42.5"}' >/dev/null
RESP_ASCII="$(curl -fsS "${COMMAND_URL}/api/v3/device/name/ASCII-Instrument-01/SetSetpoint")"
python3 -c 'import sys,json; v=float(json.loads(sys.argv[1])["event"]["readings"][0]["value"]); assert abs(v-42.5)<0.01, v' "$RESP_ASCII"
echo "  -> ASCII Stream read/write OK (Setpoint=42.5)"

echo "[4/5] Verifying live MQTT exports on external-mqtt-broker for all 3 connectors..."
if [[ "$(docker inspect -f '{{.State.Running}}' external-mqtt-broker 2>/dev/null)" != "true" ]]; then
  echo "  -> SKIPPED: local external-mqtt-broker is not running (stack started with 'make up-remote')."
  echo "     Check the exports on the remote broker under '${TOPIC_PREFIX}/#'."
else
TOPICS=(
  "${TOPIC_PREFIX}/Sample-Power-Meter-Profile/Sample-Power-Meter"
  "${TOPIC_PREFIX}/CompactLogix-PLC-Profile/CompactLogix-PLC-01"
  "${TOPIC_PREFIX}/ASCII-Instrument-Profile/ASCII-Instrument-01"
)
for topic in "${TOPICS[@]}"; do
  MSG="$(docker compose -f "$COMPOSE_FILE" exec -T external-mqtt-broker \
    mosquitto_sub -h localhost -t "$topic" -C 1 -W 15)"
  if [[ -z "$MSG" ]]; then
    echo "ERROR: No MQTT message received on topic '$topic' within 15s" >&2
    exit 1
  fi
  echo "  -> Received MQTT event on $topic"
done
fi

echo "[5/5] All 3 connectors (Modbus, EtherNet/IP, ASCII Stream) verified end-to-end! Smoke test PASSED."
