package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/progress"
)

func TestProgressRendererJSONAndFailurePreservesSteps(t *testing.T) {
	var out, errOut bytes.Buffer
	r := newProgressRendererWith("Create dev1", true, false, &out, &errOut)
	tr := progress.NewTracker("create", "dev1", createStepSpecs(false), nil, r.Emit)
	tr.Start("image", "ubuntu:26.04")
	tr.Done("image", "cached", false)
	tr.Start("disk", "")
	tr.Fail("disk", progress.ErrInfo{
		Code:      "disk_full",
		Message:   "no space left on device",
		VMCreated: progress.BoolPtr(false),
	})

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 4 {
		t.Fatalf("expected >=4 JSON events, got %d:\n%s", len(lines), out.String())
	}
	var last progress.Event
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Type != progress.EventError || last.Error == nil || last.Error.FailedStep != "disk" || last.Error.VMCreated == nil || *last.Error.VMCreated {
		t.Fatalf("unexpected final event: %+v", last)
	}
	if last.Steps[0].State != progress.StateDone || last.Steps[1].State != progress.StateFailed {
		t.Fatalf("completed steps not preserved: %+v", last.Steps)
	}
}

func TestProgressRendererPlainShowsStepsAndLogsOnFailure(t *testing.T) {
	var out, errOut bytes.Buffer
	r := newProgressRendererWith("Bake ubuntu:26.04", false, false, &out, &errOut)
	tr := progress.NewTracker("bake", "ubuntu:26.04", []progress.StepSpec{
		{ID: "download", Label: "Base image download"},
		{ID: "apt", Label: "APT upgrade and install"},
	}, nil, r.Emit)
	tr.Start("download", "cached")
	tr.Done("download", "cached", false)
	tr.Start("apt", "")
	tr.Log("apt", "E: Unable to fetch archive")
	tr.Fail("apt", progress.ErrInfo{Code: "bake_failed", Message: "apt exited 100"})

	if !strings.Contains(out.String(), "[ok] Base image download") || !strings.Contains(out.String(), "[!!] APT upgrade and install") {
		t.Fatalf("plain output missing steps:\n%s", out.String())
	}
	if !strings.Contains(errOut.String(), `failed in step "APT upgrade and install"`) || !strings.Contains(errOut.String(), "E: Unable to fetch archive") {
		t.Fatalf("stderr missing failure step or log tail:\n%s", errOut.String())
	}
}

func TestCreateRecoveryHintDecidesFromVMCreatedAndRecovery(t *testing.T) {
	retryCmd := formatCreateRetryCmd("dev1", "ubuntu:26.04", "dev", 4, 4096, 30, false, false, false, "", "", "", "", "private", false, "", false, "", "", "", "", "", "")
	if !strings.Contains(retryCmd, "pvm create --name dev1 --image ubuntu:26.04 --user dev --cpus 4 --mem 4096 --disk 30") {
		t.Fatalf("retryCmd = %q", retryCmd)
	}

	var b bytes.Buffer
	printCreateRecoveryHint(&b, "dev1", retryCmd, "bake_failed", "", false, true)
	if !strings.Contains(b.String(), "resumes build VM") || !strings.Contains(b.String(), retryCmd) {
		t.Fatalf("pre-vm bake hint = %q", b.String())
	}

	b.Reset()
	printCreateRecoveryHint(&b, "dev1", retryCmd, "cloud_init_failed", "recreate", true, false)
	if !strings.Contains(b.String(), "pvm rm dev1 -y") || !strings.Contains(b.String(), retryCmd) || strings.Contains(b.String(), "&&") {
		t.Fatalf("recreate hint = %q", b.String())
	}

	b.Reset()
	printCreateRecoveryHint(&b, "dev1", retryCmd, "provision_failed", "restart", true, false)
	if !strings.Contains(b.String(), "pvm stop dev1") || !strings.Contains(b.String(), "pvm start dev1") || strings.Contains(b.String(), "&&") {
		t.Fatalf("restart hint = %q", b.String())
	}
}
