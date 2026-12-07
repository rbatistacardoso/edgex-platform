.PHONY: test up up-remote down smoke logs release

COMPOSE := docker compose -f compose.dev.yaml
# Registry the fleet pulls from (edgex-fleet-config/fleet.env).
REGISTRY ?= registry.local/edgex
# Every profile the compose file defines, so `down` also removes optional services.
ALL_PROFILES := --profile local-broker

test:
	cd device-services/device-ethernetip && go test -v ./...
	cd device-services/device-ascii-stream && go test -race -v ./...
	cd config-sync && go test -v ./...
	cd app-services/app-timescale-export && go test -v ./...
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

# Publish the fleet images under one new version, from a clean, committed tree.
# A published tag is never rebuilt: gateways only pull tags they do not have yet.
#   make release VERSION=1.1.0
release:
	@test -n "$(VERSION)" || { echo "ERROR: set VERSION, e.g. make release VERSION=1.1.0" >&2; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "ERROR: commit your changes first" >&2; exit 1; }
	@if git rev-parse -q --verify "refs/tags/v$(VERSION)" >/dev/null; then echo "ERROR: v$(VERSION) was already released" >&2; exit 1; fi
	docker build -t $(REGISTRY)/device-ethernetip:$(VERSION) device-services/device-ethernetip
	docker build -t $(REGISTRY)/device-ascii-stream:$(VERSION) device-services/device-ascii-stream
	docker build -t $(REGISTRY)/edgex-config-sync:$(VERSION) config-sync
	docker build --build-arg VERSION=$(VERSION) -t $(REGISTRY)/app-timescale-export:$(VERSION) app-services/app-timescale-export
	docker push $(REGISTRY)/device-ethernetip:$(VERSION)
	docker push $(REGISTRY)/device-ascii-stream:$(VERSION)
	docker push $(REGISTRY)/edgex-config-sync:$(VERSION)
	docker push $(REGISTRY)/app-timescale-export:$(VERSION)
	git tag -a v$(VERSION) -m "Release $(VERSION)"
	@echo "Released $(VERSION). Push the tag (git push origin v$(VERSION)) and bump the image tags in edgex-fleet-config/compose.yaml."
