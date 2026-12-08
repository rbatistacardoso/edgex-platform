package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeInstrument answers "T1?" with "T1 +023.4 C" and "SP 10" with "OK",
// both ended by CR, after an optional banner.
func fakeInstrument(t *testing.T, banner string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if banner != "" {
					_, _ = c.Write([]byte(banner + "\r"))
				}
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\r')
					if err != nil {
						return
					}
					cmd := strings.TrimLeft(strings.TrimSuffix(line, "\r"), "\n")
					reply := "ERR 01"
					switch cmd {
					case "T1?":
						reply = "T1 +023.4 C"
					case "SP 10":
						reply = "OK"
					}
					_, _ = c.Write([]byte(reply + "\r"))
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

const testProfile = `name: "Test-Profile"
deviceResources:
  - name: "T1"
    attributes:
      readCommand: "T1?"
      readRegex: '^T1 ([+-]?[0-9.]+) C$'
    properties: { valueType: "Float32", readWrite: "R" }
  - name: "Setpoint"
    attributes:
      readCommand: "SP?"
      writeTemplate: "SP {value}"
      writeAckRegex: '^OK$'
    properties: { valueType: "Int32", readWrite: "RW" }
deviceCommands:
  - name: "Telemetry"
    readWrite: "R"
    resourceOperations:
      - deviceResource: "T1"
`

func newTestLab(t *testing.T, upstream string, lf labFlags) *Lab {
	t.Helper()
	lab, cleanup, err := newLab(upstream, "127.0.0.1:0", t.TempDir(), lf, NewWireLog(100, nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return lab
}

func writeProfile(t *testing.T, body string) *Profile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := LoadProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func wireText(lab *Lab) string {
	f, _ := lab.Log.Since(0, 0)
	return lab.Log.Format(f)
}

func TestReadThroughTapRecordsWire(t *testing.T) {
	lab := newTestLab(t, fakeInstrument(t, ""), labFlags{})
	p := writeProfile(t, testProfile)
	got, err := lab.Runner.Read(p, "Telemetry", DeviceSettings{Terminator: "CR", TimeoutMs: 500})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != "T1 = 23.4 (Float32)" {
		t.Fatalf("read = %q", got)
	}
	w := wireText(lab)
	for _, want := range []string{`driver → "T1?\r"`, `driver ← "T1 +023.4 C\r"`, "executor action 1: READ Telemetry", "READ ok"} {
		if !strings.Contains(w, want) {
			t.Errorf("wire log lacks %q:\n%s", want, w)
		}
	}
}

// The lesson the lab exists for: EdgeX only sees a timeout, the wire shows
// the reply arrived but ended with CR while the device expects CRLF.
func TestWrongTerminatorVisibleOnlyOnWire(t *testing.T) {
	lab := newTestLab(t, fakeInstrument(t, ""), labFlags{})
	p := writeProfile(t, testProfile)
	_, err := lab.Runner.Read(p, "T1", DeviceSettings{Terminator: "CRLF", TimeoutMs: 300})
	if err == nil {
		t.Fatal("expected the read to fail")
	}
	// The instrument never sees a CR-terminated command... except the CR of CRLF,
	// so it does answer; the driver waits for '\n' that never comes.
	if !strings.Contains(err.Error(), "timeout") {
		t.Errorf("EdgeX-side error = %v", err)
	}
	if w := wireText(lab); !strings.Contains(w, `← "T1 +023.4 C\r"`) {
		t.Errorf("wire log should show the unread reply:\n%s", w)
	}
}

func TestBannerShiftsTheConversation(t *testing.T) {
	lab := newTestLab(t, fakeInstrument(t, "TC-200 READY"), labFlags{})
	p := writeProfile(t, testProfile)
	_, err := lab.Runner.Read(p, "T1", DeviceSettings{Terminator: "CR", TimeoutMs: 500})
	if err == nil || !strings.Contains(err.Error(), `"TC-200 READY"`) {
		t.Fatalf("first read should take the banner as the reply, got %v", err)
	}
	// The real reply to T1? is still buffered and answers the next request.
	got, err := lab.Runner.Read(p, "T1", DeviceSettings{Terminator: "CR", TimeoutMs: 500})
	if err != nil || got != "T1 = 23.4 (Float32)" {
		t.Fatalf("second read = %q, %v", got, err)
	}
	if w := wireText(lab); !strings.Contains(w, `← "TC-200 READY\r"`) {
		t.Errorf("wire log should show the banner:\n%s", w)
	}
}

func TestWritesAreGated(t *testing.T) {
	lab := newTestLab(t, fakeInstrument(t, ""), labFlags{})
	p := writeProfile(t, testProfile)
	s := DeviceSettings{Terminator: "CR", TimeoutMs: 500}
	if err := lab.Runner.Write(p, "Setpoint", "10", s); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("write without --allow-writes = %v", err)
	}
	lab.Runner.Writes = true
	if err := lab.Runner.Write(p, "Setpoint", "10", s); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := lab.Runner.Write(p, "T1", "1", s); err == nil {
		t.Fatal("write to a read-only resource should fail")
	}
	if !strings.Contains(wireText(lab), `driver → "SP 10\r"`) {
		t.Error("write not on the wire")
	}
}

func TestProbe(t *testing.T) {
	addr := fakeInstrument(t, "TC-200 READY")
	lab := newTestLab(t, addr, labFlags{})
	if _, err := lab.Prober.Probe("T1?", "CR", 200*time.Millisecond); err == nil {
		t.Fatal("probing must be off by default")
	}
	lab.Prober.Allow = regexp.MustCompile(`\?$`)
	if _, err := lab.Prober.Probe("SP 10", "CR", 200*time.Millisecond); err == nil {
		t.Fatal("command outside --probe-allow was sent")
	}
	got, err := lab.Prober.Probe("T1?", "CR", 300*time.Millisecond)
	if err != nil || !strings.Contains(got, `"TC-200 READY\rT1 +023.4 C\r"`) {
		t.Fatalf("probe = %q, %v", got, err)
	}
	got, err = lab.Prober.Probe("", "", 200*time.Millisecond)
	if err != nil || !strings.Contains(got, "TC-200 READY") {
		t.Fatalf("listen-only probe = %q, %v", got, err)
	}
}

func TestProfileCheck(t *testing.T) {
	p := writeProfile(t, testProfile)
	if probs := p.Check(); len(probs) != 0 {
		t.Fatalf("valid profile flagged: %v", probs)
	}
	bad := writeProfile(t, `name: "Bad"
deviceResources:
  - name: "A"
    attributes: { readComand: "X", readRegex: "(" }
    properties: { valueType: "Float", readWrite: "R" }
deviceCommands:
  - name: "C"
    readWrite: "R"
    resourceOperations: [ { deviceResource: "B" } ]
`)
	joined := strings.Join(bad.Check(), "\n")
	for _, want := range []string{`valueType "Float"`, `"readComand" is not used`, "no readCommand", "readRegex does not compile", `unknown resource "B"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("check lacks %q:\n%s", want, joined)
		}
	}
}

func TestTypedValue(t *testing.T) {
	for _, c := range []struct{ typ, in string }{{"Int8", "-5"}, {"Uint16", "65535"}, {"Float32", "1.5"}, {"Bool", "true"}, {"String", "x"}} {
		if _, err := typedValue(c.typ, c.in); err != nil {
			t.Errorf("%s %q: %v", c.typ, c.in, err)
		}
	}
	if _, err := typedValue("Int8", "300"); err == nil {
		t.Error("Int8 300 should overflow")
	}
}

func TestMCPSession(t *testing.T) {
	lab := newTestLab(t, fakeInstrument(t, ""), labFlags{terminator: "CR"})
	path := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(path, []byte(testProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = lab.ServeMCP(inR, outW); outW.Close() }()
	dec := json.NewDecoder(outR)
	call := func(id int, method string, params any) map[string]any {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if _, err := inW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		var resp map[string]any
		if err := dec.Decode(&resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	init := call(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if init["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize = %v", init)
	}
	_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"))
	list := call(2, "tools/list", map[string]any{})
	if n := len(list["result"].(map[string]any)["tools"].([]any)); n != 7 {
		t.Fatalf("tools = %d", n)
	}
	text := func(r map[string]any) (string, bool) {
		res := r["result"].(map[string]any)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
	}
	if s, isErr := text(call(3, "tools/call", map[string]any{"name": "device_read", "arguments": map[string]any{"profile_path": path, "target": "T1"}})); isErr || s != "T1 = 23.4 (Float32)" {
		t.Fatalf("device_read = %q (error %v)", s, isErr)
	}
	if s, _ := text(call(4, "tools/call", map[string]any{"name": "wire_log", "arguments": map[string]any{}})); !strings.Contains(s, `← "T1 +023.4 C\r"`) {
		t.Fatalf("wire_log = %q", s)
	}
	if s, isErr := text(call(5, "tools/call", map[string]any{"name": "wire_probe", "arguments": map[string]any{"command": "T1?"}})); !isErr || !strings.Contains(s, "disabled") {
		t.Fatalf("wire_probe = %q", s)
	}
	if e := call(6, "nope", nil); e["error"] == nil {
		t.Fatal("unknown method should error")
	}
	inW.Close()
}
