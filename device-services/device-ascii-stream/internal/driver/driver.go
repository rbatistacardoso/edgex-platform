package driver

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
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
	defaultRequestTimeoutMs  = 30000
	defaultTerminator        = "CRLF"
	semicolonFF              = ";FF"
	defaultReconnectInterval = 5 * time.Second
	tcpKeepAliveInterval     = 15 * time.Second
	maxFrameBytes            = 64 * 1024
	// How long the pre-send check waits to see whether anything arrived. It adds about this
	// much to each command when the connection is quiet, which is the normal case.
	preSendCheckWindow = time.Millisecond
	// Placeholder a profile attribute may use for the device's own Address.
	addressPlaceholder = "{address}"
)

// An Address is pasted into commands and patterns, so it may only hold plain characters.
var validAddress = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type asciiConfig struct {
	Host             string
	Port             int
	Terminator       string // Wire bytes, not the configuration enum.
	TimeoutMs        int
	RequestTimeoutMs int
	Address          string // Optional instrument address that replaces {address} in profile attributes.
}

type tcpClient struct {
	name              string
	lc                logger.LoggingClient
	reconnectInterval time.Duration
	cfg               asciiConfig

	session  chan struct{} // serializes wire request/response exchanges for this device
	dialSlot chan struct{} // serializes dial attempts between background loop and callers

	stateMu      sync.Mutex // leaf lock protecting connection state fields (never held across I/O)
	closed       bool
	conn         net.Conn
	reader       *bufio.Reader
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
	if adminState == models.Locked {
		return d.RemoveDevice(deviceName, protocols)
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
	if len(reqs) == 0 {
		return []*dsModels.CommandValue{}, nil
	}
	started := time.Now()
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		return nil, err
	}

	type readOp struct {
		req dsModels.CommandRequest
		cmd string
		re  *regexp.Regexp
	}
	ops := make([]readOp, len(reqs))
	for i, req := range reqs {
		readCmd, err := requiredAttr(req, "readCommand")
		if err != nil {
			return nil, err
		}
		if readCmd, err = withAddress(readCmd, cfg.Address, false); err != nil {
			return nil, fmt.Errorf("resource %q readCommand: %w", req.DeviceResourceName, err)
		}
		re, err := d.resourceRegex(req, "readRegex", cfg.Address)
		if err != nil {
			return nil, fmt.Errorf("resource %q: %w", req.DeviceResourceName, err)
		}
		ops[i] = readOp{
			req: req,
			cmd: readCmd,
			re:  re,
		}
	}

	results := make([]*dsModels.CommandValue, 0, len(ops))
	err = d.withClient(deviceName, cfg, started, func(ctx context.Context, tc *tcpClient) error {
		// Coalesce identical readCommands within a single batch so multi-field
		// instrument responses (e.g., all channels, relay status bitmasks, versions)
		// only perform one wire exchange per batch.
		batchCache := make(map[string]string, len(ops))
		for _, op := range ops {
			line, cached := batchCache[op.cmd]
			if !cached {
				var err error
				line, err = tc.exchange(ctx, op.cmd, nil)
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
					return fmt.Errorf("resource %q regex %q on line %q: %w", op.req.DeviceResourceName, op.re, line, err)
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
	if len(reqs) == 0 {
		return nil
	}
	started := time.Now()
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		return err
	}

	ops := make([]writeOperation, len(reqs))
	for i, req := range reqs {
		tplStr, err := requiredAttr(req, "writeTemplate")
		if err != nil {
			return err
		}
		if tplStr, err = withAddress(tplStr, cfg.Address, false); err != nil {
			return fmt.Errorf("resource %q writeTemplate: %w", req.DeviceResourceName, err)
		}
		val, valStr, err := extractParamValue(req.Type, params[i])
		if err != nil {
			return fmt.Errorf("resource %q extract write value: %w", req.DeviceResourceName, err)
		}
		if containsWriteTerminator(valStr, cfg.Terminator) {
			return fmt.Errorf("resource %q write value contains illegal line terminator character", req.DeviceResourceName)
		}
		rendered, err := d.renderWriteTemplate(tplStr, val, valStr)
		if err != nil {
			return fmt.Errorf("resource %q render writeTemplate %q: %w", req.DeviceResourceName, tplStr, err)
		}
		if containsWriteTerminator(rendered, cfg.Terminator) {
			return fmt.Errorf("resource %q rendered write command contains illegal line terminator character", req.DeviceResourceName)
		}
		ops[i], err = d.prepareWrite(req, rendered, cfg)
		if err != nil {
			return fmt.Errorf("resource %q: %w", req.DeviceResourceName, err)
		}
	}

	return d.withClient(deviceName, cfg, started, func(ctx context.Context, tc *tcpClient) error {
		for i, op := range ops {
			if err := op.execute(ctx, tc); err != nil {
				return fmt.Errorf("resource %q: %d of %d batch operations completed before failure, %d subsequent operations skipped: %w",
					reqs[i].DeviceResourceName, i, len(ops), len(ops)-i-1, err)
			}
		}
		return nil
	})
}

type writeOperation struct {
	command              string
	ack, pending, verify *regexp.Regexp
	verifyCommand        string
}

// prepareWrite gathers everything one write needs (acknowledgement, interim and verification
// patterns) and checks that the profile combined them sensibly, before anything is sent.
// The device's Address replaces {address} in every one of these attributes.
func (d *Driver) prepareWrite(req dsModels.CommandRequest, command string, cfg asciiConfig) (writeOperation, error) {
	term := cfg.Terminator
	verifyCommand, err := withAddress(optionalAttr(req, "writeVerifyCommand"), cfg.Address, false)
	if err != nil {
		return writeOperation{}, fmt.Errorf("writeVerifyCommand: %w", err)
	}
	op := writeOperation{command: command, verifyCommand: verifyCommand}
	if op.ack, err = d.resourceRegex(req, "writeAckRegex", cfg.Address); err != nil {
		return op, err
	}
	if op.pending, err = d.resourceRegex(req, "writePendingRegex", cfg.Address); err != nil {
		return op, err
	}
	if op.verify, err = d.resourceRegex(req, "writeVerifyRegex", cfg.Address); err != nil {
		return op, err
	}
	if op.pending != nil && op.ack == nil {
		return op, errors.New("writePendingRegex requires writeAckRegex")
	}
	if (op.verifyCommand != "") != (op.verify != nil) {
		return op, errors.New("writeVerifyCommand and writeVerifyRegex must be configured together")
	}
	if containsWriteTerminator(op.verifyCommand, term) {
		return op, errors.New("writeVerifyCommand contains a message terminator")
	}
	return op, nil
}

func (op writeOperation) execute(ctx context.Context, tc *tcpClient) error {
	reply, err := tc.exchange(ctx, op.command, op.pending)
	if err != nil {
		return err
	}
	if op.ack != nil && !op.ack.MatchString(reply) {
		return fmt.Errorf("write ack mismatch: reply %q did not match %q", reply, op.ack)
	}
	if op.verify != nil {
		reply, err = tc.exchange(ctx, op.verifyCommand, nil)
		if err != nil {
			return fmt.Errorf("write sent, verification incomplete: %w", err)
		}
		if !op.verify.MatchString(reply) {
			return fmt.Errorf("write verification %q returned %q", op.verifyCommand, reply)
		}
	}
	return nil
}

// resourceRegex compiles the regular expression stored in a resource attribute, after putting
// the device's Address in place of {address}. A missing attribute means "no pattern".
func (d *Driver) resourceRegex(req dsModels.CommandRequest, key, address string) (*regexp.Regexp, error) {
	pattern := optionalAttr(req, key)
	if pattern == "" {
		return nil, nil
	}
	pattern, err := withAddress(pattern, address, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	re, err := d.compileRegex(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid %s %q: %w", key, pattern, err)
	}
	return re, nil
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
		session:           make(chan struct{}, 1),
		dialSlot:          make(chan struct{}, 1),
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

func acquire(ctx context.Context, slot chan struct{}) error {
	select {
	case slot <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-slot
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Driver) withClient(deviceName string, cfg asciiConfig, started time.Time, fn func(context.Context, *tcpClient) error) error {
	tc := d.getOrCreateClient(deviceName, cfg)
	ctx, cancel := context.WithDeadline(tc.ctx, started.Add(time.Duration(cfg.RequestTimeoutMs)*time.Millisecond))
	defer cancel()

	queued := time.Now()
	if err := acquire(ctx, tc.session); err != nil {
		return fmt.Errorf("device %q waiting for session (%s), no command sent: %w", deviceName, time.Since(queued), err)
	}
	defer func() { <-tc.session }()
	if tc.lc != nil {
		tc.lc.Debugf("ascii-tcp %q session wait %s", deviceName, time.Since(queued))
	}
	if err := tc.ensureConnected(ctx); err != nil {
		return fmt.Errorf("no command sent: %w", err)
	}
	return fn(ctx, tc)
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
			if err := tc.tryDial(tc.ctx); err != nil {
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

func (tc *tcpClient) ensureConnected(ctx context.Context) error {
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
	return tc.tryDial(ctx)
}

func (tc *tcpClient) tryDial(ctx context.Context) error {
	if err := acquire(ctx, tc.dialSlot); err != nil {
		return err
	}
	defer func() { <-tc.dialSlot }()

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
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wrapped := fmt.Errorf("dial %s %s: %w", protocolName, addr, err)
		tc.stateMu.Lock()
		tc.lastDialFail = time.Now()
		tc.lastDialErr = wrapped
		tc.stateMu.Unlock()
		return wrapped
	}

	tc.stateMu.Lock()
	if tc.closed {
		tc.stateMu.Unlock()
		_ = conn.Close()
		return fmt.Errorf("device %q client was closed", tc.name)
	}
	if tc.conn != nil {
		tc.stateMu.Unlock()
		_ = conn.Close()
		return nil
	}
	tc.conn = conn
	tc.reader = bufio.NewReader(conn)
	tc.lastDialFail = time.Time{}
	tc.lastDialErr = nil
	tc.stateMu.Unlock()
	return nil
}

// exchange sends one command and returns the instrument's reply. The caller must hold the
// device session, so no other command can use the connection meanwhile.
//
// Before sending, readyConn makes sure the connection is quiet and alive. After sending,
// exchange reads one reply; if that reply matches pending (an interim answer such as
// "PENDING"), it reads one more line on the same connection for the final answer. Sending
// and both replies share one deadline: TimeoutMs, or less if the request budget runs out
// first. If anything goes wrong after the command was sent, the connection is closed, so a
// reply that arrives late can never be taken as the answer to the next command.
func (tc *tcpClient) exchange(ctx context.Context, command string, pending *regexp.Regexp) (string, error) {
	start := time.Now()
	if tc.lc != nil {
		defer func() { tc.lc.Debugf("ascii-tcp %q exchange duration %s", tc.name, time.Since(start)) }()
	}
	deadline := start.Add(time.Duration(tc.cfg.TimeoutMs) * time.Millisecond)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if !deadline.After(start) {
		return "", fmt.Errorf("command not sent: %w", context.DeadlineExceeded)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("command not sent: %w", err)
	}
	conn, reader, err := tc.readyConn(ctx, deadline)
	if err != nil {
		return "", fmt.Errorf("command not sent: %w", err)
	}
	// From here on the whole exchange (send, interim reply, final reply) shares one deadline.
	// This also replaces the short read deadline left behind by the pre-send check.
	if err := conn.SetDeadline(deadline); err != nil {
		tc.dropConn(conn)
		return "", fmt.Errorf("command not sent: %w", err)
	}
	if _, err := conn.Write([]byte(command + tc.cfg.Terminator)); err != nil {
		tc.dropConn(conn)
		return "", fmt.Errorf("send failed, instrument outcome unknown: %w", err)
	}
	line, err := readLineWithTerm(reader, tc.cfg.Terminator)
	if err == nil && pending != nil && pending.MatchString(line) {
		interim := line
		line, err = readLineWithTerm(reader, tc.cfg.Terminator)
		if err == nil && pending.MatchString(line) {
			err = fmt.Errorf("repeated interim reply %q", line)
		}
		if err != nil {
			err = fmt.Errorf("waiting for final reply after %q: %w", interim, err)
		}
	}
	if err != nil {
		tc.dropConn(conn)
		return "", fmt.Errorf("incomplete reply, connection closed, instrument outcome unknown: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return line, nil
}

// readyConn hands the caller a connection that is safe to send a command on.
//
// Replies carry no request ID, so the driver pairs them with commands by order: the next
// line that arrives is taken as the answer to the command just sent. That only works if
// the connection is quiet and alive at the moment of sending. readyConn checks this first:
//
//   - Text already waiting (an extra line, an echo, a greeting) cannot be the answer to a
//     command that has not been sent yet. It is logged and thrown away, so it never shifts
//     the replies of the commands that follow.
//   - A connection the instrument or the network has already closed is replaced by a new
//     one. This is safe even for writes, because nothing has been sent yet.
//
// It replaces the connection at most once per command. If the new connection is also
// unusable, the command fails without being sent.
func (tc *tcpClient) readyConn(ctx context.Context, deadline time.Time) (net.Conn, *bufio.Reader, error) {
	for attempt := 1; ; attempt++ {
		conn, reader, err := tc.snapshotConn()
		if err != nil {
			return nil, nil, err
		}
		discarded, err := checkBeforeSend(conn, reader)
		if len(discarded) > 0 {
			tc.logWarn("ascii-tcp %q discarded %d unexpected bytes received before sending a command: %q",
				tc.name, len(discarded), preview(discarded))
		}
		if err == nil {
			return conn, reader, nil
		}
		tc.dropConn(conn)
		if attempt == 2 {
			return nil, nil, fmt.Errorf("new connection also unusable: %w", err)
		}
		tc.logInfo("ascii-tcp %q connection unusable before sending (%v); reconnecting", tc.name, err)
		// The reconnect must fit in the time this exchange has left.
		dialCtx, cancel := context.WithDeadline(ctx, deadline)
		dialErr := tc.tryDial(dialCtx)
		cancel()
		if dialErr != nil {
			return nil, nil, fmt.Errorf("%v; reconnect failed: %w", err, dialErr)
		}
	}
}

// checkBeforeSend reads whatever the instrument sent while no command was waiting, without
// waiting for more, and returns it so the caller can log and drop it. It returns an error
// when the connection turns out to be closed or the instrument will not stop talking.
func checkBeforeSend(conn net.Conn, reader *bufio.Reader) ([]byte, error) {
	// A short read deadline turns each read below into a quick look: "is anything there?".
	// It must lie in the future: with a deadline already in the past, Go gives up before
	// asking the operating system, and bytes it has already received would go unseen.
	if err := conn.SetReadDeadline(time.Now().Add(preSendCheckWindow)); err != nil {
		return nil, err
	}
	var discarded []byte
	for {
		// Peek returns at once if the reader already holds bytes; otherwise it asks the
		// connection and waits at most until the deadline above.
		_, err := reader.Peek(1)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return discarded, nil // Quiet and alive: the normal case.
		}
		if err != nil {
			// EOF or a reset: the instrument or the network closed the connection.
			return discarded, fmt.Errorf("connection closed by the instrument or the network: %w", err)
		}
		waiting := reader.Buffered()
		if len(discarded)+waiting > maxFrameBytes {
			return discarded, fmt.Errorf("instrument sent more than %d bytes without being asked", maxFrameBytes)
		}
		chunk, _ := reader.Peek(waiting) // Cannot fail: these bytes are already in the reader.
		discarded = append(discarded, chunk...)
		_, _ = reader.Discard(waiting)
	}
}

// preview shortens discarded text for the log, so a chatty instrument cannot flood it.
func preview(b []byte) string {
	const limit = 200
	if len(b) > limit {
		return string(b[:limit]) + "..."
	}
	return string(b)
}

func (tc *tcpClient) snapshotConn() (net.Conn, *bufio.Reader, error) {
	tc.stateMu.Lock()
	defer tc.stateMu.Unlock()
	if tc.closed {
		return nil, nil, fmt.Errorf("device %q client closed", tc.name)
	}
	if tc.conn == nil {
		return nil, nil, fmt.Errorf("device %q not connected", tc.name)
	}
	return tc.conn, tc.reader, nil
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

func containsWriteTerminator(s, term string) bool {
	return strings.ContainsAny(s, "\r\n") || strings.Contains(s, term)
}

func readLineWithTerm(r *bufio.Reader, term string) (string, error) {
	if term == semicolonFF {
		termBytes := []byte(term)
		frame := make([]byte, 0, 256)
		for {
			b, err := r.ReadByte()
			if err != nil {
				return "", err
			}
			frame = append(frame, b)
			if len(frame) > maxFrameBytes {
				return "", fmt.Errorf("response frame exceeds %d bytes without %q terminator", maxFrameBytes, term)
			}
			if b == 'F' && bytes.HasSuffix(frame, termBytes) {
				return string(frame[:len(frame)-len(termBytes)]), nil
			}
		}
	}
	delim := byte('\n')
	if term == "\r" {
		delim = '\r'
	}
	var buf []byte
	for {
		chunk, err := r.ReadSlice(delim)
		if len(buf)+len(chunk) > maxFrameBytes {
			return "", fmt.Errorf("response line exceeds %d bytes without terminator", maxFrameBytes)
		}
		buf = append(buf, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return "", err
	}
	line := strings.TrimRight(string(buf), "\r\n")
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
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("non-finite float32 %q", s)
		}
		return float32(v), nil
	case common.ValueTypeFloat64:
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("non-finite float64 %q", s)
		}
		return v, nil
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
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, "", fmt.Errorf("non-finite float32 value")
		}
		return v, strconv.FormatFloat(float64(v), 'f', -1, 32), nil
	case common.ValueTypeFloat64:
		v, err := param.Float64Value()
		if err != nil {
			return nil, "", err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, "", fmt.Errorf("non-finite float64 value")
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

// withAddress puts the device's Address wherever a profile attribute says {address}, so one
// profile serves every unit of a model and each device only states its own address.
// Inside a regular expression (quote=true) the address is escaped to match literally.
// An attribute that asks for an address the device does not have is an error, so the driver
// never sends a command with the address missing.
func withAddress(attr, address string, quote bool) (string, error) {
	if !strings.Contains(attr, addressPlaceholder) {
		return attr, nil
	}
	if address == "" {
		return "", fmt.Errorf("uses %s but the device has no Address", addressPlaceholder)
	}
	if quote {
		address = regexp.QuoteMeta(address)
	}
	return strings.ReplaceAll(attr, addressPlaceholder, address), nil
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
	if err != nil || timeoutMs <= 0 || int64(timeoutMs) > math.MaxInt64/int64(time.Millisecond) {
		return asciiConfig{}, fmt.Errorf("invalid %s TimeoutMs: %v", protocolName, props["TimeoutMs"])
	}
	requestMs, err := propToInt(props["RequestTimeoutMs"], max(defaultRequestTimeoutMs, timeoutMs))
	if err != nil || requestMs <= 0 || int64(requestMs) > math.MaxInt64/int64(time.Millisecond) {
		return asciiConfig{}, fmt.Errorf("invalid %s RequestTimeoutMs: %v", protocolName, props["RequestTimeoutMs"])
	}
	// Address is optional: only instruments that are addressed on a shared line need it.
	address := strings.TrimSpace(propToString(props["Address"]))
	if address != "" && !validAddress.MatchString(address) {
		return asciiConfig{}, fmt.Errorf("invalid %s Address %q (letters, digits, '.', '_' and '-' only)", protocolName, address)
	}
	return asciiConfig{
		Address:          address,
		RequestTimeoutMs: requestMs,
		Host:             host,
		Port:             port,
		Terminator:       term,
		TimeoutMs:        timeoutMs,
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
	case "SEMICOLON_FF":
		return semicolonFF, nil
	default:
		return "", fmt.Errorf("invalid Terminator %q (must be CRLF, LF, CR, or SEMICOLON_FF)", enumVal)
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
		if math.IsNaN(val) || math.IsInf(val, 0) || val != math.Trunc(val) {
			return 0, fmt.Errorf("non-integer number %v", val)
		}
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
