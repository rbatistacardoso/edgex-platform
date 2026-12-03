package driver

import (
	"bufio"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

func startMockASCIIServer(t *testing.T, dropFirstWrite bool) (string, string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connCount atomic.Int32
	var setpoint atomic.Value
	setpoint.Store("25.5")
	var droppedOnce atomic.Bool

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
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.TrimRight(line, "\r\n")
					if dropFirstWrite && strings.HasPrefix(cmd, "SET:SP ") && !droppedOnce.Swap(true) {
						// Simulate abrupt connection drop mid-transaction to verify reconnect recovery.
						return
					}
					var resp string
					switch {
					case cmd == "MEAS:TEMP?":
						resp = "TEMP=23.45"
					case cmd == "MEAS:PRESS?":
						resp = "1013"
					case cmd == "MEAS:MODE?":
						resp = "MODE=AUTO"
					case cmd == "MEAS:RELAY?":
						resp = "RELAY=true"
					case cmd == "MEAS:SP?":
						resp = fmt.Sprintf("SP=%s", setpoint.Load().(string))
					case strings.HasPrefix(cmd, "SET:SP "):
						setpoint.Store(strings.TrimPrefix(cmd, "SET:SP "))
						resp = "OK"
					case cmd == "SET:BAD":
						resp = "ERR_INVALID"
					default:
						resp = "ERR_UNKNOWN"
					}
					_, _ = fmt.Fprintf(c, "%s\r\n", resp)
				}
			}(conn)
		}
	}()

	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host/port: %v", err)
	}
	return host, port, &connCount
}

func TestASCIIReadWriteAndAck(t *testing.T) {
	host, port, _ := startMockASCIIServer(t, false)
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {
			"Host":       host,
			"Port":       port,
			"Terminator": "CRLF",
			"TimeoutMs":  "1000",
		},
	}

	reqs := []dsModels.CommandRequest{
		{
			DeviceResourceName: "Temperature",
			Type:               common.ValueTypeFloat32,
			Attributes:         map[string]any{"readCommand": "MEAS:TEMP?", "readRegex": `^TEMP=([+-]?[0-9.]+)$`},
		},
		{
			DeviceResourceName: "Pressure",
			Type:               common.ValueTypeInt32,
			Attributes:         map[string]any{"readCommand": "MEAS:PRESS?", "readRegex": `^[0-9]+$`}, // full match without capture group
		},
		{
			DeviceResourceName: "Mode",
			Type:               common.ValueTypeString,
			Attributes:         map[string]any{"readCommand": "MEAS:MODE?", "readRegex": `^MODE=(\S+)$`},
		},
		{
			DeviceResourceName: "Relay",
			Type:               common.ValueTypeBool,
			Attributes:         map[string]any{"readCommand": "MEAS:RELAY?", "readRegex": `^RELAY=(true|false)$`},
		},
	}

	vals, err := drv.HandleReadCommands("inst-1", protocols, reqs)
	if err != nil {
		t.Fatalf("read commands: %v", err)
	}

	temp, _ := vals[0].Float32Value()
	if math.Abs(float64(temp-23.45)) > 0.01 {
		t.Fatalf("Temperature = %v, want 23.45", temp)
	}
	press, _ := vals[1].Int32Value()
	if press != 1013 {
		t.Fatalf("Pressure = %v, want 1013", press)
	}
	mode, _ := vals[2].StringValue()
	if mode != "AUTO" {
		t.Fatalf("Mode = %q, want AUTO", mode)
	}
	relay, _ := vals[3].BoolValue()
	if !relay {
		t.Fatalf("Relay = false, want true")
	}

	// Write with matching writeAckRegex
	spCV, _ := dsModels.NewCommandValue("Setpoint", common.ValueTypeFloat32, float32(42.5))
	writeReq := []dsModels.CommandRequest{{
		DeviceResourceName: "Setpoint",
		Type:               common.ValueTypeFloat32,
		Attributes:         map[string]any{"writeTemplate": "SET:SP {value}", "writeAckRegex": `^OK$`},
	}}
	if err := drv.HandleWriteCommands("inst-1", protocols, writeReq, []*dsModels.CommandValue{spCV}); err != nil {
		t.Fatalf("write command: %v", err)
	}

	// Read back updated setpoint
	spVals, err := drv.HandleReadCommands("inst-1", protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "Setpoint",
		Type:               common.ValueTypeFloat32,
		Attributes:         map[string]any{"readCommand": "MEAS:SP?", "readRegex": `^SP=([0-9.]+)$`},
	}})
	if err != nil {
		t.Fatalf("read back setpoint: %v", err)
	}
	gotSP, _ := spVals[0].Float32Value()
	if math.Abs(float64(gotSP-42.5)) > 0.01 {
		t.Fatalf("read back SP = %v, want 42.5", gotSP)
	}

	// Write ack mismatch must fail
	badCV, _ := dsModels.NewCommandValue("Bad", common.ValueTypeString, "x")
	badReq := []dsModels.CommandRequest{{
		DeviceResourceName: "Bad",
		Type:               common.ValueTypeString,
		Attributes:         map[string]any{"writeTemplate": "SET:BAD", "writeAckRegex": `^OK$`},
	}}
	if err := drv.HandleWriteCommands("inst-1", protocols, badReq, []*dsModels.CommandValue{badCV}); err == nil {
		t.Fatal("expected ack mismatch error")
	}

	// String write containing CRLF/LF injection must be rejected before sending
	injCV, _ := dsModels.NewCommandValue("Bad", common.ValueTypeString, "x\r\nSET:SP 999")
	if err := drv.HandleWriteCommands("inst-1", protocols, badReq, []*dsModels.CommandValue{injCV}); err == nil {
		t.Fatal("expected newline injection error")
	}
}

func TestReconnectAfterDropAndConcurrency(t *testing.T) {
	host, port, connCount := startMockASCIIServer(t, true)
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CRLF", "TimeoutMs": "500"},
	}

	spCV, _ := dsModels.NewCommandValue("Setpoint", common.ValueTypeFloat32, float32(99.0))
	writeReq := []dsModels.CommandRequest{{
		DeviceResourceName: "Setpoint",
		Type:               common.ValueTypeFloat32,
		Attributes:         map[string]any{"writeTemplate": "SET:SP {value}", "writeAckRegex": `^OK$`},
	}}

	// First write gets EOF from server drop
	if err := drv.HandleWriteCommands("inst-drop", protocols, writeReq, []*dsModels.CommandValue{spCV}); err == nil {
		t.Fatal("expected EOF error on dropped connection")
	}

	// Subsequent read must transparently reconnect and succeed
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := drv.HandleReadCommands("inst-drop", protocols, []dsModels.CommandRequest{{
				DeviceResourceName: "Temperature",
				Type:               common.ValueTypeFloat32,
				Attributes:         map[string]any{"readCommand": "MEAS:TEMP?", "readRegex": `^TEMP=([0-9.]+)$`},
			}})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read failed after reconnect: %v", err)
	}
	if connCount.Load() < 2 {
		t.Fatalf("expected reconnect (>=2 connections), got %d", connCount.Load())
	}
	_ = time.Millisecond
}
