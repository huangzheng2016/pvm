package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// createSignalContext returns the signal-bound context for foreground
// `pvm create`; tests replace it to simulate Ctrl+C deterministically.
var createSignalContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

type stringListFlag []string

func (f *stringListFlag) String() string { return strings.Join(*f, ",") }
func (f *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*f = append(*f, part)
		}
	}
	return nil
}

type createJobView struct {
	Name           string   `json:"name"`
	JobID          string   `json:"job_id"`
	Status         string   `json:"status"`
	CurrentStep    string   `json:"current_step"`
	CompletedSteps []string `json:"completed_steps"`
	FailedStep     string   `json:"failed_step"`
	Error          string   `json:"error"`
	Recovery       string   `json:"recovery"`
	VMCreated      bool     `json:"vm_created"`
	Request        struct {
		Image string `json:"image"`
		Start bool   `json:"start"`
	} `json:"request"`
}

func validateExtendedCreateAppConfig(audioSilence, renderCPUs, scale, gpu, motion, touch string) error {
	switch audioSilence {
	case "", "skip", "send":
	default:
		return fmt.Errorf("invalid --audio-silence %q (want skip or send)", audioSilence)
	}
	if renderCPUs != "" {
		n, err := strconv.Atoi(renderCPUs)
		if err != nil || n < 0 || n > 256 || strconv.Itoa(n) != renderCPUs {
			return fmt.Errorf("invalid --render-cpus %q (want 0..256)", renderCPUs)
		}
	}
	switch scale {
	case "", "1", "1.25", "1.5", "2":
	default:
		return fmt.Errorf("invalid --scale %q (want 1, 1.25, 1.5 or 2)", scale)
	}
	switch gpu {
	case "", "off", "gl":
	default:
		return fmt.Errorf("invalid --gpu %q (want off or gl)", gpu)
	}
	switch motion {
	case "", "default", "system", "reduce", "full":
	default:
		return fmt.Errorf("invalid --motion %q (want default, system, reduce or full)", motion)
	}
	switch touch {
	case "", "scroll", "mouse", "off":
	default:
		return fmt.Errorf("invalid --touch %q (want scroll, mouse or off)", touch)
	}
	return nil
}

func fullCreateAppConfigBody(clipboard, drop, notifications, audio, audioSilence, renderCPUs, scale, keyring, passkeys, gpu, motion, touch string) map[string]any {
	body := createAppConfigBody(clipboard, drop, notifications, audio, keyring, passkeys)
	if drop == "off" {
		body["drop"] = false
	}
	if notifications == "off" {
		body["notifications"] = false
	}
	if clipboard == "off" {
		body["clipboard"] = "off"
	}
	if audio == "out" {
		body["audio"] = "out"
	}
	if keyring == "off" {
		body["keyring"] = "off"
	}
	if passkeys == "off" {
		body["passkeys"] = "off"
	}
	if audioSilence != "" {
		body["audio_silence"] = audioSilence
	}
	if renderCPUs != "" {
		if n, err := strconv.Atoi(renderCPUs); err == nil {
			body["render_cpus"] = n
		}
	}
	if scale != "" {
		if f, err := strconv.ParseFloat(scale, 64); err == nil {
			body["scale"] = f
		}
	}
	if gpu != "" {
		body["gpu"] = gpu
	}
	if motion != "" {
		body["motion"] = motion
	}
	if touch != "" {
		body["touch"] = touch
	}
	return body
}

func cmdCreateList(c *daemon.Client) int {
	var list []createJobView
	if err := c.Get("/v1/create-jobs", &list); err != nil {
		return failErr(err)
	}
	if list == nil {
		list = []createJobView{}
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": list}))
	}
	if len(list) == 0 {
		fmt.Println("no active or interrupted create jobs")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATUS\tSTEP\tIMAGE\tDETAIL")
	for _, j := range list {
		step := j.CurrentStep
		if j.FailedStep != "" {
			step = j.FailedStep
		}
		if step == "" {
			step = "-"
		}
		detail := j.Error
		if detail == "" {
			detail = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", j.Name, j.Status, step, j.Request.Image, detail)
	}
	tw.Flush()
	return 0
}

func cmdCreateCancel(c *daemon.Client, name string, deleteVM bool) int {
	if err := vm.ValidateName(name); err != nil {
		return failErr(err)
	}
	path := "/v1/create-jobs/" + url.PathEscape(name) + "/cancel"
	if deleteVM {
		path += "?delete=1"
	}
	var resp struct {
		Cancelled string `json:"cancelled"`
		Deleted   bool   `json:"deleted"`
	}
	if err := c.Post(path, nil, &resp); err != nil {
		return failErr(err)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"cancelled": name, "deleted": resp.Deleted}}))
	}
	if resp.Deleted {
		fmt.Printf("cancelled create job %s and deleted VM\n", name)
	} else {
		fmt.Printf("cancelled create job %s\n", name)
	}
	return 0
}

func cmdCreateAttach(c *daemon.Client, name string) int {
	if err := vm.ValidateName(name); err != nil {
		return failErr(err)
	}
	var rec createJobView
	if err := c.Get("/v1/create-jobs/"+url.PathEscape(name), &rec); err != nil {
		return failErr(err)
	}
	if rec.Status != daemon.CreateJobRunning || rec.JobID == "" {
		return failErr(fmt.Errorf("create job %q is %s (resume with: pvm create --resume %s)", name, rec.Status, name))
	}
	// Attaching to a background create detaches on Ctrl+C without cancelling.
	return followCreatePipeline(c, name, rec.JobID, !rec.Request.Start, false, false, "pvm create --resume "+name)
}

func cmdCreateResume(c *daemon.Client, name string, detach, noWait bool) int {
	if err := vm.ValidateName(name); err != nil {
		return failErr(err)
	}
	var rec createJobView
	if err := c.Post("/v1/create-jobs/"+url.PathEscape(name)+"/resume", nil, &rec); err != nil {
		return failErr(err)
	}
	if detach {
		emitCreateAccepted(name, rec)
		return 0
	}
	return followCreatePipeline(c, name, rec.JobID, !rec.Request.Start, noWait, true, "pvm create --resume "+name)
}

func emitCreateAccepted(name string, rec createJobView) {
	if jsonOutput {
		ev := progress.Event{
			Type:   progress.EventResult,
			Op:     "create",
			Target: name,
			JobID:  rec.JobID,
			Status: "accepted",
			Data: map[string]any{
				"vm":          name,
				"job_id":      rec.JobID,
				"status":      rec.Status,
				"vm_created":  rec.VMCreated,
				"next_action": "pvm create --attach " + name,
			},
			At: time.Now(),
		}
		_ = json.NewEncoder(os.Stdout).Encode(ev)
		return
	}
	fmt.Printf("creating %s in background (job %s; attach: pvm create --attach %s)\n", name, rec.JobID, name)
}

func followCreatePipeline(c *daemon.Client, name, jobID string, noStart, noWait, cancelOnInterrupt bool, retryCmd string) int {
	start := time.Now()
	renderer := NewProgressRenderer("Create "+name, jsonOutput)
	ctx, stop := createSignalContext()
	defer stop()

	resp, err := c.GetStreamContext(ctx, "/v1/jobs/"+url.PathEscape(jobID)+"/events")
	if err != nil {
		if ctx.Err() != nil {
			return handleCreateInterrupt(c, name, cancelOnInterrupt, renderer)
		}
		return failErr(err)
	}
	defer resp.Body.Close()

	dec := json.NewDecoder(resp.Body)
	var finalEv *progress.Event
	for {
		var ev progress.Event
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return handleCreateInterrupt(c, name, cancelOnInterrupt, renderer)
			}
			if errors.Is(err, io.EOF) {
				break
			}
			return failErr(fmt.Errorf("create event stream: %w", err))
		}
		renderer.Emit(ev)
		if noWait && !noStart && ev.Type == progress.EventProgress {
			if slices.ContainsFunc(ev.Steps, func(s progress.Step) bool {
				return s.ID == "boot" && (s.State == progress.StateRunning || s.State == progress.StateDone)
			}) {
				if !jsonOutput {
					fmt.Printf("created %s; provisioning in background (watch: pvm create --attach %s)\n", name, name)
				}
				return 0
			}
		}
		switch ev.Type {
		case progress.EventError:
			vmCreated := false
			code := "create_failed"
			recovery := ""
			stepID := ev.StepID
			if ev.Error != nil {
				if ev.Error.VMCreated != nil {
					vmCreated = *ev.Error.VMCreated
				}
				if ev.Error.Code != "" {
					code = ev.Error.Code
				}
				recovery = ev.Error.Recovery
				if ev.Error.FailedStep != "" {
					stepID = ev.Error.FailedStep
				}
			}
			if !jsonOutput {
				printCreateRecoveryHint(os.Stderr, name, retryCmd, code, recovery, vmCreated, strings.HasPrefix(stepID, "image/"))
			}
			return 1
		case progress.EventResult:
			cp := ev
			finalEv = &cp
		}
	}

	if finalEv != nil {
		if !jsonOutput {
			if noStart {
				fmt.Printf("created %s (not started, --no-start)\n", name)
			} else {
				fmt.Printf("ready in %.0fs; ssh: pvm ssh %s\n", time.Since(start).Seconds(), name)
			}
		}
		return 0
	}
	if ctx.Err() != nil {
		return handleCreateInterrupt(c, name, cancelOnInterrupt, renderer)
	}
	return failErr(fmt.Errorf("daemon closed create stream without result (check: pvm create --list)"))
}

func handleCreateInterrupt(c *daemon.Client, name string, cancelOnInterrupt bool, renderer *ProgressRenderer) int {
	if !cancelOnInterrupt {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "\ndetached from %s (creation continues in daemon; re-attach: pvm create --attach %s)\n", name, name)
		}
		return 130
	}
	cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.PostContext(cancelCtx, "/v1/create-jobs/"+url.PathEscape(name)+"/cancel", nil, nil)
	if jsonOutput {
		renderer.Emit(progress.Event{
			Type:   progress.EventError,
			Op:     "create",
			Target: name,
			Status: "error",
			Error:  &progress.ErrInfo{Code: "cancelled", Message: "creation cancelled by user"},
			At:     time.Now(),
		})
	} else {
		fmt.Fprintf(os.Stderr, "\ncancelled creation of %s\n", name)
	}
	return 130
}
