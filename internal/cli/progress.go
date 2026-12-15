package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/huangzheng2016/pvm/internal/daemon"
)

type consoleView struct {
	Lines []string `json:"lines"`
	Size  int64    `json:"size"`
}

// interesting console lines during provisioning. cloud-init is chatty;
// follow mode shows only lines that answer "what is it doing now".
var cloudInitMarkers = []*regexp.Regexp{
	regexp.MustCompile(`Cloud-init v\.`),
	regexp.MustCompile(`running '(init|modules?)'`),
	regexp.MustCompile(`Cloud-init .* finished`),
	regexp.MustCompile(`^Get:\d+|^Fetched |^Selecting |^Setting up `),
	regexp.MustCompile(`Pulling fs layer|Download complete|Status: Downloaded|docker pull`),
	regexp.MustCompile(`(?i)\b(error|failed|failure|traceback)\b`),
	regexp.MustCompile(`SSH host keys|cidata|DataSourceNoCloud`),
}

func filterConsoleLines(lines []string, raw bool) []string {
	if raw {
		return lines
	}
	var out []string
	for _, ln := range lines {
		plain := stripKernelPrefix(ln)
		for _, re := range cloudInitMarkers {
			if re.MatchString(plain) {
				out = append(out, plain)
				break
			}
		}
	}
	return out
}

// consoleEscRE matches terminal escape sequences in guest console output,
// including OSC (clipboard, hyperlinks, window title) and DCS/SOS/PM/APC
// strings, as well as sequences truncated at the end of a line.
var consoleEscRE = regexp.MustCompile(
	`\x1b\[[0-9;?]*[ -/]*[@-~]` +
		`|\x1b\[[0-9;?]*[ -/]*$` +
		`|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)` +
		`|\x1b[P^_X][\s\S]*?(?:\x1b\\|$)` +
		`|\x1b[()#][0-9A-Za-z]` +
		`|\x1b[@-Z\\-_]`,
)

// sanitizeConsoleLine strips terminal escape sequences and control characters
// (C0 except tab, DEL, C1, and raw 0x80-0x9f bytes) from untrusted guest
// console lines while keeping valid UTF-8 text intact.
func sanitizeConsoleLine(s string) string {
	s = consoleEscRE.ReplaceAllString(s, "")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if c := s[i]; c < 0x20 && c != '\t' || c == 0x7f || c >= 0x80 && c <= 0x9f {
				i++
				continue
			}
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		if r < 0x20 && r != '\t' || r == 0x7f || r >= 0x80 && r <= 0x9f {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

func stripKernelPrefix(ln string) string {
	ln = sanitizeConsoleLine(ln)
	if !strings.HasPrefix(ln, "[") {
		return strings.TrimSpace(ln)
	}
	end := strings.Index(ln, "]")
	if end < 0 || end+1 >= len(ln) {
		return strings.TrimSpace(ln)
	}
	rest := strings.TrimSpace(ln[end+1:])
	rest = strings.TrimPrefix(rest, "cloud-init: ")
	if i := strings.Index(rest, "]: "); i >= 0 && strings.HasPrefix(rest, "cloud-init[") {
		rest = "cloud-init: " + rest[i+3:]
	}
	return rest
}

type stuckTracker struct {
	after     time.Duration
	lastSize  int64
	lastNewAt time.Time
}

func newStuckTracker(after time.Duration) *stuckTracker {
	return &stuckTracker{after: after, lastNewAt: time.Now()}
}

func (t *stuckTracker) observe(size int64) bool {
	if size != t.lastSize {
		t.lastSize = size
		t.lastNewAt = time.Now()
		return false
	}
	return time.Since(t.lastNewAt) > t.after
}

func followProvision(c *daemon.Client, name string, timeout time.Duration) int {
	pw := progressWriter()
	deadline := time.Now().Add(timeout)
	stuck := newStuckTracker(90 * time.Second)
	stuckNoted := false
	printed := map[string]bool{}
	var seenSize int64 = -1
	start := time.Now()

	for time.Now().Before(deadline) {
		var cv consoleView
		if err := c.Get(fmt.Sprintf("/v1/vms/%s/console?tail=400", name), &cv); err == nil {
			if seenSize < 0 {
				seenSize = cv.Size // first poll: show only fresh lines
			}
			if cv.Size > seenSize {
				for _, ln := range filterConsoleLines(cv.Lines, false) {
					key := strings.TrimSpace(ln)
					if key == "" || printed[key] {
						continue
					}
					printed[key] = true
					fmt.Fprintf(pw, "        | %s\n", ln)
				}
				seenSize = cv.Size
			}
		}

		var info vmInfoView
		if err := c.Get("/v1/vms/"+name, &info); err == nil {
			for _, st := range info.Stages {
				key := st.Stage + st.Detail
				if printed[key] {
					continue
				}
				switch st.Stage {
				case "ready":
					if !info.Ready || info.Spec.IdentityReset {
						continue
					}
					printed[key] = true
					fmt.Fprintf(pw, "[5/5] provision: SSH and agent ready (total %.0fs)\n", time.Since(start).Seconds())
					return 0
				case "failed":
					fmt.Fprintf(os.Stderr, "provision failed: %s\n", st.Detail)
					return 1
				case "provision", "ssh", "agent":
					printed[key] = true
					fmt.Fprintf(pw, "        .. %s %s\n", st.Stage, st.Detail)
				}
			}
		}

		if stuck.observe(cv.Size) && !stuckNoted {
			stuckNoted = true
			last := lastNonEmpty(cv.Lines, 3)
			fmt.Printf("        !? no console output for 90s; last lines:\n")
			for _, ln := range last {
				fmt.Printf("        !?   %s\n", sanitizeConsoleLine(ln))
			}
			fmt.Printf("        !? inspect: pvm logs %s --follow\n", name)
		}
		if !stuck.observe(cv.Size) {
			stuckNoted = false
		}
		time.Sleep(2 * time.Second)
	}
	fmt.Fprintf(os.Stderr, "provision still running after %v; keep watching: pvm logs %s --follow\n", timeout, name)
	return 1
}

func lastNonEmpty(lines []string, n int) []string {
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			out = append([]string{lines[i]}, out...)
		}
	}
	return out
}

func CmdLogs(args []string) int {
	fs := newFlagSet("logs", "[<vm>] [--follow] [--tail 200]")
	follow := fs.Bool("follow", false, "keep streaming new console lines")
	followShort := fs.Bool("f", false, "shorthand for --follow")
	tail := fs.Int("tail", 200, "lines to show initially")
	name := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		// Go's flag package stops at the first positional; accept
		// `pvm logs <name> --follow` as well as flags-first.
		name, rest = args[0], args[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if name == "" {
		name = fs.Arg(0)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	if name, _, _, err = resolveVM(c, p, name); err != nil {
		return fatalf("%v", err)
	}

	var prev []string
	first := true
	for {
		var cv consoleView
		if err := c.Get(fmt.Sprintf("/v1/vms/%s/console?tail=%d", name, *tail), &cv); err != nil {
			return fatalf("console: %v", err)
		}
		fresh := cv.Lines
		if !first {
			fresh = skipOverlap(prev, cv.Lines)
		}
		for _, ln := range fresh {
			fmt.Println(sanitizeConsoleLine(ln))
		}
		prev = cv.Lines
		first = false
		if !*follow && !*followShort {
			return 0
		}
		time.Sleep(2 * time.Second)
	}
}

// skipOverlap drops the prefix of cur that repeats the suffix of prev
// (consecutive tail windows of a growing log overlap), so follow mode
// prints each line exactly once even when lines repeat verbatim.
func skipOverlap(prev, cur []string) []string {
	maxK := len(prev)
	if len(cur) < maxK {
		maxK = len(cur)
	}
	for k := maxK; k > 0; k-- {
		equal := true
		for i := 0; i < k; i++ {
			if prev[len(prev)-k+i] != cur[i] {
				equal = false
				break
			}
		}
		if equal {
			return cur[k:]
		}
	}
	return cur
}
