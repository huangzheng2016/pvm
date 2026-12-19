package qemu

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPinsHostDeclares(t *testing.T) {
	p, err := LoadPins()
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"11.1.3-pvm2", "11.1.3-pvm3"} {
		b := p.Builds[tag]
		if b.Declares[DeclareVirgl] {
			t.Fatalf("%s still declares virgl at build level", tag)
		}
		if !b.HostDeclares["windows-amd64"][DeclareVirgl] {
			t.Fatalf("%s windows-amd64 must declare virgl", tag)
		}
		for _, host := range []string{"darwin-arm64", "linux-amd64"} {
			if b.HostDeclares[host][DeclareVirgl] {
				t.Fatalf("%s %s must not declare virgl", tag, host)
			}
		}
		d := p.DeclaresFor(BuildIdentity{ID: tag, Source: SourceProject})
		if !d[DeclareWHPXAVX] {
			t.Fatalf("%s on %s: DeclaresFor lost build-level whpx_avx_ok: %v", tag, HostKey(), d)
		}
		if tag == "11.1.3-pvm3" && !d[DeclareRAMDiscard] {
			t.Fatalf("%s on %s: DeclaresFor lost build-level ram_discard: %v", tag, HostKey(), d)
		}
		if runtimeHost := HostKey(); runtimeHost == "windows-amd64" {
			if !d[DeclareVirgl] {
				t.Fatalf("%s on %s: DeclaresFor missing host-level virgl: %v", tag, runtimeHost, d)
			}
		} else if d[DeclareVirgl] {
			t.Fatalf("%s on %s: DeclaresFor returned virgl", tag, runtimeHost)
		}
	}

	// HostDeclares[HostKey()] merges over Declares: true adds, false overrides.
	host := HostKey()
	otherHost := "darwin-arm64"
	if host == otherHost {
		otherHost = "windows-amd64"
	}
	custom := &Pins{Builds: map[string]PinBuild{
		testTag: {
			Declares: map[string]bool{DeclareWHPXAVX: true, DeclareRAMDiscard: true},
			HostDeclares: map[string]map[string]bool{
				host:      {DeclareVirgl: true, DeclareRAMDiscard: false},
				otherHost: {DeclareRAMDiscard: true},
			},
		},
		"11.1.3-pvm9": {Declares: map[string]bool{DeclareWHPXAVX: true}},
	}}
	id := BuildIdentity{ID: testTag, Source: SourceProject}
	if got := custom.DeclaresFor(id); !got[DeclareVirgl] || !got[DeclareWHPXAVX] || got[DeclareRAMDiscard] {
		t.Fatalf("host_declares merge on %s failed: %v", host, got)
	}
	if got := custom.DeclaresFor(BuildIdentity{ID: "11.1.3-pvm9", Source: SourceProject}); !got[DeclareWHPXAVX] || got[DeclareVirgl] {
		t.Fatalf("fallback to build declares failed: %v", got)
	}
}

func TestParsePinsValidatesHostDeclares(t *testing.T) {
	base := func() map[string]any {
		h := map[string]any{"asset": "pvm-qemu-" + testTag + "-" + HostKey() + ".tar.gz", "sha256": strings.Repeat("a", 64), "size": 1, "tree_sha256": strings.Repeat("b", 64), "system_sha256": strings.Repeat("c", 64)}
		return map[string]any{
			"schema": 1, "repo": PinRepo, "workflow": PinWorkflow,
			"recommended": map[string]any{},
			"builds":      map[string]any{testTag: map[string]any{"hosts": map[string]any{HostKey(): h}}},
			"revoked":     map[string]any{},
		}
	}
	enc := func(v map[string]any) []byte { b, _ := json.Marshal(v); return b }

	v := base()
	v["builds"].(map[string]any)[testTag].(map[string]any)["host_declares"] = map[string]any{HostKey(): map[string]any{"virgl": true}}
	if _, err := parsePins(enc(v)); err != nil {
		t.Fatalf("valid host_declares rejected: %v", err)
	}

	v = base()
	v["builds"].(map[string]any)[testTag].(map[string]any)["host_declares"] = map[string]any{HostKey(): map[string]any{"magic": true}}
	if _, err := parsePins(enc(v)); err == nil || !strings.Contains(err.Error(), "unknown capability") {
		t.Fatalf("unknown host capability accepted: %v", err)
	}

	v = base()
	v["builds"].(map[string]any)[testTag].(map[string]any)["host_declares"] = map[string]any{"plan9-mips": map[string]any{"virgl": true}}
	if _, err := parsePins(enc(v)); err == nil || !strings.Contains(err.Error(), "unpinned host") {
		t.Fatalf("unpinned host_declares accepted: %v", err)
	}
}
