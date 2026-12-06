package main

import (
	"log"
	"net"
	"os"
	"strings"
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

	_ = provider.TagWrite("Motor_Speed", float32(1480.5))
	_ = provider.TagWrite("Cycle_Count", int32(100))
	_ = provider.TagWrite("Fault_Code", int16(0))
	_ = provider.TagWrite("Speed_Setpoint", float32(1500.0))
	_ = provider.TagWrite("Run_Enable", bool(true))

	// Increment Cycle_Count periodically to simulate live PLC activity.
	// MapTagProvider stores tag names lowercased (CIP tag names are
	// case-insensitive), so the map key must be lowercased too.
	cycleKey := strings.ToLower("Cycle_Count")
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			provider.Mutex.Lock()
			if cur, ok := provider.Data[cycleKey].(int32); ok {
				provider.Data[cycleKey] = cur + 1
			} else {
				log.Printf("Cycle_Count not found as int32 in tag map (key %q)", cycleKey)
			}
			provider.Mutex.Unlock()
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
