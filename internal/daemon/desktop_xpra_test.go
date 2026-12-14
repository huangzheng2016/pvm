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
