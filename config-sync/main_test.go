package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	if err := os.WriteFile(filepath.Join(profilesDir, "p1.yaml"), []byte("name: Profile1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profilesDir, "p2.yaml"), []byte("name: Profile2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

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
	if err := runSync(context.Background(), srv.Client(), cfg); err != nil {
		t.Fatalf("runSync failed: %v", err)
	}
	if !putProfiles || !createdNew || !updatedExisting || !deletedStale {
		t.Fatalf("missing expected operations: put=%v create=%v update=%v delete=%v", putProfiles, createdNew, updatedExisting, deletedStale)
	}

	// Verify 207 item-level error causes non-zero error
	force207Error = true
	if err := runSync(context.Background(), srv.Client(), cfg); err == nil {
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
