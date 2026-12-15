package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const testSub = `proxies:
  - {name: HK 01, type: ss, server: 203.0.113.10, port: 8388, cipher: aes-256-gcm, password: YOUR_TOKEN}
  - {name: JP 01, type: ss, server: 203.0.113.20, port: 8388, cipher: aes-256-gcm, password: YOUR_TOKEN}
  - {name: US 01, type: ss, server: 203.0.113.30, port: 8388, cipher: aes-256-gcm, password: YOUR_TOKEN}
`

// mihomoFixture is a daemon whose gateway records the configs it gets,
// and a subscription server whose answer the test sets.
type mihomoFixture struct {
	t        *testing.T
	s        *Server
	link     string
	mu       sync.Mutex
	body     string
	status   int
	deployed []string
	fail     error
}

func newMihomoFixture(t *testing.T) *mihomoFixture {
	t.Setenv("PVM_HOME", t.TempDir())
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	st, err := cluster.LoadStore(filepath.Join(p.Home, "clusters"))
	if err != nil {
		t.Fatal(err)
	}
	f := &mihomoFixture{t: t, body: testSub, status: 200}
	f.s = &Server{P: p, Clusters: st, mihomoDeploy: func(name string, cfg []byte) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail != nil {
			return f.fail
		}
		f.deployed = append(f.deployed, string(cfg))
		return nil
	}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.WriteHeader(f.status)
		w.Write([]byte(f.body))
	}))
	t.Cleanup(srv.Close)
	old := downloadSubscription
	hc := srv.Client()
	downloadSubscription = func(ctx context.Context, link string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
		if err != nil {
			return nil, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("status %s", resp.Status)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	}
	t.Cleanup(func() { downloadSubscription = old })
	f.link = srv.URL + "/api/v1/client/subscribe?token=YOUR_TOKEN"
	return f
}

func (f *mihomoFixture) call(method, path string, body any) (int, map[string]any) {
	f.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	rec := httptest.NewRecorder()
	f.s.handler().ServeHTTP(rec, httptest.NewRequest(method, path, &buf))
	if strings.Contains(rec.Body.String(), "YOUR_TOKEN") {
		f.t.Errorf("%s %s answered with the token: %s", method, path, rec.Body.String())
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (f *mihomoFixture) entry(name string) *exit.Entry {
	f.t.Helper()
	e, err := exit.LoadEntry(filepath.Join(f.s.P.Home, "exits"), name)
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

func (f *mihomoFixture) nodes(name string) []string {
	f.t.Helper()
	src, err := f.s.loadMihomoSource(name)
	if err != nil {
		f.t.Fatal(err)
	}
	return src.Names()
}

func (f *mihomoFixture) set(body string, status int) {
	f.mu.Lock()
	f.body, f.status = body, status
	f.mu.Unlock()
}

func (f *mihomoFixture) lastDeploy() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deployed) == 0 {
		return ""
	}
	return f.deployed[len(f.deployed)-1]
}

func TestMihomoSubscription(t *testing.T) {
	f := newMihomoFixture(t)

	// --list reads the nodes and saves nothing
	code, out := f.call("POST", "/v1/exits/import", map[string]any{"name": "my-sub", "subscription": f.link, "list": true})
	if code != 200 || !reflect.DeepEqual(out["nodes"], []any{"HK 01", "JP 01", "US 01"}) || out["host"] != "127.0.0.1" {
		t.Fatalf("list = %d %v", code, out)
	}
	if _, err := os.Stat(filepath.Join(f.s.P.Home, "exits", "my-sub.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--list saved the exit: %v", err)
	}

	code, out = f.call("POST", "/v1/exits/import", map[string]any{"name": "my-sub", "subscription": f.link, "chain": []string{"HK 01", "JP 01"}})
	if code != 201 || out["every"] != "24h" {
		t.Fatalf("import = %d %v", code, out)
	}
	e := f.entry("my-sub")
	if sub := e.Mihomo.Subscription; sub == nil || sub.Host != "127.0.0.1" || sub.Every != "24h" || sub.UpdatedAt.IsZero() {
		t.Fatalf("subscription = %+v", e.Mihomo.Subscription)
	}
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), "YOUR_TOKEN") {
		t.Fatal("the exit entry holds the link")
	}
	linkPath := mihomoLinkPath(f.s.P.Home, "my-sub")
	if b, err := os.ReadFile(linkPath); err != nil || strings.TrimSpace(string(b)) != f.link {
		t.Fatalf("link file = %q, %v", b, err)
	}
	if !strings.Contains(f.lastDeploy(), "dialer-proxy: pvm-hop-0") {
		t.Fatalf("deployed:\n%s", f.lastDeploy())
	}

	// HK 01 leaves, TW 01 comes: the exit keeps HK 01 as it was
	f.set(strings.Replace(testSub, "name: HK 01", "name: TW 01", 1), 200)
	code, out = f.call("POST", "/v1/exits/my-sub/update", nil)
	if code != 200 || !reflect.DeepEqual(out["added"], []any{"TW 01"}) || !reflect.DeepEqual(out["removed"], []any{"HK 01"}) || !reflect.DeepEqual(out["kept"], []any{"HK 01"}) {
		t.Fatalf("update = %d %v", code, out)
	}
	if got := f.nodes("my-sub"); !reflect.DeepEqual(got, []string{"TW 01", "JP 01", "US 01", "HK 01"}) {
		t.Fatalf("nodes = %v", got)
	}
	if sub := f.entry("my-sub").Mihomo.Subscription; !reflect.DeepEqual(sub.Kept, []string{"HK 01"}) || sub.Error != "" {
		t.Fatalf("subscription = %+v", sub)
	}

	// the same answer again changes nothing on the gateway
	deploys := len(f.deployed)
	code, out = f.call("POST", "/v1/exits/my-sub/update", nil)
	if code != 200 || out["changed"] != false || len(f.deployed) != deploys {
		t.Fatalf("update again = %d %v, %d deploys", code, out, len(f.deployed)-deploys)
	}

	// a failed download is recorded, without the link
	f.set("", 503)
	code, out = f.call("POST", "/v1/exits/my-sub/update", nil)
	if code != 502 {
		t.Fatalf("failed update = %d %v", code, out)
	}
	if sub := f.entry("my-sub").Mihomo.Subscription; !strings.Contains(sub.Error, "503") || strings.Contains(sub.Error, "YOUR_TOKEN") {
		t.Fatalf("recorded error = %q", sub.Error)
	}

	// a gateway that refuses the update keeps the old nodes
	f.set(strings.Replace(testSub, "name: US 01", "name: SG 01", 1), 200)
	f.fail = errors.New("gateway down")
	if code, out = f.call("POST", "/v1/exits/my-sub/update", nil); code != 502 {
		t.Fatalf("update with the gateway failing = %d %v", code, out)
	}
	if got := f.nodes("my-sub"); !reflect.DeepEqual(got, []string{"TW 01", "JP 01", "US 01", "HK 01"}) {
		t.Fatalf("nodes after a failed apply = %v", got)
	}
	f.fail = nil

	// leaving the kept node drops it
	code, out = f.call("POST", "/v1/exits/my-sub/mihomo", map[string]any{"chain": []string{"JP 01"}})
	if code != 200 || !reflect.DeepEqual(out["chain"], []any{"JP 01"}) {
		t.Fatalf("set chain = %d %v", code, out)
	}
	e = f.entry("my-sub")
	if e.Mihomo.Selected != "JP 01" || e.Mihomo.Chain != nil || e.Mihomo.Subscription.Kept != nil {
		t.Fatalf("after set chain: %+v %+v", e.Mihomo, e.Mihomo.Subscription)
	}
	if got := f.nodes("my-sub"); !reflect.DeepEqual(got, []string{"TW 01", "JP 01", "US 01"}) {
		t.Fatalf("nodes after leaving HK 01 = %v", got)
	}
	if strings.Contains(f.lastDeploy(), "pvm-hop") {
		t.Fatalf("single node deployed with hops:\n%s", f.lastDeploy())
	}

	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"chain": []string{"XX 99"}}, 400},
		{map[string]any{"chain": []string{"JP 01", "JP 01"}}, 400},
		{map[string]any{"update_every": "1h"}, 400},
		{map[string]any{}, 400},
	} {
		if code, out := f.call("POST", "/v1/exits/my-sub/mihomo", c.body); code != c.code {
			t.Errorf("set %v = %d %v", c.body, code, out)
		}
	}
	if code, out = f.call("POST", "/v1/exits/my-sub/mihomo", map[string]any{"update_every": "off"}); code != 200 || f.entry("my-sub").Mihomo.Subscription.Every != "off" {
		t.Fatalf("set off = %d %v", code, out)
	}

	// the timezone the CLI set stays through the daemon's changes
	e = f.entry("my-sub")
	e.TZ = "Asia/Tokyo"
	if err := exit.SaveEntry(filepath.Join(f.s.P.Home, "exits"), e); err != nil {
		t.Fatal(err)
	}
	f.call("POST", "/v1/exits/my-sub/mihomo", map[string]any{"update_every": "6h"})
	if e := f.entry("my-sub"); e.TZ != "Asia/Tokyo" || e.Mihomo.Subscription.Every != "6h" {
		t.Fatalf("after set: tz %q every %q", e.TZ, e.Mihomo.Subscription.Every)
	}

	// a new import that the gateway refuses leaves the exit as it was
	f.fail = errors.New("gateway down")
	if code, out = f.call("POST", "/v1/exits/import", map[string]any{"name": "my-sub", "subscription": f.link, "select": "SG 01"}); code != 502 {
		t.Fatalf("failed re-import = %d %v", code, out)
	}
	if e := f.entry("my-sub"); e.Mihomo.Selected != "JP 01" || e.TZ != "Asia/Tokyo" {
		t.Fatalf("after a failed re-import: %+v tz %q", e.Mihomo, e.TZ)
	}
	f.fail = nil

	f.call("DELETE", "/v1/exits/my-sub/mihomo", nil)
	if _, err := os.Stat(linkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link is left after remove: %v", err)
	}
}

func TestMihomoFileImportHasNoUpdates(t *testing.T) {
	f := newMihomoFixture(t)
	content := map[string]any{"name": "my-file", "content_b64": "cHJveGllczoKICAtIHtuYW1lOiBIIDAxLCB0eXBlOiBzcywgc2VydmVyOiAyMDMuMC4xMTMuMTAsIHBvcnQ6IDgzODgsIGNpcGhlcjogYWVzLTI1Ni1nY20sIHBhc3N3b3JkOiB4fQo=", "file": "/home/me/sub.yaml"}
	if code, out := f.call("POST", "/v1/exits/import", content); code != 201 {
		t.Fatalf("import = %d %v", code, out)
	}
	if e := f.entry("my-file"); e.Mihomo.Subscription != nil || e.Mihomo.File != "/home/me/sub.yaml" {
		t.Fatalf("mihomo = %+v", e.Mihomo)
	}
	if code, _ := f.call("POST", "/v1/exits/my-file/update", nil); code != 400 {
		t.Errorf("update of a file import = %d", code)
	}
	if code, _ := f.call("POST", "/v1/exits/my-file/mihomo", map[string]any{"update_every": "24h"}); code != 400 {
		t.Errorf("update interval of a file import = %d", code)
	}
	content["update_every"] = "24h"
	if code, _ := f.call("POST", "/v1/exits/import", content); code != 400 {
		t.Errorf("file import with an interval = %d", code)
	}
}

func TestMihomoUpdatesWhenDue(t *testing.T) {
	f := newMihomoFixture(t)
	for _, name := range []string{"due", "fresh"} {
		if code, out := f.call("POST", "/v1/exits/import", map[string]any{"name": name, "subscription": f.link}); code != 201 {
			t.Fatalf("import %s = %d %v", name, code, out)
		}
	}
	e := f.entry("due")
	e.Mihomo.Subscription.UpdatedAt = time.Now().Add(-25 * time.Hour)
	if err := exit.SaveEntry(filepath.Join(f.s.P.Home, "exits"), e); err != nil {
		t.Fatal(err)
	}
	before := f.entry("fresh").Mihomo.Subscription.UpdatedAt
	f.set(strings.Replace(testSub, "name: US 01", "name: SG 01", 1), 200)
	f.s.updateDueSubscriptions(t.Context(), time.Now())
	if sub := f.entry("due").Mihomo.Subscription; time.Since(sub.UpdatedAt) > time.Minute || !reflect.DeepEqual(sub.Added, []string{"SG 01"}) {
		t.Errorf("due = %+v", sub)
	}
	if sub := f.entry("fresh").Mihomo.Subscription; !sub.UpdatedAt.Equal(before) {
		t.Errorf("fresh was updated: %+v", sub)
	}
}
