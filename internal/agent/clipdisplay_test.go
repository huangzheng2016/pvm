package agent

import "testing"

func TestClipDisplay(t *testing.T) {
	for in, want := range map[string][2]string{
		"1000:text":         {"1000:text", appDisplay},
		"1000:text:desktop": {"1000:text", desktopDisplay},
		"1000:files":        {"1000:files", appDisplay},
	} {
		rest, display := clipDisplay(in)
		if rest != want[0] || display != want[1] {
			t.Errorf("%s: %q on %s, want %q on %s", in, rest, display, want[0], want[1])
		}
	}
}
