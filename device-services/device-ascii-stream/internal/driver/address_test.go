package driver

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
)

// startAddressedInstrument plays an instrument on a shared RS-485 line at address 002: it
// answers only commands that carry its own address, like an MKS 937B, and records every
// command it receives so a test can check exactly what went on the wire.
func startAddressedInstrument(t *testing.T) (host, port string, received func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var got []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					// Read one ";FF"-terminated command, the 937B framing.
					var b strings.Builder
					for !strings.HasSuffix(b.String(), semicolonFF) {
						ch, err := r.ReadByte()
						if err != nil {
							return
						}
						b.WriteByte(ch)
					}
					cmd := strings.TrimSuffix(b.String(), semicolonFF)
					mu.Lock()
					got = append(got, cmd)
					mu.Unlock()
					switch cmd {
					case "@002PRZ?":
						_, _ = c.Write([]byte("@002ACK3.40E-08 OFF;FF"))
					case "@002SP1!5.00E-06":
						_, _ = c.Write([]byte("@002ACK5.00E-06;FF"))
					}
				}
			}(conn)
		}
	}()
	host, port, _ = net.SplitHostPort(ln.Addr().String())
	return host, port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

// newAddressedDriver starts a driver for one device on the fake instrument; address "" leaves
// the Address property out, as a device without an address would.
func newAddressedDriver(t *testing.T, host, port, address string) (*Driver, map[string]models.ProtocolProperties) {
	t.Helper()
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })
	props := models.ProtocolProperties{"Host": host, "Port": port, "Terminator": "SEMICOLON_FF", "TimeoutMs": "500"}
	if address != "" {
		props["Address"] = address
	}
	return drv, map[string]models.ProtocolProperties{"ascii-tcp": props}
}

// prz is a resource written the way the MKS 937B profile writes it: the address is a placeholder.
var prz = dsModels.CommandRequest{
	DeviceResourceName: "Channel1Pressure",
	Type:               common.ValueTypeString,
	Attributes: map[string]any{
		"readCommand": "@{address}PRZ?",
		"readRegex":   "^@{address}ACK([^ ]+)",
	},
}

func TestAddressFromDeviceFillsCommandAndRegex(t *testing.T) {
	host, port, received := startAddressedInstrument(t)
	drv, protocols := newAddressedDriver(t, host, port, "002")

	vals, err := drv.HandleReadCommands("mks", protocols, []dsModels.CommandRequest{prz})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got, _ := vals[0].StringValue(); got != "3.40E-08" {
		t.Fatalf("Channel1Pressure = %q, want 3.40E-08", got)
	}
	if got := received(); len(got) != 1 || got[0] != "@002PRZ?" {
		t.Fatalf("instrument received %q, want exactly [@002PRZ?]", got)
	}
}

// A profile that needs an address must never send a command without one: "@PRZ?" could be
// misread by other instruments on the same line.
func TestMissingAddressSendsNothing(t *testing.T) {
	host, port, received := startAddressedInstrument(t)
	drv, protocols := newAddressedDriver(t, host, port, "")

	_, err := drv.HandleReadCommands("mks", protocols, []dsModels.CommandRequest{prz})
	if err == nil || !strings.Contains(err.Error(), "has no Address") {
		t.Fatalf("err = %v, want a missing Address error", err)
	}
	if got := received(); len(got) != 0 {
		t.Fatalf("instrument received %q, want nothing", got)
	}
}

func TestWriteAttributesUseAddress(t *testing.T) {
	host, port, received := startAddressedInstrument(t)
	drv, protocols := newAddressedDriver(t, host, port, "002")

	req := dsModels.CommandRequest{
		DeviceResourceName: "Relay1Setpoint",
		Type:               common.ValueTypeString,
		Attributes: map[string]any{
			"writeTemplate": "@{address}SP1!{value}",
			"writeAckRegex": "^@{address}ACK",
		},
	}
	param, err := dsModels.NewCommandValue("Relay1Setpoint", common.ValueTypeString, "5.00E-06")
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.HandleWriteCommands("mks", protocols, []dsModels.CommandRequest{req}, []*dsModels.CommandValue{param}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := received(); len(got) != 1 || got[0] != "@002SP1!5.00E-06" {
		t.Fatalf("instrument received %q, want exactly [@002SP1!5.00E-06]", got)
	}
}

func TestAddressValidation(t *testing.T) {
	for _, bad := range []string{"0 2", "002;FF", "a\rb", "@2"} {
		_, err := parseASCIIConfig(map[string]models.ProtocolProperties{"ascii-tcp": {
			"Host": "localhost", "Port": "1", "Address": bad,
		}})
		if err == nil {
			t.Errorf("Address %q accepted, want an error", bad)
		}
	}
	cfg, err := parseASCIIConfig(map[string]models.ProtocolProperties{"ascii-tcp": {
		"Host": "localhost", "Port": "1", "Address": " 002 ",
	}})
	if err != nil || cfg.Address != "002" {
		t.Fatalf("cfg.Address = %q, err = %v; want 002", cfg.Address, err)
	}
}

// Inside a regular expression the address must match literally: a "." in it is not "any character".
func TestAddressIsLiteralInsideRegex(t *testing.T) {
	pattern, err := withAddress("^@{address}ACK", "1.2", true)
	if err != nil {
		t.Fatal(err)
	}
	if pattern != `^@1\.2ACK` {
		t.Fatalf("pattern = %q, want ^@1\\.2ACK", pattern)
	}
	if got, _ := withAddress("PR1?", "", false); got != "PR1?" {
		t.Fatalf("attribute without placeholder changed to %q", got)
	}
}
