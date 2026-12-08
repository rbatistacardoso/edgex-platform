package main

// A minimal Model Context Protocol server (JSON-RPC 2.0, one message per line
// on stdin/stdout) exposing the lab's tools. Claude Code starts it as a child
// process; both agents share this process, so the executor's reads and the
// supervisor's wire log see the same tap.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(args map[string]any) (string, error)
}

// Lab holds everything the tools act on.
type Lab struct {
	Upstream string
	TapAddr  string
	RunDir   string
	Log      *WireLog
	Runner   *Runner
	Prober   *Prober
	Defaults DeviceSettings
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

func argStr(a map[string]any, k string) string {
	if v, ok := a[k].(string); ok {
		return v
	}
	return ""
}

func argInt(a map[string]any, k string) int {
	if v, ok := a[k].(float64); ok {
		return int(v)
	}
	return 0
}

func (l *Lab) settings(a map[string]any) DeviceSettings {
	s := l.Defaults
	if v := argStr(a, "terminator"); v != "" {
		s.Terminator = v
	}
	if v := argInt(a, "timeout_ms"); v > 0 {
		s.TimeoutMs = v
	}
	return s
}

func (l *Lab) Tools() []tool {
	deviceProps := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"profile_path": str("Path of the device profile YAML to use."),
			"terminator":   str("Device setting Terminator: CRLF, LF, CR or SEMICOLON_FF. Default " + orDefault(l.Defaults.Terminator, "CRLF") + "."),
			"timeout_ms":   num(fmt.Sprintf("Device setting TimeoutMs. Default %d.", orDefaultInt(l.Defaults.TimeoutMs, 2000))),
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	return []tool{
		{
			Name:        "lab_info",
			Description: "Describe this lab session: instrument address, what is allowed (probing, writes), defaults and where files go.",
			InputSchema: obj(map[string]any{}),
			run: func(map[string]any) (string, error) {
				probe := "disabled"
				if l.Prober.Allow != nil {
					probe = "allowed for commands matching " + l.Prober.Allow.String()
				}
				return fmt.Sprintf("instrument: %s\ndriver connects through tap: %s\nprobing: %s\nwrites: %v\ndefault Terminator: %s, TimeoutMs: %d\nrun dir: %s\nlast wire seq: %d",
					l.Upstream, l.TapAddr, probe, l.Runner.Writes, orDefault(l.Defaults.Terminator, "CRLF"), orDefaultInt(l.Defaults.TimeoutMs, 2000), l.RunDir, l.Log.LastSeq()), nil
			},
		},
		{
			Name:        "profile_check",
			Description: "Check a device profile file the way EdgeX and the ASCII driver would, without talking to the instrument.",
			InputSchema: obj(map[string]any{"profile_path": str("Path of the device profile YAML.")}, "profile_path"),
			run: func(a map[string]any) (string, error) {
				p, err := LoadProfile(argStr(a, "profile_path"))
				if err != nil {
					return "", err
				}
				if probs := p.Check(); len(probs) > 0 {
					return "", fmt.Errorf("%d problem(s):\n- %s", len(probs), strings.Join(probs, "\n- "))
				}
				return fmt.Sprintf("profile %q OK: %d resources, %d commands", p.Name, len(p.DeviceResources), len(p.DeviceCommands)), nil
			},
		},
		{
			Name:        "device_read",
			Description: "Read a deviceCommand or a deviceResource through the real ASCII driver, as core-command would. Returns the values or the exact error EdgeX would report. The connection persists between calls like in the device service; changing terminator or timeout_ms reconnects.",
			InputSchema: obj(deviceProps(map[string]any{"target": str("deviceCommand or deviceResource name.")}), "profile_path", "target"),
			run: func(a map[string]any) (string, error) {
				p, err := LoadProfile(argStr(a, "profile_path"))
				if err != nil {
					return "", err
				}
				return l.Runner.Read(p, argStr(a, "target"), l.settings(a))
			},
		},
		{
			Name:        "device_write",
			Description: "Write a value to one writable deviceResource through the real ASCII driver. Only works when the session allows writes.",
			InputSchema: obj(deviceProps(map[string]any{
				"resource": str("deviceResource name."),
				"value":    str("Value as text, e.g. 25.5 or true."),
			}), "profile_path", "resource", "value"),
			run: func(a map[string]any) (string, error) {
				p, err := LoadProfile(argStr(a, "profile_path"))
				if err != nil {
					return "", err
				}
				if err := l.Runner.Write(p, argStr(a, "resource"), argStr(a, "value"), l.settings(a)); err != nil {
					return "", err
				}
				return "write accepted", nil
			},
		},
		{
			Name:        "wire_log",
			Description: "Raw TCP traffic recorded by the tap, oldest first: '→' client to instrument, '←' instrument to client, control bytes escaped (\\r, \\n, \\xNN). Notes (----) mark each executor action and its result. Use 'since' with the last seq you saw to get only new frames.",
			InputSchema: obj(map[string]any{
				"since": num("Return frames with seq greater than this. Default 0."),
				"limit": num("Maximum frames. Default 200."),
			}),
			run: func(a map[string]any) (string, error) {
				limit := argInt(a, "limit")
				if limit <= 0 {
					limit = 200
				}
				frames, dropped := l.Log.Since(argInt(a, "since"), limit)
				if len(frames) == 0 {
					return fmt.Sprintf("no new frames (last seq %d)", l.Log.LastSeq()), nil
				}
				out := l.Log.Format(frames)
				if dropped {
					out = "(older frames were dropped from memory; the full log is wire.jsonl in the run dir)\n" + out
				}
				if last := frames[len(frames)-1].Seq; last < l.Log.LastSeq() {
					out += fmt.Sprintf("(more frames after seq %d)\n", last)
				}
				return out, nil
			},
		},
		{
			Name:        "wire_probe",
			Description: "Open a fresh connection straight to the instrument, optionally send one command, and return every byte received while listening. An empty command just listens (shows banners and unsolicited messages). Only commands allowed by the session's probe filter are sent.",
			InputSchema: obj(map[string]any{
				"command":    str("Command text without terminator. Empty to only listen."),
				"terminator": str("CRLF, LF, CR, SEMICOLON_FF or NONE. Default CRLF."),
				"listen_ms":  num("How long to collect bytes. Default 1500, max 30000."),
			}),
			run: func(a map[string]any) (string, error) {
				return l.Prober.Probe(argStr(a, "command"), argStr(a, "terminator"), time.Duration(argInt(a, "listen_ms"))*time.Millisecond)
			},
		},
		{
			Name:        "lab_report",
			Description: "Save the final lab report (Markdown) as report.md in the run dir.",
			InputSchema: obj(map[string]any{"markdown": str("The report.")}, "markdown"),
			run: func(a map[string]any) (string, error) {
				path := filepath.Join(l.RunDir, "report.md")
				if err := os.WriteFile(path, []byte(argStr(a, "markdown")), 0o644); err != nil {
					return "", err
				}
				return "saved " + path, nil
			},
		},
	}
}

// ServeMCP answers requests until in is closed.
func (l *Lab) ServeMCP(in io.Reader, out io.Writer) error {
	tools := l.Tools()
	byName := map[string]tool{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	var wmu sync.Mutex
	enc := json.NewEncoder(out)
	reply := func(m rpcMessage) {
		m.JSONRPC = "2.0"
		wmu.Lock()
		defer wmu.Unlock()
		_ = enc.Encode(m)
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req rpcMessage
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			reply(rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}})
			continue
		}
		if len(req.ID) == 0 || req.Method == "" {
			continue // notification or a response to us: nothing to answer
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			reply(rpcMessage{ID: req.ID, Result: map[string]any{
				"protocolVersion": orDefault(p.ProtocolVersion, "2025-06-18"),
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "profile-lab", "version": "1.0.0"},
			}})
		case "ping":
			reply(rpcMessage{ID: req.ID, Result: map[string]any{}})
		case "tools/list":
			reply(rpcMessage{ID: req.ID, Result: map[string]any{"tools": tools}})
		case "resources/list":
			reply(rpcMessage{ID: req.ID, Result: map[string]any{"resources": []any{}}})
		case "prompts/list":
			reply(rpcMessage{ID: req.ID, Result: map[string]any{"prompts": []any{}}})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				reply(rpcMessage{ID: req.ID, Error: &rpcError{Code: -32602, Message: err.Error()}})
				continue
			}
			t, ok := byName[p.Name]
			if !ok {
				reply(rpcMessage{ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool " + p.Name}})
				continue
			}
			if p.Arguments == nil {
				p.Arguments = map[string]any{}
			}
			// Tools run concurrently; the runner serializes device access itself.
			go func(id json.RawMessage) {
				text, err := t.run(p.Arguments)
				isErr := err != nil
				if isErr {
					text = "ERROR: " + err.Error()
				}
				reply(rpcMessage{ID: id, Result: map[string]any{
					"content": []any{map[string]any{"type": "text", "text": text}},
					"isError": isErr,
				}})
			}(req.ID)
		default:
			reply(rpcMessage{ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method}})
		}
	}
	return sc.Err()
}
