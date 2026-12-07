package main

import (
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Profiles are configuration owned by the fleet repository. This file owns the
// contract that configuration must honour: profile structure, device references,
// and the attributes each driver in this repository (or upstream) understands.

type profileResource struct {
	Name       string         `yaml:"name"`
	Attributes map[string]any `yaml:"attributes"`
	Properties struct {
		ValueType string `yaml:"valueType"`
		ReadWrite string `yaml:"readWrite"`
	} `yaml:"properties"`
}

type profileCommand struct {
	Name               string `yaml:"name"`
	ReadWrite          string `yaml:"readWrite"`
	ResourceOperations []struct {
		DeviceResource string `yaml:"deviceResource"`
	} `yaml:"resourceOperations"`
}

// Profile is the subset of an EdgeX device profile that validation needs.
// Parsing is deliberately non-strict: profiles carry many fields we pass through untouched.
type Profile struct {
	Name            string            `yaml:"name"`
	DeviceResources []profileResource `yaml:"deviceResources"`
	DeviceCommands  []profileCommand  `yaml:"deviceCommands"`

	path string
}

// Catalog maps profile name to its parsed profile and source file.
type Catalog map[string]Profile

// loadCatalog reads every *.yaml / *.yml file under dir (recursively).
func loadCatalog(dir string) (Catalog, error) {
	cat := Catalog{}
	var problems []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var p Profile
		if err := yaml.Unmarshal(raw, &p); err != nil {
			problems = append(problems, fmt.Sprintf("%s: invalid YAML: %v", path, err))
			return nil
		}
		p.path = path
		if strings.TrimSpace(p.Name) == "" {
			problems = append(problems, fmt.Sprintf("%s: profile has no name", path))
			return nil
		}
		if prev, dup := cat[p.Name]; dup {
			problems = append(problems, fmt.Sprintf("profile name %q defined twice (%s and %s)", p.Name, prev.path, path))
			return nil
		}
		cat[p.Name] = p
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read profiles dir %q: %w", dir, err)
	}
	if len(problems) > 0 {
		return nil, validationError(problems)
	}
	return cat, nil
}

type validationError []string

func (v validationError) Error() string {
	return fmt.Sprintf("%d validation problem(s):\n  - %s", len(v), strings.Join(v, "\n  - "))
}

// referencedProfiles returns the sorted set of profile names used by devices.
func referencedProfiles(devices []DeviceSpec) []string {
	seen := map[string]bool{}
	var out []string
	for _, d := range devices {
		if d.ProfileName != "" && !seen[d.ProfileName] {
			seen[d.ProfileName] = true
			out = append(out, d.ProfileName)
		}
	}
	sort.Strings(out)
	return out
}

// ValidateOptions holds optional fleet-level constraints.
type ValidateOptions struct {
	// AllowedServices limits serviceName values (the device services shipped in the stack). Empty = no limit.
	AllowedServices []string
	// OTNetworks, if set, requires every device host/address that is an IP to fall inside one of them.
	OTNetworks []netip.Prefix
}

// validate checks the catalog structure, devices and their references.
// It never talks to EdgeX: it is safe to run in CI.
func validate(cat Catalog, devices []DeviceSpec, opts ValidateOptions) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	names := make([]string, 0, len(cat))
	for n := range cat {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, p := range checkProfileStructure(cat[n]) {
			add("profile %q: %s", n, p)
		}
	}

	allowed := map[string]bool{}
	for _, s := range opts.AllowedServices {
		allowed[s] = true
	}

	seenDev := map[string]bool{}
	checkedPair := map[string]bool{}
	for i, d := range devices {
		label := d.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		if d.Name == "" || d.ServiceName == "" || d.ProfileName == "" {
			add("device %s: name, serviceName and profileName are required", label)
			continue
		}
		if seenDev[d.Name] {
			add("device %q: duplicate name", d.Name)
		}
		seenDev[d.Name] = true

		if len(allowed) > 0 && !allowed[d.ServiceName] {
			add("device %q: serviceName %q is not shipped in this stack (available: %s)", d.Name, d.ServiceName, strings.Join(opts.AllowedServices, ", "))
		}
		if len(d.Protocols) == 0 {
			add("device %q: no protocols defined", d.Name)
		}
		for _, p := range checkOTAddresses(d, opts.OTNetworks) {
			add("device %q: %s", d.Name, p)
		}

		prof, ok := cat[d.ProfileName]
		if !ok {
			add("device %q: profile %q not found in catalog", d.Name, d.ProfileName)
			continue
		}
		for _, ae := range d.AutoEvents {
			if dur, err := time.ParseDuration(ae.Interval); err != nil || dur <= 0 {
				add("device %q: autoEvent interval %q is not a positive duration", d.Name, ae.Interval)
			}
			if !profileHasSource(prof, ae.SourceName) {
				add("device %q: autoEvent sourceName %q not found in profile %q", d.Name, ae.SourceName, prof.Name)
			}
		}

		pair := d.ProfileName + "\x00" + d.ServiceName
		if checkedPair[pair] {
			continue
		}
		checkedPair[pair] = true
		if check, known := attributeCheckers[d.ServiceName]; known {
			for _, r := range prof.DeviceResources {
				for _, p := range check(r) {
					add("profile %q resource %q (used by %s): %s", prof.Name, r.Name, d.ServiceName, p)
				}
			}
		}
	}

	if len(problems) > 0 {
		return validationError(problems)
	}
	return nil
}

var validReadWrite = map[string]bool{"R": true, "W": true, "RW": true, "WR": true}

func checkProfileStructure(p Profile) []string {
	var out []string
	if len(p.DeviceResources) == 0 {
		out = append(out, "has no deviceResources")
	}
	res := map[string]bool{}
	for _, r := range p.DeviceResources {
		if r.Name == "" {
			out = append(out, "deviceResource without name")
			continue
		}
		if res[r.Name] {
			out = append(out, fmt.Sprintf("duplicate deviceResource %q", r.Name))
		}
		res[r.Name] = true
		if r.Properties.ValueType == "" {
			out = append(out, fmt.Sprintf("deviceResource %q has no properties.valueType", r.Name))
		}
		if !validReadWrite[r.Properties.ReadWrite] {
			out = append(out, fmt.Sprintf("deviceResource %q has invalid properties.readWrite %q", r.Name, r.Properties.ReadWrite))
		}
	}
	cmds := map[string]bool{}
	for _, c := range p.DeviceCommands {
		if c.Name == "" {
			out = append(out, "deviceCommand without name")
			continue
		}
		if cmds[c.Name] || res[c.Name] {
			out = append(out, fmt.Sprintf("deviceCommand %q duplicates another resource/command name", c.Name))
		}
		cmds[c.Name] = true
		if !validReadWrite[c.ReadWrite] {
			out = append(out, fmt.Sprintf("deviceCommand %q has invalid readWrite %q", c.Name, c.ReadWrite))
		}
		for _, op := range c.ResourceOperations {
			if !res[op.DeviceResource] {
				out = append(out, fmt.Sprintf("deviceCommand %q references unknown deviceResource %q", c.Name, op.DeviceResource))
			}
		}
	}
	return out
}

func profileHasSource(p Profile, source string) bool {
	for _, r := range p.DeviceResources {
		if r.Name == source {
			return true
		}
	}
	for _, c := range p.DeviceCommands {
		if c.Name == source {
			return true
		}
	}
	return false
}

func checkOTAddresses(d DeviceSpec, nets []netip.Prefix) []string {
	if len(nets) == 0 {
		return nil
	}
	var out []string
	for proto, props := range d.Protocols {
		for _, key := range []string{"Address", "Host"} {
			raw, ok := props[key]
			if !ok {
				continue
			}
			addr, err := netip.ParseAddr(strings.TrimSpace(fmt.Sprintf("%v", raw)))
			if err != nil {
				continue // hostnames are allowed; only literal IPs are checked
			}
			inside := false
			for _, n := range nets {
				if n.Contains(addr) {
					inside = true
					break
				}
			}
			if !inside {
				out = append(out, fmt.Sprintf("%s.%s %s is outside the gateway's OT networks", proto, key, addr))
			}
		}
	}
	return out
}

// ---- driver attribute contracts -------------------------------------------------

type attrChecker func(r profileResource) []string

// attributeCheckers is keyed by device service name. Unknown services are not checked.
var attributeCheckers = map[string]attrChecker{
	"device-modbus":       checkModbusAttrs,
	"device-ethernetip":   checkEtherNetIPAttrs,
	"device-ascii-stream": checkASCIIAttrs,
}

func attrString(r profileResource, key string) string {
	v, ok := r.Attributes[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", v))
}

func isReadable(rw string) bool { return strings.Contains(rw, "R") }
func isWritable(rw string) bool { return strings.Contains(rw, "W") }

// Mirrors edgexfoundry/device-modbus-go internal/driver/constant.go (upper-cased by the driver).
var modbusTables = map[string]bool{
	"DISCRETES_INPUT": true, "DISCRETE_INPUTS": true, "COILS": true,
	"INPUT_REGISTERS": true, "HOLDING_REGISTERS": true,
}

func checkModbusAttrs(r profileResource) []string {
	var out []string
	table := attrString(r, "primaryTable")
	if table == "" {
		out = append(out, "missing attribute primaryTable")
	} else if !modbusTables[strings.ToUpper(table)] {
		out = append(out, fmt.Sprintf("primaryTable %q is not one of COILS, DISCRETE_INPUTS, INPUT_REGISTERS, HOLDING_REGISTERS", table))
	}
	addr := attrString(r, "startingAddress")
	if addr == "" {
		out = append(out, "missing attribute startingAddress")
	} else {
		reg := strings.SplitN(addr, ".", 2)[0] // "N.B" selects bit B of register N
		if n, err := strconv.ParseUint(reg, 10, 16); err != nil || n > 65535 {
			out = append(out, fmt.Sprintf("startingAddress %q is not a register number 0-65535", addr))
		}
	}
	return out
}

func checkEtherNetIPAttrs(r profileResource) []string {
	if attrString(r, "tagName") == "" {
		return []string{"missing attribute tagName"}
	}
	return nil
}

func checkASCIIAttrs(r profileResource) []string {
	var out []string
	rw := r.Properties.ReadWrite
	if isReadable(rw) {
		if attrString(r, "readCommand") == "" {
			out = append(out, "readable resource missing attribute readCommand")
		}
		if re := attrString(r, "readRegex"); re == "" {
			out = append(out, "readable resource missing attribute readRegex")
		} else if _, err := regexp.Compile(re); err != nil {
			out = append(out, fmt.Sprintf("readRegex does not compile: %v", err))
		}
	}
	if isWritable(rw) {
		tpl := attrString(r, "writeTemplate")
		if tpl == "" {
			out = append(out, "writable resource missing attribute writeTemplate")
		} else if !strings.Contains(tpl, "{value}") {
			out = append(out, "writeTemplate has no {value} placeholder")
		}
		if ack := attrString(r, "writeAckRegex"); ack != "" {
			if _, err := regexp.Compile(ack); err != nil {
				out = append(out, fmt.Sprintf("writeAckRegex does not compile: %v", err))
			}
		}
	}
	return out
}
