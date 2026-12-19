package daemon

import (
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/image"
)

// The desktop server runs Xfce on its own display, and the image's ibus
// autostart is rewritten only while it is the one the image put there.
func TestDesktopXpraScript(t *testing.T) {
	s := desktopXpraScript("1600x900", "send", false)
	for _, want := range []string{
		"start-desktop " + desktopXpraDisplay + " ",
		"--start-child=startxfce4",
		"--exit-with-children=yes",
		"--resize-display=1600x900",
		`printf %s 'send' > "$d/audio-silence"`,
		"--unit=" + desktopXpraUnit + " ",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	if !strings.Contains(s, shellQuote(strings.TrimSuffix(image.IbusAutostartV1, "\n"))) || !strings.Contains(s, shellQuote(image.IbusAutostart)) {
		t.Error("script does not replace the image's ibus autostart")
	}
	if desktopXpraDisplay == appDisplay {
		t.Error("the desktop shares the app server's display")
	}
}

func TestDesktopWorkspaceFilesScript(t *testing.T) {
	s := desktopWorkspaceFilesScript("/workspace/web/src", "/workspace/web")
	for _, want := range []string{
		`DISPLAY=` + desktopXpraDisplay,
		`-- thunar "$dir"`,
		`'/workspace/web/src'`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("workspace files script lacks %q:\n%s", want, s)
		}
	}
}

func TestAppLaunchScriptThunarOpensWorkspaceDir(t *testing.T) {
	s := appLaunchScript(&appRecord{ID: "thunar", Kind: "cmd", Argv: []string{"thunar"}}, "/workspace/web/sub", "/workspace/web", 2, "off", false, false)
	if !strings.Contains(s, `"$@" "$dir"`) {
		t.Errorf("expected thunar launch script with workspace cwd to pass \"$dir\":\n%s", s)
	}
	s2 := appLaunchScript(&appRecord{ID: "thunar", Kind: "cmd", Argv: []string{"thunar", "/tmp"}}, "/workspace/web/sub", "/workspace/web", 2, "off", false, false)
	if strings.Contains(s2, `"$@" "$dir"`) {
		t.Errorf("expected thunar launch script with explicit path not to append \"$dir\":\n%s", s2)
	}
}
