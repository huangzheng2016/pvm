package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/native"
)

func TestLoadDefaultsAndValidation(t *testing.T) {
	for _, tt := range []struct {
		name, data          string
		wantMem             int
		wantUpdate, wantErr bool
	}{
		{"empty", "", native.DefaultMemMB(), false, false},
		{"zero", "defaults:\n  mem_mb: 0\n", native.DefaultMemMB(), false, false},
		{"negative", "defaults:\n  mem_mb: -1\n", native.DefaultMemMB(), false, false},
		{"explicit", "defaults:\n  mem_mb: 2048\nupdate_check: true\n", 2048, true, false},
		{"unknown", "defaults:\n  mem_mbb: 2048\n", 0, false, true},
		{"documents", "defaults: {}\n---\nupdate_check: true\n", 0, false, true},
		{"power off", "power: off\n", native.DefaultMemMB(), false, false},
		{"power auto", "power: auto\n", native.DefaultMemMB(), false, false},
		{"bad power", "power: eco\n", 0, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.data), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v", err)
			}
			if err == nil && (cfg.Defaults.MemMB != tt.wantMem || cfg.UpdateCheck != tt.wantUpdate) {
				t.Fatalf("config = %+v", cfg)
			}
		})
	}
	if cfg, err := Load(filepath.Join(t.TempDir(), "absent")); err != nil || cfg.UpdateCheck {
		t.Fatalf("missing config: %v, %v", cfg, err)
	}
}

func TestSetKey(t *testing.T) {
	const commented = "# my settings\ndefaults:\n  mem_mb: 2048 # plenty\n\nupdate_check: true\n"
	for _, tt := range []struct {
		name, data, value, want string
	}{
		{"add keeps comments and keys", commented, "off", commented + "power: off\n"},
		{"replace", "power: off # mine\nbackend: wsl\n", "auto", "power: auto # mine\nbackend: wsl\n"},
		{"replace value on next line", "power:\n  off\nbackend: wsl\n", "auto", "power: auto\nbackend: wsl\n"},
		{"clear", "# top\npower: off\nbackend: wsl\n", "", "# top\nbackend: wsl\n"},
		{"clear when unset", commented, "", commented},
		{"no trailing newline", "backend: wsl", "off", "backend: wsl\npower: off\n"},
		{"crlf", "backend: wsl\r\npower: off\r\n", "auto", "backend: wsl\r\npower: auto\r\n"},
		{"empty file", "", "off", "power: off\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := SetPower(path, tt.value); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != tt.want {
				t.Fatalf("file = %q, %v; want %q", got, err, tt.want)
			}
			if cfg, err := Load(path); err != nil || cfg.Power != tt.value {
				t.Fatalf("load = %+v, %v", cfg, err)
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := SetPower(path, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("clearing created the file: %v", err)
		}
		if err := SetPower(path, "off"); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != "power: off\n" {
			t.Fatalf("file = %q", got)
		}
	})
	for _, tt := range []struct{ name, data, value string }{
		{"unknown key", "defaults:\n  mem_mbb: 2048\n", "off"},
		{"flow mapping", "{backend: wsl, power: off}\n", "auto"},
		{"invalid value", "backend: wsl\n", "eco"},
		{"bare cr line breaks", "backend: auto\rpower: auto\r", "off"},
	} {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := SetPower(path, tt.value); err == nil {
				t.Fatal("no error")
			}
			if got, _ := os.ReadFile(path); string(got) != tt.data {
				t.Fatalf("file rewritten: %q", got)
			}
		})
	}
}

func TestSetPower(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("# mine\nbackend: wsl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetPower(path, "off"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "# mine\nbackend: wsl\npower: off\n" {
		t.Fatalf("file = %q", got)
	}
	if cfg, err := Load(path); err != nil || cfg.PowerAuto() || cfg.Backend != "wsl" {
		t.Fatalf("load = %+v, %v", cfg, err)
	}
	if err := SetPower(path, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "# mine\nbackend: wsl\n" {
		t.Fatalf("file = %q", got)
	}
	if err := SetPower(path, "eco"); err == nil {
		t.Fatal("power eco accepted")
	}
}
