package driver

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	dsModels "github.com/edgexfoundry/device-sdk-go/v4/pkg/models"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/models"
	"gopkg.in/yaml.v3"
)

// mks937bReplies are answers recorded from a real MKS 937B at address 002 on 2026-12-08
// (cold cathodes on channels 1 and 3, convection Pirani on channel 6). Queries not listed
// here get the value that unit gave for the same kind of query.
var mks937bReplies = map[string]string{
	"PRZ?":  "3.40E-08 NOGAUGE 7.60E-07 NOGAUGE NO_GAUGE LO<E-03",
	"SSA?":  "100010000000",
	"ENA?":  "100020000000",
	"T1?":   "G",
	"T3?":   "G",
	"MT?":   "CC,CC,PR,NA",
	"U?":    "mBAR",
	"SN?":   "937A001567",
	"DLY?":  "8",
	"STA?":  "CC",
	"STB?":  "CC",
	"STC?":  "NC,CP",
	"FV5?":  "", // the real unit answers its COMM firmware query with nothing
	"SP1?":  "5.00E-06",
	"PRO1?": "5.00E-05",
	"PRO3?": "2.00E-04",
	"CSE1?": "OFF",
	"CTL1?": "OFF",
	"CP1?":  "ON",
	"FRC1?": "1.6E-05",
	"CHP1?": "4.00E-03",
	"CSP1?": "2.67E-03",
	"TDC1?": "3",
}

// mks937bAnswer gives the reply body for one query, falling back to the reply recorded for the
// same command family (for example SP7? answers like SP1?).
func mks937bAnswer(query string) string {
	if r, ok := mks937bReplies[query]; ok {
		return r
	}
	family := strings.TrimRight(strings.TrimSuffix(query, "?"), "0123456789")
	switch family {
	case "SH":
		return "2.00E-05"
	case "SD":
		return "BELOW"
	case "FV":
		return "2.12"
	}
	if r, ok := mks937bReplies[family+"1?"]; ok {
		return r
	}
	return ""
}

func loadMKS937BProfile(t *testing.T) models.DeviceProfile {
	t.Helper()
	profilePath := filepath.Join("..", "..", "..", "..", "dev", "profiles", "mks-937b.yaml")
	raw, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read %s: %v", profilePath, err)
	}
	var dto dtos.DeviceProfile
	if err := yaml.Unmarshal(raw, &dto); err != nil {
		t.Fatalf("unmarshal EdgeX DeviceProfile DTO: %v", err)
	}
	return dtos.ToDeviceProfileModel(dto)
}

// The 937B profile is used on a controller in production, so the test first proves it can
// only read, then plays every deviceCommand against replies recorded from the real unit.
func TestMKS937BProfileIsReadOnlyAndReadsRecordedReplies(t *testing.T) {
	profile := loadMKS937BProfile(t)

	resByName := make(map[string]models.DeviceResource, len(profile.DeviceResources))
	for _, r := range profile.DeviceResources {
		if _, dup := resByName[r.Name]; dup {
			t.Fatalf("duplicate deviceResource %q", r.Name)
		}
		resByName[r.Name] = r
		if r.Properties.ReadWrite != common.ReadWrite_R {
			t.Errorf("%s: readWrite %q, want R", r.Name, r.Properties.ReadWrite)
		}
		for key := range r.Attributes {
			if strings.HasPrefix(key, "write") {
				t.Errorf("%s: has write attribute %q", r.Name, key)
			}
		}
		cmd, _ := r.Attributes["readCommand"].(string)
		// A 937B query is "@<address><command>?"; "!" would make it a setting.
		if !strings.HasPrefix(cmd, "@{address}") || !strings.HasSuffix(cmd, "?") || strings.Contains(cmd, "!") {
			t.Errorf("%s: readCommand %q is not an addressed query", r.Name, cmd)
		}
	}

	// Fake controller at address 002: it answers its own address only and logs every query.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var sent []string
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
					sent = append(sent, cmd)
					mu.Unlock()
					if query, ok := strings.CutPrefix(cmd, "@002"); ok {
						_, _ = c.Write([]byte("@002ACK" + mks937bAnswer(query) + semicolonFF))
					}
				}
			}(conn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	drv := NewDriver()
	_ = drv.Initialize(nil)
	t.Cleanup(func() { _ = drv.Stop(true) })
	protocols := map[string]models.ProtocolProperties{"ascii-tcp": {
		"Host": host, "Port": port, "Terminator": "SEMICOLON_FF", "TimeoutMs": "1000", "Address": "002",
	}}

	got := map[string]string{}
	queries := map[string]int{}
	for _, c := range profile.DeviceCommands {
		mu.Lock()
		before := len(sent)
		mu.Unlock()
		reqs := make([]dsModels.CommandRequest, 0, len(c.ResourceOperations))
		for _, op := range c.ResourceOperations {
			r, ok := resByName[op.DeviceResource]
			if !ok {
				t.Fatalf("deviceCommand %q references unknown resource %q", c.Name, op.DeviceResource)
			}
			reqs = append(reqs, dsModels.CommandRequest{DeviceResourceName: r.Name, Type: r.Properties.ValueType, Attributes: r.Attributes})
		}
		vals, err := drv.HandleReadCommands("mks", protocols, reqs)
		if err != nil {
			t.Fatalf("deviceCommand %q: %v", c.Name, err)
		}
		for _, v := range vals {
			got[v.DeviceResourceName], _ = v.StringValue()
		}
		mu.Lock()
		queries[c.Name] = len(sent) - before
		mu.Unlock()
	}

	if len(got) != 101 {
		t.Errorf("read %d values, want 101", len(got))
	}
	// Shared queries are sent once per group: PRZ, SSA, T1 and T3 cover 20 values.
	for name, want := range map[string]int{"Pressures": 4, "Settings": 57, "Identity": 13} {
		if queries[name] != want {
			t.Errorf("%s sent %d queries, want %d", name, queries[name], want)
		}
	}
	for name, want := range map[string]string{
		"Channel1Pressure":       "3.40E-08",
		"Channel6Pressure":       "LO<E-03",
		"Relay5SetpointStatus":   "1",
		"Relay5Mode":             "2",
		"Relay2Mode":             "0",
		"ColdCathode3Status":     "G",
		"ColdCathode1RelayDelay": "3",
		"SensorTypeC":            "NC,CP",
		"FirmwareCOMM":           "",
		"PressureUnit":           "mBAR",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, cmd := range sent {
		if !strings.HasPrefix(cmd, "@002") || strings.Contains(cmd, "!") {
			t.Fatalf("sent %q: every query must be addressed to 002 and read-only", cmd)
		}
	}
}
