package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
)

// ProgressRenderer renders progress.Events as compact NDJSON when jsonMode is
// true, an in-place ANSI step tree on an interactive TTY, or clean milestone
// lines on a non-TTY stream.
type ProgressRenderer struct {
	mu       sync.Mutex
	out      io.Writer
	errOut   io.Writer
	jsonMode bool
	tty      bool
	title    string

	drawnLines int
	lastStates map[string]string
	lastBucket map[string]int
	logsByStep map[string][]string
}

// NewProgressRenderer creates a renderer writing NDJSON to stdout in jsonMode,
// or human step progress to stderr otherwise so stdout stays clean for results.
func NewProgressRenderer(title string, jsonMode bool) *ProgressRenderer {
	if jsonMode {
		return newProgressRendererWith(title, true, false, os.Stdout, os.Stderr)
	}
	tty := isTTY(os.Stderr) && enableVT(os.Stderr)
	return newProgressRendererWith(title, false, tty, os.Stderr, os.Stderr)
}

func newProgressRendererWith(title string, jsonMode, tty bool, out, errOut io.Writer) *ProgressRenderer {
	return &ProgressRenderer{
		out:        out,
		errOut:     errOut,
		jsonMode:   jsonMode,
		tty:        tty,
		title:      title,
		lastStates: map[string]string{},
		lastBucket: map[string]int{},
		logsByStep: map[string][]string{},
	}
}

// Emit handles one progress.Event.
func (r *ProgressRenderer) Emit(ev progress.Event) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.jsonMode {
		b, err := json.Marshal(ev)
		if err == nil {
			_, _ = r.out.Write(append(b, '\n'))
		}
		return
	}

	if ev.Type == progress.EventLog {
		key := ev.StepID
		buf := append(r.logsByStep[key], ev.Line)
		if len(buf) > 20 {
			buf = buf[len(buf)-20:]
		}
		r.logsByStep[key] = buf
		return
	}

	if r.tty {
		r.renderTTYLocked(ev)
	} else {
		r.renderPlainLocked(ev)
	}

	if ev.Type == progress.EventError && ev.Error != nil {
		stepName := ev.Error.StepLabel
		if stepName == "" {
			stepName = ev.Error.FailedStep
		}
		if stepName != "" {
			fmt.Fprintf(r.errOut, "failed in step %q: %s\n", stepName, ev.Error.Message)
		} else {
			fmt.Fprintf(r.errOut, "failed: %s\n", ev.Error.Message)
		}
		tail := r.logsByStep[ev.Error.FailedStep]
		if len(tail) == 0 {
			tail = r.logsByStep[ev.StepID]
		}
		if len(tail) > 15 {
			tail = tail[len(tail)-15:]
		}
		if len(tail) > 0 {
			fmt.Fprintln(r.errOut, "last output:")
			for _, ln := range tail {
				fmt.Fprintf(r.errOut, "  | %s\n", ln)
			}
		}
	}
}

func (r *ProgressRenderer) renderTTYLocked(ev progress.Event) {
	lines := r.formatTree(ev)
	if r.drawnLines > 0 {
		fmt.Fprintf(r.out, "\x1b[%dA", r.drawnLines)
	}
	for _, ln := range lines {
		fmt.Fprintf(r.out, "\x1b[2K%s\n", ln)
	}
	for i := len(lines); i < r.drawnLines; i++ {
		fmt.Fprintf(r.out, "\x1b[2K\n")
	}
	if extra := r.drawnLines - len(lines); extra > 0 {
		fmt.Fprintf(r.out, "\x1b[%dA", extra)
	}
	r.drawnLines = len(lines)
}

func (r *ProgressRenderer) renderPlainLocked(ev progress.Event) {
	var walk func(prefix string, steps []progress.Step, indent string)
	walk = func(prefix string, steps []progress.Step, indent string) {
		for _, s := range steps {
			path := s.ID
			if prefix != "" {
				path = prefix + "/" + s.ID
			}
			prev := r.lastStates[path]
			if s.State != prev {
				r.lastStates[path] = s.State
				switch s.State {
				case progress.StateRunning:
					if len(s.Steps) == 0 || prev == "" {
						fmt.Fprintf(r.out, "%s%s\n", indent, formatStepLine(s, false))
					}
				case progress.StateDone, progress.StateSkipped, progress.StateFailed:
					fmt.Fprintf(r.out, "%s%s\n", indent, formatStepLine(s, false))
				}
			} else if s.State == progress.StateRunning && s.Total > 0 {
				bucket := int(s.Done * 5 / s.Total) // every 20%
				if bucket > r.lastBucket[path] && bucket < 5 {
					r.lastBucket[path] = bucket
					fmt.Fprintf(r.out, "%s%s\n", indent, formatStepLine(s, false))
				}
			}
			if len(s.Steps) > 0 {
				walk(path, s.Steps, indent+"  ")
			}
		}
	}
	walk("", ev.Steps, "")
}

func (r *ProgressRenderer) formatTree(ev progress.Event) []string {
	head := r.title
	if head == "" {
		head = ev.Op
		if ev.Target != "" {
			head += " " + ev.Target
		}
	}
	switch ev.Type {
	case progress.EventResult:
		head += fmt.Sprintf(" (done in %s)", formatDurationSec(ev.ElapsedMS/1000))
	case progress.EventError:
		head += fmt.Sprintf(" (failed after %s)", formatDurationSec(ev.ElapsedMS/1000))
	default:
		if ev.ETASec != nil {
			head += fmt.Sprintf(" (time left: %s)", formatDurationSec(*ev.ETASec))
		} else {
			head += " (time left: unknown)"
		}
	}
	lines := []string{head}
	var walk func(steps []progress.Step, indent string)
	walk = func(steps []progress.Step, indent string) {
		for _, s := range steps {
			lines = append(lines, indent+formatStepLine(s, true))
			if len(s.Steps) > 0 {
				walk(s.Steps, indent+"  ")
			}
		}
	}
	walk(ev.Steps, "")
	return lines
}

func formatStepLine(s progress.Step, withPointer bool) string {
	var mark string
	switch s.State {
	case progress.StateDone:
		mark = "  [ok]"
	case progress.StateSkipped:
		mark = "  [--]"
	case progress.StateRunning:
		if withPointer {
			mark = "> [..]"
		} else {
			mark = "  [..]"
		}
	case progress.StateFailed:
		if withPointer {
			mark = "> [!!]"
		} else {
			mark = "  [!!]"
		}
	default:
		mark = "  [  ]"
	}

	var parts []string
	parts = append(parts, mark+" "+s.Label)

	metric := formatStepMetric(s)
	if metric != "" {
		parts = append(parts, metric)
	}
	if s.Detail != "" && s.Detail != metric {
		parts = append(parts, s.Detail)
	}

	switch s.State {
	case progress.StateDone, progress.StateFailed:
		if s.ElapsedMS > 0 {
			parts = append(parts, formatElapsed(s.ElapsedMS))
		}
	case progress.StateRunning:
		if s.ETASec != nil {
			parts = append(parts, "time left: "+formatDurationSec(*s.ETASec))
		} else if len(s.Steps) == 0 {
			parts = append(parts, "time left: unknown")
		}
	case progress.StatePending:
		if s.ETASec != nil {
			parts = append(parts, "~"+formatDurationSec(*s.ETASec))
		}
	}
	return strings.Join(parts, "  ")
}

func formatStepMetric(s progress.Step) string {
	if s.Total <= 0 {
		return ""
	}
	switch s.Unit {
	case progress.UnitBytes:
		pct := float64(s.Done) * 100 / float64(s.Total)
		if pct > 100 {
			pct = 100
		}
		out := fmt.Sprintf("%.0f%% (%s / %s)", pct, formatBytes(s.Done), formatBytes(s.Total))
		if s.RateBPS > 0 && s.State == progress.StateRunning {
			out += fmt.Sprintf(", %s/s", formatBytes(s.RateBPS))
		}
		return out
	case progress.UnitPackages:
		return fmt.Sprintf("%d / %d packages", s.Done, s.Total)
	case progress.UnitPercent:
		return fmt.Sprintf("%d%%", s.Done)
	default:
		return ""
	}
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatElapsed(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return formatDurationSec(ms / 1000)
}

func formatDurationSec(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	d := time.Duration(sec) * time.Second
	if d < time.Minute {
		return fmt.Sprintf("%ds", sec)
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh %02dm", sec/3600, (sec%3600)/60)
}
