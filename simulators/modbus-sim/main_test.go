package main

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func TestModbusStoreReadWrite(t *testing.T) {
	s := newModbusStore()

	// FC04 read input registers 0..1
	resp := s.handlePDU([]byte{0x04, 0x00, 0x00, 0x00, 0x02})
	if resp[0] != 0x04 || resp[1] != 4 {
		t.Fatalf("unexpected FC04 response: %v", resp)
	}
	if binary.BigEndian.Uint16(resp[2:4]) != 2305 {
		t.Fatalf("expected voltage raw 2305, got %d", binary.BigEndian.Uint16(resp[2:4]))
	}

	// FC06 write holding register 2 = 4200
	wresp := s.handlePDU([]byte{0x06, 0x00, 0x02, 0x10, 0x68})
	if wresp[0] != 0x06 {
		t.Fatalf("unexpected FC06 response: %v", wresp)
	}
	rresp := s.handlePDU([]byte{0x03, 0x00, 0x02, 0x00, 0x01})
	if binary.BigEndian.Uint16(rresp[2:4]) != 4200 {
		t.Fatalf("expected holding reg 2 = 4200, got %d", binary.BigEndian.Uint16(rresp[2:4]))
	}

	// FC05 write coil 0 = true, FC01 read coil 0
	s.handlePDU([]byte{0x05, 0x00, 0x00, 0xFF, 0x00})
	cresp := s.handlePDU([]byte{0x01, 0x00, 0x00, 0x00, 0x01})
	if cresp[2]&0x01 != 1 {
		t.Fatalf("expected coil 0 = 1, got %v", cresp)
	}

	// FC05 invalid coil value must return exception 0x03 (Illegal Data Value)
	badCoil := s.handlePDU([]byte{0x05, 0x00, 0x00, 0x00, 0x01})
	if len(badCoil) != 2 || badCoil[0] != 0x85 || badCoil[1] != 0x03 {
		t.Fatalf("expected FC05 exception 0x03, got %v", badCoil)
	}

	// FC10 write multiple holding registers 3..4
	w10 := s.handlePDU([]byte{0x10, 0x00, 0x03, 0x00, 0x02, 0x04, 0x00, 0x0A, 0x00, 0x14})
	if len(w10) != 5 || w10[0] != 0x10 {
		t.Fatalf("unexpected FC10 response: %v", w10)
	}
	r10 := s.handlePDU([]byte{0x03, 0x00, 0x03, 0x00, 0x02})
	if binary.BigEndian.Uint16(r10[2:4]) != 10 || binary.BigEndian.Uint16(r10[4:6]) != 20 {
		t.Fatalf("unexpected FC10 readback: %v", r10)
	}

	// Out-of-range address -> exception 0x02; unsupported FC -> exception 0x01
	if exc := s.handlePDU([]byte{0x03, 0x00, 0xFF, 0x00, 0x01}); exc[0] != 0x83 || exc[1] != 0x02 {
		t.Fatalf("expected exception 0x02, got %v", exc)
	}
	if exc := s.handlePDU([]byte{0x2B, 0x00}); exc[0] != 0xAB || exc[1] != 0x01 {
		t.Fatalf("expected exception 0x01, got %v", exc)
	}

	// MBAP TCP framing over net.Pipe
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		serveConn(c1, s)
		close(done)
	}()
	// TxID=1, Proto=0, Len=6 (UnitID + 5-byte PDU), Unit=1, FC04 addr=0 qty=1
	req := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x04, 0x00, 0x00, 0x00, 0x01}
	if _, err := c2.Write(req); err != nil {
		t.Fatalf("write MBAP: %v", err)
	}
	respFrame := make([]byte, 11)
	if _, err := io.ReadFull(c2, respFrame); err != nil {
		t.Fatalf("read MBAP: %v", err)
	}
	if binary.BigEndian.Uint16(respFrame[9:11]) != 2305 {
		t.Fatalf("MBAP FC04 value = %d, want 2305", binary.BigEndian.Uint16(respFrame[9:11]))
	}
	_ = c2.Close()
	<-done
}
