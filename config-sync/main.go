package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const managedLabel = "fleet-managed"

type Config struct {
	CoreMetadataURL string
	ProfilesDir     string
	DevicesFile     string
	WaitTimeout     time.Duration
}

type DevicesFile struct {
	DeviceList []DeviceSpec `yaml:"deviceList"`
}

type AutoEventSpec struct {
	Interval          string  `yaml:"interval" json:"interval"`
	OnChange          bool    `yaml:"onChange" json:"onChange"`
	OnChangeThreshold float64 `yaml:"onChangeThreshold" json:"onChangeThreshold"`
	SourceName        string  `yaml:"sourceName" json:"sourceName"`
}

type DeviceSpec struct {
	Name        string                    `yaml:"name" json:"name"`
	ServiceName string                    `yaml:"serviceName" json:"serviceName"`
	ProfileName string                    `yaml:"profileName" json:"profileName"`
	Description string                    `yaml:"description" json:"description"`
	Labels      []string                  `yaml:"labels" json:"labels"`
	Protocols   map[string]map[string]any `yaml:"protocols" json:"protocols"`
	AutoEvents  []AutoEventSpec           `yaml:"autoEvents" json:"autoEvents"`
}

type devicePayload struct {
	Name           string                    `json:"name"`
	Description    string                    `json:"description"`
	AdminState     string                    `json:"adminState,omitempty"`
	OperatingState string                    `json:"operatingState,omitempty"`
	Labels         []string                  `json:"labels"`
	ServiceName    string                    `json:"serviceName"`
	ProfileName    string                    `json:"profileName"`
	Protocols      map[string]map[string]any `json:"protocols"`
	AutoEvents     []AutoEventSpec           `json:"autoEvents"`
}

type apiDeviceRequest struct {
	APIVersion string        `json:"apiVersion"`
	Device     devicePayload `json:"device"`
}

type baseResponse struct {
	StatusCode int    `json:"statusCode"`
	Message    string `json:"message"`
}

type multiDeviceResponse struct {
	Devices []struct {
		Name string `json:"name"`
	} `json:"devices"`
}

const usage = `usage: edgex-config-sync [sync|validate]

  sync      (default) validate, then reconcile profiles and devices into core-metadata
  validate  offline check of PROFILES_DIR and DEVICES_FILE; never contacts EdgeX

environment:
  PROFILES_DIR          profile catalog, searched recursively (default /profiles)
  DEVICES_FILE          devices.yaml of this gateway (default /config/devices.yaml)
  CORE_METADATA_URL     sync only (default http://edgex-core-metadata:59881)
  WAIT_TIMEOUT_SECONDS  sync only (default 120)
  ALLOWED_SERVICES      optional comma list of serviceName values the stack ships
  OT_NETWORKS           optional comma list of CIDRs device IPs must fall inside
  ALLOW_EMPTY_DEVICE_LIST  set "true" to allow an empty devices.yaml (deletes all managed devices)
`

func main() {
	cfg := Config{
		CoreMetadataURL: strings.TrimRight(envOrDefault("CORE_METADATA_URL", "http://edgex-core-metadata:59881"), "/"),
		ProfilesDir:     envOrDefault("PROFILES_DIR", "/profiles"),
		DevicesFile:     envOrDefault("DEVICES_FILE", "/config/devices.yaml"),
		WaitTimeout:     time.Duration(envIntOrDefault("WAIT_TIMEOUT_SECONDS", 120)) * time.Second,
	}
	opts, err := validateOptionsFromEnv()
	if err != nil {
		log.Fatalf("edgex-config-sync: %v", err)
	}

	mode := "sync"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "validate":
		if _, _, err := loadAndValidate(cfg, opts); err != nil {
			log.Fatalf("validation failed: %v", err)
		}
		log.Println("edgex-config-sync validate: OK")
	case "sync":
		ctx, cancel := context.WithTimeout(context.Background(), cfg.WaitTimeout)
		defer cancel()
		client := &http.Client{Timeout: 15 * time.Second}
		if err := runSync(ctx, client, cfg, opts); err != nil {
			log.Fatalf("edgex-config-sync failed: %v", err)
		}
		log.Println("edgex-config-sync completed successfully.")
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func validateOptionsFromEnv() (ValidateOptions, error) {
	var opts ValidateOptions
	for _, s := range splitList(os.Getenv("ALLOWED_SERVICES")) {
		opts.AllowedServices = append(opts.AllowedServices, s)
	}
	for _, c := range splitList(os.Getenv("OT_NETWORKS")) {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return opts, fmt.Errorf("OT_NETWORKS: %w", err)
		}
		opts.OTNetworks = append(opts.OTNetworks, p)
	}
	return opts, nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadAndValidate reads the catalog and devices file and checks them offline.
func loadAndValidate(cfg Config, opts ValidateOptions) (Catalog, DevicesFile, error) {
	cat, err := loadCatalog(cfg.ProfilesDir)
	if err != nil {
		return nil, DevicesFile{}, err
	}
	spec, err := loadDevicesFile(cfg.DevicesFile)
	if err != nil {
		return nil, DevicesFile{}, fmt.Errorf("load devices file %q: %w", cfg.DevicesFile, err)
	}
	if err := validate(cat, spec.DeviceList, opts); err != nil {
		return nil, DevicesFile{}, err
	}
	return cat, spec, nil
}

func runSync(ctx context.Context, client *http.Client, cfg Config, opts ValidateOptions) error {
	// Validate before touching core-metadata: a bad commit must change nothing on the gateway.
	// Only referenced profiles are checked during sync so an unrelated catalog edit cannot block this gateway.
	syncOpts := opts
	syncOpts.OnlyReferencedProfiles = true
	cat, spec, err := loadAndValidate(cfg, syncOpts)
	if err != nil {
		return fmt.Errorf("validation: %w", err)
	}

	log.Printf("Waiting for core-metadata at %s...", cfg.CoreMetadataURL)
	if err := waitUntilReady(ctx, client, cfg.CoreMetadataURL+"/api/v3/ping"); err != nil {
		return fmt.Errorf("core-metadata readiness: %w", err)
	}

	// Only profiles this gateway uses are uploaded: a catalog edit reaches a gateway
	// only when that gateway references the profile.
	if err := syncProfiles(ctx, client, cfg.CoreMetadataURL, cat, referencedProfiles(spec.DeviceList)); err != nil {
		return fmt.Errorf("profile sync: %w", err)
	}

	// Devices are created only after each driver has loaded its profile cache;
	// see waitForDeviceService for why the record alone is not enough.
	services := uniqueServices(spec.DeviceList)
	for _, svc := range services {
		log.Printf("Waiting for device service %q to finish starting...", svc)
		if err := waitForDeviceService(ctx, client, cfg.CoreMetadataURL, svc); err != nil {
			return fmt.Errorf("device service %q not ready: %w", svc, err)
		}
	}

	if err := reconcileDevices(ctx, client, cfg.CoreMetadataURL, spec.DeviceList); err != nil {
		return fmt.Errorf("device reconciliation: %w", err)
	}
	return nil
}

func syncProfiles(ctx context.Context, client *http.Client, baseURL string, cat Catalog, names []string) error {
	uploadURL := baseURL + "/api/v3/deviceprofile/uploadfile"
	for _, name := range names {
		prof, ok := cat[name]
		if !ok {
			return fmt.Errorf("profile %q not found in catalog", name)
		}
		path := prof.path
		status, body, err := uploadProfileMultipart(ctx, client, http.MethodPost, uploadURL, path)
		if err != nil {
			return fmt.Errorf("POST profile %s: %w", path, err)
		}
		if status == http.StatusConflict {
			status, body, err = uploadProfileMultipart(ctx, client, http.MethodPut, uploadURL, path)
			if err != nil {
				return fmt.Errorf("PUT profile %s: %w", path, err)
			}
		}
		if status < 200 || status >= 300 {
			return fmt.Errorf("upload profile %s returned HTTP %d: %s", path, status, string(body))
		}
		log.Printf("Synced profile %s (HTTP %d)", filepath.Base(path), status)
	}
	return nil
}

func uploadProfileMultipart(ctx context.Context, client *http.Client, method, endpoint, filePath string) (int, []byte, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return 0, nil, err
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return 0, nil, err
	}
	if _, err := part.Write(data); err != nil {
		return 0, nil, err
	}
	if err := writer.Close(); err != nil {
		return 0, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, err := readLimitedBody(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("read %s %s response: %w", method, endpoint, err)
	}
	return resp.StatusCode, respBody, nil
}

func reconcileDevices(ctx context.Context, client *http.Client, baseURL string, desired []DeviceSpec) error {
	remainingManaged, err := listManagedDevices(ctx, client, baseURL)
	if err != nil {
		return err
	}

	var toCreate []apiDeviceRequest
	var toUpdate []apiDeviceRequest

	for _, d := range desired {
		if d.Name == "" || d.ServiceName == "" || d.ProfileName == "" {
			return fmt.Errorf("device entry missing required field (name=%q serviceName=%q profileName=%q)", d.Name, d.ServiceName, d.ProfileName)
		}
		autoEvents := d.AutoEvents
		if autoEvents == nil {
			autoEvents = []AutoEventSpec{}
		}
		baseDev := devicePayload{
			Name:        d.Name,
			Description: d.Description,
			Labels:      withManagedLabel(d.Labels),
			ServiceName: d.ServiceName,
			ProfileName: d.ProfileName,
			Protocols:   normalizeProtocols(d.Protocols),
			AutoEvents:  autoEvents,
		}

		exists := remainingManaged[d.Name]
		if exists {
			delete(remainingManaged, d.Name)
		} else {
			exists, err = deviceExists(ctx, client, baseURL, d.Name)
			if err != nil {
				return err
			}
		}
		if exists {
			toUpdate = append(toUpdate, apiDeviceRequest{APIVersion: "v3", Device: baseDev})
		} else {
			createDev := baseDev
			createDev.AdminState = "UNLOCKED"
			createDev.OperatingState = "UP"
			toCreate = append(toCreate, apiDeviceRequest{APIVersion: "v3", Device: createDev})
		}
	}

	if len(toCreate) > 0 {
		if err := sendDeviceBatch(ctx, client, http.MethodPost, baseURL+"/api/v3/device", toCreate); err != nil {
			return fmt.Errorf("create devices: %w", err)
		}
		log.Printf("Created %d device(s)", len(toCreate))
	}

	if len(toUpdate) > 0 {
		if err := sendDeviceBatch(ctx, client, http.MethodPatch, baseURL+"/api/v3/device", toUpdate); err != nil {
			return fmt.Errorf("update devices: %w", err)
		}
		log.Printf("Updated %d device(s)", len(toUpdate))
	}

	for name := range remainingManaged {
		if err := deleteDevice(ctx, client, baseURL, name); err != nil {
			return fmt.Errorf("delete stale fleet device %q: %w", name, err)
		}
		log.Printf("Deleted stale fleet-managed device %q", name)
	}

	return nil
}

func listManagedDevices(ctx context.Context, client *http.Client, baseURL string) (map[string]bool, error) {
	endpoint := fmt.Sprintf("%s/api/v3/device/all?labels=%s&limit=-1", baseURL, url.QueryEscape(managedLabel))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read %s response: %w", endpoint, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s returned HTTP %d: %s", endpoint, resp.StatusCode, string(body))
	}

	var parsed multiDeviceResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode device list: %w", err)
	}
	out := make(map[string]bool, len(parsed.Devices))
	for _, d := range parsed.Devices {
		out[d.Name] = true
	}
	return out, nil
}

func deviceExists(ctx context.Context, client *http.Client, baseURL, name string) (bool, error) {
	endpoint := fmt.Sprintf("%s/api/v3/device/name/%s", baseURL, url.PathEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return false, fmt.Errorf("GET %s returned unexpected HTTP %d", endpoint, resp.StatusCode)
}

func sendDeviceBatch(ctx context.Context, client *http.Client, method, endpoint string, batch []apiDeviceRequest) error {
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s %s response: %w", method, endpoint, err)
	}

	if resp.StatusCode != http.StatusMultiStatus && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("%s %s returned HTTP %d: %s", method, endpoint, resp.StatusCode, string(body))
	}

	var items []baseResponse
	if err := json.Unmarshal(body, &items); err != nil {
		return fmt.Errorf("decode %s %s response (%s): %w", method, endpoint, string(body), err)
	}
	if len(items) != len(batch) {
		return fmt.Errorf("%s %s returned %d item(s) for batch of %d", method, endpoint, len(items), len(batch))
	}
	for i, item := range items {
		if item.StatusCode < 200 || item.StatusCode >= 300 {
			return fmt.Errorf("batch item %d failed (statusCode=%d): %s", i, item.StatusCode, item.Message)
		}
	}
	return nil
}

func deleteDevice(ctx context.Context, client *http.Client, baseURL, name string) error {
	endpoint := fmt.Sprintf("%s/api/v3/device/name/%s", baseURL, url.PathEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return fmt.Errorf("read DELETE %s response: %w", endpoint, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("DELETE %s returned HTTP %d: %s", endpoint, resp.StatusCode, string(body))
	}
	return nil
}

// pollInterval is how long the waits below pause between attempts. Tests shorten it.
var pollInterval = 2 * time.Second

// deviceServiceRecord is the part of core-metadata's device service record we read:
// where the driver listens and when it last registered itself.
type deviceServiceRecord struct {
	Service struct {
		BaseAddress string `json:"baseAddress"`
		Created     int64  `json:"created"`
		Modified    int64  `json:"modified"`
	} `json:"service"`
}

// waitForDeviceService returns once the driver named svc can safely receive new devices.
//
// Why this is more than "the record exists": a device-sdk-go v4 driver opens its HTTP port
// and subscribes to core-metadata's "device added" events before it loads its profile cache.
// If a device is created in that gap, the driver panics and Docker restarts it. The record in
// core-metadata survives restarts, so it can exist long before the new driver is ready.
//
// What we rely on: the driver registers itself again (core-metadata bumps "modified") only
// after the cache is loaded. So we ask the driver's own /api/v3/ping and remember the last time
// it did not answer. If it never failed, it was already running before we started. If it did
// fail, it was (re)starting, and we wait until its registration is newer than that failure.
// A brand-new record is also fine: the first registration happens after the cache, too.
func waitForDeviceService(ctx context.Context, client *http.Client, metadataURL, svc string) error {
	recordURL := fmt.Sprintf("%s/api/v3/deviceservice/name/%s", metadataURL, url.PathEscape(svc))
	var lastFailure int64 // milliseconds since 1970; 0 means the ping has not failed yet
	for {
		// waiting says what we are still waiting for, so a timeout explains itself.
		var waiting string
		rec, err := getDeviceServiceRecord(ctx, client, recordURL)
		switch {
		case err != nil:
			waiting = fmt.Sprintf("its record in core-metadata (%v)", err)
		case rec.Service.BaseAddress == "":
			waiting = "a baseAddress in its core-metadata record"
		case !endpointAnswers(ctx, client, strings.TrimRight(rec.Service.BaseAddress, "/")+"/api/v3/ping"):
			lastFailure = time.Now().UnixMilli()
			waiting = "its ping at " + rec.Service.BaseAddress
		case lastFailure == 0 || max(rec.Service.Created, rec.Service.Modified) > lastFailure:
			return nil
		default:
			waiting = "it to register again after starting (profile cache not loaded yet)"
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for %s: %w", waiting, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// getDeviceServiceRecord fetches one device service record from core-metadata.
// It fails while the driver has never registered (HTTP 404) or core-metadata misbehaves.
func getDeviceServiceRecord(ctx context.Context, client *http.Client, endpoint string) (deviceServiceRecord, error) {
	var rec deviceServiceRecord
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return rec, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return rec, err
	}
	defer resp.Body.Close()
	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return rec, err
	}
	if resp.StatusCode != http.StatusOK {
		return rec, fmt.Errorf("GET %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	if err := json.Unmarshal(body, &rec); err != nil {
		return rec, fmt.Errorf("decode %s: %w", endpoint, err)
	}
	return rec, nil
}

// endpointAnswers makes one GET and reports whether it came back with a 2xx status.
func endpointAnswers(ctx context.Context, client *http.Client, endpoint string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// waitUntilReady polls endpoint until it answers with a 2xx status or ctx runs out.
func waitUntilReady(ctx context.Context, client *http.Client, endpoint string) error {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for %s: %w", endpoint, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

func loadDevicesFile(path string) (DevicesFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return DevicesFile{}, err
	}
	defer f.Close()

	var df DevicesFile
	if err := decodeYAMLFile(f, &df, true); err != nil {
		return DevicesFile{}, err
	}
	if len(df.DeviceList) == 0 && strings.ToLower(os.Getenv("ALLOW_EMPTY_DEVICE_LIST")) != "true" {
		return DevicesFile{}, fmt.Errorf("deviceList is empty in %q (set ALLOW_EMPTY_DEVICE_LIST=true to intentionally delete all managed devices)", path)
	}
	return df, nil
}

func uniqueServices(devices []DeviceSpec) []string {
	seen := make(map[string]bool)
	var out []string
	for _, d := range devices {
		if d.ServiceName != "" && !seen[d.ServiceName] {
			seen[d.ServiceName] = true
			out = append(out, d.ServiceName)
		}
	}
	sort.Strings(out)
	return out
}

func withManagedLabel(labels []string) []string {
	out := make([]string, 0, len(labels)+1)
	seen := false
	for _, l := range labels {
		if l == managedLabel {
			seen = true
		}
		out = append(out, l)
	}
	if !seen {
		out = append(out, managedLabel)
	}
	return out
}

const maxHTTPBodyBytes = 10 << 20 // 10 MiB

func readLimitedBody(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxHTTPBodyBytes))
}

// normalizeProtocols recursively converts YAML map[any]any values so JSON marshaling never fails.
func normalizeProtocols(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return map[string]map[string]any{}
	}
	out := make(map[string]map[string]any, len(in))
	for proto, props := range in {
		clean := make(map[string]any, len(props))
		for k, v := range props {
			clean[k] = normalizeYAMLValue(v)
		}
		out[proto] = clean
	}
	return out
}

func normalizeYAMLValue(v any) any {
	switch val := v.(type) {
	case map[any]any:
		m := make(map[string]any, len(val))
		for k, item := range val {
			m[fmt.Sprintf("%v", k)] = normalizeYAMLValue(item)
		}
		return m
	case map[string]any:
		m := make(map[string]any, len(val))
		for k, item := range val {
			m[k] = normalizeYAMLValue(item)
		}
		return m
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = normalizeYAMLValue(item)
		}
		return out
	default:
		return v
	}
}

func envOrDefault(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(k string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
		log.Printf("WARNING: ignoring invalid %s=%q; using default %d", k, v, fallback)
	}
	return fallback
}
