package main

import (
	"github.com/edgex-fleet/edgex-platform/device-services/device-ascii-stream/internal/driver"
	"github.com/edgexfoundry/device-sdk-go/v4/pkg/startup"
)

const (
	serviceName = "device-ascii-stream"
	version     = "1.0.0"
)

func main() {
	d := driver.NewDriver()
	startup.Bootstrap(serviceName, version, d)
}
