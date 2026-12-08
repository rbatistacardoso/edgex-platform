package driver

import (
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"testing"

	"github.com/danomagnum/gologix"
	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

func startMockPLC(t *testing.T) (string, string, *gologix.MapTagProvider) {
	t.Helper()
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	udpLn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		_ = tcpLn.Close()
		t.Fatalf("listen udp: %v", err)
	}

	router := gologix.NewRouter()
	provider := &gologix.MapTagProvider{}
	path, err := gologix.ParsePath("1,0")
	if err != nil {
		t.Fatalf("parse path: %v", err)
	}
	router.Handle(path.Bytes(), provider)

	_ = provider.TagWrite("Motor_Speed", float32(1450.5))
	_ = provider.TagWrite("Cycle_Count", int32(42))
	_ = provider.TagWrite("Fault_Code", int16(7))
	_ = provider.TagWrite("Speed_Setpoint", float32(1200.0))
	_ = provider.TagWrite("Run_Enable", bool(false))

	srv := gologix.NewServer(router)
	go func() { _ = srv.Serve(tcpLn, udpLn) }()
	t.Cleanup(func() {
		_ = tcpLn.Close()
		_ = udpLn.Close()
	})

	host, port, err := net.SplitHostPort(tcpLn.Addr().String())
	if err != nil {
		t.Fatalf("split host/port: %v", err)
	}
	return host, port, provider
}

func TestReadAndWriteCommands(t *testing.T) {
	host, port, provider := startMockPLC(t)

	drv := NewDriver()
	if err := drv.Initialize(nil); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ethernetip": {
			"Host":      host,
			"Port":      port,
			"Slot":      "0",
			"TimeoutMs": "2000",
		},
	}

	if err := drv.ValidateDevice(models.Device{Name: "plc-1", Protocols: protocols}); err != nil {
		t.Fatalf("validate device: %v", err)
	}

	reqs := []dsModels.CommandRequest{
		{DeviceResourceName: "MotorSpeed", Type: common.ValueTypeFloat32, Attributes: map[string]any{"tagName": "Motor_Speed"}},
		{DeviceResourceName: "CycleCount", Type: common.ValueTypeInt32, Attributes: map[string]any{"tagName": "Cycle_Count"}},
		{DeviceResourceName: "FaultCode", Type: common.ValueTypeInt16, Attributes: map[string]any{"tagName": "Fault_Code"}},
		{DeviceResourceName: "RunEnable", Type: common.ValueTypeBool, Attributes: map[string]any{"tagName": "Run_Enable"}},
	}

	vals, err := drv.HandleReadCommands("plc-1", protocols, reqs)
	if err != nil {
		t.Fatalf("read commands: %v", err)
	}
	if len(vals) != 4 {
		t.Fatalf("expected 4 values, got %d", len(vals))
	}

	speed, _ := vals[0].Float32Value()
	if math.Abs(float64(speed-1450.5)) > 0.01 {
		t.Fatalf("MotorSpeed = %v, want 1450.5", speed)
	}
	cycles, _ := vals[1].Int32Value()
	if cycles != 42 {
		t.Fatalf("CycleCount = %v, want 42", cycles)
	}
	fault, _ := vals[2].Int16Value()
	if fault != 7 {
		t.Fatalf("FaultCode = %v, want 7", fault)
	}
	runEn, _ := vals[3].BoolValue()
	if runEn {
		t.Fatalf("RunEnable = true, want false")
	}

	// Test writes
	spCV, _ := dsModels.NewCommandValue("SpeedSetpoint", common.ValueTypeFloat32, float32(1750.25))
	runCV, _ := dsModels.NewCommandValue("RunEnable", common.ValueTypeBool, true)
	writeReqs := []dsModels.CommandRequest{
		{DeviceResourceName: "SpeedSetpoint", Type: common.ValueTypeFloat32, Attributes: map[string]any{"tagName": "Speed_Setpoint"}},
		{DeviceResourceName: "RunEnable", Type: common.ValueTypeBool, Attributes: map[string]any{"tagName": "Run_Enable"}},
	}
	if err := drv.HandleWriteCommands("plc-1", protocols, writeReqs, []*dsModels.CommandValue{spCV, runCV}); err != nil {
		t.Fatalf("write commands: %v", err)
	}

	rawSP, err := provider.TagRead("Speed_Setpoint", 1)
	if err != nil || math.Abs(float64(rawSP.(float32)-1750.25)) > 0.01 {
		t.Fatalf("provider Speed_Setpoint = %v (%v), want 1750.25", rawSP, err)
	}
	rawRun, err := provider.TagRead("Run_Enable", 1)
	if err != nil || rawRun != true {
		t.Fatalf("provider Run_Enable = %v (%v), want true", rawRun, err)
	}
}

func TestValidateDeviceErrors(t *testing.T) {
	drv := NewDriver()
	cases := []struct {
		name  string
		props models.ProtocolProperties
	}{
		{"missing host", models.ProtocolProperties{"Port": "44818"}},
		{"slot > 255", models.ProtocolProperties{"Host": "127.0.0.1", "Slot": "256"}},
		{"negative slot", models.ProtocolProperties{"Host": "127.0.0.1", "Slot": "-1"}},
		{"fractional port", models.ProtocolProperties{"Host": "127.0.0.1", "Port": float64(44818.5)}},
	}
	for _, tc := range cases {
		if err := drv.ValidateDevice(models.Device{
			Name:      "bad",
			Protocols: map[string]models.ProtocolProperties{"ethernetip": tc.props},
		}); err == nil {
			t.Errorf("expected error for %s", tc.name)
		}
	}

	if _, err := extractTagName(dsModels.CommandRequest{
		DeviceResourceName: "NullTag",
		Attributes:         map[string]any{"tagName": nil},
	}); err == nil {
		t.Error("expected error for nil tagName")
	}

	nanCV, _ := dsModels.NewCommandValue("Speed", common.ValueTypeFloat32, float32(math.NaN()))
	if _, err := extractTypedParam(common.ValueTypeFloat32, nanCV); err == nil {
		t.Error("expected error for NaN Float32 write")
	}
}

func TestUpdateDevicePreservesUnchangedClient(t *testing.T) {
	drv := NewDriver()
	protocols := map[string]models.ProtocolProperties{
		"ethernetip": {"Host": "127.0.0.1", "Port": "44818", "Slot": "0", "TimeoutMs": "1000"},
	}
	if err := drv.AddDevice("plc-keep", protocols, models.Unlocked); err != nil {
		t.Fatalf("AddDevice: %v", err)
	}
	drv.mu.Lock()
	first := drv.clients["plc-keep"]
	drv.mu.Unlock()

	if err := drv.UpdateDevice("plc-keep", protocols, models.Unlocked); err != nil {
		t.Fatalf("UpdateDevice: %v", err)
	}
	drv.mu.Lock()
	second := drv.clients["plc-keep"]
	drv.mu.Unlock()
	if first != second {
		t.Fatal("UpdateDevice with unchanged config must preserve existing client")
	}

	if err := drv.UpdateDevice("plc-keep", protocols, models.Locked); err != nil {
		t.Fatalf("UpdateDevice(LOCKED): %v", err)
	}
	drv.mu.Lock()
	_, exists := drv.clients["plc-keep"]
	drv.mu.Unlock()
	if exists {
		t.Fatal("locking device must remove its client")
	}
}

func TestShouldKeepSessionAndCIPRecovery(t *testing.T) {
	// Unit-test shouldKeepSession classification directly (note: gologix's mock server closes the
	// TCP socket on unknown tags rather than replying with a CIP status frame, whereas real PLCs
	// return CIP status codes on an open session).
	if !shouldKeepSession(nil, validationError{errors.New("bad value")}) {
		t.Error("validationError must keep session")
	}
	if shouldKeepSession(nil, io.EOF) {
		t.Error("nil/disconnected client must not keep session")
	}

	host, port, _ := startMockPLC(t)
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ethernetip": {"Host": host, "Port": port, "Slot": "0", "TimeoutMs": "2000"},
	}
	goodReq := []dsModels.CommandRequest{
		{DeviceResourceName: "MotorSpeed", Type: common.ValueTypeFloat32, Attributes: map[string]any{"tagName": "Motor_Speed"}},
	}
	if _, err := drv.HandleReadCommands("plc-cip", protocols, goodReq); err != nil {
		t.Fatalf("initial read failed: %v", err)
	}
	drv.mu.Lock()
	dc := drv.clients["plc-cip"]
	drv.mu.Unlock()
	dc.mu.Lock()
	liveClient := dc.client
	dc.mu.Unlock()

	if !shouldKeepSession(liveClient, gologix.CIPStatusError{Status: gologix.CIPStatus_PathDestinationUnknown}) {
		t.Error("CIPStatus_PathDestinationUnknown on live session should keep session")
	}
	if !shouldKeepSession(liveClient, errors.New("read of Missing returned status PathSegmentError")) {
		t.Error("PathSegmentError string on live session should keep session")
	}
	if shouldKeepSession(liveClient, gologix.CIPStatusError{Status: gologix.CIPStatus_ConnectionLost}) {
		t.Error("CIPStatus_ConnectionLost must drop session")
	}
	if shouldKeepSession(liveClient, io.EOF) {
		t.Error("io.EOF must drop session")
	}

	// Reading an unknown tag on mock server drops the socket; the next valid read must transparently reconnect.
	badTagReq := []dsModels.CommandRequest{
		{DeviceResourceName: "Missing", Type: common.ValueTypeFloat32, Attributes: map[string]any{"tagName": "No_Such_Tag"}},
	}
	if _, err := drv.HandleReadCommands("plc-cip", protocols, badTagReq); err == nil {
		t.Fatal("expected error reading nonexistent tag")
	}
	if _, err := drv.HandleReadCommands("plc-cip", protocols, goodReq); err != nil {
		t.Fatalf("expected transparent reconnect after server error, got: %v", err)
	}

	// Unsupported valueType fails fast before touching the PLC.
	badTypeReq := []dsModels.CommandRequest{
		{DeviceResourceName: "BadType", Type: common.ValueTypeFloat64, Attributes: map[string]any{"tagName": "Motor_Speed"}},
	}
	if _, err := drv.HandleReadCommands("plc-cip", protocols, badTypeReq); err == nil {
		t.Fatal("expected error for unsupported Float64 valueType")
	}

	// Concurrent reads share the single session safely under -race.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := drv.HandleReadCommands("plc-cip", protocols, goodReq); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read failed: %v", err)
	}
}
