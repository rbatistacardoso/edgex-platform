package driver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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

func TestSemicolonFFExchange(t *testing.T) {
	term, err := resolveTerminator("SEMICOLON_FF")
	if err != nil {
		t.Fatal(err)
	}
	client, instrument := net.Pipe()
	defer client.Close()
	defer instrument.Close()
	tc := tcpClient{conn: client, reader: bufio.NewReader(client), cfg: asciiConfig{Terminator: term, TimeoutMs: 1000}}
	wire := make(chan string, 1)
	go func() {
		cmd := make([]byte, len("SET OFF;FF"))
		_, err := io.ReadFull(instrument, cmd)
		wire <- string(cmd)
		if err == nil {
			for _, chunk := range []string{"OFF;F?;", "F", "Fnext;FF"} {
				if _, err := io.WriteString(instrument, chunk); err != nil {
					return
				}
			}
		}
	}()
	if got, err := tc.exchange(context.Background(), "SET OFF", nil); err != nil || got != "OFF;F?" {
		t.Fatalf("first reply = %q, %v", got, err)
	}
	if got := <-wire; got != "SET OFF;FF" {
		t.Fatalf("command on wire = %q", got)
	}
	if got, err := readLineWithTerm(tc.reader, term); err != nil || got != "next" {
		t.Fatalf("buffered reply = %q, %v", got, err)
	}
}

func TestSemicolonFFRejectsWriteDelimiter(t *testing.T) {
	d := NewDriver()
	protocols := map[string]models.ProtocolProperties{protocolName: {"Host": "localhost", "Port": 1, "Terminator": "SEMICOLON_FF"}}
	for _, tc := range []struct{ value, template, wantErr string }{
		{"OFF;FFNEXT", "SET", "write value contains"},
		{"FF", "SET;{value}", "rendered write command contains"},
	} {
		cv, err := dsModels.NewCommandValue("Mode", common.ValueTypeString, tc.value)
		if err != nil {
			t.Fatal(err)
		}
		req := dsModels.CommandRequest{DeviceResourceName: "Mode", Type: common.ValueTypeString, Attributes: map[string]any{"writeTemplate": tc.template}}
		err = d.HandleWriteCommands("instrument", protocols, []dsModels.CommandRequest{req}, []*dsModels.CommandValue{cv})
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("template %q: want %q validation error, got %v", tc.template, tc.wantErr, err)
		}
	}
}

func TestASCIIReadWriteAndAck(t *testing.T) {
	host, port, connCount := startMockASCIIServer(t, false)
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

	// Write ack mismatch must fail WITHOUT closing the TCP connection
	badCV, _ := dsModels.NewCommandValue("Bad", common.ValueTypeString, "x")
	badReq := []dsModels.CommandRequest{{
		DeviceResourceName: "Bad",
		Type:               common.ValueTypeString,
		Attributes:         map[string]any{"writeTemplate": "SET:BAD", "writeAckRegex": `^OK$`},
	}}
	if err := drv.HandleWriteCommands("inst-1", protocols, badReq, []*dsModels.CommandValue{badCV}); err == nil {
		t.Fatal("expected ack mismatch error")
	}

	// Regex mismatch on read must also keep the TCP connection open
	if _, err := drv.HandleReadCommands("inst-1", protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "BadMatch",
		Type:               common.ValueTypeFloat32,
		Attributes:         map[string]any{"readCommand": "MEAS:MODE?", "readRegex": `^NUM=([0-9]+)$`},
	}}); err == nil {
		t.Fatal("expected regex mismatch error")
	}

	// Subsequent read still uses the exact same TCP connection (connCount == 1)
	if _, err := drv.HandleReadCommands("inst-1", protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "ModeRaw",
		Type:               common.ValueTypeString,
		Attributes:         map[string]any{"readCommand": "MEAS:MODE?"}, // optional readRegex -> full line
	}}); err != nil {
		t.Fatalf("read after parse/ack error failed: %v", err)
	}
	if connCount.Load() != 1 {
		t.Fatalf("expected TCP connection to stay open (connCount=1), got %d", connCount.Load())
	}

	// String write containing CRLF/LF injection must be rejected before sending
	injCV, _ := dsModels.NewCommandValue("Bad", common.ValueTypeString, "x\r\nSET:SP 999")
	if err := drv.HandleWriteCommands("inst-1", protocols, badReq, []*dsModels.CommandValue{injCV}); err == nil {
		t.Fatal("expected newline injection error")
	}
}

func TestGoTemplatesCoalescingAndScalarTypes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var received []string
	var multiCount atomic.Int32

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
					line, err := r.ReadString('\r')
					if err != nil {
						return
					}
					cmd := strings.TrimRight(line, "\r\n")
					mu.Lock()
					received = append(received, cmd)
					mu.Unlock()

					var resp string
					switch cmd {
					case "MULTI":
						multiCount.Add(1)
						resp = "1.25E-06,4294967295,-9999999999"
					default:
						resp = "OK"
					}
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

	// Coalesced batch read across Float64, Uint32, Int64
	vals, err := drv.HandleReadCommands("tpl-dev", protocols, []dsModels.CommandRequest{
		{DeviceResourceName: "F64", Type: common.ValueTypeFloat64, Attributes: map[string]any{"readCommand": "MULTI", "readRegex": `^([^,]+),`}},
		{DeviceResourceName: "U32", Type: common.ValueTypeUint32, Attributes: map[string]any{"readCommand": "MULTI", "readRegex": `^[^,]+,([^,]+),`}},
		{DeviceResourceName: "I64", Type: common.ValueTypeInt64, Attributes: map[string]any{"readCommand": "MULTI", "readRegex": `^[^,]+,[^,]+,(.+)$`}},
	})
	if err != nil {
		t.Fatalf("coalesced read: %v", err)
	}
	if multiCount.Load() != 1 {
		t.Fatalf("expected 1 coalesced wire exchange for MULTI, got %d", multiCount.Load())
	}
	if f64, _ := vals[0].Float64Value(); math.Abs(f64-1.25e-6) > 1e-12 {
		t.Fatalf("F64 = %v, want 1.25e-6", f64)
	}
	if u32, _ := vals[1].Uint32Value(); u32 != 4294967295 {
		t.Fatalf("U32 = %v, want 4294967295", u32)
	}
	if i64, _ := vals[2].Int64Value(); i64 != -9999999999 {
		t.Fatalf("I64 = %v, want -9999999999", i64)
	}

	// Go text/template writes: scientific notation, zero-disable, bool command switching, literal command
	fVal, _ := dsModels.NewCommandValue("SP", common.ValueTypeFloat32, float32(1.2e-5))
	zVal, _ := dsModels.NewCommandValue("SP", common.ValueTypeFloat32, float32(0))
	bTrue, _ := dsModels.NewCommandValue("CC", common.ValueTypeBool, true)
	bFalse, _ := dsModels.NewCommandValue("CC", common.ValueTypeBool, false)
	trigVal, _ := dsModels.NewCommandValue("Reset", common.ValueTypeBool, true)

	spReq := dsModels.CommandRequest{
		DeviceResourceName: "SP",
		Type:               common.ValueTypeFloat32,
		Attributes:         map[string]any{"writeTemplate": `{{if .}}RLY1={{printf "%.1E" .}}{{else}}RLY1=0{{end}}`, "writeAckRegex": `^OK$`},
	}
	ccReq := dsModels.CommandRequest{
		DeviceResourceName: "CC",
		Type:               common.ValueTypeBool,
		Attributes:         map[string]any{"writeTemplate": `{{if .}}ECC1{{else}}XCC1{{end}}`, "writeAckRegex": `^OK$`},
	}
	rstReq := dsModels.CommandRequest{
		DeviceResourceName: "Reset",
		Type:               common.ValueTypeBool,
		Attributes:         map[string]any{"writeTemplate": "HWRESET", "writeAckRegex": `^OK$`},
	}

	if err := drv.HandleWriteCommands("tpl-dev", protocols,
		[]dsModels.CommandRequest{spReq, spReq, ccReq, ccReq, rstReq},
		[]*dsModels.CommandValue{fVal, zVal, bTrue, bFalse, trigVal},
	); err != nil {
		t.Fatalf("template writes failed: %v", err)
	}

	mu.Lock()
	got := append([]string(nil), received[1:]...) // skip initial MULTI
	mu.Unlock()
	want := []string{"RLY1=1.2E-05", "RLY1=0", "ECC1", "XCC1", "HWRESET"}
	if len(got) != len(want) {
		t.Fatalf("sent commands = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("command[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestLateReplyNeverAnswersAnotherCommand reproduces the dangerous case for multi-channel
// instruments: the first command times out, the next one is sent immediately (a queued
// AutoEvent or API call), and the late reply then arrives. The late reply has the same
// format as a good one, so if it were read as the answer to the next command the values
// would silently shift between channels. Every read must return its own channel's value.
func TestLateReplyNeverAnswersAnotherCommand(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connCount atomic.Int32
	var firstCmdSeen atomic.Bool
	var p1Count atomic.Int32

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
					if !strings.HasPrefix(cmd, "P") {
						_, _ = fmt.Fprintf(c, "ERR\r")
						continue
					}
					if cmd == "P1" {
						p1Count.Add(1)
					}
					// Only the very first command of the test answers late: after the
					// client's 100 ms timeout, but while the next command is still waiting.
					if !firstCmdSeen.Swap(true) {
						time.Sleep(150 * time.Millisecond)
					}
					// The reply does not name the channel, like a real gauge ("1.2E-05").
					_, _ = fmt.Fprintf(c, "VAL=%s\r", strings.TrimPrefix(cmd, "P"))
				}
			}(conn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CR", "TimeoutMs": "100"},
	}
	read := func(channel string) (int32, error) {
		vals, err := drv.HandleReadCommands("gauge", protocols, []dsModels.CommandRequest{{
			DeviceResourceName: "Channel" + channel,
			Type:               common.ValueTypeInt32,
			Attributes:         map[string]any{"readCommand": "P" + channel, "readRegex": `^VAL=(\d+)$`},
		}})
		if err != nil {
			return 0, err
		}
		return vals[0].Int32Value()
	}

	if _, err := read("1"); err == nil {
		t.Fatal("expected a timeout error for the slow first command")
	}
	if p1Count.Load() != 1 {
		t.Fatalf("driver must never auto-resend a command: P1 sent %d times, want 1", p1Count.Load())
	}

	// No pause: the next commands go out while the late "VAL=1" is still on its way.
	for _, ch := range []string{"2", "3", "1", "2", "3"} {
		got, err := read(ch)
		if err != nil {
			t.Fatalf("read channel %s after timeout: %v", ch, err)
		}
		if want := ch; fmt.Sprint(got) != want {
			t.Fatalf("channel %s returned %d: a reply was taken as the answer to another command", ch, got)
		}
	}
	if connCount.Load() != 2 {
		t.Fatalf("a timeout must close the connection and the next read reconnect once: connCount = %d, want 2", connCount.Load())
	}
}

func TestReconnectAfterDropAndConcurrency(t *testing.T) {
	host, port, connCount := startMockASCIIServer(t, true)
	drv := NewDriver()
	drv.reconnectInterval = 50 * time.Millisecond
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

	// First write gets EOF from server drop (must NOT resend write)
	if err := drv.HandleWriteCommands("inst-drop", protocols, writeReq, []*dsModels.CommandValue{spCV}); err == nil {
		t.Fatal("expected EOF error on dropped connection")
	}

	// Subsequent concurrent reads transparently share the reconnected TCP connection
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
}

func TestBackgroundReconnectSupervisor(t *testing.T) {
	// Reserve an ephemeral port, then close it so the device starts unreachable.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	host, port, _ := net.SplitHostPort(addr)
	_ = ln.Close()

	drv := NewDriver()
	drv.reconnectInterval = 50 * time.Millisecond
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CR", "TimeoutMs": "200"},
	}
	if err := drv.AddDevice("bg-dev", protocols, models.Unlocked); err != nil {
		t.Fatalf("AddDevice: %v", err)
	}

	// While server is down, reads fail immediately without hanging.
	if _, err := drv.HandleReadCommands("bg-dev", protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "Ping",
		Type:               common.ValueTypeString,
		Attributes:         map[string]any{"readCommand": "PING"},
	}}); err == nil {
		t.Fatal("expected error while device is down")
	}

	// Bring server up on the same address; background supervisor must connect automatically.
	ln2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("re-listen %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = ln2.Close() })

	connectedCh := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := ln2.Accept()
			if err != nil {
				return
			}
			select {
			case connectedCh <- struct{}{}:
			default:
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\r')
					if err != nil {
						return
					}
					if strings.TrimRight(line, "\r\n") == "PING" {
						_, _ = fmt.Fprintf(c, "PONG\r")
					}
				}
			}(conn)
		}
	}()

	// Wait for the background loop to connect on its own (no commands sent!)
	select {
	case <-connectedCh:
	case <-time.After(1 * time.Second):
		t.Fatal("background reconnect supervisor did not connect after server came up")
	}

	// Poll briefly for stateMu to finish storing conn, then verify read succeeds.
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		vals, err := drv.HandleReadCommands("bg-dev", protocols, []dsModels.CommandRequest{{
			DeviceResourceName: "Ping",
			Type:               common.ValueTypeString,
			Attributes:         map[string]any{"readCommand": "PING"},
		}})
		if err == nil {
			if s, _ := vals[0].StringValue(); s != "PONG" {
				t.Fatalf("Ping = %q, want PONG", s)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("read failed after background reconnect: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReadLineWithTermRejectsOversizedFrames(t *testing.T) {
	oversized := strings.Repeat("A", maxFrameBytes+10)
	if _, err := readLineWithTerm(bufio.NewReader(strings.NewReader(oversized+"\n")), "\n"); err == nil {
		t.Fatal("expected error for oversized LF frame")
	}
	if _, err := readLineWithTerm(bufio.NewReader(strings.NewReader(oversized+semicolonFF)), semicolonFF); err == nil {
		t.Fatal("expected error for oversized SEMICOLON_FF frame")
	}
}

func TestLockedDeviceReleasesConnection(t *testing.T) {
	host, port, connCount := startMockASCIIServer(t, false)
	drv := NewDriver()
	drv.reconnectInterval = 50 * time.Millisecond
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })

	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CRLF", "TimeoutMs": "500"},
	}
	if err := drv.AddDevice("locked-dev", protocols, models.Locked); err != nil {
		t.Fatalf("AddDevice(LOCKED): %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if connCount.Load() != 0 {
		t.Fatalf("locked device must not open a TCP connection, got %d", connCount.Load())
	}

	if err := drv.UpdateDevice("locked-dev", protocols, models.Unlocked); err != nil {
		t.Fatalf("UpdateDevice(UNLOCKED): %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for connCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if connCount.Load() == 0 {
		t.Fatal("unlocked device did not connect")
	}

	if err := drv.UpdateDevice("locked-dev", protocols, models.Locked); err != nil {
		t.Fatalf("UpdateDevice(LOCKED): %v", err)
	}
	drv.mu.Lock()
	_, stillPresent := drv.clients["locked-dev"]
	drv.mu.Unlock()
	if stillPresent {
		t.Fatal("locking device must remove and close its active client")
	}
}

func TestRejectsNonFiniteFloatsAndFractionalInts(t *testing.T) {
	for _, raw := range []string{"NaN", "Inf", "-Inf", "+Inf"} {
		if _, err := parseValue(common.ValueTypeFloat32, raw); err == nil {
			t.Errorf("parseValue(Float32, %q) should fail", raw)
		}
		if _, err := parseValue(common.ValueTypeFloat64, raw); err == nil {
			t.Errorf("parseValue(Float64, %q) should fail", raw)
		}
	}
	if _, err := propToInt(float64(502.5), 0); err == nil {
		t.Error("propToInt(502.5) should fail")
	}
}

// A connected device without a reconnect supervisor lets these tests control
// every byte and hold the session independently of the network scheduler.
func pipeDevice(t *testing.T, timeout, requestTimeout int) (*Driver, *tcpClient, net.Conn, map[string]models.ProtocolProperties) {
	t.Helper()
	protocols := map[string]models.ProtocolProperties{"ascii-tcp": {
		"Host": "localhost", "Port": 1234, "Terminator": "CR", "TimeoutMs": timeout, "RequestTimeoutMs": requestTimeout,
	}}
	cfg, err := parseASCIIConfig(protocols)
	if err != nil {
		t.Fatal(err)
	}
	conn, peer := net.Pipe()
	t.Cleanup(func() { conn.Close(); peer.Close() })
	tc := &tcpClient{name: "test", cfg: cfg, ctx: context.Background(), conn: conn,
		reader: bufio.NewReader(conn), session: make(chan struct{}, 1)}
	d := NewDriver()
	d.clients[tc.name] = tc
	return d, tc, peer, protocols
}

func TestRequestExpiresWaitingForSession(t *testing.T) {
	drv, tc, peer, protocols := pipeDevice(t, 1000, 60)
	tc.session <- struct{}{}
	req := dsModels.CommandRequest{DeviceResourceName: "set", Type: common.ValueTypeBool, Attributes: map[string]any{"writeTemplate": "SET"}}
	cv, _ := dsModels.NewCommandValue("set", common.ValueTypeBool, true)
	err := drv.HandleWriteCommands(tc.name, protocols, []dsModels.CommandRequest{req}, []*dsModels.CommandValue{cv})
	<-tc.session
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "no command sent") {
		t.Fatalf("queued write: %v", err)
	}
	go func() {
		r := bufio.NewReader(peer)
		line, _ := r.ReadString('\r')
		fmt.Fprint(peer, line)
	}()
	vals, err := drv.HandleReadCommands(tc.name, protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "value", Type: common.ValueTypeString, Attributes: map[string]any{"readCommand": "NEXT"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if value, _ := vals[0].StringValue(); value != "NEXT" {
		t.Fatalf("unexpected queued command: %q", value)
	}
}

type deadlineRecorder struct {
	net.Conn
	deadlines []time.Time
}

func (c *deadlineRecorder) SetDeadline(end time.Time) error {
	if !end.IsZero() {
		c.deadlines = append(c.deadlines, end)
	}
	return c.Conn.SetDeadline(end)
}

func TestWriteBatchUsesOneDeadlineAndReportsPartialCompletion(t *testing.T) {
	drv, tc, peer, protocols := pipeDevice(t, 3000, 200)
	rec := &deadlineRecorder{Conn: tc.conn}
	tc.conn = rec
	go func() {
		r := bufio.NewReader(peer)
		for _, reply := range []string{"OK\r", "PENDING\r"} {
			if _, err := r.ReadString('\r'); err != nil {
				return
			}
			if _, err := io.WriteString(peer, reply); err != nil {
				return
			}
		}
	}()
	var reqs []dsModels.CommandRequest
	var params []*dsModels.CommandValue
	for _, name := range []string{"first", "second", "third"} {
		reqs = append(reqs, dsModels.CommandRequest{DeviceResourceName: name, Type: common.ValueTypeBool,
			Attributes: map[string]any{"writeTemplate": name, "writeAckRegex": "^OK$", "writePendingRegex": "^PENDING$"}})
		cv, _ := dsModels.NewCommandValue(name, common.ValueTypeBool, true)
		params = append(params, cv)
	}
	err := drv.HandleWriteCommands(tc.name, protocols, reqs, params)
	for _, msg := range []string{"second", "1 of 3", "1 subsequent", "PENDING", "outcome unknown"} {
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("missing %q in batch failure: %v", msg, err)
		}
	}
	if tc.isConnected() {
		t.Fatal("socket with missing final acknowledgement retained")
	}
	if len(rec.deadlines) != 2 || !rec.deadlines[0].Equal(rec.deadlines[1]) {
		t.Fatalf("batch deadlines: %v", rec.deadlines)
	}
}

// An instrument that answers one command with two lines must not shift the replies of the
// commands that follow. The extra line is checked both when it arrives together with the
// reply (already buffered by the driver) and when it arrives a moment later (still waiting
// on the connection).
func TestExtraLineNeverAnswersTheNextCommand(t *testing.T) {
	for _, tc := range []struct {
		name       string
		extraDelay time.Duration
	}{
		{"extra line in the same packet", 0},
		{"extra line arrives later", 20 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
							switch strings.TrimRight(line, "\r\n") {
							case "P1":
								if tc.extraDelay == 0 {
									_, _ = io.WriteString(c, "1.20E-05\r\n9.99E-01\r\n")
									continue
								}
								_, _ = io.WriteString(c, "1.20E-05\r\n")
								time.Sleep(tc.extraDelay)
								_, _ = io.WriteString(c, "9.99E-01\r\n")
							case "P2":
								_, _ = io.WriteString(c, "3.00E-03\r\n")
							}
						}
					}(conn)
				}
			}()

			host, port, _ := net.SplitHostPort(ln.Addr().String())
			drv := NewDriver()
			_ = drv.Initialize(nil)
			t.Cleanup(func() { _ = drv.Stop(true) })
			protocols := map[string]models.ProtocolProperties{
				"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CRLF", "TimeoutMs": "500"},
			}
			read := func(cmd string) string {
				t.Helper()
				vals, err := drv.HandleReadCommands("gauge", protocols, []dsModels.CommandRequest{{
					DeviceResourceName: cmd,
					Type:               common.ValueTypeString,
					Attributes:         map[string]any{"readCommand": cmd},
				}})
				if err != nil {
					t.Fatalf("read %s: %v", cmd, err)
				}
				s, _ := vals[0].StringValue()
				return s
			}

			if got := read("P1"); got != "1.20E-05" {
				t.Fatalf("P1 = %q, want 1.20E-05", got)
			}
			time.Sleep(tc.extraDelay + 50*time.Millisecond) // Let the extra line reach the driver.
			if got := read("P2"); got != "3.00E-03" {
				t.Fatalf("P2 = %q, want 3.00E-03: the extra line of P1 was taken as the answer", got)
			}
		})
	}
}

// When the instrument closed the connection while it was idle (a reboot, for example), the
// next command must go out on a new connection instead of failing. A write is used on
// purpose: replacing the connection is safe because nothing had been sent yet.
func TestClosedConnectionIsReplacedBeforeSending(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connCount, setCount atomic.Int32
	firstClosed := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if connCount.Add(1) == 1 {
				_ = conn.Close() // The instrument drops the first connection while idle.
				close(firstClosed)
				continue
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(line, "SET ") {
						setCount.Add(1)
						_, _ = io.WriteString(c, "OK\r\n")
					}
				}
			}(conn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })
	protocols := map[string]models.ProtocolProperties{
		"ascii-tcp": {"Host": host, "Port": port, "Terminator": "CRLF", "TimeoutMs": "500"},
	}
	if err := drv.AddDevice("relay", protocols, models.Unlocked); err != nil {
		t.Fatalf("AddDevice: %v", err)
	}
	select {
	case <-firstClosed:
	case <-time.After(time.Second):
		t.Fatal("background loop did not connect")
	}
	time.Sleep(50 * time.Millisecond) // Let the close reach the driver's side of the socket.

	cv, _ := dsModels.NewCommandValue("Output", common.ValueTypeInt32, int32(1))
	err = drv.HandleWriteCommands("relay", protocols, []dsModels.CommandRequest{{
		DeviceResourceName: "Output",
		Type:               common.ValueTypeInt32,
		Attributes:         map[string]any{"writeTemplate": "SET {value}", "writeAckRegex": `^OK$`},
	}}, []*dsModels.CommandValue{cv})
	if err != nil {
		t.Fatalf("write after idle close: %v", err)
	}
	if setCount.Load() != 1 || connCount.Load() != 2 {
		t.Fatalf("SET sent %d times over %d connections, want once over 2", setCount.Load(), connCount.Load())
	}
}

// An instrument that keeps talking without being asked cannot be cleaned up by discarding:
// the check gives up after maxFrameBytes so the connection gets replaced.
func TestPreSendCheckGivesUpOnEndlessChatter(t *testing.T) {
	conn := chattyConn{}
	discarded, err := checkBeforeSend(conn, bufio.NewReader(conn))
	if err == nil || !strings.Contains(err.Error(), "without being asked") {
		t.Fatalf("want a chatter error, got %v (discarded %d bytes)", err, len(discarded))
	}
}

// chattyConn always has more text to read, like an instrument that never stops sending.
// Only the two methods the pre-send check uses are implemented.
type chattyConn struct{ net.Conn }

func (chattyConn) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'X'
	}
	return len(p), nil
}

func (chattyConn) SetReadDeadline(time.Time) error { return nil }
