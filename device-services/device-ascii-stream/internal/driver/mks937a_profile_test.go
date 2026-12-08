package driver

import (
	"bufio"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
	"gopkg.in/yaml.v3"
)

type mockMKS937A struct {
	mu             sync.Mutex
	pressures      [5]string
	combos         [2]string
	relaySP        [5]string
	proSP          map[int]string
	ctlSP          map[int]string
	sen            map[int]string
	relayEnabled   [5]bool
	relayStates    string
	ccFirstAttempt map[int]bool
	ccEnabled      map[int]bool
	filEnabled     map[int]bool
	degasState     [2]byte
	atmCal         [4]byte
	zeroCal        [4]byte
	ecur           map[int]string
	autra          map[int]string
	conv           map[int]string
	autz           map[int]string
	head           map[int]string
	controlCfg     string
	delay          string
	freq           string
	unit           string
	frontLocked    bool
	calLocked      bool
	comLocked      bool
	rs485Delay     string
	gaugesResp     string
	verResp        string
	cmdCounts      map[string]int
	hwResetCount   int
}

func (m *mockMKS937A) count(cmd string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cmdCounts[cmd]
}

func (m *mockMKS937A) resets() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hwResetCount
}

func newMockMKS937A() *mockMKS937A {
	return &mockMKS937A{
		pressures:      [5]string{"1.2E-05", "  .5E-03", "HV_OFF!", "NOGAUGE!", "1.0E+02"},
		combos:         [2]string{"3.4E-06", "LO"},
		relaySP:        [5]string{"1.0E-04", "2.5E-03", "5.0E-02", "1.0E-01", "5.0E+01"},
		proSP:          map[int]string{1: "1.0E-02", 2: "5.0E-03", 4: "2.0E-03"},
		ctlSP:          map[int]string{1: "5.0E-03", 2: "2.0E-03"},
		sen:            map[int]string{1: "1.0E+01", 2: "2.0E+01"},
		relayStates:    "rly01011",
		ccFirstAttempt: map[int]bool{1: true, 2: false, 4: false},
		ccEnabled:      map[int]bool{},
		filEnabled:     map[int]bool{},
		degasState:     [2]byte{'0', 'X'},
		atmCal:         [4]byte{'F', 'u', 'U', 'X'},
		zeroCal:        [4]byte{'U', 'F', 'u', 'X'},
		ecur:           map[int]string{1: "R.1mA", 2: "E 4mA"},
		autra:          map[int]string{1: "ON", 2: "OFF"},
		conv:           map[int]string{2: "Pt", 3: "Tg", 4: "Pt", 5: "Tg"},
		autz:           map[int]string{2: "ON", 3: "OFF", 4: "ON", 5: "OFF"},
		head:           map[int]string{2: "10", 3: "100", 4: "1000", 5: "10000"},
		controlCfg:     "B2, B1X",
		delay:          "3 Sec.",
		freq:           "60 Hz",
		unit:           "mbar",
		rs485Delay:     "8 ms",
		gaugesResp:     "gaCcPrCv",
		verResp:        "2.10,1.05",
		cmdCounts:      make(map[string]int),
	}
}

func (m *mockMKS937A) handle(cmd string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cmdCounts[cmd]++

	switch cmd {
	case "P1", "P2", "P3", "P4", "P5":
		return m.pressures[cmd[1]-'1']
	case "PZ":
		return fmt.Sprintf("%-9s%-9s%-9s%-9s%s", m.pressures[0], m.pressures[1], m.pressures[2], m.pressures[3], m.pressures[4])
	case "C1", "C2":
		return m.combos[cmd[1]-'1']
	case "RELAYS":
		return m.relayStates
	case "DEGAS":
		return "degas" + string(m.degasState[:])
	case "ATM":
		return "ATM:" + string(m.atmCal[:])
	case "ZERO":
		return "ZERO:" + string(m.zeroCal[:])
	case "HWRESET":
		m.hwResetCount++
		return "OK"
	case "CONTROL":
		return m.controlCfg
	case "DELAY":
		return m.delay
	case "FREQ":
		return m.freq
	case "UNIT":
		return m.unit
	case "FRONT":
		if m.frontLocked {
			return "FP LOCK"
		}
		return "FP FREE"
	case "EFRONT":
		m.frontLocked = false
		return "OK"
	case "XFRONT":
		m.frontLocked = true
		return "OK"
	case "CAL":
		if m.calLocked {
			return "CALLOCK"
		}
		return "CALFREE"
	case "ECAL":
		m.calLocked = false
		return "OK"
	case "XCAL":
		m.calLocked = true
		return "OK"
	case "COM":
		if m.comLocked {
			return "COMLOCK"
		}
		return "COMFREE"
	case "ECOM":
		m.comLocked = false
		return "OK"
	case "XCOM":
		m.comLocked = true
		return "OK"
	case "TD":
		return m.rs485Delay
	case "T0", "T1", "T4", "T8":
		m.rs485Delay = cmd[1:] + " ms"
		return "OK"
	case "GAUGES":
		return m.gaugesResp
	case "VER":
		return m.verResp
	}

	// Parameterized commands
	switch {
	case strings.HasPrefix(cmd, "RLY"):
		ch := int(cmd[3] - '0')
		if len(cmd) == 4 {
			return m.relaySP[ch-1]
		}
		val := strings.TrimPrefix(cmd[4:], "=")
		if val == "0" {
			m.relaySP[ch-1] = "0.0E+00"
		} else {
			m.relaySP[ch-1] = val
		}
		return "OK"
	case strings.HasPrefix(cmd, "PRO"):
		ch := int(cmd[3] - '0')
		if len(cmd) == 4 {
			return m.proSP[ch]
		}
		val := strings.TrimPrefix(cmd[4:], "=")
		if val == "0" {
			m.proSP[ch] = "0.0E+00"
		} else {
			m.proSP[ch] = val
		}
		return "OK"
	case strings.HasPrefix(cmd, "CTL"):
		ch := int(cmd[3] - '0')
		if len(cmd) == 4 {
			return m.ctlSP[ch]
		}
		val := strings.TrimPrefix(cmd[4:], "=")
		if val == "0" {
			m.ctlSP[ch] = "0.0E+00"
		} else {
			m.ctlSP[ch] = val
		}
		return "OK"
	case strings.HasPrefix(cmd, "SEN"):
		ch := int(cmd[3] - '0')
		if len(cmd) == 4 {
			return m.sen[ch]
		}
		m.sen[ch] = strings.TrimPrefix(cmd[4:], "=")
		return "OK"
	case len(cmd) == 3 && (cmd[:2] == "ER" || cmd[:2] == "XR"):
		ch := int(cmd[2] - '0')
		m.relayEnabled[ch-1] = cmd[0] == 'E'
		return "OK"
	case len(cmd) == 4 && (cmd[:3] == "ECC" || cmd[:3] == "XCC"):
		ch := int(cmd[3] - '0')
		if cmd[0] == 'E' {
			if m.ccFirstAttempt[ch] {
				m.ccFirstAttempt[ch] = false
				return "AGAIN"
			}
			m.ccEnabled[ch] = true
			return "PENDING\rOK"
		}
		m.ccEnabled[ch] = false
		return "OK"
	case len(cmd) == 5 && (cmd[:4] == "EFIL" || cmd[:4] == "XFIL"):
		ch := int(cmd[4] - '0')
		m.filEnabled[ch] = cmd[0] == 'E'
		if cmd[0] == 'E' {
			return "PENDING\rOK"
		}
		return "OK"
	case len(cmd) == 5 && (cmd[:4] == "EDEG" || cmd[:4] == "XDEG"):
		ch := int(cmd[4] - '0')
		if cmd[0] == 'E' {
			m.degasState[ch-1] = '1'
		} else {
			m.degasState[ch-1] = '0'
		}
		return "OK"
	case strings.HasPrefix(cmd, "ATM") && len(cmd) == 6 && cmd[4] == '=':
		ch := int(cmd[3] - '2')
		if cmd[5] == 'F' {
			m.atmCal[ch] = 'F'
			return "OK"
		}
		m.atmCal[ch] = 'u'
		return "CONFIRM"
	case strings.HasPrefix(cmd, "ZERO") && len(cmd) == 7 && cmd[5] == '=':
		ch := int(cmd[4] - '2')
		if cmd[6] == 'F' {
			m.zeroCal[ch] = 'F'
			return "OK"
		}
		m.zeroCal[ch] = 'u'
		return "CONFIRM"
	case strings.HasPrefix(cmd, "ECUR"):
		ch := int(cmd[4] - '0')
		if len(cmd) == 5 {
			return fmt.Sprintf("%d)%s", ch, m.ecur[ch])
		}
		val := strings.TrimPrefix(cmd[5:], "=")
		m.ecur[ch] = "E" + val + "mA"
		return "OK"
	case strings.HasPrefix(cmd, "AUTRA"):
		ch := int(cmd[5] - '0')
		if len(cmd) == 6 {
			return fmt.Sprintf("AR%d %s", ch, m.autra[ch])
		}
		m.autra[ch] = strings.TrimPrefix(cmd[6:], "=")
		return "OK"
	case strings.HasPrefix(cmd, "CONV") && len(cmd) == 5:
		ch := int(cmd[4] - '0')
		return fmt.Sprintf("%d)%s", ch, m.conv[ch])
	case strings.HasPrefix(cmd, "AUTZ"):
		ch := int(cmd[4] - '0')
		if len(cmd) == 5 {
			return fmt.Sprintf("AZ%d %s", ch, m.autz[ch])
		}
		m.autz[ch] = strings.TrimPrefix(cmd[5:], "=")
		return "OK"
	case strings.HasPrefix(cmd, "HEAD") && len(cmd) == 5:
		ch := int(cmd[4] - '0')
		return fmt.Sprintf("%d)%s", ch, m.head[ch])
	}
	return "NotCMD!"
}

func loadMKS937AProfile(t *testing.T) models.DeviceProfile {
	t.Helper()
	profilePath := filepath.Join("..", "..", "..", "..", "dev", "profiles", "mks-937a.yaml")
	raw, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read %s: %v", profilePath, err)
	}
	var dto dtos.DeviceProfile
	if err := yaml.Unmarshal(raw, &dto); err != nil {
		t.Fatalf("unmarshal/validate EdgeX DeviceProfile DTO: %v", err)
	}
	return dtos.ToDeviceProfileModel(dto)
}

func TestMKS937AProfileSchemaAndEndToEnd(t *testing.T) {
	profile := loadMKS937AProfile(t)
	if profile.Name != "MKS-937A-Profile" {
		t.Fatalf("profile.Name = %q, want MKS-937A-Profile", profile.Name)
	}

	// Build resource lookup & verify EdgeX naming uniqueness (no resource/command collisions).
	resByName := make(map[string]models.DeviceResource, len(profile.DeviceResources))
	for _, r := range profile.DeviceResources {
		if _, dup := resByName[r.Name]; dup {
			t.Fatalf("duplicate deviceResource %q", r.Name)
		}
		resByName[r.Name] = r
	}
	cmdNames := make(map[string]bool, len(profile.DeviceCommands))
	for _, c := range profile.DeviceCommands {
		if cmdNames[c.Name] {
			t.Fatalf("duplicate deviceCommand %q", c.Name)
		}
		if _, collides := resByName[c.Name]; collides {
			t.Fatalf("deviceCommand %q collides with deviceResource of the same name", c.Name)
		}
		cmdNames[c.Name] = true
		for _, op := range c.ResourceOperations {
			if _, ok := resByName[op.DeviceResource]; !ok {
				t.Fatalf("deviceCommand %q references unknown resource %q", c.Name, op.DeviceResource)
			}
		}
	}

	// Start mock MKS-937A TCP server (CR terminator).
	mks := newMockMKS937A()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connCount atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connCount.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\r')
					if err != nil {
						return
					}
					cmd := strings.TrimRight(line, "\r\n")
					resp := mks.handle(cmd)
					_, _ = fmt.Fprintf(c, "%s\r", resp)
				}
			}(conn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CR", "TimeoutMs": "1000"},
	}

	reqFor := func(name string) dsModels.CommandRequest {
		r, ok := resByName[name]
		if !ok {
			t.Fatalf("unknown resource %q", name)
		}
		return dsModels.CommandRequest{
			DeviceResourceName: r.Name,
			Type:               r.Properties.ValueType,
			Attributes:         r.Attributes,
		}
	}

	readCmd := func(cmdName string) []*dsModels.CommandValue {
		for _, c := range profile.DeviceCommands {
			if c.Name == cmdName {
				reqs := make([]dsModels.CommandRequest, 0, len(c.ResourceOperations))
				for _, op := range c.ResourceOperations {
					reqs = append(reqs, reqFor(op.DeviceResource))
				}
				vals, err := drv.HandleReadCommands("mks-01", protocols, reqs)
				if err != nil {
					t.Fatalf("deviceCommand %q failed: %v", cmdName, err)
				}
				return vals
			}
		}
		t.Fatalf("unknown deviceCommand %q", cmdName)
		return nil
	}

	// 1. Exercise ALL deviceCommands and verify coalescing.
	allP := readCmd("AllPressures")
	wantP := []string{"1.2E-05", ".5E-03", "HV_OFF!", "NOGAUGE!", "1.0E+02"}
	for i, w := range wantP {
		if got, _ := allP[i].StringValue(); got != w {
			t.Fatalf("AllPressures[%d] = %q, want %q", i, got, w)
		}
	}
	if mks.count("PZ") != 1 {
		t.Fatalf("expected 1 PZ wire command for AllPressures, got %d", mks.count("PZ"))
	}

	combos := readCmd("CombinationPressures")
	if v, _ := combos[0].StringValue(); v != "3.4E-06" {
		t.Fatalf("C1 = %q, want 3.4E-06", v)
	}
	if v, _ := combos[1].StringValue(); v != "LO" {
		t.Fatalf("C2 = %q, want LO", v)
	}

	relays := readCmd("RelayStatuses")
	wantRelays := []bool{false, true, false, true, true}
	for i, w := range wantRelays {
		if got, _ := relays[i].BoolValue(); got != w {
			t.Fatalf("Relay%dStatus = %v, want %v", i+1, got, w)
		}
	}
	if mks.count("RELAYS") != 1 {
		t.Fatalf("expected 1 RELAYS wire command, got %d", mks.count("RELAYS"))
	}

	_ = readCmd("RelaySetpoints")

	degas := readCmd("DegasStatus")
	if v, _ := degas[0].StringValue(); v != "0" {
		t.Fatalf("DegasCh1Status = %q, want 0", v)
	}
	if v, _ := degas[1].StringValue(); v != "X" {
		t.Fatalf("DegasCh2Status = %q, want X", v)
	}
	if mks.count("DEGAS") != 1 {
		t.Fatalf("expected 1 DEGAS wire command, got %d", mks.count("DEGAS"))
	}

	atmSt := readCmd("AtmCalibrationStatus")
	wantAtm := []string{"F", "u", "U", "X"}
	for i, w := range wantAtm {
		if got, _ := atmSt[i].StringValue(); got != w {
			t.Fatalf("AtmCalCh%dStatus = %q, want %q", i+2, got, w)
		}
	}
	if mks.count("ATM") != 1 {
		t.Fatalf("expected 1 ATM wire command, got %d", mks.count("ATM"))
	}

	zeroSt := readCmd("ZeroCalibrationStatus")
	wantZero := []string{"U", "F", "u", "X"}
	for i, w := range wantZero {
		if got, _ := zeroSt[i].StringValue(); got != w {
			t.Fatalf("ZeroCalCh%dStatus = %q, want %q", i+2, got, w)
		}
	}
	if mks.count("ZERO") != 1 {
		t.Fatalf("expected 1 ZERO wire command, got %d", mks.count("ZERO"))
	}

	// Test GAUGES with "ga" prefix (manual p.28) AND without "ga" prefix (EPICS .proto).
	gauges := readCmd("InstalledGauges")
	if g0, _ := gauges[0].StringValue(); g0 != "Cc" {
		t.Fatalf("GaugeSlotCC = %q, want Cc", g0)
	}
	if g1, _ := gauges[1].StringValue(); g1 != "Pr" {
		t.Fatalf("GaugeSlotA = %q, want Pr", g1)
	}
	if g2, _ := gauges[2].StringValue(); g2 != "Cv" {
		t.Fatalf("GaugeSlotB = %q, want Cv", g2)
	}
	if mks.count("GAUGES") != 1 {
		t.Fatalf("expected 1 GAUGES wire command, got %d", mks.count("GAUGES"))
	}
	mks.mu.Lock()
	mks.gaugesResp = "HcP1Nc" // no "ga" prefix
	mks.mu.Unlock()
	gauges2 := readCmd("InstalledGauges")
	if g0, _ := gauges2[0].StringValue(); g0 != "Hc" {
		t.Fatalf("GaugeSlotCC (no prefix) = %q, want Hc", g0)
	}
	if g2, _ := gauges2[2].StringValue(); g2 != "Nc" {
		t.Fatalf("GaugeSlotB (no prefix) = %q, want Nc", g2)
	}

	vers := readCmd("FirmwareVersions")
	if v0, _ := vers[0].StringValue(); v0 != "2.10" {
		t.Fatalf("ControllerVersion = %q, want 2.10", v0)
	}
	if v1, _ := vers[1].StringValue(); v1 != "1.05" {
		t.Fatalf("CommModuleVersion = %q, want 1.05", v1)
	}
	if mks.count("VER") != 1 {
		t.Fatalf("expected 1 VER wire command, got %d", mks.count("VER"))
	}

	cfg := readCmd("ControllerConfig")
	if u, _ := cfg[0].StringValue(); u != "mbar" {
		t.Fatalf("PressureUnit = %q, want mbar", u)
	}
	if f, _ := cfg[1].Int32Value(); f != 60 {
		t.Fatalf("LineFrequency = %d, want 60", f)
	}
	if d, _ := cfg[2].Int32Value(); d != 3 {
		t.Fatalf("ColdCathodeDelay = %d, want 3", d)
	}
	if cc, _ := cfg[3].StringValue(); cc != "B2, B1X" {
		t.Fatalf("ControlChannelConfig = %q, want 'B2, B1X'", cc)
	}
	if td, _ := cfg[4].Int32Value(); td != 8 {
		t.Fatalf("RS485Delay = %d, want 8", td)
	}

	locks := readCmd("SecurityLocks")
	for i, w := range []string{"FREE", "FREE", "FREE"} {
		if got, _ := locks[i].StringValue(); got != w {
			t.Fatalf("SecurityLocks[%d] = %q, want %q", i, got, w)
		}
	}

	// 2. Exercise EVERY readable resource individually.
	for _, r := range profile.DeviceResources {
		if !strings.Contains(r.Properties.ReadWrite, "R") {
			continue
		}
		if _, err := drv.HandleReadCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor(r.Name)}); err != nil {
			t.Fatalf("read resource %q failed: %v", r.Name, err)
		}
	}

	// 3. Test ColdCathode1Power AGAIN behavior: first ECC1 returns AGAIN -> driver fails without retry or TCP drop,
	//    second ECC1 returns PENDING then OK on the same socket.
	ccTrue, _ := dsModels.NewCommandValue("ColdCathode1Power", common.ValueTypeBool, true)
	if err := drv.HandleWriteCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("ColdCathode1Power")}, []*dsModels.CommandValue{ccTrue}); err == nil || !strings.Contains(err.Error(), "AGAIN") {
		t.Fatalf("first ECC1 expected AGAIN error, got: %v", err)
	}
	if mks.count("ECC1") != 1 {
		t.Fatalf("driver must not auto-retry ECC1 on AGAIN: count=%d, want 1", mks.count("ECC1"))
	}
	if err := drv.HandleWriteCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("ColdCathode1Power")}, []*dsModels.CommandValue{ccTrue}); err != nil {
		t.Fatalf("second ECC1 should succeed after final OK: %v", err)
	}

	next, err := drv.HandleReadCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("Channel1Pressure")})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := next[0].StringValue(); got != "1.2E-05" {
		t.Fatalf("pressure after PENDING/OK = %q", got)
	}
	mks.mu.Lock()
	mks.pressures[0] = "OK"
	mks.mu.Unlock()
	if _, err := drv.HandleReadCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("Channel1Pressure")}); err == nil {
		t.Fatal("standalone OK accepted as pressure")
	}
	// 4. Exercise EVERY writable resource with representative values (including disable=0 for setpoints).
	for _, r := range profile.DeviceResources {
		if !strings.Contains(r.Properties.ReadWrite, "W") {
			continue
		}
		var cv *dsModels.CommandValue
		switch r.Properties.ValueType {
		case common.ValueTypeFloat32:
			cv, err = dsModels.NewCommandValue(r.Name, common.ValueTypeFloat32, float32(3.5e-4))
		case common.ValueTypeBool:
			cv, err = dsModels.NewCommandValue(r.Name, common.ValueTypeBool, false)
		case common.ValueTypeInt32:
			cv, err = dsModels.NewCommandValue(r.Name, common.ValueTypeInt32, int32(4))
		case common.ValueTypeString:
			val := "ON"
			if strings.Contains(r.Name, "Calibration") {
				val = "U"
			} else if strings.Contains(r.Name, "EmissionCurrent") {
				val = ".4"
			}
			cv, err = dsModels.NewCommandValue(r.Name, common.ValueTypeString, val)
		default:
			t.Fatalf("unhandled writable type %s for %s", r.Properties.ValueType, r.Name)
		}
		if err != nil {
			t.Fatalf("NewCommandValue(%s): %v", r.Name, err)
		}
		if err := drv.HandleWriteCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor(r.Name)}, []*dsModels.CommandValue{cv}); err != nil {
			t.Fatalf("write resource %q failed: %v", r.Name, err)
		}
	}

	// Verify scientific readback & disable-with-0 on Relay1Setpoint
	spRead, err := drv.HandleReadCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("Relay1Setpoint")})
	if err != nil {
		t.Fatalf("read back Relay1Setpoint: %v", err)
	}
	if v, _ := spRead[0].Float32Value(); math.Abs(float64(v-3.5e-4)) > 1e-6 {
		t.Fatalf("Relay1Setpoint = %v, want 3.5e-4", v)
	}
	zeroCV, _ := dsModels.NewCommandValue("Relay1Setpoint", common.ValueTypeFloat32, float32(0))
	if err := drv.HandleWriteCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("Relay1Setpoint")}, []*dsModels.CommandValue{zeroCV}); err != nil {
		t.Fatalf("disable Relay1Setpoint with 0 failed: %v", err)
	}
	if mks.count("RLY1=0") != 1 {
		t.Fatalf("expected RLY1=0 command when writing 0, got counts=%v", mks.count("RLY1=0"))
	}

	// Verify calibration factory write ("F" -> "OK") and security lock enable/disable round-trip
	fCal, _ := dsModels.NewCommandValue("Channel2AtmCalibration", common.ValueTypeString, "F")
	if err := drv.HandleWriteCommands("mks-01", protocols, []dsModels.CommandRequest{reqFor("Channel2AtmCalibration")}, []*dsModels.CommandValue{fCal}); err != nil {
		t.Fatalf("ATM2=F failed: %v", err)
	}
	if mks.resets() != 1 {
		t.Fatalf("expected HWRESET to be sent once, got %d", mks.resets())
	}

	// Entire suite (including AGAIN error!) must have stayed on ONE single persistent TCP connection!
	if connCount.Load() != 1 {
		t.Fatalf("expected single persistent TCP connection throughout all MKS-937A operations, got %d", connCount.Load())
	}
}
