package main

import (
	"encoding/binary"
	"io"
	"log"
	"math"
	"net"
	"os"
	"sync"
	"time"
)

const modbusConnTimeout = 60 * time.Second

type modbusStore struct {
	mu          sync.Mutex
	coils       [16]bool
	inputRegs   [16]uint16
	holdingRegs [16]uint16
}

func newModbusStore() *modbusStore {
	s := &modbusStore{}
	s.inputRegs[0] = 2305 // 230.5 V (scale 0.1)
	s.inputRegs[1] = 1250 // 12.50 A (scale 0.01)

	bits := math.Float32bits(2.88) // 2.88 kW big-endian
	s.holdingRegs[0] = uint16(bits >> 16)
	s.holdingRegs[1] = uint16(bits & 0xFFFF)
	s.holdingRegs[2] = 5000 // PowerLimitSetpoint = 5000 W
	s.coils[0] = false
	return s
}

func (s *modbusStore) handlePDU(pdu []byte) []byte {
	if len(pdu) < 1 {
		return nil
	}
	fc := pdu[0]
	s.mu.Lock()
	defer s.mu.Unlock()

	switch fc {
	case 0x01: // Read Coils
		if len(pdu) < 5 {
			return []byte{fc | 0x80, 0x03}
		}
		addr := int(binary.BigEndian.Uint16(pdu[1:3]))
		qty := int(binary.BigEndian.Uint16(pdu[3:5]))
		if qty < 1 || addr+qty > len(s.coils) {
			return []byte{fc | 0x80, 0x02}
		}
		byteCount := (qty + 7) / 8
		resp := make([]byte, 2+byteCount)
		resp[0] = fc
		resp[1] = byte(byteCount)
		for i := 0; i < qty; i++ {
			if s.coils[addr+i] {
				resp[2+i/8] |= 1 << uint(i%8)
			}
		}
		return resp

	case 0x03, 0x04: // Read Holding (0x03) / Input (0x04) Registers
		if len(pdu) < 5 {
			return []byte{fc | 0x80, 0x03}
		}
		addr := int(binary.BigEndian.Uint16(pdu[1:3]))
		qty := int(binary.BigEndian.Uint16(pdu[3:5]))
		regs := s.holdingRegs[:]
		if fc == 0x04 {
			regs = s.inputRegs[:]
		}
		if qty < 1 || addr+qty > len(regs) {
			return []byte{fc | 0x80, 0x02}
		}
		resp := make([]byte, 2+qty*2)
		resp[0] = fc
		resp[1] = byte(qty * 2)
		for i := 0; i < qty; i++ {
			binary.BigEndian.PutUint16(resp[2+i*2:4+i*2], regs[addr+i])
		}
		return resp

	case 0x05: // Write Single Coil
		if len(pdu) < 5 {
			return []byte{fc | 0x80, 0x03}
		}
		addr := int(binary.BigEndian.Uint16(pdu[1:3]))
		val := binary.BigEndian.Uint16(pdu[3:5])
		if val != 0x0000 && val != 0xFF00 {
			return []byte{fc | 0x80, 0x03}
		}
		if addr >= len(s.coils) {
			return []byte{fc | 0x80, 0x02}
		}
		s.coils[addr] = val == 0xFF00
		return append([]byte{}, pdu[:5]...)

	case 0x06: // Write Single Register
		if len(pdu) < 5 {
			return []byte{fc | 0x80, 0x03}
		}
		addr := int(binary.BigEndian.Uint16(pdu[1:3]))
		val := binary.BigEndian.Uint16(pdu[3:5])
		if addr >= len(s.holdingRegs) {
			return []byte{fc | 0x80, 0x02}
		}
		s.holdingRegs[addr] = val
		return append([]byte{}, pdu[:5]...)

	case 0x10: // Write Multiple Registers
		if len(pdu) < 6 {
			return []byte{fc | 0x80, 0x03}
		}
		addr := int(binary.BigEndian.Uint16(pdu[1:3]))
		qty := int(binary.BigEndian.Uint16(pdu[3:5]))
		byteCount := int(pdu[5])
		if qty < 1 || byteCount != qty*2 || len(pdu) < 6+byteCount || addr+qty > len(s.holdingRegs) {
			return []byte{fc | 0x80, 0x02}
		}
		for i := 0; i < qty; i++ {
			s.holdingRegs[addr+i] = binary.BigEndian.Uint16(pdu[6+i*2 : 8+i*2])
		}
		return append([]byte{}, pdu[:5]...)

	default:
		return []byte{fc | 0x80, 0x01}
	}
}

func serveConn(conn net.Conn, store *modbusStore) {
	defer conn.Close()
	mbap := make([]byte, 7)
	for {
		_ = conn.SetDeadline(time.Now().Add(modbusConnTimeout))
		if _, err := io.ReadFull(conn, mbap); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint16(mbap[4:6]))
		if length < 2 || length > 260 {
			return
		}
		pdu := make([]byte, length-1)
		if _, err := io.ReadFull(conn, pdu); err != nil {
			return
		}
		respPDU := store.handlePDU(pdu)
		if respPDU == nil {
			return
		}
		resp := make([]byte, 7+len(respPDU))
		copy(resp[0:4], mbap[0:4])
		binary.BigEndian.PutUint16(resp[4:6], uint16(1+len(respPDU)))
		resp[6] = mbap[6]
		copy(resp[7:], respPDU)
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

func main() {
	addr := ":5020"
	if v := os.Getenv("MODBUS_ADDR"); v != "" {
		addr = v
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	log.Printf("modbus-sim listening on %s", addr)
	store := newModbusStore()
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept error: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go serveConn(conn, store)
	}
}
