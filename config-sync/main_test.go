package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunSyncCreateUpdateDeleteAnd207Errors(t *testing.T) {
	tmp := t.TempDir()
	profilesDir := filepath.Join(tmp, "profiles")
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(profilesDir, "modbus", "p1.yaml"), modbusProfileYAML("Profile1"))
	writeFile(t, filepath.Join(profilesDir, "ethernetip", "p2.yaml"), eipProfileYAML("Profile2"))
	// Not referenced by any device: must never be uploaded.
	writeFile(t, filepath.Join(profilesDir, "modbus", "unused.yaml"), modbusProfileYAML("Unused-Profile"))

	devicesYAML := `
deviceList:
  - name: "Existing-Dev"
    serviceName: "device-modbus"
    profileName: "Profile1"
    labels: ["modbus"]
    protocols:
      modbus-tcp:
        Address: "sim"
        Port: "5020"
  - name: "New-Dev"
    serviceName: "device-ethernetip"
    profileName: "Profile2"
    labels: ["eip"]
    protocols:
      ethernetip:
        Host: "plc"
`
	devicesFile := filepath.Join(tmp, "devices.yaml")
	if err := os.WriteFile(devicesFile, []byte(devicesYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var putProfiles, deletedStale, createdNew, updatedExisting bool
	var force207Error bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/ping":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v3/deviceprofile/uploadfile" && r.Method == http.MethodPost:
			if err := r.ParseMultipartForm(1 << 20); err == nil {
				if fh := r.MultipartForm.File["file"]; len(fh) == 1 && fh[0].Filename == "unused.yaml" {
					t.Fatalf("unreferenced profile must not be uploaded")
				}
			}
			// Simulate one profile existing (409 -> PUT) and one new (201)
			if !putProfiles {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case r.URL.Path == "/api/v3/deviceprofile/uploadfile" && r.Method == http.MethodPut:
			putProfiles = true
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/api/v3/deviceservice/name/"):
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v3/device/all":
			if r.URL.Query().Get("labels") != managedLabel {
				t.Fatalf("expected labels=%s, got %q", managedLabel, r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"devices": []map[string]string{
					{"name": "Existing-Dev"},
					{"name": "Stale-Dev"},
				},
			})
		case r.URL.Path == "/api/v3/device/name/New-Dev" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/api/v3/device" && r.Method == http.MethodPost:
			createdNew = true
			w.WriteHeader(http.StatusMultiStatus)
			if force207Error {
				_ = json.NewEncoder(w).Encode([]baseResponse{{StatusCode: 400, Message: "bad device"}})
				return
			}
			_ = json.NewEncoder(w).Encode([]baseResponse{{StatusCode: 201, Message: "ok"}})
		case r.URL.Path == "/api/v3/device" && r.Method == http.MethodPatch:
			updatedExisting = true
			w.WriteHeader(http.StatusMultiStatus)
			_ = json.NewEncoder(w).Encode([]baseResponse{{StatusCode: 200, Message: "ok"}})
		case r.URL.Path == "/api/v3/device/name/Stale-Dev" && r.Method == http.MethodDelete:
			deletedStale = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	cfg := Config{
		CoreMetadataURL: srv.URL,
		ProfilesDir:     profilesDir,
		DevicesFile:     devicesFile,
		WaitTimeout:     5 * time.Second,
	}
	if err := runSync(context.Background(), srv.Client(), cfg, ValidateOptions{}); err != nil {
		t.Fatalf("runSync failed: %v", err)
	}
	if !putProfiles || !createdNew || !updatedExisting || !deletedStale {
		t.Fatalf("missing expected operations: put=%v create=%v update=%v delete=%v", putProfiles, createdNew, updatedExisting, deletedStale)
	}

	// Verify 207 item-level error causes non-zero error
	force207Error = true
	if err := runSync(context.Background(), srv.Client(), cfg, ValidateOptions{}); err == nil {
		t.Fatal("expected error when 207 batch contains statusCode 400")
	}

	// Verify unknown YAML field (e.g. typo 'devices:' instead of 'deviceList:') is rejected
	badFile := filepath.Join(tmp, "bad-devices.yaml")
	if err := os.WriteFile(badFile, []byte("devices:\n  - name: X\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDevicesFile(badFile); err == nil {
		t.Fatal("expected error for unknown YAML key 'devices'")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func modbusProfileYAML(name string) string {
	return `name: "` + name + `"
deviceResources:
  - name: "Voltage"
    attributes: { primaryTable: "INPUT_REGISTERS", startingAddress: 0 }
    properties: { valueType: "Uint16", readWrite: "R" }
deviceCommands:
  - name: "Telemetry"
    readWrite: "R"
    resourceOperations:
      - deviceResource: "Voltage"
`
}

func eipProfileYAML(name string) string {
	return `name: "` + name + `"
deviceResources:
  - name: "Speed"
    attributes: { tagName: "Motor_Speed" }
    properties: { valueType: "Float32", readWrite: "R" }
`
}

func mustValidate(t *testing.T, profiles map[string]string, devicesYAML string, opts ValidateOptions) error {
	t.Helper()
	tmp := t.TempDir()
	for rel, body := range profiles {
		writeFile(t, filepath.Join(tmp, "profiles", rel), body)
	}
	writeFile(t, filepath.Join(tmp, "devices.yaml"), devicesYAML)
	_, _, err := loadAndValidate(Config{ProfilesDir: filepath.Join(tmp, "profiles"), DevicesFile: filepath.Join(tmp, "devices.yaml")}, opts)
	return err
}

func TestValidateAcceptsGoodConfig(t *testing.T) {
	devices := `
deviceList:
  - name: "Meter-01"
    serviceName: "device-modbus"
    profileName: "PM"
    protocols:
      modbus-tcp: { Address: "10.10.0.10", Port: "502", UnitID: "1" }
    autoEvents:
      - { interval: "5s", onChange: false, sourceName: "Telemetry" }
`
	opts := ValidateOptions{
		AllowedServices: []string{"device-modbus"},
		OTNetworks:      []netip.Prefix{netip.MustParsePrefix("10.10.0.0/24")},
	}
	if err := mustValidate(t, map[string]string{"modbus/pm.yaml": modbusProfileYAML("PM")}, devices, opts); err != nil {
		t.Fatalf("expected valid config, got: %v", err)
	}
}

func TestValidateRejectsBadConfig(t *testing.T) {
	asciiBad := `name: "ASCII"
deviceResources:
  - name: "Temp"
    attributes: { readCommand: "T?", readRegex: "^T=(" }
    properties: { valueType: "Float32", readWrite: "R" }
  - name: "SP"
    attributes: { readCommand: "SP?", readRegex: "^SP=(.*)$", writeTemplate: "SET:SP" }
    properties: { valueType: "Float32", readWrite: "RW" }
`
	modbusBad := `name: "PM"
deviceResources:
  - name: "Voltage"
    attributes: { primaryTable: "INPUTS", startingAddress: "abc" }
    properties: { valueType: "Uint16", readWrite: "R" }
deviceCommands:
  - name: "Telemetry"
    readWrite: "R"
    resourceOperations:
      - deviceResource: "Missing"
`
	devices := `
deviceList:
  - name: "Meter-01"
    serviceName: "device-modbus"
    profileName: "PM"
    protocols:
      modbus-tcp: { Address: "192.168.99.5", Port: "502" }
    autoEvents:
      - { interval: "soon", onChange: false, sourceName: "Nope" }
  - name: "Meter-01"
    serviceName: "device-ascii-stream"
    profileName: "ASCII"
    protocols:
      ascii-tcp: { Host: "10.10.0.30", Port: "9001" }
  - name: "PLC-01"
    serviceName: "device-ethernetip"
    profileName: "Not-In-Catalog"
    protocols:
      ethernetip: { Host: "10.10.0.20" }
`
	opts := ValidateOptions{
		AllowedServices: []string{"device-modbus", "device-ascii-stream"},
		OTNetworks:      []netip.Prefix{netip.MustParsePrefix("10.10.0.0/24")},
	}
	err := mustValidate(t, map[string]string{"pm.yaml": modbusBad, "sub/ascii.yaml": asciiBad}, devices, opts)
	if err == nil {
		t.Fatal("expected validation errors")
	}
	for _, want := range []string{
		`references unknown deviceResource "Missing"`,
		`primaryTable "INPUTS"`,
		`startingAddress "abc"`,
		`interval "soon"`,
		`sourceName "Nope"`,
		`outside the gateway's OT networks`,
		`"Meter-01": duplicate name`,
		`readRegex does not compile`,
		`writeTemplate has no {value}`,
		`serviceName "device-ethernetip" is not shipped`,
		`profile "Not-In-Catalog" not found`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing problem %q in:\n%v", want, err)
		}
	}
}

func TestCatalogRejectsDuplicateProfileNames(t *testing.T) {
	devices := "deviceList:\n  - name: A\n    serviceName: device-modbus\n    profileName: PM\n    protocols: {modbus-tcp: {Address: x}}\n"
	err := mustValidate(t, map[string]string{"a/pm.yaml": modbusProfileYAML("PM"), "b/pm.yaml": modbusProfileYAML("PM")}, devices, ValidateOptions{})
	if err == nil || !strings.Contains(err.Error(), "defined twice") {
		t.Fatalf("expected duplicate profile error, got %v", err)
	}
}

func TestSyncDoesNotTouchEdgeXWhenInvalid(t *testing.T) {
	tmp := t.TempDir()
	writeFile(t, filepath.Join(tmp, "profiles", "pm.yaml"), modbusProfileYAML("PM"))
	writeFile(t, filepath.Join(tmp, "devices.yaml"), "deviceList:\n  - name: A\n    serviceName: device-modbus\n    profileName: Missing\n    protocols: {modbus-tcp: {Address: x}}\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("no request expected, got %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	cfg := Config{CoreMetadataURL: srv.URL, ProfilesDir: filepath.Join(tmp, "profiles"), DevicesFile: filepath.Join(tmp, "devices.yaml"), WaitTimeout: time.Second}
	if err := runSync(context.Background(), srv.Client(), cfg, ValidateOptions{}); err == nil {
		t.Fatal("expected validation error")
	}
}
