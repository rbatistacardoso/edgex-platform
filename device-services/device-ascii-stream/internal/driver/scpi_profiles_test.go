package driver

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
	"gopkg.in/yaml.v3"
)

// mockSCPI is a minimal SCPI instrument: "HDR value" stores value under HDR, "HDR?" returns it,
// "*OPC?" returns 1, and several commands on one line are split on ";" with replies joined by ";".
// ON/OFF are stored as 1/0, the way SCPI instruments answer boolean queries.
type mockSCPI struct {
	mu    sync.Mutex
	state map[string]string
	lines []string // every line received, in order
}

func (m *mockSCPI) handle(line string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines = append(m.lines, line)
	var replies []string
	for _, part := range strings.Split(line, ";") {
		part = strings.TrimSpace(part)
		switch {
		case part == ":SYST:ERR?":
			reply := m.state["queuedError"]
			delete(m.state, "queuedError")
			if reply == "" {
				reply = `+0,"No error"`
			}
			replies = append(replies, reply)
		case part == "*OPC?":
			replies = append(replies, "1")
		case strings.HasSuffix(part, "?"):
			v, ok := m.state[strings.TrimSuffix(part, "?")]
			if !ok {
				v = "-113,\"Undefined header\""
			}
			replies = append(replies, v)
		default:
			hdr, val, _ := strings.Cut(part, " ")
			switch val {
			case "ON":
				val = "1"
			case "OFF":
				val = "0"
			}
			m.state[hdr] = val
		}
	}
	return strings.Join(replies, ";")
}

func (m *mockSCPI) received() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.lines...)
}

type scpiHarness struct {
	t         *testing.T
	profile   models.DeviceProfile
	res       map[string]models.DeviceResource
	drv       *Driver
	protocols map[string]models.ProtocolProperties
	inst      *mockSCPI
}

func newSCPIHarness(t *testing.T, file, terminator, eol string, state map[string]string) *scpiHarness {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "dev", "profiles", file))
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var dto dtos.DeviceProfile
	if err := yaml.Unmarshal(raw, &dto); err != nil {
		t.Fatalf("unmarshal %s: %v", file, err)
	}
	profile := dtos.ToDeviceProfileModel(dto)

	res := make(map[string]models.DeviceResource)
	for _, r := range profile.DeviceResources {
		if _, dup := res[r.Name]; dup {
			t.Fatalf("duplicate deviceResource %q", r.Name)
		}
		res[r.Name] = r
		rw := r.Properties.ReadWrite
		if strings.Contains(rw, "R") && r.Attributes["readCommand"] == nil {
			t.Fatalf("%s: readable resource without readCommand", r.Name)
		}
		if strings.Contains(rw, "W") && (r.Attributes["writeTemplate"] == nil || r.Attributes["writeAckRegex"] != "^1$") {
			t.Fatalf("%s: writable resource needs writeTemplate and writeAckRegex ^1$", r.Name)
		}
	}
	for _, c := range profile.DeviceCommands {
		if _, clash := res[c.Name]; clash {
			t.Fatalf("deviceCommand %q collides with a resource", c.Name)
		}
		for _, op := range c.ResourceOperations {
			r, ok := res[op.DeviceResource]
			if !ok {
				t.Fatalf("deviceCommand %q references unknown resource %q", c.Name, op.DeviceResource)
			}
			if r.Properties.ReadWrite != "R" {
				t.Fatalf("deviceCommand %q must stay read-only (autoEvent source), has %q", c.Name, r.Name)
			}
		}
	}

	inst := &mockSCPI{state: state}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					_, _ = fmt.Fprintf(c, "%s%s", inst.handle(strings.TrimRight(line, "\r\n")), eol)
				}
			}(conn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })
	return &scpiHarness{
		t: t, profile: profile, res: res, drv: drv, inst: inst,
		protocols: map[string]models.ProtocolProperties{
			"ascii-tcp": {"Host": host, "Port": port, "Terminator": terminator, "TimeoutMs": "1000"},
		},
	}
}

func (h *scpiHarness) req(name string) dsModels.CommandRequest {
	r, ok := h.res[name]
	if !ok {
		h.t.Fatalf("unknown resource %q", name)
	}
	return dsModels.CommandRequest{DeviceResourceName: r.Name, Type: r.Properties.ValueType, Attributes: r.Attributes}
}

func (h *scpiHarness) write(name string, value any) error {
	cv, err := dsModels.NewCommandValue(name, h.res[name].Properties.ValueType, value)
	if err != nil {
		h.t.Fatalf("NewCommandValue(%s): %v", name, err)
	}
	return h.drv.HandleWriteCommands("dev", h.protocols, []dsModels.CommandRequest{h.req(name)}, []*dsModels.CommandValue{cv})
}

func (h *scpiHarness) mustWrite(name string, value any, wantLine string) {
	h.t.Helper()
	if err := h.write(name, value); err != nil {
		h.t.Fatalf("write %s=%v: %v", name, value, err)
	}
	lines := h.inst.received()
	if len(lines) < 2 || lines[len(lines)-1] != ":SYST:ERR?" {
		h.t.Fatalf("missing SCPI verification after %s", name)
	}
	if got := lines[len(lines)-2]; got != wantLine {
		h.t.Fatalf("write %s=%v sent %q, want %q", name, value, got, wantLine)
	}
}

// mustRefuse checks that a write fails before anything reaches the instrument.
func (h *scpiHarness) mustRefuse(name string, value any) {
	h.t.Helper()
	before := len(h.inst.received())
	if err := h.write(name, value); err == nil {
		h.t.Fatalf("write %s=%v should be refused", name, value)
	}
	if after := len(h.inst.received()); after != before {
		h.t.Fatalf("refused write %s=%v still sent %q", name, value, h.inst.received()[before:])
	}
}

func (h *scpiHarness) read(names ...string) []*dsModels.CommandValue {
	h.t.Helper()
	reqs := make([]dsModels.CommandRequest, len(names))
	for i, n := range names {
		reqs[i] = h.req(n)
	}
	vals, err := h.drv.HandleReadCommands("dev", h.protocols, reqs)
	if err != nil {
		h.t.Fatalf("read %v: %v", names, err)
	}
	return vals
}

func (h *scpiHarness) readCommand(name string) []*dsModels.CommandValue {
	h.t.Helper()
	for _, c := range h.profile.DeviceCommands {
		if c.Name == name {
			var names []string
			for _, op := range c.ResourceOperations {
				names = append(names, op.DeviceResource)
			}
			return h.read(names...)
		}
	}
	h.t.Fatalf("unknown deviceCommand %q", name)
	return nil
}

// floatPairs writes every Float64 "-SP" resource and reads its "-RB" partner back.
func (h *scpiHarness) floatPairs(value func(r models.DeviceResource) float64) int {
	h.t.Helper()
	n := 0
	for _, r := range h.profile.DeviceResources {
		if r.Properties.ValueType != common.ValueTypeFloat64 || !strings.HasSuffix(r.Name, "-SP") {
			continue
		}
		v := value(r)
		if err := h.write(r.Name, v); err != nil {
			h.t.Fatalf("write %s=%v: %v", r.Name, v, err)
		}
		rb := strings.TrimSuffix(r.Name, "-SP") + "-RB"
		got, _ := h.read(rb)[0].Float64Value()
		if got != v {
			h.t.Fatalf("%s = %v after writing %s=%v", rb, got, r.Name, v)
		}
		n++
	}
	return n
}

func TestRSSML01Profile(t *testing.T) {
	h := newSCPIHarness(t, "rs-sml01.yaml", "CRLF", "\r\n", map[string]string{
		"*IDN":          "Rohde&Schwarz,SML01,123456/001,2.10",
		":AM:DEPT":      "30",
		":SOUR:FREQ":    "100000000",
		":AM:STAT":      "0",
		":POW:LEV:IMM":  "-30",
		":POW:LIM:AMP":  "13",
		":POW:ALC:STAT": "1",
	})
	if got := len(h.profile.DeviceResources); got != 14 {
		t.Fatalf("SML01 profile has %d resources, the IOC has 14 records", got)
	}

	if v, _ := h.read("IDN-Cte")[0].StringValue(); v != "Rohde&Schwarz,SML01,123456/001,2.10" {
		t.Fatalf("IDN-Cte = %q", v)
	}
	all := h.readCommand("AllReadbacks")
	if v, _ := all[1].Float64Value(); v != 1e8 {
		t.Fatalf("Frequency-RB = %v, want 1e8", v)
	}
	if v, _ := all[5].BoolValue(); !v {
		t.Fatalf("OutputEnbl-Sts = false, want true")
	}

	h.mustWrite("Frequency-SP", 2.5e8, ":SOUR:FREQ 250000000;*OPC?")
	h.mustWrite("RFLvl-SP", -12.5, ":POW:LEV:IMM -12.5;*OPC?")
	h.mustWrite("FreqEnbl-Sel", true, ":AM:STAT 1;*OPC?")
	h.mustWrite("OutputEnbl-Sel", false, ":POW:ALC:STAT 0;*OPC?")
	h.mustWrite("Reset-Cmd", true, "*RST;*CLS;*OPC?")
	h.mustRefuse("Reset-Cmd", false)
	h.inst.mu.Lock()
	h.inst.state["queuedError"] = `-222,"Data out of range"`
	h.inst.mu.Unlock()
	if err := h.write("Frequency-SP", 2.5e8); err == nil || !strings.Contains(err.Error(), "-222") {
		t.Fatalf("OPC followed by a queued error must fail: %v", err)
	}

	if v, _ := h.read("FreqEnbl-Sts")[0].BoolValue(); !v {
		t.Fatalf("FreqEnbl-Sts = false after writing true")
	}
	if v, _ := h.read("OutputEnbl-Sts")[0].BoolValue(); v {
		t.Fatalf("OutputEnbl-Sts = true after writing false")
	}
	if n := h.floatPairs(func(r models.DeviceResource) float64 { return 42.25 }); n != 4 {
		t.Fatalf("checked %d SP/RB pairs, want 4", n)
	}
}

func TestAgilent33521AProfile(t *testing.T) {
	h := newSCPIHarness(t, "agilent-33521a.yaml", "LF", "\n", map[string]string{
		"*IDN":                           "Agilent Technologies,33521A,MY52000000,3.0-1.19-2.00-52-00",
		"OUTPut1":                        "0",
		"SOURce1:FUNCtion":               "SIN",
		"SOURce1:FREQuency":              "+1.000000000000000E+03",
		"SOURce1:SWEep:SPACing":          "LIN",
		"SOURce1:FUNCtion:PRBS:DATA":     "PN7",
		"SOURce1:FUNCtion:ARBitrary":     `"INT:\BUILTIN\EXP_RISE.ARB"`,
		"SOURce1:SWEep:STATe":            "0",
		"SOURce1:FUNCtion:RAMP:SYMMetry": "+1.000000000000000E+02",
	})
	if got := len(h.profile.DeviceResources); got != 53 {
		t.Fatalf("33521A profile has %d resources, the IOC has 53 instrument records", got)
	}

	if v, _ := h.read("Freq-RB")[0].Float64Value(); v != 1000 {
		t.Fatalf("Freq-RB = %v, want 1000 (instrument answers +1.0E+03)", v)
	}
	if v, _ := h.read("ArbitraryWfmFile-RB")[0].StringValue(); v != `INT:\BUILTIN\EXP_RISE.ARB` {
		t.Fatalf("ArbitraryWfmFile-RB = %q, quotes must be stripped", v)
	}

	// Booleans go out as ON/OFF, come back as 1/0.
	h.mustWrite("ChanOut-Sel", true, "OUTPut1 ON;*OPC?")
	h.mustWrite("SweepState-Sel", false, "SOURce1:SWEep:STATe OFF;*OPC?")
	if v, _ := h.read("ChanOut-Sts")[0].BoolValue(); !v {
		t.Fatalf("ChanOut-Sts = false after writing true")
	}

	// Enums: only the IOC's choices reach the instrument.
	h.mustWrite("WfmFunction-Sel", "SQU", "SOURce1:FUNCtion SQU;*OPC?")
	h.mustWrite("SweepSpacing-Sel", "LOG", "SOURce1:SWEep:SPACing LOG;*OPC?")
	h.mustWrite("PRBSSeqType-Sel", "PN23", "SOURce1:FUNCtion:PRBS:DATA PN23;*OPC?")
	h.mustRefuse("WfmFunction-Sel", "SIN;*RST")
	h.mustRefuse("WfmFunction-Sel", "sin")
	h.mustRefuse("SweepSpacing-Sel", "")
	h.mustRefuse("PRBSSeqType-Sel", "PN8")
	if v, _ := h.read("WfmFunction-Sts")[0].StringValue(); v != "SQU" {
		t.Fatalf("WfmFunction-Sts = %q, want SQU", v)
	}

	// File names are quoted; a quote or control character cannot break out.
	h.mustWrite("ArbitraryLoadWfmFile-Cmd", `USB:\waves\ramp_1.arb`, `MMEMory:LOAD:DATA1 "USB:\waves\ramp_1.arb";*OPC?`)
	h.mustWrite("ArbitraryStoreWfmFile-Cmd", "INT:/my wave.arb", `MMEMory:STOR:DATA1 "INT:/my wave.arb";*OPC?`)
	h.mustWrite("ArbitraryWfmFile-SP", "INT:/my wave.arb", `SOURce1:FUNCtion:ARBitrary "INT:/my wave.arb";*OPC?`)
	if v, _ := h.read("ArbitraryWfmFile-RB")[0].StringValue(); v != "INT:/my wave.arb" {
		t.Fatalf("ArbitraryWfmFile-RB = %q", v)
	}
	h.mustRefuse("ArbitraryWfmFile-SP", `a";*RST;"`)
	h.mustRefuse("ArbitraryLoadWfmFile-Cmd", "a\tb")

	// Waveform data: commas pass, ";" never does.
	h.mustWrite("ArbitraryLoadWfmData-Cmd", "myArb,0.1,-0.5,1e-3", "SOURce1:DATA:ARBitrary myArb,0.1,-0.5,1e-3;*OPC?")
	h.mustRefuse("ArbitraryLoadWfmData-Cmd", "myArb,0.1;*RST")

	h.mustWrite("ClearMemory-Cmd", true, "DATA:VOLatile:CLEar;*OPC?")
	h.mustRefuse("ClearMemory-Cmd", false)

	// Every numeric setpoint at its IOC lower limit, read back through its -RB partner.
	n := h.floatPairs(func(r models.DeviceResource) float64 {
		if r.Properties.Minimum == nil {
			t.Fatalf("%s: missing minimum (IOC DRVL)", r.Name)
		}
		return *r.Properties.Minimum
	})
	if n != 18 {
		t.Fatalf("checked %d SP/RB pairs, want 18", n)
	}

	all := h.readCommand("AllReadbacks")
	if len(all) != 24 {
		t.Fatalf("AllReadbacks returned %d values, want 24", len(all))
	}
}
