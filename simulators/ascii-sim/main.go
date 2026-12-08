package main

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	maxSimLineBytes = 4096
	simConnTimeout  = 60 * time.Second
)

type instrumentState struct {
	mu       sync.Mutex
	temp     string
	pressure string
	mode     string
	setpoint string
	relay    string
}

func (s *instrumentState) handle(cmd string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case cmd == "MEAS:TEMP?":
		return "TEMP=" + s.temp
	case cmd == "MEAS:PRESS?":
		return "PRESS=" + s.pressure
	case cmd == "MEAS:MODE?":
		return "MODE=" + s.mode
	case cmd == "MEAS:SP?":
		return "SP=" + s.setpoint
	case cmd == "MEAS:RELAY?":
		return "RELAY=" + s.relay
	case strings.HasPrefix(cmd, "SET:SP "):
		s.setpoint = strings.TrimSpace(strings.TrimPrefix(cmd, "SET:SP "))
		return "OK"
	case strings.HasPrefix(cmd, "SET:RELAY "):
		s.relay = strings.TrimSpace(strings.TrimPrefix(cmd, "SET:RELAY "))
		return "OK"
	default:
		return "ERR_UNKNOWN"
	}
}

func readBoundedLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxSimLineBytes {
			return "", fmt.Errorf("line exceeds %d bytes", maxSimLineBytes)
		}
		buf = append(buf, chunk...)
		if err == nil {
			return string(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return "", err
	}
}

func serveConn(conn net.Conn, st *instrumentState) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		_ = conn.SetDeadline(time.Now().Add(simConnTimeout))
		line, err := readBoundedLine(r)
		if err != nil {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		resp := st.handle(cmd)
		if _, err := fmt.Fprintf(conn, "%s\r\n", resp); err != nil {
			return
		}
	}
}

func main() {
	addr := ":9001"
	if v := os.Getenv("ASCII_ADDR"); v != "" {
		addr = v
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	persona := os.Getenv("ASCII_PERSONA")
	if persona == "tc200" {
		cfg, err := tc200ConfigFromEnv()
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("ascii-sim (persona tc200, banner=%v, alarm every %s) listening on %s", cfg.Banner, cfg.AlarmEvery, addr)
		st := newTC200State()
		acceptLoop(ln, func(c net.Conn) { serveTC200Conn(c, st, cfg) })
		return
	}
	if persona != "" && persona != "generic" {
		log.Fatalf("unknown ASCII_PERSONA %q (use generic or tc200)", persona)
	}
	log.Printf("ascii-sim listening on %s", addr)
	st := &instrumentState{
		temp:     "24.60",
		pressure: "1013",
		mode:     "RUN",
		setpoint: "25.0",
		relay:    "false",
	}
	acceptLoop(ln, func(c net.Conn) { serveConn(c, st) })
}

func acceptLoop(ln net.Listener, serve func(net.Conn)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept error: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go serve(conn)
	}
}
