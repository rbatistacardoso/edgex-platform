package main

import (
	"log"
	"net"
	"os"
	"time"

	"github.com/danomagnum/gologix"
)

func main() {
	router := gologix.NewRouter()
	provider := &gologix.MapTagProvider{}

	path, err := gologix.ParsePath("1,0")
	if err != nil {
		log.Fatalf("parse path: %v", err)
	}
	router.Handle(path.Bytes(), provider)

	for tag, val := range map[string]any{
		"Motor_Speed":    float32(1480.5),
		"Cycle_Count":    int32(100),
		"Fault_Code":     int16(0),
		"Speed_Setpoint": float32(1500.0),
		"Run_Enable":     bool(true),
	} {
		if err := provider.TagWrite(tag, val); err != nil {
			log.Fatalf("seed tag %q: %v", tag, err)
		}
	}

	// Increment Cycle_Count periodically via the public TagProvider interface.
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			raw, err := provider.TagRead("Cycle_Count", 1)
			if err != nil {
				log.Printf("read Cycle_Count: %v", err)
				continue
			}
			cur, ok := raw.(int32)
			if !ok {
				log.Printf("Cycle_Count unexpected type %T", raw)
				continue
			}
			if err := provider.TagWrite("Cycle_Count", cur+1); err != nil {
				log.Printf("write Cycle_Count: %v", err)
			}
		}
	}()

	tcpAddr := ":44818"
	if v := os.Getenv("EIP_ADDR"); v != "" {
		tcpAddr = v
	}
	tcpLn, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		log.Fatalf("listen tcp %s: %v", tcpAddr, err)
	}
	udpLn, err := net.ListenPacket("udp", tcpAddr)
	if err != nil {
		log.Fatalf("listen udp %s: %v", tcpAddr, err)
	}

	log.Printf("ethernetip-sim (CompactLogix slot 0) listening on %s", tcpAddr)
	srv := gologix.NewServer(router)
	if err := srv.Serve(tcpLn, udpLn); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
