package driver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/edgexfoundry/device-sdk-go/v4/pkg/interfaces"
	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/clients/logger"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

const (
	protocolName             = "ascii-tcp"
	defaultTimeoutMs         = 2000
	defaultTerminator        = "CRLF"
	defaultReconnectInterval = 5 * time.Second
	tcpKeepAliveInterval     = 15 * time.Second
	staleDrainTimeout        = 10 * time.Millisecond
)

type asciiConfig struct {
	Host       string
	Port       int
	Terminator string // "\r\n", "\n", or "\r"
	TimeoutMs  int
}

type tcpClient struct {
	name              string
	lc                logger.LoggingClient
	reconnectInterval time.Duration
	cfg               asciiConfig

	opMu   sync.Mutex // serializes wire request/response exchanges for this device
	dialMu sync.Mutex // serializes dial attempts between background loop and callers

	stateMu      sync.Mutex // leaf lock protecting connection state fields (never held across I/O)
	closed       bool
	conn         net.Conn
	reader       *bufio.Reader
	dirty        bool // set after a read timeout; next exchange drains late bytes without closing TCP
	lastDialFail time.Time
	lastDialErr  error

	ctx         context.Context
	cancel      context.CancelFunc
	reconnectCh chan struct{}
	doneCh      chan struct{}
	stopOnce    sync.Once
}

// Driver implements EdgeX ProtocolDriver for general request/response ASCII TCP instruments
// driven declaratively by Go regular expressions and Go text/template write templates.
type Driver struct {
	lc                logger.LoggingClient
	sdk               interfaces.DeviceServiceSDK
	reconnectInterval time.Duration

	mu      sync.Mutex
	clients map[string]*tcpClient

	regexMu    sync.RWMutex
	regexCache map[string]*regexp.Regexp

	tplMu    sync.RWMutex
	tplCache map[string]*template.Template
}

// NewDriver constructs an ASCII stream ProtocolDriver.
func NewDriver() *Driver {
	return &Driver{
		reconnectInterval: defaultReconnectInterval,
		clients:           make(map[string]*tcpClient),
		regexCache:        make(map[string]*regexp.Regexp),
		tplCache:          make(map[string]*template.Template),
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
	if d.sdk == nil {
		return nil
	}
	for _, dev := range d.sdk.Devices() {
		if _, ok := dev.Protocols[protocolName]; !ok {
			continue
		}
		if err := d.AddDevice(dev.Name, dev.Protocols, dev.AdminState); err != nil && d.lc != nil {
			d.lc.Warnf("failed to initialize %s client for device %q: %v", protocolName, dev.Name, err)
		}
	}
	return nil
}

func (d *Driver) Stop(force bool) error {
	d.mu.Lock()
	clients := make([]*tcpClient, 0, len(d.clients))
	for name, tc := range d.clients {
		clients = append(clients, tc)
		delete(d.clients, name)
	}
	d.mu.Unlock()

	for _, tc := range clients {
		tc.close()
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
	if existing != nil && existing.cfg == cfg && !existing.isClosed() {
		d.mu.Unlock()
		return nil
	}
	tc := d.newTCPClient(deviceName, cfg)
	d.clients[deviceName] = tc
	d.mu.Unlock()

	if existing != nil {
		existing.close()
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
		tc.close()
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

	type readOp struct {
		req     dsModels.CommandRequest
		cmd     string
		re      *regexp.Regexp
		pattern string
	}
	ops := make([]readOp, len(reqs))
	for i, req := range reqs {
		readCmd, err := requiredAttr(req, "readCommand")
		if err != nil {
			return nil, err
		}
		var re *regexp.Regexp
		pattern := optionalAttr(req, "readRegex")
		if pattern != "" {
			re, err = d.compileRegex(pattern)
			if err != nil {
				return nil, fmt.Errorf("resource %q invalid readRegex %q: %w", req.DeviceResourceName, pattern, err)
			}
		}
		ops[i] = readOp{
			req:     req,
			cmd:     readCmd,
			re:      re,
			pattern: pattern,
		}
	}

	results := make([]*dsModels.CommandValue, 0, len(ops))
	err = d.withClient(deviceName, cfg, func(tc *tcpClient) error {
		// Coalesce identical readCommands within a single batch so multi-field
		// instrument responses (e.g., all channels, relay status bitmasks, versions)
		// only perform one wire exchange per batch.
		batchCache := make(map[string]string, len(ops))
		for _, op := range ops {
			line, cached := batchCache[op.cmd]
			if !cached {
				var err error
				line, err = tc.exchange(op.cmd)
				if err != nil {
					return fmt.Errorf("resource %q read exchange %q: %w", op.req.DeviceResourceName, op.cmd, err)
				}
				batchCache[op.cmd] = line
			}

			matched := line
			if op.re != nil {
				var err error
				matched, err = extractRegexValue(op.re, line)
				if err != nil {
					return fmt.Errorf("resource %q regex %q on line %q: %w", op.req.DeviceResourceName, op.pattern, line, err)
				}
			}

			typedVal, err := parseValue(op.req.Type, matched)
			if err != nil {
				return fmt.Errorf("resource %q parse %q as %s: %w", op.req.DeviceResourceName, matched, op.req.Type, err)
			}

			cv, err := dsModels.NewCommandValue(op.req.DeviceResourceName, op.req.Type, typedVal)
			if err != nil {
				return fmt.Errorf("resource %q create CommandValue: %w", op.req.DeviceResourceName, err)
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
		cmd   string
		ackRe *regexp.Regexp
	}
	ops := make([]writeOp, len(reqs))
	for i, req := range reqs {
		tplStr, err := requiredAttr(req, "writeTemplate")
		if err != nil {
			return err
		}
		val, valStr, err := extractParamValue(req.Type, params[i])
		if err != nil {
			return fmt.Errorf("resource %q extract write value: %w", req.DeviceResourceName, err)
		}
		if strings.ContainsAny(valStr, "\r\n") {
			return fmt.Errorf("resource %q write value contains illegal line terminator character", req.DeviceResourceName)
		}
		rendered, err := d.renderWriteTemplate(tplStr, val, valStr)
		if err != nil {
			return fmt.Errorf("resource %q render writeTemplate %q: %w", req.DeviceResourceName, tplStr, err)
		}
		if strings.ContainsAny(rendered, "\r\n") {
			return fmt.Errorf("resource %q rendered write command contains illegal line terminator character", req.DeviceResourceName)
		}
		var ackRe *regexp.Regexp
		if ackPattern := optionalAttr(req, "writeAckRegex"); ackPattern != "" {
			ackRe, err = d.compileRegex(ackPattern)
			if err != nil {
				return fmt.Errorf("resource %q invalid writeAckRegex %q: %w", req.DeviceResourceName, ackPattern, err)
			}
		}
		ops[i] = writeOp{
			cmd:   rendered,
			ackRe: ackRe,
		}
	}

	return d.withClient(deviceName, cfg, func(tc *tcpClient) error {
		for i, op := range ops {
			// Always read one reply line to keep the TCP line stream synchronized.
			// Never auto-retry commands; message-level retries belong to callers/AutoEvents.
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

func (d *Driver) compileTemplate(tplStr string) (*template.Template, error) {
	d.tplMu.RLock()
	tpl, ok := d.tplCache[tplStr]
	d.tplMu.RUnlock()
	if ok {
		return tpl, nil
	}
	compiled, err := template.New("write").Option("missingkey=error").Parse(tplStr)
	if err != nil {
		return nil, err
	}
	d.tplMu.Lock()
	if d.tplCache == nil {
		d.tplCache = make(map[string]*template.Template)
	}
	d.tplCache[tplStr] = compiled
	d.tplMu.Unlock()
	return compiled, nil
}

func (d *Driver) renderWriteTemplate(tplStr string, val any, defaultStr string) (string, error) {
	if strings.Contains(tplStr, "{{") {
		tpl, err := d.compileTemplate(tplStr)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		if err := tpl.Execute(&b, val); err != nil {
			return "", err
		}
		return b.String(), nil
	}
	if strings.Contains(tplStr, "{value}") {
		return strings.ReplaceAll(tplStr, "{value}", defaultStr), nil
	}
	return tplStr, nil
}

func (d *Driver) newTCPClient(deviceName string, cfg asciiConfig) *tcpClient {
	interval := d.reconnectInterval
	if interval <= 0 {
		interval = defaultReconnectInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	tc := &tcpClient{
		name:              deviceName,
		lc:                d.lc,
		reconnectInterval: interval,
		cfg:               cfg,
		ctx:               ctx,
		cancel:            cancel,
		reconnectCh:       make(chan struct{}, 1),
		doneCh:            make(chan struct{}),
	}
	go tc.maintainConnection()
	return tc
}

func (d *Driver) getOrCreateClient(deviceName string, cfg asciiConfig) *tcpClient {
	d.mu.Lock()
	if d.clients == nil {
		d.clients = make(map[string]*tcpClient)
	}
	tc, ok := d.clients[deviceName]
	var replaced *tcpClient
	if !ok || tc.isClosed() || tc.cfg != cfg {
		if ok {
			replaced = tc
		}
		tc = d.newTCPClient(deviceName, cfg)
		d.clients[deviceName] = tc
	}
	d.mu.Unlock()

	if replaced != nil {
		replaced.close()
	}
	return tc
}

func (d *Driver) withClient(deviceName string, cfg asciiConfig, fn func(*tcpClient) error) error {
	tc := d.getOrCreateClient(deviceName, cfg)
	tc.opMu.Lock()
	defer tc.opMu.Unlock()

	if err := tc.ensureConnected(); err != nil {
		return err
	}
	return fn(tc)
}

func (tc *tcpClient) maintainConnection() {
	defer close(tc.doneCh)
	for {
		select {
		case <-tc.ctx.Done():
			return
		default:
		}

		if !tc.isConnected() {
			if err := tc.tryDial(); err != nil {
				if tc.ctx.Err() != nil {
					return
				}
				tc.logWarn("ascii-tcp %q (%s:%d) connect failed: %v; retrying in %s",
					tc.name, tc.cfg.Host, tc.cfg.Port, err, tc.reconnectInterval)
				timer := time.NewTimer(tc.reconnectInterval)
				select {
				case <-tc.ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				continue
			}
			tc.logInfo("ascii-tcp %q connected to %s:%d", tc.name, tc.cfg.Host, tc.cfg.Port)
		}

		// Connected: stay idle until a transport disconnect is signaled or client stops.
		select {
		case <-tc.ctx.Done():
			return
		case <-tc.reconnectCh:
		}
	}
}

func (tc *tcpClient) ensureConnected() error {
	tc.stateMu.Lock()
	if tc.closed {
		tc.stateMu.Unlock()
		return fmt.Errorf("device %q client was closed or replaced", tc.name)
	}
	if tc.conn != nil {
		tc.stateMu.Unlock()
		return nil
	}
	lastFail := tc.lastDialFail
	lastErr := tc.lastDialErr
	tc.stateMu.Unlock()

	// If the background supervisor already failed recently, fail fast instead of
	// hammering the unreachable endpoint on every AutoEvent tick.
	if !lastFail.IsZero() && time.Since(lastFail) < tc.reconnectInterval {
		return fmt.Errorf("device %q not connected (reconnecting every %s): %w", tc.name, tc.reconnectInterval, lastErr)
	}
	return tc.tryDial()
}

func (tc *tcpClient) tryDial() error {
	tc.dialMu.Lock()
	defer tc.dialMu.Unlock()

	tc.stateMu.Lock()
	if tc.closed {
		tc.stateMu.Unlock()
		return fmt.Errorf("device %q client was closed", tc.name)
	}
	if tc.conn != nil {
		tc.stateMu.Unlock()
		return nil
	}
	tc.stateMu.Unlock()

	addr := net.JoinHostPort(tc.cfg.Host, strconv.Itoa(tc.cfg.Port))
	dialer := &net.Dialer{
		Timeout:   time.Duration(tc.cfg.TimeoutMs) * time.Millisecond,
		KeepAlive: tcpKeepAliveInterval,
	}
	conn, err := dialer.DialContext(tc.ctx, "tcp", addr)
	if err != nil {
		wrapped := fmt.Errorf("dial %s %s: %w", protocolName, addr, err)
		tc.stateMu.Lock()
		tc.lastDialFail = time.Now()
		tc.lastDialErr = wrapped
		tc.stateMu.Unlock()
		return wrapped
	}

	tc.stateMu.Lock()
	if tc.closed || tc.conn != nil {
		tc.stateMu.Unlock()
		_ = conn.Close()
		return nil
	}
	tc.conn = conn
	tc.reader = bufio.NewReader(conn)
	tc.dirty = false
	tc.lastDialFail = time.Time{}
	tc.lastDialErr = nil
	tc.stateMu.Unlock()
	return nil
}

// exchange sends one command and reads one terminated reply line.
// It only closes the TCP socket on real transport/I/O errors (EOF, reset, write failure).
// Read timeouts mark the stream dirty so late bytes are drained before the next exchange
// without tearing down a healthy TCP connection.
func (tc *tcpClient) exchange(command string) (string, error) {
	conn, reader, dirty, err := tc.snapshotConn()
	if err != nil {
		return "", err
	}

	if dirty {
		if err := tc.drainStale(conn, reader); err != nil {
			tc.dropConn(conn)
			return "", err
		}
		tc.setDirty(false)
	}

	timeout := time.Duration(tc.cfg.TimeoutMs) * time.Millisecond
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		tc.dropConn(conn)
		return "", err
	}

	payload := command + tc.cfg.Terminator
	if _, err := conn.Write([]byte(payload)); err != nil {
		tc.dropConn(conn)
		return "", err
	}

	line, err := readLineWithTerm(reader, tc.cfg.Terminator)
	if err != nil {
		if isTimeoutErr(err) {
			// Device did not answer in time. Keep TCP open, flag stream dirty so any
			// late reply is drained before the next command, and never auto-resend.
			tc.setDirty(true)
			_ = conn.SetDeadline(time.Time{})
			return "", err
		}
		tc.dropConn(conn)
		return "", err
	}
	_ = conn.SetDeadline(time.Time{})
	return line, nil
}

// drainStale discards any late bytes left in the buffer or kernel receive queue after
// a previous read timeout. Returns non-nil only if the TCP connection itself died.
func (tc *tcpClient) drainStale(conn net.Conn, reader *bufio.Reader) error {
	if n := reader.Buffered(); n > 0 {
		if _, err := reader.Discard(n); err != nil {
			return err
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(staleDrainTimeout)); err != nil {
		return err
	}
	var buf [256]byte
	for {
		_, err := reader.Read(buf[:])
		if err != nil {
			if isTimeoutErr(err) {
				_ = conn.SetReadDeadline(time.Time{})
				return nil
			}
			return err
		}
	}
}

func (tc *tcpClient) snapshotConn() (net.Conn, *bufio.Reader, bool, error) {
	tc.stateMu.Lock()
	defer tc.stateMu.Unlock()
	if tc.closed {
		return nil, nil, false, fmt.Errorf("device %q client closed", tc.name)
	}
	if tc.conn == nil {
		return nil, nil, false, fmt.Errorf("device %q not connected", tc.name)
	}
	return tc.conn, tc.reader, tc.dirty, nil
}

func (tc *tcpClient) setDirty(dirty bool) {
	tc.stateMu.Lock()
	tc.dirty = dirty
	tc.stateMu.Unlock()
}

func (tc *tcpClient) isConnected() bool {
	tc.stateMu.Lock()
	defer tc.stateMu.Unlock()
	return !tc.closed && tc.conn != nil
}

func (tc *tcpClient) isClosed() bool {
	tc.stateMu.Lock()
	defer tc.stateMu.Unlock()
	return tc.closed
}

// dropConn closes the broken socket and wakes the background reconnect loop.
func (tc *tcpClient) dropConn(broken net.Conn) {
	tc.stateMu.Lock()
	if tc.conn == broken && tc.conn != nil {
		_ = tc.conn.Close()
		tc.conn = nil
		tc.reader = nil
		tc.dirty = false
	}
	closed := tc.closed
	tc.stateMu.Unlock()

	if !closed {
		select {
		case tc.reconnectCh <- struct{}{}:
		default:
		}
	}
}

func (tc *tcpClient) close() {
	tc.stopOnce.Do(func() {
		tc.stateMu.Lock()
		tc.closed = true
		conn := tc.conn
		tc.conn = nil
		tc.reader = nil
		tc.stateMu.Unlock()

		tc.cancel()
		if conn != nil {
			_ = conn.Close()
		}
		<-tc.doneCh
	})
}

func (tc *tcpClient) logInfo(msg string, args ...any) {
	if tc.lc != nil {
		tc.lc.Infof(msg, args...)
	}
}

func (tc *tcpClient) logWarn(msg string, args ...any) {
	if tc.lc != nil {
		tc.lc.Warnf(msg, args...)
	}
}

func isTimeoutErr(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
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
	line := strings.TrimRight(raw, "\r\n")
	if term == "\r" {
		line = strings.TrimLeft(line, "\n")
	}
	return line, nil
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
	if valueType == common.ValueTypeString {
		return raw, nil
	}
	s := strings.TrimSpace(raw)
	switch valueType {
	case common.ValueTypeFloat32:
		v, err := strconv.ParseFloat(s, 32)
		if err != nil {
			return nil, err
		}
		return float32(v), nil
	case common.ValueTypeFloat64:
		return strconv.ParseFloat(s, 64)
	case common.ValueTypeInt8:
		v, err := strconv.ParseInt(s, 10, 8)
		return int8(v), err
	case common.ValueTypeInt16:
		v, err := strconv.ParseInt(s, 10, 16)
		return int16(v), err
	case common.ValueTypeInt32:
		v, err := strconv.ParseInt(s, 10, 32)
		return int32(v), err
	case common.ValueTypeInt64:
		return strconv.ParseInt(s, 10, 64)
	case common.ValueTypeUint8:
		v, err := strconv.ParseUint(s, 10, 8)
		return uint8(v), err
	case common.ValueTypeUint16:
		v, err := strconv.ParseUint(s, 10, 16)
		return uint16(v), err
	case common.ValueTypeUint32:
		v, err := strconv.ParseUint(s, 10, 32)
		return uint32(v), err
	case common.ValueTypeUint64:
		return strconv.ParseUint(s, 10, 64)
	case common.ValueTypeBool:
		return strconv.ParseBool(s)
	default:
		return nil, fmt.Errorf("unsupported valueType %q", valueType)
	}
}

func extractParamValue(valueType string, param *dsModels.CommandValue) (any, string, error) {
	if param == nil {
		return nil, "", fmt.Errorf("nil command value")
	}
	switch valueType {
	case common.ValueTypeFloat32:
		v, err := param.Float32Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatFloat(float64(v), 'f', -1, 32), nil
	case common.ValueTypeFloat64:
		v, err := param.Float64Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatFloat(v, 'f', -1, 64), nil
	case common.ValueTypeInt8:
		v, err := param.Int8Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatInt(int64(v), 10), nil
	case common.ValueTypeInt16:
		v, err := param.Int16Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatInt(int64(v), 10), nil
	case common.ValueTypeInt32:
		v, err := param.Int32Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatInt(int64(v), 10), nil
	case common.ValueTypeInt64:
		v, err := param.Int64Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatInt(v, 10), nil
	case common.ValueTypeUint8:
		v, err := param.Uint8Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatUint(uint64(v), 10), nil
	case common.ValueTypeUint16:
		v, err := param.Uint16Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatUint(uint64(v), 10), nil
	case common.ValueTypeUint32:
		v, err := param.Uint32Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatUint(uint64(v), 10), nil
	case common.ValueTypeUint64:
		v, err := param.Uint64Value()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatUint(v, 10), nil
	case common.ValueTypeBool:
		v, err := param.BoolValue()
		if err != nil {
			return nil, "", err
		}
		return v, strconv.FormatBool(v), nil
	case common.ValueTypeString:
		v, err := param.StringValue()
		if err != nil {
			return nil, "", err
		}
		return v, v, nil
	default:
		return nil, "", fmt.Errorf("unsupported valueType %q", valueType)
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
