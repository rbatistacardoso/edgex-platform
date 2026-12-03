package driver

import (
	"bufio"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/edgexfoundry/device-sdk-go/v4/pkg/interfaces"
	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/clients/logger"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

const (
	protocolName      = "ascii-tcp"
	defaultTimeoutMs  = 2000
	defaultTerminator = "CRLF"
)

type asciiConfig struct {
	Host       string
	Port       int
	Terminator string // "\r\n", "\n", or "\r"
	TimeoutMs  int
}

type tcpClient struct {
	mu     sync.Mutex
	closed bool
	cfg    asciiConfig
	conn   net.Conn
	reader *bufio.Reader
}

// Driver implements EdgeX ProtocolDriver for general request/response ASCII TCP instruments
// using device-profile-defined commands and Go regular expressions.
type Driver struct {
	lc         logger.LoggingClient
	sdk        interfaces.DeviceServiceSDK
	mu         sync.Mutex
	clients    map[string]*tcpClient
	regexMu    sync.RWMutex
	regexCache map[string]*regexp.Regexp
}

// NewDriver constructs an ASCII stream ProtocolDriver.
func NewDriver() *Driver {
	return &Driver{
		clients:    make(map[string]*tcpClient),
		regexCache: make(map[string]*regexp.Regexp),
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
	for name, tc := range d.clients {
		tc.closeConn()
		delete(d.clients, name)
	}
	return nil
}

func (d *Driver) AddDevice(deviceName string, protocols map[string]models.ProtocolProperties, adminState models.AdminState) error {
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		return err
	}
	d.mu.Lock()
	existing := d.clients[deviceName]
	d.clients[deviceName] = &tcpClient{cfg: cfg}
	d.mu.Unlock()
	if existing != nil {
		existing.closeConn()
	}
	return nil
}

func (d *Driver) UpdateDevice(deviceName string, protocols map[string]models.ProtocolProperties, adminState models.AdminState) error {
	return d.AddDevice(deviceName, protocols, adminState)
}

func (d *Driver) RemoveDevice(deviceName string, protocols map[string]models.ProtocolProperties) error {
	d.mu.Lock()
	tc, ok := d.clients[deviceName]
	if ok {
		delete(d.clients, deviceName)
	}
	d.mu.Unlock()
	if ok {
		tc.closeConn()
	}
	return nil
}

func (d *Driver) ValidateDevice(device models.Device) error {
	_, err := parseASCIIConfig(device.Protocols)
	return err
}

func (d *Driver) Discover() error {
	return nil
}

func (d *Driver) HandleReadCommands(deviceName string, protocols map[string]models.ProtocolProperties, reqs []dsModels.CommandRequest) ([]*dsModels.CommandValue, error) {
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		return nil, err
	}

	results := make([]*dsModels.CommandValue, 0, len(reqs))
	err = d.withClient(deviceName, cfg, func(tc *tcpClient) error {
		for _, req := range reqs {
			readCmd, err := requiredAttr(req, "readCommand")
			if err != nil {
				return err
			}
			readRegexStr, err := requiredAttr(req, "readRegex")
			if err != nil {
				return err
			}
			re, err := d.compileRegex(readRegexStr)
			if err != nil {
				return fmt.Errorf("resource %q invalid readRegex %q: %w", req.DeviceResourceName, readRegexStr, err)
			}

			line, err := tc.exchange(readCmd)
			if err != nil {
				return fmt.Errorf("resource %q read exchange %q: %w", req.DeviceResourceName, readCmd, err)
			}

			matched, err := extractRegexValue(re, line)
			if err != nil {
				return fmt.Errorf("resource %q regex %q on line %q: %w", req.DeviceResourceName, readRegexStr, line, err)
			}

			typedVal, err := parseValue(req.Type, matched)
			if err != nil {
				return fmt.Errorf("resource %q parse %q as %s: %w", req.DeviceResourceName, matched, req.Type, err)
			}

			cv, err := dsModels.NewCommandValue(req.DeviceResourceName, req.Type, typedVal)
			if err != nil {
				return fmt.Errorf("resource %q create CommandValue: %w", req.DeviceResourceName, err)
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
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		return err
	}

	type writeOp struct {
		cmd    string
		ackRe  *regexp.Regexp
	}
	ops := make([]writeOp, len(reqs))
	for i, req := range reqs {
		tpl, err := requiredAttr(req, "writeTemplate")
		if err != nil {
			return err
		}
		valStr, err := formatParamValue(req.Type, params[i])
		if err != nil {
			return fmt.Errorf("resource %q format write value: %w", req.DeviceResourceName, err)
		}
		if strings.ContainsAny(valStr, "\r\n") {
			return fmt.Errorf("resource %q write value contains illegal line terminator character", req.DeviceResourceName)
		}
		var ackRe *regexp.Regexp
		if ackPattern := optionalAttr(req, "writeAckRegex"); ackPattern != "" {
			ackRe, err = d.compileRegex(ackPattern)
			if err != nil {
				return fmt.Errorf("resource %q invalid writeAckRegex %q: %w", req.DeviceResourceName, ackPattern, err)
			}
		}
		ops[i] = writeOp{
			cmd:   strings.ReplaceAll(tpl, "{value}", valStr),
			ackRe: ackRe,
		}
	}

	return d.withClient(deviceName, cfg, func(tc *tcpClient) error {
		for i, op := range ops {
			// Always read one reply line to keep the TCP line stream synchronized.
			reply, err := tc.exchange(op.cmd)
			if err != nil {
				return fmt.Errorf("resource %q write exchange %q: %w", reqs[i].DeviceResourceName, op.cmd, err)
			}
			if op.ackRe != nil && !op.ackRe.MatchString(reply) {
				return fmt.Errorf("resource %q write ack mismatch: reply %q did not match %q", reqs[i].DeviceResourceName, reply, op.ackRe.String())
			}
		}
		return nil
	})
}

func (d *Driver) compileRegex(pattern string) (*regexp.Regexp, error) {
	d.regexMu.RLock()
	re, ok := d.regexCache[pattern]
	d.regexMu.RUnlock()
	if ok {
		return re, nil
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	d.regexMu.Lock()
	if d.regexCache == nil {
		d.regexCache = make(map[string]*regexp.Regexp)
	}
	d.regexCache[pattern] = compiled
	d.regexMu.Unlock()
	return compiled, nil
}

func (d *Driver) getOrCreateClient(deviceName string, cfg asciiConfig) *tcpClient {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.clients == nil {
		d.clients = make(map[string]*tcpClient)
	}
	tc, ok := d.clients[deviceName]
	if !ok {
		tc = &tcpClient{cfg: cfg}
		d.clients[deviceName] = tc
	}
	return tc
}

func (d *Driver) withClient(deviceName string, cfg asciiConfig, fn func(*tcpClient) error) error {
	tc := d.getOrCreateClient(deviceName, cfg)
	tc.mu.Lock()
	defer tc.mu.Unlock()

	if tc.closed {
		return fmt.Errorf("device %q client was closed or replaced; retry", deviceName)
	}

	if tc.conn != nil && tc.cfg != cfg {
		tc.closeUnlocked()
		tc.cfg = cfg
	}

	if tc.conn == nil {
		if err := tc.connectUnlocked(cfg); err != nil {
			return err
		}
	}

	if err := fn(tc); err != nil {
		// Close and discard bufio.Reader on any error/timeout so buffered stale bytes never leak.
		tc.closeUnlocked()
		return err
	}
	return nil
}

func (tc *tcpClient) connectUnlocked(cfg asciiConfig) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return fmt.Errorf("dial ascii-tcp %s: %w", addr, err)
	}
	tc.conn = conn
	tc.reader = bufio.NewReader(conn)
	tc.cfg = cfg
	return nil
}

func (tc *tcpClient) exchange(command string) (string, error) {
	timeout := time.Duration(tc.cfg.TimeoutMs) * time.Millisecond
	if err := tc.conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return "", err
	}
	payload := command + tc.cfg.Terminator
	if _, err := tc.conn.Write([]byte(payload)); err != nil {
		return "", err
	}
	line, err := readLineWithTerm(tc.reader, tc.cfg.Terminator)
	if err != nil {
		return "", err
	}
	return line, nil
}

func readLineWithTerm(r *bufio.Reader, term string) (string, error) {
	delim := byte('\n')
	if term == "\r" {
		delim = '\r'
	}
	raw, err := r.ReadString(delim)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(raw, "\r\n"), nil
}

func (tc *tcpClient) closeConn() {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tc.closed = true
	tc.closeUnlocked()
}

func (tc *tcpClient) closeUnlocked() {
	if tc.conn != nil {
		_ = tc.conn.Close()
		tc.conn = nil
	}
	tc.reader = nil
}

func extractRegexValue(re *regexp.Regexp, line string) (string, error) {
	matches := re.FindStringSubmatch(line)
	if len(matches) == 0 {
		return "", fmt.Errorf("no match")
	}
	if len(matches) > 1 {
		return matches[1], nil
	}
	return matches[0], nil
}

func parseValue(valueType, raw string) (any, error) {
	s := strings.TrimSpace(raw)
	switch valueType {
	case common.ValueTypeFloat32:
		v, err := strconv.ParseFloat(s, 32)
		if err != nil {
			return nil, err
		}
		return float32(v), nil
	case common.ValueTypeInt32:
		v, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return nil, err
		}
		return int32(v), nil
	case common.ValueTypeBool:
		return strconv.ParseBool(s)
	case common.ValueTypeString:
		return raw, nil
	default:
		return nil, fmt.Errorf("unsupported valueType %q (supported: Float32, Int32, Bool, String)", valueType)
	}
}

func formatParamValue(valueType string, param *dsModels.CommandValue) (string, error) {
	if param == nil {
		return "", fmt.Errorf("nil command value")
	}
	switch valueType {
	case common.ValueTypeFloat32:
		v, err := param.Float32Value()
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(float64(v), 'f', -1, 32), nil
	case common.ValueTypeInt32:
		v, err := param.Int32Value()
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(int64(v), 10), nil
	case common.ValueTypeBool:
		v, err := param.BoolValue()
		if err != nil {
			return "", err
		}
		return strconv.FormatBool(v), nil
	case common.ValueTypeString:
		return param.StringValue()
	default:
		return "", fmt.Errorf("unsupported valueType %q (supported: Float32, Int32, Bool, String)", valueType)
	}
}

func requiredAttr(req dsModels.CommandRequest, key string) (string, error) {
	val := optionalAttr(req, key)
	if val == "" {
		return "", fmt.Errorf("resource %q missing required attribute %q", req.DeviceResourceName, key)
	}
	return val, nil
}

func optionalAttr(req dsModels.CommandRequest, key string) string {
	raw, ok := req.Attributes[key]
	if !ok || raw == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", raw))
}

func parseASCIIConfig(protocols map[string]models.ProtocolProperties) (asciiConfig, error) {
	props, ok := protocols[protocolName]
	if !ok {
		return asciiConfig{}, fmt.Errorf("missing %q protocol properties", protocolName)
	}
	host := strings.TrimSpace(propToString(props["Host"]))
	if host == "" {
		return asciiConfig{}, fmt.Errorf("%s protocol missing required 'Host'", protocolName)
	}
	port, err := propToInt(props["Port"], 0)
	if err != nil || port <= 0 || port > 65535 {
		return asciiConfig{}, fmt.Errorf("invalid %s Port: %v", protocolName, props["Port"])
	}
	termEnum := strings.ToUpper(strings.TrimSpace(propToString(props["Terminator"])))
	if termEnum == "" {
		termEnum = defaultTerminator
	}
	term, err := resolveTerminator(termEnum)
	if err != nil {
		return asciiConfig{}, err
	}
	timeoutMs, err := propToInt(props["TimeoutMs"], defaultTimeoutMs)
	if err != nil || timeoutMs <= 0 {
		return asciiConfig{}, fmt.Errorf("invalid %s TimeoutMs: %v", protocolName, props["TimeoutMs"])
	}
	return asciiConfig{
		Host:       host,
		Port:       port,
		Terminator: term,
		TimeoutMs:  timeoutMs,
	}, nil
}

func resolveTerminator(enumVal string) (string, error) {
	switch enumVal {
	case "CRLF":
		return "\r\n", nil
	case "LF":
		return "\n", nil
	case "CR":
		return "\r", nil
	default:
		return "", fmt.Errorf("invalid Terminator %q (must be CRLF, LF, or CR)", enumVal)
	}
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
