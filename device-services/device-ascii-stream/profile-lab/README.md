# profile-lab

A tool for writing device profiles for the [ASCII driver](../README.md) with two AI agents.
The **executor** writes the profile and tests it through the real driver code, seeing only what
EdgeX sees: values or error messages. The **supervisor** sees the raw TCP traffic between the
driver and the instrument, works out what the instrument really does, and teaches the executor.

Why: when a profile is wrong, EdgeX reports a symptom ("timeout", "regex no match") but not the
cause. The cause is on the wire: a reply ended by CR instead of CRLF, a banner sent on connect
that shifts every reply by one, an alarm line nobody asked for, a reply spread over two lines.
Some of these a profile can fix; others need a driver feature, and the lab says which.

For a plain-language walkthrough in Portuguese, see
[docs/LABORATORIO-PROFILES.md](../../../docs/LABORATORIO-PROFILES.md).

## Quick start (simulator)

From the repository root, in two terminals:

```bash
make lab-sim
```

```bash
make lab
```

`make lab-sim` starts the fictional TC-200 temperature controller on `127.0.0.1:9101`
(simulator persona `tc200`: CR terminator, banner on connect, an alarm line every 30 s, a
two-line reply to `OUT?`). `make lab` builds `bin/profile-lab` and opens Claude Code with the
supervisor as the main agent; the profile is written to `.profile-lab/tc200.yaml` and the
session files to `.profile-lab/runs/<timestamp>/`.

Override `LAB_INSTRUMENT`, `LAB_PROFILE`, `LAB_MANUAL` and `LAB_FLAGS` for another instrument,
and add options such as `--headless` with `LAB_EXTRA`.
`LAB_FLAGS` defaults to `--probe-allow '\?$'` (the supervisor may send query commands); set it
empty for real hardware unless you know every matching command is harmless.

## Commands

| Command | Purpose |
|---|---|
| `profile-lab run` | Write the session files and start Claude Code with both agents |
| `profile-lab tap` | Record traffic for a human: point a device's `Host`/`Port` at the tap and watch the frames |
| `profile-lab mcp` | The MCP server Claude Code starts; holds the tap and the driver |

`run` options:

| Option | Default | Meaning |
|---|---|---|
| `--instrument HOST:PORT` | required | Instrument, serial-to-TCP gateway or simulator |
| `--profile FILE` | required | Profile the executor writes (may not exist yet) |
| `--manual FILE` | none | Manual or notes the supervisor reads |
| `--goal TEXT` | every read function | What the profile must cover |
| `--probe-allow REGEX` | empty (off) | Commands the supervisor may send directly |
| `--allow-writes` | off | Let the executor write through the driver |
| `--terminator`, `--timeout-ms` | driver defaults | Default device settings; agents override per call |
| `--headless` | off | Run with `claude -p`, print a trace, save `transcript.jsonl` |
| `--model`, `--claude`, `--run-dir`, `--dry-run` | | Model, Claude Code binary, session folder, print command only |

## How it works

```
executor ──device_read──▶ real driver (internal/driver) ──▶ tap ──▶ instrument
                                                             │
supervisor ◀──wire_log── every byte, both directions, with notes per executor action
supervisor ──wire_probe──────────────────────────────────────────▶ instrument (own connection)
```

- One MCP server process holds the tap, the driver and the wire log; both agents use it.
- The executor's tools are `profile_check`, `device_read`, `device_write` and file editing. The
  supervisor's are `wire_log`, `wire_probe`, `lab_report` and reading files. The split is
  enforced by each agent's tool list (Claude Code `--agents`), not only by the prompt: the
  executor cannot read the wire and the supervisor cannot edit the profile.
- `device_read` resolves a deviceCommand or deviceResource as core-command does and calls the
  driver's `HandleReadCommands`. SDK value transforms (scale, offset, mask) are not applied.
- The driver keeps its connection between calls, as in the device service, so effects such as a
  banner or a shifted conversation show up exactly as they would in EdgeX.
- Session files: `wire.jsonl` (every frame), `report.md` (supervisor's final report in
  Portuguese), `task.md`, `mcp.json`, `agents.json`, and `transcript.jsonl` in headless mode.
  Claude Code runs inside the session folder, so the repository's own `CLAUDE.md` and memory
  do not leak into the agents.

The agent instructions are in [agents/supervisor.md](agents/supervisor.md) and
[agents/executor.md](agents/executor.md), embedded in the binary at build time.

## Safety

Probing and writes are off by default. On real hardware, allow only commands you know are
read-only (for example `--probe-allow '^(P[1-5]|PZ|RELAYS)$'`), and use `--allow-writes` only
when the goal needs it. The supervisor is told not to request state-changing commands unless
the session and the goal allow them.
