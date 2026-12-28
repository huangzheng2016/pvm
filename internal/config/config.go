package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/vm"
)

type Config struct {
	Defaults    Defaults `yaml:"defaults"`
	UpdateCheck bool     `yaml:"update_check"`
	Backend     string   `yaml:"backend,omitempty"` // auto | native | wsl (Windows host mode)
	DefaultVM   string   `yaml:"default_vm,omitempty"`
	// PerfVM is the global switch for the PerfVM CPU profile under WHPX:
	// auto (the default) gives it to every VM on a build validated for
	// it, off reverts every VM to the safe profile at its next start.
	PerfVM string `yaml:"perfvm,omitempty"`
	// Power is the switch for scheduling VMs by load: auto (the default)
	// keeps idle VMs and gateways frugal and moves busy ones to the
	// performance cores where the host supports it, off leaves every VM
	// at full speed all the time.
	Power string `yaml:"power,omitempty"`
	// HostGPU selects the Windows host GPU preference for QEMU and Xpra:
	// igpu (default), dgpu, or system.
	HostGPU string `yaml:"host_gpu,omitempty"`
}

// PowerAuto reports whether VMs are scheduled by load.
func (c *Config) PowerAuto() bool { return c.Power != "off" }

// EffectiveHostGPU returns the effective Windows host GPU preference.
func (c *Config) EffectiveHostGPU() string {
	if c == nil || c.HostGPU == "" {
		return "igpu"
	}
	return c.HostGPU
}

// PerfVMAllowed reports whether perfvm lets VMs use the PerfVM profile.
func (c *Config) PerfVMAllowed() bool { return c.PerfVM != "off" }

type Defaults struct {
	CPUs   int `yaml:"cpus"`
	MemMB  int `yaml:"mem_mb"`
	DiskGB int `yaml:"disk_gb"`
}

func Default() *Config {
	return &Config{Defaults: Defaults{CPUs: native.DefaultCPUs(), MemMB: native.DefaultMemMB(), DiskGB: 20}}
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Default(), nil
	}
	if err != nil {
		return nil, err
	}
	return parse(data)
}

func parse(data []byte) (*Config, error) {
	cfg := Default()
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && err != io.EOF {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("config must contain exactly one YAML document")
	}
	if cfg.Defaults.CPUs <= 0 {
		cfg.Defaults.CPUs = native.DefaultCPUs()
	}
	if cfg.Defaults.MemMB <= 0 {
		cfg.Defaults.MemMB = native.DefaultMemMB()
	}
	if cfg.Defaults.DiskGB <= 0 {
		cfg.Defaults.DiskGB = 20
	}
	switch cfg.Backend {
	case "", "auto", "native", "wsl":
	default:
		return nil, fmt.Errorf("invalid backend %q (want auto, native, or wsl)", cfg.Backend)
	}
	switch cfg.PerfVM {
	case "", "auto", "off":
	default:
		return nil, fmt.Errorf("invalid perfvm %q (want auto or off)", cfg.PerfVM)
	}
	switch cfg.Power {
	case "", "auto", "off":
	default:
		return nil, fmt.Errorf("invalid power %q (want auto or off)", cfg.Power)
	}
	switch cfg.HostGPU {
	case "", "igpu", "dgpu", "system":
	default:
		return nil, fmt.Errorf("invalid host_gpu %q (want igpu, dgpu, or system)", cfg.HostGPU)
	}
	if cfg.DefaultVM != "" {
		if err := vm.ValidateName(cfg.DefaultVM); err != nil {
			return nil, fmt.Errorf("default_vm: %w", err)
		}
	}
	return cfg, nil
}

// SetDefaultVM stores name as default_vm, or removes the key when name is
// empty.
func SetDefaultVM(path, name string) error {
	if name != "" {
		if err := vm.ValidateName(name); err != nil {
			return err
		}
	}
	return setKey(path, "default_vm", name, func(c *Config) *string { return &c.DefaultVM })
}

// SetPower stores power (auto or off), or removes the key when mode is
// empty.
func SetPower(path, mode string) error {
	switch mode {
	case "", "auto", "off":
	default:
		return fmt.Errorf("invalid power %q (want auto or off)", mode)
	}
	return setKey(path, "power", mode, func(c *Config) *string { return &c.Power })
}

// SetHostGPU stores host_gpu (dgpu or system), or removes the key when mode
// is empty or igpu (the default).
func SetHostGPU(path, mode string) error {
	switch mode {
	case "", "igpu":
		mode = ""
	case "dgpu", "system":
	default:
		return fmt.Errorf("invalid host_gpu %q (want igpu, dgpu, or system)", mode)
	}
	return setKey(path, "host_gpu", mode, func(c *Config) *string { return &c.HostGPU })
}

// setKey stores value under the top-level key, or removes the key when
// value is empty. It edits that one line of the file's text instead of
// writing the loaded Config back: Load fills the host-derived defaults,
// which must not end up pinned in the file, and the user's comments and
// other keys stay as they wrote them. A file Load rejects is left
// untouched.
func setKey(path, name, value string, field func(*Config) *string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	want, err := parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if *field(want) == value {
		return nil
	}
	*field(want) = value

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	lines := strings.SplitAfter(string(data), "\n")
	var key, val *yaml.Node
	if len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		pairs := doc.Content[0].Content
		for i := 0; i+1 < len(pairs); i += 2 {
			if pairs[i].Value == name {
				key, val = pairs[i], pairs[i+1]
			}
		}
	}
	// a value such as null is not a string unless quoted
	scalar := value
	var plain string
	if yaml.Unmarshal([]byte(value), &plain) != nil || plain != value {
		scalar = `"` + value + `"`
	}
	var out string
	switch {
	// YAML also ends a line at a bare CR, which the split above does not
	case key != nil && val.Line > len(lines):
		return fmt.Errorf("%s: cannot edit %s in place; set it by hand", path, name)
	case key != nil:
		// a plain value may sit on the line after its key
		repl := ""
		if value != "" {
			repl = name + ": " + scalar
			if val.LineComment != "" {
				repl += " " + val.LineComment
			}
			repl += eol
		}
		out = strings.Join(lines[:key.Line-1], "") + repl + strings.Join(lines[val.Line:], "")
	default:
		out = string(data)
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += eol
		}
		out += name + ": " + scalar + eol
	}
	// The edit is textual, so prove it changed nothing else before the
	// file is replaced (a flow-style or otherwise unusual layout).
	got, err := parse([]byte(out))
	if err != nil || *got != *want {
		return fmt.Errorf("%s: cannot edit %s in place; set it by hand", path, name)
	}
	return fsutil.AtomicWrite(path, []byte(out), 0o600)
}
