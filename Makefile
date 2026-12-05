.PHONY: test up down smoke logs images push bundle version

# Dev = the production stack + a dev layer (builds, simulators, fake external broker).
COMPOSE  = docker compose -f stack/compose.yaml -f dev/compose.override.yaml --env-file dev/dev.env
VERSION  = $(shell sed -n 's/^version: *"\(.*\)"/\1/p' stack/manifest.yaml)
REGISTRY = $(shell sed -n 's/^registry: *"\(.*\)"/\1/p' stack/manifest.yaml)
CUSTOM_IMAGES = device-ethernetip:device-services/device-ethernetip \
                device-ascii-stream:device-services/device-ascii-stream \
                edgex-config-sync:config-sync

test:
	cd device-services/device-ethernetip && go test -v ./...
	cd device-services/device-ascii-stream && go test -race -v ./...
	cd config-sync && go test -v ./...
	cd simulators/modbus-sim && go test -v ./...

up:
	$(COMPOSE) up -d --build

down:
	$(COMPOSE) down -v

smoke:
	./scripts/smoke_test.sh

logs:
	$(COMPOSE) logs -f edgex-config-sync device-modbus device-ethernetip device-ascii-stream app-mqtt-export

version:
	@echo $(VERSION)

# ---- release: one version for every custom image + the stack bundle ----

images:
	@for pair in $(CUSTOM_IMAGES); do \
		name=$${pair%%:*}; ctx=$${pair#*:}; \
		echo "==> $(REGISTRY)/$$name:$(VERSION)"; \
		docker build -t $(REGISTRY)/$$name:$(VERSION) $$ctx || exit 1; \
	done

push: images
	@for pair in $(CUSTOM_IMAGES); do docker push $(REGISTRY)/$${pair%%:*}:$(VERSION) || exit 1; done

bundle:
	mkdir -p dist
	tar -czf dist/edge-stack-$(VERSION).tar.gz -C stack .
	@echo "dist/edge-stack-$(VERSION).tar.gz"
