package config

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/huangzheng2016/pvm/internal/native"
)

type Config struct {
	Defaults    Defaults `yaml:"defaults"`
	UpdateCheck bool     `yaml:"update_check"`
	Backend     string   `yaml:"backend,omitempty"` // auto | native | wsl (Windows host mode)
	// PerfVM is the global switch for the PerfVM CPU profile under WHPX:
	// auto (the default) gives it to every VM on a build validated for
	// it, off reverts every VM to the safe profile at its next start.
	PerfVM string `yaml:"perfvm,omitempty"`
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
	return cfg, nil
}
