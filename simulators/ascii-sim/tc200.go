package main

// TC-200: a fictional temperature controller used by profile-lab to rehearse
// the quirks real ASCII instruments have and a device profile cannot see:
//   - CR terminator both ways (a CRLF profile waits forever for '\n');
//   - a banner sent as soon as a client connects;
//   - unsolicited alarm lines between replies;
//   - one command ("OUT?") answered with two lines;
//   - a channel that answers with a status word instead of a number.

import (
	"bufio"
	"fmt"
	"math/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const tc200Banner = "TC-200 READY"

type tc200Config struct {
	Banner     bool
	AlarmEvery time.Duration
}

// tc200ConfigFromEnv reads ASCII_BANNER (default true) and ASCII_ALARM_EVERY
// (Go duration, default 30s, 0 disables).
func tc200ConfigFromEnv() (tc200Config, error) {
	cfg := tc200Config{Banner: true, AlarmEvery: 30 * time.Second}
	if v := os.Getenv("ASCII_BANNER"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("ASCII_BANNER: %w", err)
		}
		cfg.Banner = b
	}
	if v := os.Getenv("ASCII_ALARM_EVERY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("ASCII_ALARM_EVERY: %w", err)
		}
		cfg.AlarmEvery = d
	}
	return cfg, nil
}

type tc200State struct {
	mu        sync.Mutex
	t1        float64
	setpoint  float64
	out       [2]bool
	lastAlarm string
	jitter    func() float64
}

func newTC200State() *tc200State {
	return &tc200State{
		t1:        23.4,
		setpoint:  25.0,
		out:       [2]bool{true, false},
		lastAlarm: "NONE",
		jitter:    func() float64 { return (rand.Float64() - 0.5) * 0.4 },
	}
}

func onOff(b bool) string {
	if b {
		return "ON"
	}
	return "OFF"
}

// handle returns the reply lines (without terminator) for one command.
func (s *tc200State) handle(cmd string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case cmd == "*IDN?":
		return []string{"TC-200,SN 004512,FW 1.4"}
	case cmd == "T1?":
		return []string{fmt.Sprintf("T1 %+06.1f C", s.t1+s.jitter())}
	case cmd == "T2?":
		return []string{"T2 SENSOR_OPEN"}
	case cmd == "SP?":
		return []string{fmt.Sprintf("SP %+06.1f", s.setpoint)}
	case strings.HasPrefix(cmd, "SP "):
		v, err := strconv.ParseFloat(strings.TrimSpace(cmd[3:]), 64)
		if err != nil {
			return []string{"ERR 02"}
		}
		if v < 0 || v > 150 {
			return []string{"ERR 03"}
		}
		s.setpoint = v
		return []string{"OK"}
	case cmd == "OUT?":
		return []string{"OUT1 " + onOff(s.out[0]), "OUT2 " + onOff(s.out[1])}
	case len(cmd) > 4 && strings.HasPrefix(cmd, "OUT") && (cmd[3] == '1' || cmd[3] == '2') && cmd[4] == ' ':
		i := int(cmd[3] - '1')
		switch strings.TrimSpace(cmd[5:]) {
		case "ON":
			s.out[i] = true
		case "OFF":
			s.out[i] = false
		default:
			return []string{"ERR 02"}
		}
		return []string{"OK"}
	case cmd == "ALM?":
		return []string{"ALM " + s.lastAlarm}
	default:
		return []string{"ERR 01"}
	}
}

func (s *tc200State) raiseAlarm() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAlarm = "T1 HIGH"
	return "!ALM T1 HIGH"
}

// readCRLine reads one command ended by CR. A leading LF (left over from a
// client that sends CRLF) is ignored; a client that sends only LF never
// completes a command, like the real instrument.
func readCRLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		if b == '\r' {
			return strings.TrimLeft(string(buf), "\n"), nil
		}
		buf = append(buf, b)
		if len(buf) > maxSimLineBytes {
			return "", fmt.Errorf("line exceeds %d bytes", maxSimLineBytes)
		}
	}
}

func serveTC200Conn(conn net.Conn, st *tc200State, cfg tc200Config) {
	defer conn.Close()
	var wmu sync.Mutex
	send := func(lines ...string) error {
		wmu.Lock()
		defer wmu.Unlock()
		for _, l := range lines {
			if _, err := conn.Write([]byte(l + "\r")); err != nil {
				return err
			}
		}
		return nil
	}

	done := make(chan struct{})
	defer close(done)
	if cfg.Banner {
		if err := send(tc200Banner); err != nil {
			return
		}
	}
	if cfg.AlarmEvery > 0 {
		go func() {
			t := time.NewTicker(cfg.AlarmEvery)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					if send(st.raiseAlarm()) != nil {
						return
					}
				}
			}
		}()
	}

	r := bufio.NewReader(conn)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(simConnTimeout))
		cmd, err := readCRLine(r)
		if err != nil {
			return
		}
		if cmd == "" {
			continue
		}
		if send(st.handle(cmd)...) != nil {
			return
		}
	}
}
