package cli

import "testing"

func TestCheckDesktopFlags(t *testing.T) {
	for _, c := range []struct {
		name                               string
		legacy, modern, public, open, stop bool
		ok                                 bool
	}{
		{name: "default", ok: true},
		{name: "legacy", legacy: true, public: true, open: true, ok: true},
		{name: "modern", modern: true, ok: true},
		{name: "stop", stop: true, ok: true},
		{name: "both kinds", legacy: true, modern: true},
		{name: "stop modern", modern: true, stop: true},
		{name: "stop legacy", legacy: true, stop: true},
		{name: "default public", public: true},
		{name: "default open", open: true},
		{name: "modern public", modern: true, public: true},
		{name: "modern open", modern: true, open: true},
	} {
		err := checkDesktopFlags(c.legacy, c.modern, c.public, c.open, c.stop)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
