package cli

import (
	"bufio"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSanitizeNotification(t *testing.T) {
	title, body, ok := sanitizeNotification("dev1", "Firefox", "<b>Download complete</b>\r\n", "File <i>report.pdf</i><br/>saved &amp; ready\x07\x1b[31m")
	if !ok {
		t.Fatal("expected valid notification")
	}
	if title != "[dev1] Firefox: Download complete" {
		t.Fatalf("title = %q", title)
	}
	if body != "File report.pdf\nsaved & ready[31m" {
		t.Fatalf("body = %q", body)
	}

	// Summary already prefixed with app name should not duplicate app name.
	title, _, ok = sanitizeNotification("dev1", "Claude", "Claude finished task", "")
	if !ok || title != "[dev1] Claude finished task" {
		t.Fatalf("dedup title = %q, ok=%v", title, ok)
	}

	// Empty summary falls back to app name when body is non-empty.
	title, body, ok = sanitizeNotification("dev1", "Terminal", "", "build ok")
	if !ok || title != "[dev1] Terminal" || body != "build ok" {
		t.Fatalf("empty summary = (%q, %q, %v)", title, body, ok)
	}

	// Both empty -> dropped.
	if _, _, ok := sanitizeNotification("dev1", "App", " \x00\t ", "\r\n"); ok {
		t.Fatal("expected empty notification to be dropped")
	}

	// Length caps enforced in runes.
	longSummary := strings.Repeat("通", 200)
	longBody := strings.Repeat("知", 400)
	title, body, ok = sanitizeNotification("dev1", "", longSummary, longBody)
	if !ok {
		t.Fatal("expected truncated notification")
	}
	if got := utf8.RuneCountInString(strings.TrimPrefix(title, "[dev1] ")); got != maxNotifyTitleRunes {
		t.Fatalf("summary runes = %d, want %d", got, maxNotifyTitleRunes)
	}
	if got := utf8.RuneCountInString(body); got != maxNotifyBodyRunes {
		t.Fatalf("body runes = %d, want %d", got, maxNotifyBodyRunes)
	}
}

func TestNotifyLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	lim := newNotifyLimiter(now)
	for i := 0; i < 5; i++ {
		if !lim.allow(now) {
			t.Fatalf("burst item %d unexpectedly rejected", i)
		}
	}
	if lim.allow(now) {
		t.Fatal("6th burst item should be rate limited")
	}
	if lim.allow(now.Add(1 * time.Second)) {
		t.Fatal("refill after 1s should still be < 1 token")
	}
	if !lim.allow(now.Add(2 * time.Second)) {
		t.Fatal("expected 1 token after 2s")
	}
}

func TestReadBoundedLine(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("short\n" + strings.Repeat("a", 200) + "\nok\n"))
	line, over, err := readBoundedLine(r, 64)
	if err != nil || over || string(line) != "short" {
		t.Fatalf("line1 = (%q, %v, %v)", line, over, err)
	}
	line, over, err = readBoundedLine(r, 64)
	if err != nil || !over || len(line) != 0 {
		t.Fatalf("line2 = (%q, %v, %v), want over=true", line, over, err)
	}
	line, over, err = readBoundedLine(r, 64)
	if err != nil || over || string(line) != "ok" {
		t.Fatalf("line3 = (%q, %v, %v)", line, over, err)
	}
}
