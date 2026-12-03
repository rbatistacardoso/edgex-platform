package driver

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danomagnum/gologix"
	"github.com/edgexfoundry/device-sdk-go/v4/pkg/interfaces"
	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/clients/logger"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

const (
	protocolName     = "ethernetip"
	defaultPort      = 44818
	defaultSlot      = 0
	defaultTimeoutMs = 3000
)

type eipConfig struct {
	Host      string
	Port      int
	Slot      int
	TimeoutMs int
}

type deviceClient struct {
	mu     sync.Mutex
	closed bool
	cfg    eipConfig
	client *gologix.Client
}

// Driver implements EdgeX ProtocolDriver for Allen-Bradley CompactLogix PLCs via EtherNet/IP CIP.
type Driver struct {
	lc      logger.LoggingClient
	sdk     interfaces.DeviceServiceSDK
	mu      sync.Mutex
	clients map[string]*deviceClient
}

// NewDriver constructs an EtherNet/IP ProtocolDriver.
func NewDriver() *Driver {
	return &Driver{
		clients: make(map[string]*deviceClient),
	}
}

func (d *Driver) Initialize(sdk interfaces.DeviceServiceSDK) error {
	d.sdk = sdk
	if sdk != nil {
		d.lc = sdk.LoggingClient()
	}
	return nil
}

func (d *Driver) Start() error {
	return nil
}

func (d *Driver) Stop(force bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name, dc := range d.clients {
		dc.closeClient()
		delete(d.clients, name)
	}
	return nil
}

func (d *Driver) AddDevice(deviceName string, protocols map[string]models.ProtocolProperties, adminState models.AdminState) error {
	cfg, err := parseEIPConfig(protocols)
	if err != nil {
		return err
	}
	d.mu.Lock()
	existing := d.clients[deviceName]
	d.clients[deviceName] = &deviceClient{cfg: cfg}
	d.mu.Unlock()
	if existing != nil {
		existing.closeClient()
	}
	return nil
}

func (d *Driver) UpdateDevice(deviceName string, protocols map[string]models.ProtocolProperties, adminState models.AdminState) error {
	return d.AddDevice(deviceName, protocols, adminState)
}

func (d *Driver) RemoveDevice(deviceName string, protocols map[string]models.ProtocolProperties) error {
	d.mu.Lock()
	dc, ok := d.clients[deviceName]
	if ok {
		delete(d.clients, deviceName)
	}
	d.mu.Unlock()
	if ok {
		dc.closeClient()
	}
	return nil
}

func (d *Driver) ValidateDevice(device models.Device) error {
	_, err := parseEIPConfig(device.Protocols)
	return err
}

func (d *Driver) Discover() error {
	return nil
}

type validationError struct{ err error }

func (e validationError) Error() string { return e.err.Error() }
func (e validationError) Unwrap() error { return e.err }

func (d *Driver) HandleReadCommands(deviceName string, protocols map[string]models.ProtocolProperties, reqs []dsModels.CommandRequest) ([]*dsModels.CommandValue, error) {
	cfg, err := parseEIPConfig(protocols)
	if err != nil {
		return nil, err
	}
	tagNames := make([]string, len(reqs))
	for i, req := range reqs {
		tagName, err := extractTagName(req)
		if err != nil {
			return nil, err
		}
		if !isSupportedValueType(req.Type) {
			return nil, fmt.Errorf("unsupported EtherNet/IP valueType %q (supported: Bool, Int16, Int32, Float32)", req.Type)
		}
		tagNames[i] = tagName
	}

	results := make([]*dsModels.CommandValue, 0, len(reqs))
	err = d.withClient(deviceName, cfg, func(client *gologix.Client) error {
		for i, req := range reqs {
			val, err := readTagTyped(client, tagNames[i], req.Type)
			if err != nil {
				return fmt.Errorf("read tag %q for resource %q: %w", tagNames[i], req.DeviceResourceName, err)
			}
			cv, err := dsModels.NewCommandValue(req.DeviceResourceName, req.Type, val)
			if err != nil {
				return validationError{fmt.Errorf("create command value for %q: %w", req.DeviceResourceName, err)}
			}
			results = append(results, cv)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (d *Driver) HandleWriteCommands(deviceName string, protocols map[string]models.ProtocolProperties, reqs []dsModels.CommandRequest, params []*dsModels.CommandValue) error {
	if len(reqs) != len(params) {
		return fmt.Errorf("request count (%d) does not match parameter count (%d)", len(reqs), len(params))
	}
	cfg, err := parseEIPConfig(protocols)
	if err != nil {
		return err
	}

	type writeOp struct {
		tagName string
		val     any
	}
	ops := make([]writeOp, len(reqs))
	for i, req := range reqs {
		tagName, err := extractTagName(req)
		if err != nil {
			return err
		}
		val, err := extractTypedParam(req.Type, params[i])
		if err != nil {
			return fmt.Errorf("extract write value for %q: %w", req.DeviceResourceName, err)
		}
		ops[i] = writeOp{tagName: tagName, val: val}
	}

	return d.withClient(deviceName, cfg, func(client *gologix.Client) error {
		for i, op := range ops {
			if err := client.Write(op.tagName, op.val); err != nil {
				return fmt.Errorf("write tag %q for resource %q: %w", op.tagName, reqs[i].DeviceResourceName, err)
			}
		}
		return nil
	})
}

func isSupportedValueType(vt string) bool {
	switch vt {
	case common.ValueTypeBool, common.ValueTypeInt16, common.ValueTypeInt32, common.ValueTypeFloat32:
		return true
	default:
		return false
	}
}

func (d *Driver) getOrCreateDeviceClient(deviceName string, cfg eipConfig) *deviceClient {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.clients == nil {
		d.clients = make(map[string]*deviceClient)
	}
	dc, ok := d.clients[deviceName]
	if !ok {
		dc = &deviceClient{cfg: cfg}
		d.clients[deviceName] = dc
	}
	return dc
}

func (d *Driver) withClient(deviceName string, cfg eipConfig, fn func(*gologix.Client) error) error {
	dc := d.getOrCreateDeviceClient(deviceName, cfg)
	dc.mu.Lock()
	defer dc.mu.Unlock()

	if dc.closed {
		return fmt.Errorf("device %q client was closed or replaced; retry", deviceName)
	}

	if dc.client != nil && dc.cfg != cfg {
		_ = dc.client.Disconnect()
		dc.client = nil
		dc.cfg = cfg
	}

	if dc.client == nil || !dc.client.Connected() {
		client, err := connectEIP(cfg)
		if err != nil {
			return err
		}
		dc.client = client
		dc.cfg = cfg
	}

	if err := fn(dc.client); err != nil {
		var ve validationError
		if !isValidationErr(err, &ve) {
			_ = dc.client.Disconnect()
			dc.client = nil
		}
		return err
	}
	return nil
}

func isValidationErr(err error, target *validationError) bool {
	if ve, ok := err.(validationError); ok {
		*target = ve
		return true
	}
	return false
}

func (dc *deviceClient) closeClient() {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	dc.closed = true
	if dc.client != nil {
		_ = dc.client.Disconnect()
		dc.client = nil
	}
}

func connectEIP(cfg eipConfig) (*gologix.Client, error) {
	target := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	client := gologix.NewClient(target)
	path, err := gologix.ParsePath(fmt.Sprintf("1,%d", cfg.Slot))
	if err != nil {
		return nil, fmt.Errorf("invalid CIP slot %d: %w", cfg.Slot, err)
	}
	client.Controller.Path = path
	client.SocketTimeout = time.Duration(cfg.TimeoutMs) * time.Millisecond
	if err := client.Connect(); err != nil {
		return nil, fmt.Errorf("connect EtherNet/IP %s (slot %d): %w", target, cfg.Slot, err)
	}
	return client, nil
}

func readTagTyped(client *gologix.Client, tagName, valueType string) (any, error) {
	switch valueType {
	case common.ValueTypeBool:
		var v bool
		if err := client.Read(tagName, &v); err != nil {
			return nil, err
		}
		return v, nil
	case common.ValueTypeInt16:
		var v int16
		if err := client.Read(tagName, &v); err != nil {
			return nil, err
		}
		return v, nil
	case common.ValueTypeInt32:
		var v int32
		if err := client.Read(tagName, &v); err != nil {
			return nil, err
		}
		return v, nil
	case common.ValueTypeFloat32:
		var v float32
		if err := client.Read(tagName, &v); err != nil {
			return nil, err
		}
		return v, nil
	default:
		return nil, fmt.Errorf("unsupported EtherNet/IP valueType %q (supported: Bool, Int16, Int32, Float32)", valueType)
	}
}

func extractTypedParam(valueType string, param *dsModels.CommandValue) (any, error) {
	if param == nil {
		return nil, fmt.Errorf("nil command value")
	}
	switch valueType {
	case common.ValueTypeBool:
		return param.BoolValue()
	case common.ValueTypeInt16:
		return param.Int16Value()
	case common.ValueTypeInt32:
		return param.Int32Value()
	case common.ValueTypeFloat32:
		return param.Float32Value()
	default:
		return nil, fmt.Errorf("unsupported EtherNet/IP valueType %q (supported: Bool, Int16, Int32, Float32)", valueType)
	}
}

func extractTagName(req dsModels.CommandRequest) (string, error) {
	raw, ok := req.Attributes["tagName"]
	if !ok {
		return "", fmt.Errorf("resource %q missing required attribute 'tagName'", req.DeviceResourceName)
	}
	tagName := strings.TrimSpace(fmt.Sprintf("%v", raw))
	if tagName == "" {
		return "", fmt.Errorf("resource %q has empty 'tagName' attribute", req.DeviceResourceName)
	}
	return tagName, nil
}

func parseEIPConfig(protocols map[string]models.ProtocolProperties) (eipConfig, error) {
	props, ok := protocols[protocolName]
	if !ok {
		return eipConfig{}, fmt.Errorf("missing %q protocol properties", protocolName)
	}
	host := strings.TrimSpace(propToString(props["Host"]))
	if host == "" {
		return eipConfig{}, fmt.Errorf("%s protocol missing required 'Host'", protocolName)
	}
	port, err := propToInt(props["Port"], defaultPort)
	if err != nil || port <= 0 || port > 65535 {
		return eipConfig{}, fmt.Errorf("invalid %s Port: %v", protocolName, props["Port"])
	}
	slot, err := propToInt(props["Slot"], defaultSlot)
	if err != nil || slot < 0 {
		return eipConfig{}, fmt.Errorf("invalid %s Slot: %v", protocolName, props["Slot"])
	}
	timeoutMs, err := propToInt(props["TimeoutMs"], defaultTimeoutMs)
	if err != nil || timeoutMs <= 0 {
		return eipConfig{}, fmt.Errorf("invalid %s TimeoutMs: %v", protocolName, props["TimeoutMs"])
	}
	return eipConfig{
		Host:      host,
		Port:      port,
		Slot:      slot,
		TimeoutMs: timeoutMs,
	}, nil
}

func propToString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func propToInt(v any, fallback int) (int, error) {
	if v == nil {
		return fallback, nil
	}
	switch val := v.(type) {
	case int:
		return val, nil
	case int64:
		return int(val), nil
	case float64:
		return int(val), nil
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return fallback, nil
		}
		return strconv.Atoi(s)
	default:
		return strconv.Atoi(strings.TrimSpace(fmt.Sprintf("%v", val)))
	}
}
