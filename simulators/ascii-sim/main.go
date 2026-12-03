package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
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

func serveConn(conn net.Conn, st *instrumentState) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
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
	log.Printf("ascii-sim listening on %s", addr)
	st := &instrumentState{
		temp:     "24.60",
		pressure: "1013",
		mode:     "RUN",
		setpoint: "25.0",
		relay:    "false",
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept error: %v", err)
			continue
		}
		go serveConn(conn, st)
	}
}
