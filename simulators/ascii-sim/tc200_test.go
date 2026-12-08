package main

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

func TestTC200Commands(t *testing.T) {
	st := newTC200State()
	st.jitter = func() float64 { return 0 }
	cases := [][2]string{
		{"T1?", "T1 +023.4 C"},
		{"T2?", "T2 SENSOR_OPEN"},
		{"SP?", "SP +025.0"},
		{"SP 999", "ERR 03"},
		{"SP x", "ERR 02"},
		{"SP 30.5", "OK"},
		{"OUT2 ON", "OK"},
		{"OUT2 X", "ERR 02"},
		{"NOPE", "ERR 01"},
		{"ALM?", "ALM NONE"},
	}
	for _, c := range cases {
		if got := strings.Join(st.handle(c[0]), "|"); got != c[1] {
			t.Errorf("%s = %q, want %q", c[0], got, c[1])
		}
	}
	if got := strings.Join(st.handle("SP?"), "|"); got != "SP +030.5" {
		t.Errorf("SP? after write = %q", got)
	}
	if got := strings.Join(st.handle("OUT?"), "|"); got != "OUT1 ON|OUT2 ON" {
		t.Errorf("OUT? = %q", got)
	}
}

func TestTC200WireQuirks(t *testing.T) {
	st := newTC200State()
	st.jitter = func() float64 { return 0 }
	c1, c2 := net.Pipe()
	go serveTC200Conn(c1, st, tc200Config{Banner: true, AlarmEvery: 50 * time.Millisecond})
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c2)

	read := func() string {
		s, err := r.ReadString('\r')
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return strings.TrimSuffix(s, "\r")
	}
	if got := read(); got != tc200Banner {
		t.Fatalf("banner = %q", got)
	}
	// CRLF from the client works: the leading LF of the next command is dropped.
	if _, err := c2.Write([]byte("T1?\r\nOUT?\r\n")); err != nil {
		t.Fatal(err)
	}
	var got []string
	for len(got) < 3 {
		l := read()
		if strings.HasPrefix(l, "!ALM") {
			continue
		}
		got = append(got, l)
	}
	if strings.Join(got, "|") != "T1 +023.4 C|OUT1 ON|OUT2 OFF" {
		t.Fatalf("replies = %q", got)
	}
	for {
		if l := read(); l == "!ALM T1 HIGH" {
			break
		}
	}
}
