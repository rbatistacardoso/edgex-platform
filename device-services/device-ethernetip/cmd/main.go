package main

import (
	"github.com/edgex-fleet/edgex-platform/device-services/device-ethernetip/internal/driver"
	"github.com/edgexfoundry/device-sdk-go/v4/pkg/startup"
)

const serviceName = "device-ethernetip"

// version is stamped at build time via -ldflags "-X main.version=...".
var version = "0.0.0-dev"

func main() {
	d := driver.NewDriver()
	startup.Bootstrap(serviceName, version, d)
}
