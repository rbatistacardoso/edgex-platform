.PHONY: test up down smoke logs

test:
	cd device-services/device-ethernetip && go test -v ./...
	cd device-services/device-ascii-stream && go test -race -v ./...
	cd config-sync && go test -v ./...
	cd simulators/modbus-sim && go test -v ./...

up:
	docker compose -f compose.dev.yaml up -d --build

down:
	docker compose -f compose.dev.yaml down -v

smoke:
	./scripts/smoke_test.sh

logs:
	docker compose -f compose.dev.yaml logs -f edgex-config-sync edgex-device-modbus edgex-device-ethernetip edgex-device-ascii-stream edgex-app-mqtt-export
