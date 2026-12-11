package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
    autoEvents:
      - { interval: "1s", onChange: true, onChangeThreshold: 1.5, sourceName: "Voltage" }
  - name: "New-Dev"
    serviceName: "device-ethernetip"
    profileName: "Profile2"
    labels: ["eip"]
    protocols:
      ethernetip:
        Host: "plc"
    autoEvents:
      - { interval: "2s", onChange: true, onChangeThreshold: 0.25, sourceName: "Speed" }
`
	devicesFile := filepath.Join(tmp, "devices.yaml")
	if err := os.WriteFile(devicesFile, []byte(devicesYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var putProfiles, deletedStale, createdNew, updatedExisting bool
	var force207Error bool
	var srvURL string // set right after the server starts; used as the drivers' baseAddress

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/device" {
			var batch []struct {
				Device struct {
					AutoEvents []struct {
						Threshold float64 `json:"onChangeThreshold"`
					} `json:"autoEvents"`
				} `json:"device"`
			}
			want := 0.25 // POST for New-Dev
			if r.Method == http.MethodPatch {
				want = 1.5 // PATCH for Existing-Dev
			}
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil || len(batch) != 1 ||
				len(batch[0].Device.AutoEvents) != 1 || batch[0].Device.AutoEvents[0].Threshold != want {
				t.Errorf("%s expected autoEvent threshold %v, got %+v (decode error %v)", r.Method, want, batch, err)
			}
		}
		switch {
		case r.URL.Path == "/api/v3/ping":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v3/deviceprofile/uploadfile" && r.Method == http.MethodPost:
			if err := r.ParseMultipartForm(1 << 20); err == nil {
				if fh := r.MultipartForm.File["file"]; len(fh) == 1 && fh[0].Filename == "unused.yaml" {
					t.Errorf("unreferenced profile must not be uploaded")
					http.Error(w, "unreferenced profile", http.StatusInternalServerError)
					return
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
			// The driver "lives" on this same server, so its ping is the /api/v3/ping case above.
			_ = json.NewEncoder(w).Encode(map[string]any{"service": map[string]any{"baseAddress": srvURL, "modified": 1}})
		case r.URL.Path == "/api/v3/device/all":
			if r.URL.Query().Get("labels") != managedLabel {
				t.Errorf("expected labels=%s, got %q", managedLabel, r.URL.RawQuery)
				http.Error(w, "wrong labels query", http.StatusBadRequest)
				return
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
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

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

func TestAutoEventThresholdValidation(t *testing.T) {
	devices := `deviceList:
  - name: Meter
    serviceName: device-modbus
    profileName: PM
    protocols: {modbus-tcp: {Address: sim}}
    autoEvents:
      - {interval: 1s, onChange: true, sourceName: Voltage, onChangeThreshold: LIMIT}
`
	for _, limit := range []string{"0", "-0.5", ".nan", ".inf", "-.inf"} {
		t.Run(limit, func(t *testing.T) {
			err := mustValidate(t, map[string]string{"pm.yaml": modbusProfileYAML("PM")},
				strings.Replace(devices, "LIMIT", limit, 1), ValidateOptions{})
			if limit == "0" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "onChangeThreshold") {
				t.Fatalf("expected invalid threshold error for %s, got %v", limit, err)
			}
		})
	}
}

func TestValidateRejectsBadConfig(t *testing.T) {
	asciiBad := `name: "ASCII"
deviceResources:
  - name: "Temp"
    attributes: { readCommand: "T?", readRegex: "^T=(" }
    properties: { valueType: "Float32", readWrite: "R" }
  - name: "SP"
    attributes: { readCommand: "SP?", readRegex: "^SP=(.*)$", writeTemplate: "SET:{{if .}}ON", writePendingRegex: "(", writeVerifyCommand: "ERR?;FF" }
    properties: { valueType: "Float32", readWrite: "RW" }
  - name: "EmptyWrite"
    attributes: {}
    properties: { valueType: "Bool", readWrite: "W" }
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
      ascii-tcp: { Host: "10.10.0.30", Port: "9001", Terminator: "SEMICOLON_FF", RequestTimeoutMs: -1 }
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
		`writeTemplate does not parse`,
		`writePendingRegex does not compile`,
		`writePendingRegex requires writeAckRegex`,
		`writeVerifyCommand and writeVerifyRegex must be configured together`,
		`writeVerifyCommand contains the configured ;FF terminator`,
		`RequestTimeoutMs "-1"`,
		`writable resource missing attribute writeTemplate`,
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
		t.Errorf("no request expected, got %s %s", r.Method, r.URL)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer srv.Close()
	cfg := Config{CoreMetadataURL: srv.URL, ProfilesDir: filepath.Join(tmp, "profiles"), DevicesFile: filepath.Join(tmp, "devices.yaml"), WaitTimeout: time.Second}
	if err := runSync(context.Background(), srv.Client(), cfg, ValidateOptions{}); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidateAcceptsASCIIVariantsAndDevCatalog(t *testing.T) {
	asciiVariants := `name: "ASCII-Variants"
deviceResources:
  - name: "RawLine"
    attributes: { readCommand: "*IDN?" }
    properties: { valueType: "String", readWrite: "R" }
  - name: "Toggle"
    attributes: { readCommand: "OUT?", writeTemplate: "{{if .}}ON{{else}}OFF{{end}}", writeAckRegex: "^OK$" }
    properties: { valueType: "Bool", readWrite: "RW" }
  - name: "Reset"
    attributes: { writeTemplate: "HWRESET" }
    properties: { valueType: "Bool", readWrite: "W" }
`
	devices := `
deviceList:
  - name: "Inst-01"
    serviceName: "device-ascii-stream"
    profileName: "ASCII-Variants"
    protocols:
      ascii-tcp: { Host: "10.10.0.30", Port: "9001" }
`
	if err := mustValidate(t, map[string]string{"ascii.yaml": asciiVariants}, devices, ValidateOptions{}); err != nil {
		t.Fatalf("expected valid ASCII variants, got: %v", err)
	}

	// Validate every real profile shipped in ../dev/profiles against its matching driver.
	devProfilesDir := filepath.Join("..", "dev", "profiles")
	cat, err := loadCatalog(devProfilesDir)
	if err != nil {
		t.Fatalf("loadCatalog(%s): %v", devProfilesDir, err)
	}
	profileServices := map[string]string{
		"Sample-Power-Meter-Profile": "device-modbus",
		"CompactLogix-PLC-Profile":   "device-ethernetip",
		"ASCII-Instrument-Profile":   "device-ascii-stream",
		"MKS-937A-Profile":           "device-ascii-stream",
		"MKS-937B-Profile":           "device-ascii-stream",
		"Agilent-33521A-Profile":     "device-ascii-stream",
		"RS-SML01-Profile":           "device-ascii-stream",
	}
	var devList strings.Builder
	devList.WriteString("deviceList:\n")
	for name := range cat {
		svc, ok := profileServices[name]
		if !ok {
			t.Fatalf("unmapped profile %q in %s: add it to profileServices so it stays covered", name, devProfilesDir)
		}
		devList.WriteString("  - name: \"Dev-" + name + "\"\n")
		devList.WriteString("    serviceName: \"" + svc + "\"\n")
		devList.WriteString("    profileName: \"" + name + "\"\n")
		switch svc {
		case "device-modbus":
			devList.WriteString("    protocols:\n      modbus-tcp: { Address: \"10.10.0.1\", Port: \"502\" }\n")
		case "device-ethernetip":
			devList.WriteString("    protocols:\n      ethernetip: { Host: \"10.10.0.1\", Port: \"44818\", Slot: \"0\" }\n")
		case "device-ascii-stream":
			devList.WriteString("    protocols:\n      ascii-tcp: { Host: \"10.10.0.1\", Port: \"4001\", Terminator: \"CR\" }\n")
		}
	}
	devFile := filepath.Join(t.TempDir(), "devices.yaml")
	writeFile(t, devFile, devList.String())
	if _, _, err := loadAndValidate(Config{ProfilesDir: devProfilesDir, DevicesFile: devFile}, ValidateOptions{}); err != nil {
		t.Fatalf("dev/profiles failed validation:\n%v", err)
	}
}

func TestConfigSyncEdgeCases(t *testing.T) {
	// 1. Modbus bit index validation ("N.B" requires B in 0..15)
	modbusBitBad := `name: "BitBad"
deviceResources:
  - name: "BadAlpha"
    attributes: { primaryTable: "HOLDING_REGISTERS", startingAddress: "10.abc" }
    properties: { valueType: "Bool", readWrite: "R" }
  - name: "BadRange"
    attributes: { primaryTable: "HOLDING_REGISTERS", startingAddress: "10.16" }
    properties: { valueType: "Bool", readWrite: "R" }
  - name: "GoodBit"
    attributes: { primaryTable: "HOLDING_REGISTERS", startingAddress: "10.15" }
    properties: { valueType: "Bool", readWrite: "R" }
`
	devs := `
deviceList:
  - name: "M1"
    serviceName: "device-modbus"
    profileName: "BitBad"
    protocols: { modbus-tcp: { Address: "10.0.0.1", Port: "502" } }
`
	err := mustValidate(t, map[string]string{"bit.yaml": modbusBitBad}, devs, ValidateOptions{})
	if err == nil || !strings.Contains(err.Error(), `invalid bit index "abc"`) || !strings.Contains(err.Error(), `invalid bit index "16"`) {
		t.Fatalf("expected bit index errors, got: %v", err)
	}

	// 2. OnlyReferencedProfiles ignores broken unreferenced profile during sync
	brokenUnused := `name: "BrokenUnused"
deviceResources:
  - name: "X"
    properties: { valueType: "Int16", readWrite: "BAD" }
`
	goodDevs := `
deviceList:
  - name: "M1"
    serviceName: "device-modbus"
    profileName: "PM"
    protocols: { modbus-tcp: { Address: "10.0.0.1", Port: "502" } }
`
	profiles := map[string]string{"pm.yaml": modbusProfileYAML("PM"), "unused.yaml": brokenUnused}
	if err := mustValidate(t, profiles, goodDevs, ValidateOptions{}); err == nil {
		t.Fatal("full validate must reject broken unused profile")
	}
	if err := mustValidate(t, profiles, goodDevs, ValidateOptions{OnlyReferencedProfiles: true}); err != nil {
		t.Fatalf("OnlyReferencedProfiles must ignore broken unused profile, got: %v", err)
	}

	// 3. Empty/comment-only devices.yaml works when ALLOW_EMPTY_DEVICE_LIST=true
	emptyPath := filepath.Join(t.TempDir(), "devices.yaml")
	writeFile(t, emptyPath, "# intentionally empty\n")
	t.Setenv("ALLOW_EMPTY_DEVICE_LIST", "true")
	df, err := loadDevicesFile(emptyPath)
	if err != nil || len(df.DeviceList) != 0 {
		t.Fatalf("loadDevicesFile(empty, ALLOW_EMPTY_DEVICE_LIST=true) = %+v, %v", df, err)
	}

	// 4. normalizeProtocols handles nested map[any]any so json.Marshal succeeds
	nested := map[string]map[string]any{
		"custom": {"meta": map[any]any{1: "one", "nested": []any{map[any]any{true: "yes"}}}},
	}
	if _, err := json.Marshal(normalizeProtocols(nested)); err != nil {
		t.Fatalf("json.Marshal(normalizeProtocols) failed: %v", err)
	}

	// 5. Quoted numeric property, empty resourceOperations, writable autoEvent, unsupported EIP valueType, bad protocol
	badContractProfile := `name: "BadContract"
deviceResources:
  - name: "SP"
    attributes: { tagName: "Motor_SP" }
    properties: { valueType: "Float64", readWrite: "RW", maximum: "100" }
deviceCommands:
  - name: "EmptyCmd"
    readWrite: "R"
    resourceOperations: []
`
	badContractDevs := `
deviceList:
  - name: "PLC-Bad"
    serviceName: "device-ethernetip"
    profileName: "BadContract"
    protocols:
      ethernetip: { Host: "10.0.0.1", Slot: "300" }
    autoEvents:
      - { interval: "5s", onChange: false, sourceName: "SP" }
`
	err = mustValidate(t, map[string]string{"bad.yaml": badContractProfile}, badContractDevs, ValidateOptions{})
	if err == nil {
		t.Fatal("expected contract validation errors")
	}
	for _, want := range []string{
		`quotes numeric property "maximum"`,
		`deviceCommand "EmptyCmd" has no resourceOperations`,
		`autoEvents must only read`,
		`unsupported EtherNet/IP valueType "Float64"`,
		`ethernetip Slot "300" must be an integer 0-255`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing expected error %q in:\n%v", want, err)
		}
	}
}

func TestRejectTrailingEquipmentDocuments(t *testing.T) {
	profile := modbusProfileYAML("PM")
	devices := "deviceList: [{name: Meter, profileName: PM, serviceName: device-modbus, protocols: {modbus-tcp: {Address: sim}}}]\n"
	for _, tc := range []struct{ name, profile, devices string }{
		{"profile", profile + "\n---\nname: Extra\n", devices},
		{"devices", profile, devices + "---\ndeviceList: []\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := mustValidate(t, map[string]string{"pm.yaml": tc.profile}, tc.devices, ValidateOptions{})
			if err == nil || !strings.Contains(err.Error(), "one YAML document") {
				t.Fatalf("expected trailing document error, got %v", err)
			}
		})
	}
}

// TestWaitForDeviceServiceWaitsForReRegistration replays the make-up race: core-metadata still
// holds the driver's record from the last run, the driver restarts, its ping comes back, and only
// later does it register again (after loading its profile cache). Devices must wait for that.
func TestWaitForDeviceServiceWaitsForReRegistration(t *testing.T) {
	defer func(old time.Duration) { pollInterval = old }(pollInterval)
	pollInterval = 10 * time.Millisecond

	var pings atomic.Int32 // how many times the driver's ping was called
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/ping":
			// The first two pings hit a driver that is still restarting.
			if pings.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/api/v3/deviceservice/name/device-modbus":
			// Old registration until the driver has answered two pings, then a fresh one.
			modified := int64(1000)
			if pings.Load() >= 4 {
				modified = time.Now().UnixMilli()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"service": map[string]any{"baseAddress": srvURL, "created": 1, "modified": modified}})
		default:
			t.Errorf("unexpected request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := waitForDeviceService(ctx, srv.Client(), srv.URL, "device-modbus"); err != nil {
		t.Fatalf("waitForDeviceService: %v", err)
	}
	// Ping 3 already answered, but the record was still old: returning there is the bug.
	if got := pings.Load(); got != 5 {
		t.Fatalf("expected to return on the 5th ping, after the fresh registration; returned after %d", got)
	}
}

// TestWaitForDeviceServiceCases covers a driver that was already running before the sync,
// a driver that has never registered, and one that keeps an old registration forever.
func TestWaitForDeviceServiceCases(t *testing.T) {
	defer func(old time.Duration) { pollInterval = old }(pollInterval)
	pollInterval = 10 * time.Millisecond

	cases := []struct {
		name       string
		record     func(base string) (int, string) // HTTP status and body for the record
		pingOK     func(n int32) bool
		wantErrHas string // empty means it must succeed
	}{
		{
			name: "already running: old record, ping answers at once",
			record: func(base string) (int, string) {
				return 200, fmt.Sprintf(`{"service":{"baseAddress":%q,"modified":1000}}`, base)
			},
			pingOK: func(int32) bool { return true },
		},
		{
			name:       "never registered",
			record:     func(string) (int, string) { return 404, `{}` },
			pingOK:     func(int32) bool { return true },
			wantErrHas: "its record in core-metadata",
		},
		{
			name: "restarted but never registers again",
			record: func(base string) (int, string) {
				return 200, fmt.Sprintf(`{"service":{"baseAddress":%q,"modified":1000}}`, base)
			},
			pingOK:     func(n int32) bool { return n > 1 },
			wantErrHas: "register again",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var pings atomic.Int32
			var srvURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v3/ping" {
					if !tc.pingOK(pings.Add(1)) {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
					return
				}
				status, body := tc.record(srvURL)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			srvURL = srv.URL

			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			err := waitForDeviceService(ctx, srv.Client(), srv.URL, "device-x")
			if tc.wantErrHas == "" && err != nil {
				t.Fatalf("expected success, got %v", err)
			}
			if tc.wantErrHas != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErrHas)) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErrHas, err)
			}
		})
	}
}
