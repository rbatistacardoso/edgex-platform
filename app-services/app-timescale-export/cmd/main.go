// app-timescale-export: EdgeX v4 application service that writes readings to PostgreSQL/TimescaleDB.
package main

import (
	"os"

	"github.com/edgex-fleet/edgex-platform/app-services/app-timescale-export/internal/export"
	"github.com/edgexfoundry/app-functions-sdk-go/v4/pkg"
	"github.com/edgexfoundry/app-functions-sdk-go/v4/pkg/interfaces"
	"github.com/edgexfoundry/app-functions-sdk-go/v4/pkg/transforms"
)

const serviceKey = "app-timescale-export"

func main() {
	os.Exit(run())
}

func run() int {
	service, ok := pkg.NewAppService(serviceKey)
	if !ok {
		return 1
	}
	lc := service.LoggingClient()

	cfg := &export.ServiceConfig{}
	if err := service.LoadCustomConfig(cfg, "TimescaleExport"); err != nil {
		lc.Errorf("loading TimescaleExport configuration: %v", err)
		return 1
	}
	tc := cfg.TimescaleExport

	// Gateway identity comes from the same site.env as the MQTT topic (set by compose).
	site := export.Site{Plant: os.Getenv("SITE_PLANT"), Area: os.Getenv("SITE_AREA"), IPC: os.Getenv("SITE_IPC")}
	creds := func() (string, string, error) {
		s, err := service.SecretProvider().GetSecret(tc.SecretName, "username", "password")
		if err != nil {
			return "", "", err
		}
		return s["username"], s["password"], nil
	}

	exporter, err := export.New(tc, site, creds)
	if err != nil {
		lc.Errorf("invalid TimescaleExport configuration: %v", err)
		return 1
	}
	defer exporter.Close()

	// Optional filters first; empty lists mean "everything".
	var pipeline []interfaces.AppFunction
	if names := export.SplitList(tc.DeviceNames); len(names) > 0 {
		pipeline = append(pipeline, transforms.NewFilterFor(names).FilterByDeviceName)
	}
	if names := export.SplitList(tc.ResourceNames); len(names) > 0 {
		pipeline = append(pipeline, transforms.NewFilterFor(names).FilterByResourceName)
	}
	pipeline = append(pipeline, exporter.Export)

	if err := service.SetDefaultFunctionsPipeline(pipeline...); err != nil {
		lc.Errorf("setting the pipeline: %v", err)
		return 1
	}
	lc.Infof("exporting to %s:%s/%s with columns %s", tc.Host, tc.Port, tc.Database, tc.Columns)

	if err := service.Run(); err != nil {
		lc.Errorf("Run returned error: %v", err)
		return 1
	}
	return 0
}
