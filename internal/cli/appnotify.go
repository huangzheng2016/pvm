package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const (
	maxNotifyLineBytes  = 4096
	maxNotifyAppRunes   = 48
	maxNotifyTitleRunes = 120
	maxNotifyBodyRunes  = 240
)

var (
	notifyBreakRe = regexp.MustCompile(`(?i)<br\s*/?>`)
	notifyTagRe   = regexp.MustCompile(`(?i)</?(?:b|i|u|a(?:\s+[^>]*)?|span(?:\s+[^>]*)?)>`)
)

type guestNotification struct {
	ID      uint32 `json:"id"`
	App     string `json:"app"`
	Summary string `json:"summary"`
	Body    string `json:"body"`
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func cleanNotifySingleLine(s string, maxRunes int) string {
	s = notifyBreakRe.ReplaceAllString(s, " ")
	s = notifyTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return truncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

func cleanNotifyBody(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = notifyBreakRe.ReplaceAllString(s, "\n")
	s = notifyTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	var b strings.Builder
	prevNL := false
	for _, r := range s {
		if r == '\n' {
			if !prevNL && b.Len() > 0 {
				b.WriteByte('\n')
				prevNL = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		prevNL = false
	}
	return truncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

// sanitizeNotification enforces VM attribution, strips control characters and
// basic HTML markup, and caps field lengths so a guest cannot spoof the host.
func sanitizeNotification(vm, appName, summary, body string) (title, text string, ok bool) {
	app := cleanNotifySingleLine(appName, maxNotifyAppRunes)
	sum := cleanNotifySingleLine(summary, maxNotifyTitleRunes)
	text = cleanNotifyBody(body, maxNotifyBodyRunes)
	if sum == "" && text == "" {
		return "", "", false
	}
	prefix := "[" + vm + "] "
	switch {
	case sum == "":
		if app != "" {
			title = prefix + app
		} else {
			title = prefix + "Notification"
		}
	case app != "" && !strings.HasPrefix(strings.ToLower(sum), strings.ToLower(app)):
		title = prefix + app + ": " + sum
	default:
		title = prefix + sum
	}
	return title, text, true
}

// notifyLimiter is a simple token bucket (burst 5, refill 1 per 2s).
type notifyLimiter struct {
	tokens float64
	burst  float64
	rate   float64 // tokens per second
	last   time.Time
}

func newNotifyLimiter(now time.Time) *notifyLimiter {
	return &notifyLimiter{tokens: 5, burst: 5, rate: 0.5, last: now}
}

func (l *notifyLimiter) allow(now time.Time) bool {
	if now.After(l.last) {
		l.tokens += now.Sub(l.last).Seconds() * l.rate
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.last = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func readBoundedLine(r *bufio.Reader, max int) ([]byte, bool, error) {
	var buf []byte
	over := false
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				return buf, over, nil
			}
			return nil, over, err
		}
		if !over {
			if len(buf)+len(frag) > max {
				over = true
				buf = nil
			} else {
				buf = append(buf, frag...)
			}
		}
		if !isPrefix {
			return buf, over, nil
		}
	}
}

// cmdAppNotify bridges guest org.freedesktop.Notifications to host OS
// notifications until the Xpra client exits or notifications are turned off.
func cmdAppNotify(p *paths.Paths, args []string) int {
	if len(args) != 2 && (len(args) != 3 || args[2] != "desktop") {
		return fatalf("usage: pvm app __notify <vm> <client-pid> [desktop]")
	}
	vmName := args[0]
	pid, err := strconv.Atoi(args[1])
	if err != nil || pid <= 0 {
		return fatalf("bad pid %q", args[1])
	}
	suffix := ""
	if len(args) == 3 {
		suffix = ":desktop"
	}
	c := daemon.NewClient(p)
	limiter := newNotifyLimiter(time.Now())
	emitter := newHostNotifier()
	defer emitter.Close()

	for clientProcessAlive(pid) {
		s, err := c.Upgrade("/v1/vms/" + vmName + "/stream?target=notify" + suffix)
		if err != nil {
			if strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "notifications are off") {
				return 0
			}
			time.Sleep(2 * time.Second)
			continue
		}
		stopWatch := make(chan struct{})
		go func() {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-stopWatch:
					return
				case <-t.C:
					if !clientProcessAlive(pid) {
						_ = s.Close()
						return
					}
				}
			}
		}()

		br := bufio.NewReaderSize(s, maxNotifyLineBytes)
		for {
			line, tooLong, err := readBoundedLine(br, maxNotifyLineBytes)
			if err != nil {
				break
			}
			if tooLong || len(line) == 0 {
				continue
			}
			var n guestNotification
			if json.Unmarshal(line, &n) != nil {
				continue
			}
			title, text, ok := sanitizeNotification(vmName, n.App, n.Summary, n.Body)
			if !ok {
				continue
			}
			if !limiter.allow(time.Now()) {
				continue
			}
			if err := emitter.Show(title, text); err != nil {
				fmt.Fprintf(os.Stderr, "notify %s: %v\n", vmName, err)
			}
		}
		close(stopWatch)
		_ = s.Close()
		if !clientProcessAlive(pid) {
			return 0
		}
		time.Sleep(time.Second)
	}
	return 0
}
