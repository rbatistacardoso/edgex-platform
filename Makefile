.PHONY: test up up-remote down smoke logs

COMPOSE := docker compose -f compose.dev.yaml
# Every profile the compose file defines, so `down` also removes optional services.
ALL_PROFILES := --profile local-broker

test:
	cd device-services/device-ethernetip && go test -v ./...
	cd device-services/device-ascii-stream && go test -race -v ./...
	cd config-sync && go test -v ./...
	cd simulators/modbus-sim && go test -v ./...

# Full stack, exporting to the local stand-in broker (external-mqtt-broker on localhost:1883).
up:
	$(COMPOSE) --profile local-broker up -d --build

# Stack without the local broker, exporting to a real broker. The address is
# resolved from inside the container, so localhost will not work.
#   make up-remote MQTT_EXPORT_BROKER=tcp://broker.example.com:1883
up-remote:
	@test -n "$(MQTT_EXPORT_BROKER)" || { echo "ERROR: set MQTT_EXPORT_BROKER, e.g. make up-remote MQTT_EXPORT_BROKER=tcp://host:1883" >&2; exit 1; }
	MQTT_EXPORT_BROKER=$(MQTT_EXPORT_BROKER) $(COMPOSE) up -d --build

down:
	$(COMPOSE) $(ALL_PROFILES) down -v

smoke:
	./scripts/smoke_test.sh

logs:
	$(COMPOSE) logs -f edgex-config-sync device-modbus device-ethernetip device-ascii-stream app-mqtt-export
