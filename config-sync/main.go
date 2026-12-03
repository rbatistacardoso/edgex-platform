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
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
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
	Interval   string `yaml:"interval" json:"interval"`
	OnChange   bool   `yaml:"onChange" json:"onChange"`
	SourceName string `yaml:"sourceName" json:"sourceName"`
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

func main() {
	cfg := Config{
		CoreMetadataURL: strings.TrimRight(envOrDefault("CORE_METADATA_URL", "http://edgex-core-metadata:59881"), "/"),
		ProfilesDir:     envOrDefault("PROFILES_DIR", "/profiles"),
		DevicesFile:     envOrDefault("DEVICES_FILE", "/config/devices.yaml"),
		WaitTimeout:     time.Duration(envIntOrDefault("WAIT_TIMEOUT_SECONDS", 120)) * time.Second,
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.WaitTimeout)
	defer cancel()

	client := &http.Client{Timeout: 15 * time.Second}
	if err := runSync(ctx, client, cfg); err != nil {
		log.Fatalf("edgex-config-sync failed: %v", err)
	}
	log.Println("edgex-config-sync completed successfully.")
}

func runSync(ctx context.Context, client *http.Client, cfg Config) error {
	log.Printf("Waiting for core-metadata at %s...", cfg.CoreMetadataURL)
	if err := waitUntilReady(ctx, client, cfg.CoreMetadataURL+"/api/v3/ping"); err != nil {
		return fmt.Errorf("core-metadata readiness: %w", err)
	}

	if err := syncProfiles(ctx, client, cfg.CoreMetadataURL, cfg.ProfilesDir); err != nil {
		return fmt.Errorf("profile sync: %w", err)
	}

	spec, err := loadDevicesFile(cfg.DevicesFile)
	if err != nil {
		return fmt.Errorf("load devices file %q: %w", cfg.DevicesFile, err)
	}

	services := uniqueServices(spec.DeviceList)
	for _, svc := range services {
		log.Printf("Waiting for device service %q to register in core-metadata...", svc)
		svcURL := fmt.Sprintf("%s/api/v3/deviceservice/name/%s", cfg.CoreMetadataURL, url.PathEscape(svc))
		if err := waitUntilReady(ctx, client, svcURL); err != nil {
			return fmt.Errorf("device service %q not ready: %w", svc, err)
		}
	}

	if err := reconcileDevices(ctx, client, cfg.CoreMetadataURL, spec.DeviceList); err != nil {
		return fmt.Errorf("device reconciliation: %w", err)
	}
	return nil
}

func syncProfiles(ctx context.Context, client *http.Client, baseURL, profilesDir string) error {
	entries, err := os.ReadDir(profilesDir)
	if err != nil {
		return fmt.Errorf("read profiles dir %q: %w", profilesDir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".yaml" || ext == ".yml" {
			files = append(files, filepath.Join(profilesDir, e.Name()))
		}
	}
	sort.Strings(files)

	uploadURL := baseURL + "/api/v3/deviceprofile/uploadfile"
	for _, path := range files {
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
	respBody, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody, nil
}

func reconcileDevices(ctx context.Context, client *http.Client, baseURL string, desired []DeviceSpec) error {
	existingManaged, err := listManagedDevices(ctx, client, baseURL)
	if err != nil {
		return err
	}

	desiredMap := make(map[string]bool, len(desired))
	var toCreate []apiDeviceRequest
	var toUpdate []apiDeviceRequest

	for _, d := range desired {
		if d.Name == "" || d.ServiceName == "" || d.ProfileName == "" {
			return fmt.Errorf("device entry missing required field (name=%q serviceName=%q profileName=%q)", d.Name, d.ServiceName, d.ProfileName)
		}
		desiredMap[d.Name] = true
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

		if existingManaged[d.Name] {
			toUpdate = append(toUpdate, apiDeviceRequest{APIVersion: "v3", Device: baseDev})
			continue
		}
		exists, err := deviceExists(ctx, client, baseURL, d.Name)
		if err != nil {
			return err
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

	for name := range existingManaged {
		if desiredMap[name] {
			continue
		}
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
	body, _ := io.ReadAll(resp.Body)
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
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusMultiStatus && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("%s %s returned HTTP %d: %s", method, endpoint, resp.StatusCode, string(body))
	}

	var items []baseResponse
	if err := json.Unmarshal(body, &items); err != nil {
		return fmt.Errorf("decode %s %s response (%s): %w", method, endpoint, string(body), err)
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
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("DELETE %s returned HTTP %d: %s", endpoint, resp.StatusCode, string(body))
	}
	return nil
}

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
		case <-time.After(2 * time.Second):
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
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&df); err != nil {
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

// normalizeProtocols ensures YAML map[any]any nested types don't break JSON marshaling.
func normalizeProtocols(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return map[string]map[string]any{}
	}
	out := make(map[string]map[string]any, len(in))
	for proto, props := range in {
		clean := make(map[string]any, len(props))
		for k, v := range props {
			clean[k] = v
		}
		out[proto] = clean
	}
	return out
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
	}
	return fallback
}
