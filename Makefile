.PHONY: test up down smoke logs images push bundle version release up-remote lab lab-sim

# Dev = the production stack + a dev layer (builds, simulators, fake external broker).
COMPOSE  = docker compose -f stack/compose.yaml -f dev/compose.override.yaml --env-file dev/dev.env
VERSION  = $(shell sed -n 's/^version: *"\(.*\)"/\1/p' stack/manifest.yaml)
REGISTRY = $(shell sed -n 's/^registry: *"\(.*\)"/\1/p' stack/manifest.yaml)
CUSTOM_IMAGES = device-ethernetip:device-services/device-ethernetip \
                device-ascii-stream:device-services/device-ascii-stream \
                edgex-config-sync:config-sync app-timescale-export:app-services/app-timescale-export

test:
	cd device-services/device-ethernetip && go test -v ./...
	cd device-services/device-ascii-stream && go test -race -v ./...
	cd config-sync && go test -v ./...
	cd app-services/app-timescale-export && go test -v ./...
	cd simulators/ascii-sim && go test -v ./...
	cd simulators/modbus-sim && go test -v ./...

up:
	$(COMPOSE) --profile local-broker --profile sync up -d --build

up-remote:
	@test -n "$(MQTT_EXPORT_BROKER)" || { echo "Set MQTT_EXPORT_BROKER"; exit 1; }
	MQTT_BROKER_ADDRESS="$(MQTT_EXPORT_BROKER)" $(COMPOSE) --profile sync up -d --build

down:
	$(COMPOSE) --profile local-broker --profile sync --profile timescale --profile rules down -v

smoke:
	./scripts/smoke_test.sh

logs:
	$(COMPOSE) logs -f edgex-config-sync device-modbus device-ethernetip device-ascii-stream app-mqtt-export

version:
	@echo $(VERSION)

# ---- profile-lab: AI agents that write an ASCII profile while watching the wire ----
# Defaults target the TC-200 simulator (make lab-sim). For real hardware set LAB_FLAGS=
# (probing and writes off) or allow only read-only commands.

LAB_INSTRUMENT ?= 127.0.0.1:9101
LAB_PROFILE    ?= .profile-lab/tc200.yaml
LAB_MANUAL     ?= device-services/device-ascii-stream/profile-lab/examples/tc200-manual.md
LAB_FLAGS      ?= --probe-allow '\?$$'
LAB_EXTRA      ?=

lab:
	cd device-services/device-ascii-stream && go build -o ../../bin/profile-lab ./profile-lab
	bin/profile-lab run --instrument $(LAB_INSTRUMENT) --profile $(LAB_PROFILE) $(if $(LAB_MANUAL),--manual $(LAB_MANUAL)) $(LAB_FLAGS) $(LAB_EXTRA)

lab-sim:
	cd simulators/ascii-sim && ASCII_PERSONA=tc200 ASCII_ADDR=127.0.0.1:9101 go run .

# ---- release: one version for every custom image + the stack bundle ----

images:
	@for pair in $(CUSTOM_IMAGES); do \
		name=$${pair%%:*}; ctx=$${pair#*:}; \
		echo "==> $(REGISTRY)/$$name:$(VERSION)"; \
		docker build --build-arg VERSION=$(VERSION) -t $(REGISTRY)/$$name:$(VERSION) $$ctx || exit 1; \
	done

push: images
	@for pair in $(CUSTOM_IMAGES); do docker push $(REGISTRY)/$${pair%%:*}:$(VERSION) || exit 1; done

bundle:
	mkdir -p dist
	tar -czf dist/edge-stack-$(VERSION).tar.gz -C stack .
	@echo "dist/edge-stack-$(VERSION).tar.gz"

release:
	@test -z "$$(git status --porcelain)"
	@test -n "$(VERSION)" && ! git rev-parse -q --verify "refs/tags/v$(VERSION)" >/dev/null
	$(MAKE) push bundle
	git tag -a v$(VERSION) -m "Release $(VERSION)"
