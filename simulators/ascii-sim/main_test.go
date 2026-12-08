package main

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

func TestASCIISimReadWriteAndOversizedLine(t *testing.T) {
	st := &instrumentState{
		temp:     "24.60",
		pressure: "1013",
		mode:     "RUN",
		setpoint: "25.0",
		relay:    "false",
	}
	if got := st.handle("MEAS:TEMP?"); got != "TEMP=24.60" {
		t.Fatalf("MEAS:TEMP? = %q", got)
	}
	if got := st.handle("SET:SP 42.5"); got != "OK" {
		t.Fatalf("SET:SP = %q", got)
	}
	if got := st.handle("MEAS:SP?"); got != "SP=42.5" {
		t.Fatalf("MEAS:SP? = %q", got)
	}
	if got := st.handle("NOPE"); got != "ERR_UNKNOWN" {
		t.Fatalf("unknown cmd = %q", got)
	}

	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		serveConn(c1, st)
		close(done)
	}()

	r := bufio.NewReader(c2)
	_, _ = c2.Write([]byte("MEAS:PRESS?\r\n"))
	line, err := r.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "PRESS=1013" {
		t.Fatalf("pipe read = %q, %v", line, err)
	}

	// Oversized line must terminate the connection cleanly.
	_, _ = c2.Write([]byte(strings.Repeat("X", maxSimLineBytes+32) + "\n"))
	_ = c2.Close()
	<-done
}
