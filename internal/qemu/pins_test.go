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
		if runtimeHost := HostKey(); runtimeHost != "windows-amd64" {
			if d := p.DeclaresFor(BuildIdentity{ID: tag, Source: SourceProject}); d[DeclareVirgl] {
				t.Fatalf("%s on %s: DeclaresFor returned virgl", tag, runtimeHost)
			}
		}
	}

	// HostDeclares[HostKey()] wins when present; Declares is the fallback.
	host := HostKey()
	custom := &Pins{Builds: map[string]PinBuild{
		testTag: {
			Declares: map[string]bool{DeclareWHPXAVX: true},
			HostDeclares: map[string]map[string]bool{
				host:            {DeclareVirgl: true},
				"windows-amd64": {DeclareVirgl: true, DeclareRAMDiscard: true},
			},
		},
		"11.1.3-pvm9": {Declares: map[string]bool{DeclareWHPXAVX: true}},
	}}
	id := BuildIdentity{ID: testTag, Source: SourceProject}
	if got := custom.DeclaresFor(id); !got[DeclareVirgl] || got[DeclareWHPXAVX] {
		t.Fatalf("host_declares must take precedence on %s: %v", host, got)
	}
	if host != "windows-amd64" && custom.DeclaresFor(id)[DeclareRAMDiscard] {
		t.Fatalf("another host's declares leaked into %s", host)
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
