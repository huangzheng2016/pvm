package daemon

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestParseAppIcons(t *testing.T) {
	png := "\x89PNG\r\n\x1a\nrest"
	b := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	out := strings.Join([]string{
		"firefox image/png " + b(png),
		"thunar image/svg+xml " + b(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`),
		"fake image/png " + b("<svg/>"),                             // not a PNG
		"page text/html " + b("<svg/>"),                             // not an image type
		"other image/png " + b(png),                                 // not asked about
		"big image/png " + b(png+strings.Repeat("x", appIconLimit)), // too big
		"broken image/png ###",
		"noise",
	}, "\n")
	icons := parseAppIcons(out, []string{"firefox", "thunar", "fake", "page", "big", "broken"})
	if len(icons) != 2 || icons["firefox"] == nil || icons["thunar"] == nil {
		t.Fatalf("icons = %v", icons)
	}
	if icons["firefox"].Type != "image/png" || string(icons["firefox"].Data) != png {
		t.Errorf("firefox = %+v", icons["firefox"])
	}
}

func TestAppIconsPersist(t *testing.T) {
	s := newAuditTestServer(t, &vm.Spec{Name: "dev1", User: "u"})
	icons := appIcons{"firefox": {Type: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}, "gone": nil}
	if err := s.saveAppIcons("dev1", icons); err != nil {
		t.Fatal(err)
	}
	got, err := s.loadAppIcons("dev1")
	if err != nil || len(got) != 2 || got["gone"] != nil || !sameIcon(got["firefox"], icons["firefox"]) {
		t.Fatalf("loaded %v, %v", got, err)
	}
}

func TestAppIconsRoute(t *testing.T) {
	s := newAuditTestServer(t, &vm.Spec{Name: "dev1", User: "u"})
	serve := func(method, path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handler().ServeHTTP(rr, httptest.NewRequest(method, path, nil))
		return rr
	}
	for _, q := range []string{"", "?program=a%20b", "?program=/bin/sh", "?program=" + strings.Repeat("a", 65)} {
		rr := serve("GET", "/v1/vms/dev1/apps/icons"+q)
		if rr.Code != 400 {
			t.Errorf("%q: code %d, want 400", q, rr.Code)
		}
	}
	if err := s.saveAppIcons("dev1", appIcons{"firefox": {Type: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}, "thunar": nil}); err != nil {
		t.Fatal(err)
	}
	// a stopped VM answers from what was seen
	rr := serve("GET", "/v1/vms/dev1/apps/icons?program=firefox&program=thunar&program=gedit")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"firefox"`) || strings.Contains(rr.Body.String(), "thunar") || strings.Contains(rr.Body.String(), "gedit") {
		t.Errorf("code %d body %s", rr.Code, rr.Body)
	}
}
