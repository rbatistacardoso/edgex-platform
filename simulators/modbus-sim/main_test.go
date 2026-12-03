package main

import (
	"encoding/binary"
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
}
