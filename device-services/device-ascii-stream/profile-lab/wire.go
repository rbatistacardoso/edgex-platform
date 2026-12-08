package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// Frame is one event on the wire: bytes in either direction, a connection
// opening or closing, or a note the lab adds so frames can be matched to the
// executor's actions.
type Frame struct {
	Seq  int       `json:"seq"`
	Time time.Time `json:"time"`
	Conn int       `json:"conn,omitempty"`
	// Who opened the connection: "driver" (through the tap) or "probe".
	Who string `json:"who,omitempty"`
	// Kind: "open", "close", "send" (client to instrument), "recv"
	// (instrument to client) or "note".
	Kind string `json:"kind"`
	Text string `json:"text"`
	Hex  string `json:"hex,omitempty"`
}

// WireLog keeps the most recent frames in memory and appends every frame to
// an optional JSON Lines sink.
type WireLog struct {
	mu      sync.Mutex
	start   time.Time
	frames  []Frame
	max     int
	seq     int
	nextCon int
	sink    io.Writer
	// OnFrame, if set, is called for every frame (used by `tap` to print live).
	OnFrame func(Frame)
}

func NewWireLog(max int, sink io.Writer) *WireLog {
	if max <= 0 {
		max = 5000
	}
	return &WireLog{start: time.Now(), max: max, sink: sink}
}

func (w *WireLog) NewConn() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextCon++
	return w.nextCon
}

func (w *WireLog) add(f Frame) Frame {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	f.Seq = w.seq
	f.Time = time.Now()
	w.frames = append(w.frames, f)
	if len(w.frames) > w.max {
		w.frames = append([]Frame(nil), w.frames[len(w.frames)-w.max:]...)
	}
	if w.sink != nil {
		if b, err := json.Marshal(f); err == nil {
			_, _ = w.sink.Write(append(b, '\n'))
		}
	}
	if w.OnFrame != nil {
		w.OnFrame(f)
	}
	return f
}

func (w *WireLog) Bytes(conn int, who, kind string, b []byte) {
	w.add(Frame{Conn: conn, Who: who, Kind: kind, Text: Escape(b), Hex: hex.EncodeToString(b)})
}

func (w *WireLog) Event(conn int, who, kind, text string) {
	w.add(Frame{Conn: conn, Who: who, Kind: kind, Text: text})
}

func (w *WireLog) Note(format string, args ...any) int {
	return w.add(Frame{Kind: "note", Text: fmt.Sprintf(format, args...)}).Seq
}

// Since returns up to limit frames with Seq > since, oldest first, and
// whether older frames in that range were already dropped from memory.
func (w *WireLog) Since(since, limit int) ([]Frame, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Frame
	for _, f := range w.frames {
		if f.Seq > since {
			out = append(out, f)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	dropped := len(w.frames) > 0 && w.frames[0].Seq > since+1
	return out, dropped
}

func (w *WireLog) LastSeq() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seq
}

// Format renders frames one per line, e.g.
//
//	#12   +3.204s c2 driver → "T1?\r\n"
func (w *WireLog) Format(frames []Frame) string {
	var b strings.Builder
	for _, f := range frames {
		off := f.Time.Sub(w.start).Seconds()
		switch f.Kind {
		case "note":
			fmt.Fprintf(&b, "#%-4d +%.3fs ---- %s\n", f.Seq, off, f.Text)
		case "send":
			fmt.Fprintf(&b, "#%-4d +%.3fs c%d %s → \"%s\"\n", f.Seq, off, f.Conn, f.Who, f.Text)
		case "recv":
			fmt.Fprintf(&b, "#%-4d +%.3fs c%d %s ← \"%s\"\n", f.Seq, off, f.Conn, f.Who, f.Text)
		default:
			fmt.Fprintf(&b, "#%-4d +%.3fs c%d %s [%s] %s\n", f.Seq, off, f.Conn, f.Who, f.Kind, f.Text)
		}
	}
	return b.String()
}

// Escape shows printable ASCII as is and every other byte as an escape, so
// terminators and control characters are visible: "T1 +023.4 C\r".
func Escape(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		switch {
		case c == '\\':
			s.WriteString(`\\`)
		case c == '\r':
			s.WriteString(`\r`)
		case c == '\n':
			s.WriteString(`\n`)
		case c == '\t':
			s.WriteString(`\t`)
		case c >= 0x20 && c < 0x7f:
			s.WriteByte(c)
		default:
			fmt.Fprintf(&s, `\x%02X`, c)
		}
	}
	return s.String()
}

// Tap is a transparent TCP proxy that records everything passing through it.
// Each accepted client gets its own upstream connection.
type Tap struct {
	Upstream    string
	DialTimeout time.Duration
	Log         *WireLog

	ln     net.Listener
	wg     sync.WaitGroup
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

func (t *Tap) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	t.ln = ln
	t.conns = make(map[net.Conn]struct{})
	t.wg.Add(1)
	go t.acceptLoop()
	return nil
}

func (t *Tap) Addr() string { return t.ln.Addr().String() }

func (t *Tap) Close() {
	t.mu.Lock()
	t.closed = true
	for c := range t.conns {
		_ = c.Close()
	}
	t.mu.Unlock()
	_ = t.ln.Close()
	t.wg.Wait()
}

func (t *Tap) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.conns[c] = struct{}{}
	return true
}

func (t *Tap) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

func (t *Tap) acceptLoop() {
	defer t.wg.Done()
	for {
		client, err := t.ln.Accept()
		if err != nil {
			return
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			t.serve(client)
		}()
	}
}

func (t *Tap) serve(client net.Conn) {
	id := t.Log.NewConn()
	timeout := t.DialTimeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	up, err := net.DialTimeout("tcp", t.Upstream, timeout)
	if err != nil {
		t.Log.Event(id, "driver", "open", fmt.Sprintf("driver connected but instrument %s unreachable: %v (tap closes the driver connection)", t.Upstream, err))
		_ = client.Close()
		return
	}
	if !t.track(client) || !t.track(up) {
		_ = client.Close()
		_ = up.Close()
		return
	}
	defer t.untrack(client)
	defer t.untrack(up)
	t.Log.Event(id, "driver", "open", fmt.Sprintf("driver %s ⇄ instrument %s", client.RemoteAddr(), t.Upstream))

	var once sync.Once
	closeBoth := func(reason string) {
		once.Do(func() {
			t.Log.Event(id, "driver", "close", reason)
			_ = client.Close()
			_ = up.Close()
		})
	}
	done := make(chan struct{}, 2)
	pump := func(src, dst net.Conn, kind, side string) {
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				t.Log.Bytes(id, "driver", kind, buf[:n])
				if _, werr := dst.Write(buf[:n]); werr != nil {
					closeBoth(fmt.Sprintf("write to %s failed: %v", map[string]string{"driver": "instrument", "instrument": "driver"}[side], werr))
					break
				}
			}
			if err != nil {
				if err == io.EOF {
					closeBoth(side + " closed the connection")
				} else {
					closeBoth(fmt.Sprintf("%s side: %v", side, err))
				}
				break
			}
		}
		done <- struct{}{}
	}
	go pump(client, up, "send", "driver")
	go pump(up, client, "recv", "instrument")
	<-done
	<-done
}
