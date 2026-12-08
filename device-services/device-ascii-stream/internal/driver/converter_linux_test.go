package driver

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

// Run on a bench with a USB serial adapter wired to the converter's serial port.
// The host supplies both the simulated instrument and the actual EdgeX driver.
func TestBenchSerialConverterLateReply(t *testing.T) {
	endpoint, tty := os.Getenv("ASCII_BENCH_ENDPOINT"), os.Getenv("ASCII_BENCH_TTY")
	if endpoint == "" && tty == "" {
		t.Skip("set ASCII_BENCH_ENDPOINT and ASCII_BENCH_TTY for the physical loop")
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := os.OpenFile(tty, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer serial.Close()
	if err := serial.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	serialDone := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(serial)
		for i, cmd := range []string{"P1\r", "P2\r"} {
			line, err := reader.ReadString('\r')
			if err != nil {
				serialDone <- err
				return
			}
			if line != cmd {
				serialDone <- fmt.Errorf("serial received %q, expected %q", line, cmd)
				return
			}
			if i == 0 {
				time.Sleep(750 * time.Millisecond)
			}
			if _, err := fmt.Fprintf(serial, "%d\r", i+1); err != nil {
				serialDone <- err
				return
			}
		}
		serialDone <- nil
	}()
	drv := NewDriver()
	defer drv.Stop(true)
	protocols := map[string]models.ProtocolProperties{"ascii-tcp": {
		"Host": host, "Port": port, "Terminator": "CR", "TimeoutMs": 500,
	}}
	read := func(cmd string) (int32, error) {
		vals, err := drv.HandleReadCommands("bench", protocols, []dsModels.CommandRequest{{
			DeviceResourceName: cmd, Type: common.ValueTypeInt32, Attributes: map[string]any{"readCommand": cmd},
		}})
		if err != nil {
			return 0, err
		}
		return vals[0].Int32Value()
	}
	_, firstErr := read("P1")
	got, secondErr := read("P2")
	if err := <-serialDone; err != nil {
		t.Fatalf("serial-side exchange: %v", err)
	}
	var timeout net.Error
	if !errors.As(firstErr, &timeout) || !timeout.Timeout() {
		t.Fatalf("P1 should time out: %v", firstErr)
	}
	if secondErr != nil || got != 2 {
		t.Fatalf("P2 received %d (%v), expected 2 after reconnection; late P1 has value 1", got, secondErr)
	}
}
