// profile-lab helps write device profiles for the ASCII driver: a supervisor
// agent watches the raw TCP traffic and teaches an executor agent that only
// sees what EdgeX sees. See README.md.
package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

//go:embed agents/supervisor.md
var supervisorPrompt string

//go:embed agents/executor.md
var executorPrompt string

const usage = `profile-lab: write ASCII device profiles with a supervisor agent that sees the wire.

Commands:
  profile-lab run  --instrument HOST:PORT --profile FILE [options]   start the two agents in Claude Code
  profile-lab tap  --upstream HOST:PORT [--listen ADDR] [--log FILE] record traffic for a human
  profile-lab mcp  --upstream HOST:PORT [options]                     the MCP server Claude Code starts

Run "profile-lab <command> -h" for the options of each command.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "tap":
		err = cmdTap(os.Args[2:])
	case "mcp":
		err = cmdMCP(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "profile-lab:", err)
		os.Exit(1)
	}
}

// labFlags are shared by `mcp` and `run`; `run` forwards them to `mcp`.
type labFlags struct {
	probeAllow  string
	allowWrites bool
	terminator  string
	timeoutMs   int
}

func (f *labFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.probeAllow, "probe-allow", "", "regex of commands the supervisor may send directly to the instrument; empty disables probing (safe default for real hardware)")
	fs.BoolVar(&f.allowWrites, "allow-writes", false, "let the executor write through the driver (state-changing commands)")
	fs.StringVar(&f.terminator, "terminator", "", "default device Terminator (CRLF, LF, CR, SEMICOLON_FF); agents can override per call")
	fs.IntVar(&f.timeoutMs, "timeout-ms", 0, "default device TimeoutMs; agents can override per call")
}

func (f *labFlags) args() []string {
	a := []string{}
	if f.probeAllow != "" {
		a = append(a, "--probe-allow", f.probeAllow)
	}
	if f.allowWrites {
		a = append(a, "--allow-writes")
	}
	if f.terminator != "" {
		a = append(a, "--terminator", f.terminator)
	}
	if f.timeoutMs > 0 {
		a = append(a, "--timeout-ms", fmt.Sprint(f.timeoutMs))
	}
	return a
}

func cmdTap(args []string) error {
	fs := flag.NewFlagSet("tap", flag.ExitOnError)
	upstream := fs.String("upstream", "", "instrument address HOST:PORT (required)")
	listen := fs.String("listen", "127.0.0.1:19001", "address the device service connects to instead of the instrument")
	logPath := fs.String("log", "", "also append every frame as JSON Lines to this file")
	_ = fs.Parse(args)
	if *upstream == "" {
		return errors.New("--upstream is required")
	}
	var sink *os.File
	if *logPath != "" {
		var err error
		if sink, err = os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			return err
		}
		defer sink.Close()
	}
	wl := NewWireLog(1000, nil)
	if sink != nil {
		wl.sink = sink
	}
	wl.OnFrame = func(f Frame) { fmt.Print(wl.Format([]Frame{f})) }
	tap := &Tap{Upstream: *upstream, Log: wl}
	if err := tap.Listen(*listen); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "tap listening on %s, forwarding to %s. Point the device's Host/Port at the tap. Ctrl+C to stop.\n", tap.Addr(), *upstream)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	tap.Close()
	return nil
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	upstream := fs.String("upstream", "", "instrument address HOST:PORT (required)")
	listen := fs.String("listen", "127.0.0.1:0", "tap address the driver connects to")
	runDir := fs.String("run-dir", ".", "where wire.jsonl and report.md are written")
	var lf labFlags
	lf.register(fs)
	_ = fs.Parse(args)
	if *upstream == "" {
		return errors.New("--upstream is required")
	}
	if err := os.MkdirAll(*runDir, 0o755); err != nil {
		return err
	}
	sink, err := os.OpenFile(filepath.Join(*runDir, "wire.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer sink.Close()

	lab, cleanup, err := newLab(*upstream, *listen, *runDir, lf, NewWireLog(5000, sink))
	if err != nil {
		return err
	}
	defer cleanup()
	return lab.ServeMCP(os.Stdin, os.Stdout)
}

func newLab(upstream, listen, runDir string, lf labFlags, wl *WireLog) (*Lab, func(), error) {
	var allow *regexp.Regexp
	if lf.probeAllow != "" {
		var err error
		if allow, err = regexp.Compile(lf.probeAllow); err != nil {
			return nil, nil, fmt.Errorf("--probe-allow: %w", err)
		}
	}
	tap := &Tap{Upstream: upstream, Log: wl}
	if err := tap.Listen(listen); err != nil {
		return nil, nil, err
	}
	runner, err := NewRunner(tap.Addr(), wl)
	if err != nil {
		tap.Close()
		return nil, nil, err
	}
	runner.Writes = lf.allowWrites
	lab := &Lab{
		Upstream: upstream, TapAddr: tap.Addr(), RunDir: runDir, Log: wl, Runner: runner,
		Prober:   &Prober{Upstream: upstream, Allow: allow, Log: wl},
		Defaults: DeviceSettings{Terminator: lf.terminator, TimeoutMs: lf.timeoutMs},
	}
	return lab, func() { runner.Close(); tap.Close() }, nil
}

type agentDef struct {
	Description string   `json:"description"`
	Prompt      string   `json:"prompt"`
	Tools       []string `json:"tools"`
	Model       string   `json:"model,omitempty"`
}

func mcpTool(name string) string { return "mcp__profile-lab__" + name }

func agentDefs(model string) map[string]agentDef {
	return map[string]agentDef{
		"profile-supervisor": {
			Description: "Watches the raw TCP traffic and teaches the executor how to write the device profile.",
			Prompt:      supervisorPrompt,
			Tools: []string{"Read", "Glob", "Grep", "Agent", "SendMessage", "ToolSearch",
				mcpTool("lab_info"), mcpTool("wire_log"), mcpTool("wire_probe"), mcpTool("lab_report")},
			Model: model,
		},
		"profile-executor": {
			Description: "Writes and tests the device profile through the real ASCII driver, blind to the wire like EdgeX. Use it for every profile edit and device read/write.",
			Prompt:      executorPrompt,
			Tools: []string{"Read", "Write", "Edit",
				mcpTool("lab_info"), mcpTool("profile_check"), mcpTool("device_read"), mcpTool("device_write")},
			Model: model,
		},
	}
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	instrument := fs.String("instrument", "", "instrument (or simulator) address HOST:PORT (required)")
	profile := fs.String("profile", "", "device profile YAML the executor writes; may not exist yet (required)")
	manual := fs.String("manual", "", "instrument manual or notes (Markdown, text or PDF)")
	goal := fs.String("goal", "", "what the profile must cover; default: every read function in the manual")
	runDir := fs.String("run-dir", "", "where the session files go; default .profile-lab/runs/<timestamp>")
	headless := fs.Bool("headless", false, "run without interaction (claude -p) and print progress")
	model := fs.String("model", "", "Claude model for both agents (default: Claude Code's default)")
	claudeBin := fs.String("claude", "claude", "Claude Code executable")
	dryRun := fs.Bool("dry-run", false, "write the session files and print the claude command without running it")
	var lf labFlags
	lf.register(fs)
	_ = fs.Parse(args)
	if *instrument == "" || *profile == "" {
		return errors.New("--instrument and --profile are required")
	}

	abs := func(p string) string {
		if p == "" {
			return ""
		}
		a, err := filepath.Abs(p)
		if err != nil {
			return p
		}
		return a
	}
	profilePath, manualPath := abs(*profile), abs(*manual)
	if manualPath != "" {
		if _, err := os.Stat(manualPath); err != nil {
			return fmt.Errorf("--manual: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(profilePath), 0o755); err != nil {
		return err
	}
	dir := *runDir
	if dir == "" {
		dir = filepath.Join(".profile-lab", "runs", time.Now().Format("20060102-150405"))
	}
	dir = abs(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}

	mcpArgs := append([]string{"mcp", "--upstream", *instrument, "--run-dir", dir}, lf.args()...)
	mcpConfig := map[string]any{"mcpServers": map[string]any{"profile-lab": map[string]any{"command": self, "args": mcpArgs}}}
	if err := writeJSON(filepath.Join(dir, "mcp.json"), mcpConfig); err != nil {
		return err
	}
	// agents.json is kept for reference; Claude Code gets the agents inline,
	// because interactive sessions only accept a file path with --print.
	agents := agentDefs(*model)
	if err := writeJSON(filepath.Join(dir, "agents.json"), agents); err != nil {
		return err
	}
	agentsInline, err := json.Marshal(agents)
	if err != nil {
		return err
	}

	task := fmt.Sprintf(`Write and verify an EdgeX device profile for the ASCII instrument at %s.
Profile file (the executor writes it; it may not exist yet): %s
Manual: %s
Goal: %s
Session files and your report go to: %s
Start with lab_info.`, *instrument, profilePath, orDefault(manualPath, "none; learn the protocol from the wire"),
		orDefault(*goal, "model every read function the instrument offers, grouped in a sensible deviceCommand; writes only if this session allows them"), dir)
	if err := os.WriteFile(filepath.Join(dir, "task.md"), []byte(task+"\n"), 0o644); err != nil {
		return err
	}

	cargs := []string{
		"--mcp-config", filepath.Join(dir, "mcp.json"), "--strict-mcp-config",
		"--agents", string(agentsInline), "--agent", "profile-supervisor",
		"--add-dir", filepath.Dir(profilePath),
		"--permission-mode", "acceptEdits",
		"--allowedTools", "mcp__profile-lab", "Read", "Glob", "Grep", "Agent", "SendMessage", "ToolSearch",
	}
	if manualPath != "" {
		cargs = append(cargs, "--add-dir", filepath.Dir(manualPath))
	}
	if *model != "" {
		cargs = append(cargs, "--model", *model)
	}
	if *headless {
		cargs = append(cargs, "-p", "--output-format", "stream-json", "--verbose")
	}
	cargs = append(cargs, "--", task)

	if *dryRun {
		fmt.Printf("cd %q && %s %s\n", dir, *claudeBin, shellJoin(cargs))
		return nil
	}
	fmt.Fprintf(os.Stderr, "profile-lab session in %s\n", dir)
	cmd := exec.Command(*claudeBin, cargs...)
	cmd.Dir = dir // isolates the session from the repo's own CLAUDE.md and memory
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	if !*headless {
		cmd.Stdout = os.Stdout
		return cmd.Run()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	transcript, err := os.Create(filepath.Join(dir, "transcript.jsonl"))
	if err != nil {
		return err
	}
	defer transcript.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	printStream(out, transcript)
	if err := cmd.Wait(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "\nreport: %s\nwire log: %s\n", filepath.Join(dir, "report.md"), filepath.Join(dir, "wire.jsonl"))
	return nil
}

// printStream copies Claude's stream-json to the transcript and prints a
// readable trace: which agent called which tool, and what the agents said.
func printStream(r interface{ Read([]byte) (int, error) }, transcript *os.File) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		_, _ = transcript.Write(append(append([]byte{}, line...), '\n'))
		var ev struct {
			Type            string `json:"type"`
			ParentToolUseID string `json:"parent_tool_use_id"`
			Result          string `json:"result"`
			Message         struct {
				Content []struct {
					Type  string         `json:"type"`
					Text  string         `json:"text"`
					Name  string         `json:"name"`
					Input map[string]any `json:"input"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		who := "supervisor"
		if ev.ParentToolUseID != "" {
			who = "  executor"
		}
		switch ev.Type {
		case "assistant":
			for _, c := range ev.Message.Content {
				switch c.Type {
				case "text":
					if t := strings.TrimSpace(c.Text); t != "" {
						fmt.Printf("[%s] %s\n", who, t)
					}
				case "tool_use":
					in, _ := json.Marshal(c.Input)
					s := string(in)
					if len(s) > 160 {
						s = s[:160] + "…"
					}
					fmt.Printf("[%s] → %s %s\n", who, strings.TrimPrefix(c.Name, "mcp__profile-lab__"), s)
				}
			}
		case "result":
			fmt.Printf("\n=== result ===\n%s\n", ev.Result)
		}
	}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`*?[]{}()<>|&;#~!") {
			q[i] = a
		} else {
			q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(q, " ")
}
