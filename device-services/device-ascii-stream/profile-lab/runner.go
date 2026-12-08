package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/edgex-fleet/edgex-platform/device-services/device-ascii-stream/internal/driver"
	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
	"gopkg.in/yaml.v3"
)

// Profile is the part of an EdgeX v4 device profile the ASCII driver uses.
type Profile struct {
	Name            string     `yaml:"name"`
	DeviceResources []Resource `yaml:"deviceResources"`
	DeviceCommands  []Command  `yaml:"deviceCommands"`
}

type Resource struct {
	Name       string         `yaml:"name"`
	Attributes map[string]any `yaml:"attributes"`
	Properties struct {
		ValueType string `yaml:"valueType"`
		ReadWrite string `yaml:"readWrite"`
	} `yaml:"properties"`
}

type Command struct {
	Name               string `yaml:"name"`
	ReadWrite          string `yaml:"readWrite"`
	ResourceOperations []struct {
		DeviceResource string `yaml:"deviceResource"`
	} `yaml:"resourceOperations"`
}

func LoadProfile(path string) (*Profile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Profile
	if err := yaml.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("YAML: %w", err)
	}
	return &p, nil
}

func (p *Profile) resource(name string) *Resource {
	for i := range p.DeviceResources {
		if p.DeviceResources[i].Name == name {
			return &p.DeviceResources[i]
		}
	}
	return nil
}

func (p *Profile) command(name string) *Command {
	for i := range p.DeviceCommands {
		if p.DeviceCommands[i].Name == name {
			return &p.DeviceCommands[i]
		}
	}
	return nil
}

var valueTypes = map[string]bool{
	common.ValueTypeString: true, common.ValueTypeBool: true,
	common.ValueTypeFloat32: true, common.ValueTypeFloat64: true,
	common.ValueTypeInt8: true, common.ValueTypeInt16: true, common.ValueTypeInt32: true, common.ValueTypeInt64: true,
	common.ValueTypeUint8: true, common.ValueTypeUint16: true, common.ValueTypeUint32: true, common.ValueTypeUint64: true,
}

var knownAttrs = map[string]bool{
	"readCommand": true, "readRegex": true, "writeTemplate": true, "writeAckRegex": true,
	"writePendingRegex": true, "writeVerifyCommand": true, "writeVerifyRegex": true,
}

// Check lists what the driver or EdgeX would reject, without touching the
// instrument. An empty result means the profile is structurally usable.
func (p *Profile) Check() []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if p.Name == "" {
		add("profile has no name")
	}
	if len(p.DeviceResources) == 0 {
		add("profile has no deviceResources")
	}
	seen := map[string]bool{}
	for _, r := range p.DeviceResources {
		if r.Name == "" {
			add("a deviceResource has no name")
			continue
		}
		if seen[r.Name] {
			add("resource %q is defined twice", r.Name)
		}
		seen[r.Name] = true
		if !valueTypes[r.Properties.ValueType] {
			add("resource %q: valueType %q is not supported by the ASCII driver", r.Name, r.Properties.ValueType)
		}
		rw := r.Properties.ReadWrite
		if rw != "R" && rw != "W" && rw != "RW" && rw != "WR" {
			add("resource %q: readWrite must be R, W or RW, got %q", r.Name, rw)
		}
		for k := range r.Attributes {
			if !knownAttrs[k] {
				add("resource %q: attribute %q is not used by the ASCII driver (typo?)", r.Name, k)
			}
		}
		if strings.Contains(rw, "R") && attr(r, "readCommand") == "" {
			add("resource %q: readable but has no readCommand", r.Name)
		}
		if strings.Contains(rw, "W") && attr(r, "writeTemplate") == "" {
			add("resource %q: writable but has no writeTemplate", r.Name)
		}
		for _, k := range []string{"readRegex", "writeAckRegex", "writePendingRegex", "writeVerifyRegex"} {
			if v := attr(r, k); v != "" {
				if _, err := regexp.Compile(v); err != nil {
					add("resource %q: %s does not compile: %v", r.Name, k, err)
				}
			}
		}
		if t := attr(r, "writeTemplate"); strings.Contains(t, "{{") {
			if _, err := template.New("w").Parse(t); err != nil {
				add("resource %q: writeTemplate does not parse: %v", r.Name, err)
			}
		}
		if attr(r, "writePendingRegex") != "" && attr(r, "writeAckRegex") == "" {
			add("resource %q: writePendingRegex requires writeAckRegex", r.Name)
		}
		if (attr(r, "writeVerifyCommand") == "") != (attr(r, "writeVerifyRegex") == "") {
			add("resource %q: writeVerifyCommand and writeVerifyRegex must be set together", r.Name)
		}
	}
	for _, c := range p.DeviceCommands {
		if len(c.ResourceOperations) == 0 {
			add("deviceCommand %q has no resourceOperations", c.Name)
		}
		for _, op := range c.ResourceOperations {
			r := p.resource(op.DeviceResource)
			if r == nil {
				add("deviceCommand %q uses unknown resource %q", c.Name, op.DeviceResource)
				continue
			}
			if strings.Contains(c.ReadWrite, "R") && !strings.Contains(r.Properties.ReadWrite, "R") {
				add("deviceCommand %q is readable but resource %q is not", c.Name, r.Name)
			}
		}
	}
	return problems
}

func attr(r Resource, key string) string {
	if v, ok := r.Attributes[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// DeviceSettings is the ascii-tcp protocol block of a device definition.
type DeviceSettings struct {
	Terminator string
	TimeoutMs  int
}

// Runner drives the real ASCII driver code against the tap, the way the
// device service does inside EdgeX (without the SDK's value transforms).
type Runner struct {
	Host string
	Port string
	Log  *WireLog

	mu     sync.Mutex
	drv    *driver.Driver
	calls  int
	Writes bool
}

const labDevice = "lab-device"

func NewRunner(tapAddr string, log *WireLog) (*Runner, error) {
	host, port, err := net.SplitHostPort(tapAddr)
	if err != nil {
		return nil, err
	}
	return &Runner{Host: host, Port: port, Log: log, drv: driver.NewDriver()}, nil
}

func (r *Runner) Close() { _ = r.drv.Stop(true) }

func (r *Runner) protocols(s DeviceSettings) map[string]models.ProtocolProperties {
	p := models.ProtocolProperties{"Host": r.Host, "Port": r.Port}
	if s.Terminator != "" {
		p["Terminator"] = s.Terminator
	}
	if s.TimeoutMs > 0 {
		p["TimeoutMs"] = strconv.Itoa(s.TimeoutMs)
	}
	return map[string]models.ProtocolProperties{"ascii-tcp": p}
}

func request(res *Resource) dsModels.CommandRequest {
	return dsModels.CommandRequest{DeviceResourceName: res.Name, Attributes: res.Attributes, Type: res.Properties.ValueType}
}

// Read resolves target as a deviceCommand name or a deviceResource name, as
// core-command does, and reads it in one driver call.
func (r *Runner) Read(p *Profile, target string, s DeviceSettings) (string, error) {
	var reqs []dsModels.CommandRequest
	if c := p.command(target); c != nil {
		if !strings.Contains(c.ReadWrite, "R") {
			return "", fmt.Errorf("deviceCommand %q is not readable (readWrite %q)", target, c.ReadWrite)
		}
		for _, op := range c.ResourceOperations {
			res := p.resource(op.DeviceResource)
			if res == nil {
				return "", fmt.Errorf("deviceCommand %q uses unknown resource %q", target, op.DeviceResource)
			}
			reqs = append(reqs, request(res))
		}
	} else if res := p.resource(target); res != nil {
		if !strings.Contains(res.Properties.ReadWrite, "R") {
			return "", fmt.Errorf("resource %q is not readable (readWrite %q)", target, res.Properties.ReadWrite)
		}
		reqs = append(reqs, request(res))
	} else {
		return "", fmt.Errorf("%q is neither a deviceCommand nor a deviceResource of profile %q", target, p.Name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	n := r.calls
	r.Log.Note("executor action %d: READ %s (Terminator=%s TimeoutMs=%d)", n, target, orDefault(s.Terminator, "CRLF"), orDefaultInt(s.TimeoutMs, 2000))
	start := time.Now()
	vals, err := r.drv.HandleReadCommands(labDevice, r.protocols(s), reqs)
	if err != nil {
		r.Log.Note("executor action %d: READ failed after %s: %v", n, time.Since(start).Round(time.Millisecond), err)
		return "", err
	}
	var out []string
	for _, v := range vals {
		out = append(out, fmt.Sprintf("%s = %s (%s)", v.DeviceResourceName, v.ValueToString(), v.Type))
	}
	res := strings.Join(out, "\n")
	r.Log.Note("executor action %d: READ ok after %s: %s", n, time.Since(start).Round(time.Millisecond), strings.ReplaceAll(res, "\n", "; "))
	return res, nil
}

// Write sends value to one writable resource through the driver.
func (r *Runner) Write(p *Profile, resource, value string, s DeviceSettings) error {
	if !r.Writes {
		return errors.New("writes are disabled in this lab session (start it with --allow-writes)")
	}
	res := p.resource(resource)
	if res == nil {
		return fmt.Errorf("resource %q not found in profile %q", resource, p.Name)
	}
	if !strings.Contains(res.Properties.ReadWrite, "W") {
		return fmt.Errorf("resource %q is not writable (readWrite %q)", resource, res.Properties.ReadWrite)
	}
	typed, err := typedValue(res.Properties.ValueType, value)
	if err != nil {
		return fmt.Errorf("value %q for %s resource %q: %w", value, res.Properties.ValueType, resource, err)
	}
	cv, err := dsModels.NewCommandValue(res.Name, res.Properties.ValueType, typed)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	n := r.calls
	r.Log.Note("executor action %d: WRITE %s = %q (Terminator=%s TimeoutMs=%d)", n, resource, value, orDefault(s.Terminator, "CRLF"), orDefaultInt(s.TimeoutMs, 2000))
	err = r.drv.HandleWriteCommands(labDevice, r.protocols(s), []dsModels.CommandRequest{request(res)}, []*dsModels.CommandValue{cv})
	if err != nil {
		r.Log.Note("executor action %d: WRITE failed: %v", n, err)
		return err
	}
	r.Log.Note("executor action %d: WRITE ok", n)
	return nil
}

func typedValue(valueType, s string) (any, error) {
	s = strings.TrimSpace(s)
	bits := func(t string) int {
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(t, "Uint"), "Int"))
		return n
	}
	switch valueType {
	case common.ValueTypeString:
		return s, nil
	case common.ValueTypeBool:
		return strconv.ParseBool(s)
	case common.ValueTypeFloat32:
		v, err := strconv.ParseFloat(s, 32)
		return float32(v), err
	case common.ValueTypeFloat64:
		return strconv.ParseFloat(s, 64)
	case common.ValueTypeInt8, common.ValueTypeInt16, common.ValueTypeInt32, common.ValueTypeInt64:
		v, err := strconv.ParseInt(s, 10, bits(valueType))
		if err != nil {
			return nil, err
		}
		switch valueType {
		case common.ValueTypeInt8:
			return int8(v), nil
		case common.ValueTypeInt16:
			return int16(v), nil
		case common.ValueTypeInt32:
			return int32(v), nil
		}
		return v, nil
	case common.ValueTypeUint8, common.ValueTypeUint16, common.ValueTypeUint32, common.ValueTypeUint64:
		v, err := strconv.ParseUint(s, 10, bits(valueType))
		if err != nil {
			return nil, err
		}
		switch valueType {
		case common.ValueTypeUint8:
			return uint8(v), nil
		case common.ValueTypeUint16:
			return uint16(v), nil
		case common.ValueTypeUint32:
			return uint32(v), nil
		}
		return v, nil
	}
	return nil, fmt.Errorf("unsupported valueType %q", valueType)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func orDefaultInt(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

// Prober lets the supervisor talk to the instrument directly, on its own
// connection, to learn the protocol. Every byte is recorded as "probe".
type Prober struct {
	Upstream string
	Allow    *regexp.Regexp // nil disables probing
	Log      *WireLog
}

var probeTerminators = map[string]string{"CRLF": "\r\n", "LF": "\n", "CR": "\r", "SEMICOLON_FF": ";FF", "NONE": ""}

// Probe connects, optionally sends command+terminator, and returns
// everything the instrument sent within listen.
func (p *Prober) Probe(command, terminator string, listen time.Duration) (string, error) {
	if p.Allow == nil {
		return "", errors.New("probing is disabled in this lab session (start it with --probe-allow REGEX)")
	}
	if command != "" && !p.Allow.MatchString(command) {
		return "", fmt.Errorf("command %q is not allowed by --probe-allow %q", command, p.Allow)
	}
	term, ok := probeTerminators[orDefault(terminator, "CRLF")]
	if !ok {
		return "", fmt.Errorf("terminator must be CRLF, LF, CR, SEMICOLON_FF or NONE")
	}
	if listen <= 0 {
		listen = 1500 * time.Millisecond
	}
	if listen > 30*time.Second {
		listen = 30 * time.Second
	}
	id := p.Log.NewConn()
	conn, err := net.DialTimeout("tcp", p.Upstream, 3*time.Second)
	if err != nil {
		p.Log.Event(id, "probe", "open", fmt.Sprintf("connect to %s failed: %v", p.Upstream, err))
		return "", err
	}
	defer func() {
		_ = conn.Close()
		p.Log.Event(id, "probe", "close", "probe finished")
	}()
	p.Log.Event(id, "probe", "open", "probe ⇄ instrument "+p.Upstream)
	if command != "" || terminator == "NONE" {
		out := []byte(command + term)
		if len(out) > 0 {
			if _, err := conn.Write(out); err != nil {
				return "", err
			}
			p.Log.Bytes(id, "probe", "send", out)
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(listen))
	var got []byte
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			p.Log.Bytes(id, "probe", "recv", buf[:n])
			got = append(got, buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	if len(got) == 0 {
		return fmt.Sprintf("no bytes received within %s", listen), nil
	}
	return fmt.Sprintf("received %d bytes within %s (a new connection, so a banner would appear first): \"%s\"", len(got), listen, Escape(got)), nil
}
