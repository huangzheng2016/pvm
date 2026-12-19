package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/mihomo"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/proxyimport"
	"github.com/huangzheng2016/pvm/internal/vm"
)

var downloadSubscription = proxyimport.Download

func mihomoSourcePath(home, name string) string {
	return filepath.Join(home, "exits", "sources", name+".yaml")
}

// mihomoLinkPath holds an exit's subscription link, which carries the
// provider's token: like a key, it is written 0600 and never printed.
func mihomoLinkPath(home, name string) string {
	return filepath.Join(home, "exits", "sources", name+".url")
}

func mihomoPortForName(home, name string) int {
	used := map[int]bool{}
	if entries, err := exit.ListEntries(filepath.Join(home, "exits")); err == nil {
		for _, e := range entries {
			if e.Mihomo != nil && e.Name != name {
				used[e.Mihomo.Port] = true
			}
		}
	}
	base := 17890 + int(crc32.ChecksumIEEE([]byte(name))%1000)
	for i := 0; i < 1000; i++ {
		p := 17890 + (base-17890+i)%1000
		if !used[p] {
			return p
		}
	}
	return 17890
}

// httpErr carries the status a handler answers with.
type httpErr struct {
	code int
	err  error
}

func (e *httpErr) Error() string { return e.err.Error() }

func errCode(code int, format string, a ...any) error {
	return &httpErr{code, fmt.Errorf(format, a...)}
}

func writeCodeErr(w http.ResponseWriter, err error) {
	var he *httpErr
	if errors.As(err, &he) {
		writeErr(w, he.code, he.err)
		return
	}
	writeErr(w, 500, err)
}

func (s *Server) exitsDir() string { return filepath.Join(s.P.Home, "exits") }

func (s *Server) loadMihomoSource(name string) (*proxyimport.Source, error) {
	raw, err := os.ReadFile(mihomoSourcePath(s.P.Home, name))
	if err != nil {
		return nil, errCode(404, "the nodes of exit %s are missing; import it again", name)
	}
	var src proxyimport.Source
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil, fmt.Errorf("read the nodes of exit %s: %w", name, err)
	}
	return &src, nil
}

func (s *Server) saveMihomoSource(name string, src *proxyimport.Source) error {
	b, err := json.MarshalIndent(src, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(mihomoSourcePath(s.P.Home, name)), 0o700); err != nil {
		return err
	}
	return fsutil.AtomicWrite(mihomoSourcePath(s.P.Home, name), b, 0o600)
}

// loadMihomoExit loads a Mihomo exit, refusing other kinds.
func (s *Server) loadMihomoExit(name string) (*exit.Entry, error) {
	e, err := exit.LoadEntry(s.exitsDir(), name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errCode(404, "exit %q not found", name)
	}
	if err != nil {
		return nil, err
	}
	if !e.IsMihomo() || e.Mihomo == nil {
		return nil, errCode(400, "exit %s is not a Mihomo exit", name)
	}
	return e, nil
}

// changeMihomo reloads the exit and changes its Mihomo part only, so that
// what the CLI set meanwhile, as its timezone, stays.
func (s *Server) changeMihomo(name string, change func(m *exit.MihomoSpec)) error {
	e, err := s.loadMihomoExit(name)
	if err != nil {
		return err
	}
	change(e.Mihomo)
	return exit.SaveEntry(s.exitsDir(), e)
}

// chainArg is the chain BuildMihomoConfig takes: none for a single node.
func chainArg(hops []string) []string {
	if len(hops) < 2 {
		return nil
	}
	return hops
}

// keepFile snapshots a file so that a failed change can put it back.
func keepFile(path string) func() {
	old, err := os.ReadFile(path)
	if err != nil {
		return func() { os.Remove(path) }
	}
	return func() { _ = fsutil.AtomicWrite(path, old, 0o600) }
}

func (s *Server) handleExitImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Content string `json:"content_b64"`
		// Subscription is a link to download the nodes from, in place
		// of Content.
		Subscription string `json:"subscription"`
		// File names the config file of Content, for display.
		File        string   `json:"file"`
		Select      string   `json:"select"`
		Chain       []string `json:"chain"`
		UpdateEvery string   `json:"update_every"`
		// List only reads the nodes; nothing is saved.
		List bool `json:"list"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !exit.ValidName(req.Name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name %q", req.Name))
		return
	}
	if !req.List {
		if err := s.checkTargetNamespace("exit", req.Name); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	if (req.Content == "") == (req.Subscription == "") {
		writeErr(w, 400, errors.New("give a config file or a subscription link"))
		return
	}
	if strings.ContainsFunc(req.File, unicode.IsControl) {
		writeErr(w, 400, errors.New("invalid file name"))
		return
	}
	var raw []byte
	var host string
	var err error
	if req.Subscription != "" {
		// subscription downloads enforce public-IP dialing in proxyimport;
		// tests substitute downloadSubscription for a loopback fixture.
		if host, err = proxyimport.CheckLink(req.Subscription); err != nil {
			writeErr(w, 400, err)
			return
		}
		if raw, err = downloadSubscription(r.Context(), req.Subscription); err != nil {
			writeErr(w, 502, err)
			return
		}
	} else if raw, err = base64.StdEncoding.DecodeString(req.Content); err != nil {
		writeErr(w, 400, fmt.Errorf("invalid content_b64: %w", err))
		return
	}
	src, err := proxyimport.Parse(req.Name, raw)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.List {
		writeJSON(w, 200, map[string]any{"name": req.Name, "host": host, "nodes": src.Names(), "skipped": src.Skipped})
		return
	}
	every := req.UpdateEvery
	if host == "" && every != "" {
		writeErr(w, 400, errors.New("--update-every needs a subscription link"))
		return
	}
	if host != "" && every == "" {
		every = exit.DefaultUpdateInterval
	}
	if _, ok := exit.UpdateIntervals[every]; host != "" && !ok {
		writeErr(w, 400, fmt.Errorf("invalid --update-every %q (want off, 6h, 12h, 24h or 7d)", every))
		return
	}
	selected := req.Select
	if len(req.Chain) > 0 {
		selected = req.Chain[len(req.Chain)-1]
	}
	if selected == "" {
		selected = src.Names()[0]
	}

	s.mihomoMu.Lock()
	defer s.mihomoMu.Unlock()
	port := mihomoPortForName(s.P.Home, req.Name)
	old, err := exit.LoadEntry(s.exitsDir(), req.Name)
	if err == nil && old.Mihomo != nil {
		port = old.Mihomo.Port
	}
	if err == nil && !old.IsMihomo() {
		writeErr(w, 409, fmt.Errorf("exit %s exists and is not a Mihomo exit; remove it first", req.Name))
		return
	}
	rendered, err := proxyimport.BuildMihomoConfig(src, selected, req.Chain, port)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// a failed import leaves an exit that was there as it was
	restore := []func(){
		keepFile(filepath.Join(s.exitsDir(), req.Name+".json")),
		keepFile(mihomoSourcePath(s.P.Home, req.Name)),
		keepFile(mihomoLinkPath(s.P.Home, req.Name)),
	}
	rollback := func() {
		for _, f := range restore {
			f()
		}
	}
	spec := &exit.MihomoSpec{Selected: selected, Chain: req.Chain, Port: port, File: req.File}
	if host != "" {
		spec.Subscription = &exit.MihomoSubscription{Host: host, Every: every, UpdatedAt: time.Now().UTC()}
	}
	entry := &exit.Entry{Name: req.Name, Provider: "mihomo", Transport: "tcp", Mihomo: spec, CreatedAt: time.Now()}
	if old != nil {
		// a new import replaces the nodes, not the region of the exit
		entry.CreatedAt, entry.TZ, entry.AutoTZ, entry.Locale, entry.Policy = old.CreatedAt, old.TZ, old.AutoTZ, old.Locale, old.Policy
	}
	err = s.saveMihomoSource(req.Name, src)
	if err == nil && host != "" {
		err = fsutil.AtomicWrite(mihomoLinkPath(s.P.Home, req.Name), []byte(req.Subscription+"\n"), 0o600)
	} else if err == nil {
		if err = os.Remove(mihomoLinkPath(s.P.Home, req.Name)); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	if err == nil {
		err = exit.SaveEntry(s.exitsDir(), entry)
	}
	if err != nil {
		rollback()
		writeErr(w, 500, err)
		return
	}
	if err := s.deployMihomo(req.Name, rendered, true); err != nil {
		rollback()
		what := "rolled back local registration"
		if old != nil {
			what = "kept the exit as it was"
		}
		writeErr(w, 502, fmt.Errorf("deploy mihomo exit (%s): %w", what, err))
		return
	}
	writeJSON(w, 201, map[string]any{
		"name": req.Name, "provider": "mihomo", "selected": selected, "chain": req.Chain,
		"nodes": len(src.Proxies), "skipped": src.Skipped, "host": host, "every": every,
	})
}

// mihomoGateway is the running gateway VM that runs the Mihomo cores.
func (s *Server) mihomoGateway() (*vm.Spec, int, error) {
	cl := s.Clusters.Get(1)
	if cl == nil {
		return nil, 0, errors.New("no cluster gateway yet; create a VM first")
	}
	gw, err := s.getSpec(cl.Gateway)
	if err != nil {
		return nil, 0, err
	}
	if st, err := s.instance(gw).Running(); err != nil || st == nil {
		return nil, 0, errors.New("the cluster gateway is not running; start a VM first")
	}
	return gw, cl.ID, nil
}

// deployMihomo installs the Mihomo core of exit name on the gateway or
// replaces its config. A replaced config comes back when the new one does
// not start; a new core that does not start is removed again. announce
// tells the gateway agent about a new exit.
func (s *Server) deployMihomo(name string, rendered []byte, announce bool) error {
	if s.mihomoDeploy != nil {
		return s.mihomoDeploy(name, rendered)
	}
	gw, clusterID, err := s.mihomoGateway()
	if err != nil {
		return err
	}
	binPath, err := mihomo.EnsureBinary(s.P.Runtime, native.Arch, nil)
	if err != nil {
		return err
	}
	tmpBin := "/tmp/pvm-mihomo.new"
	if err := s.scpTo(gw, binPath, tmpBin); err != nil {
		return fmt.Errorf("upload mihomo binary: %w", err)
	}
	cfgRemote := fmt.Sprintf("/tmp/pvm-mihomo-%s.yaml", name)
	cfgTmp, err := os.CreateTemp("", "pvm-mihomo-cfg-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(cfgTmp.Name())
	if _, err := cfgTmp.Write(rendered); err != nil {
		cfgTmp.Close()
		return err
	}
	cfgTmp.Close()
	if err := s.scpTo(gw, cfgTmp.Name(), cfgRemote); err != nil {
		return fmt.Errorf("upload mihomo config: %w", err)
	}
	// a config the core refuses never stops the running one
	testCmd := fmt.Sprintf(`chmod 0755 %[1]s && d=$(mktemp -d) || exit 1; %[1]s -t -d "$d/home" -f %[2]s > "$d/out" 2>&1; r=$?; `+
		`if [ $r != 0 ]; then grep -i -m1 'fatal\|error' "$d/out"; rm -f %[1]s %[2]s; fi; rm -rf -- "$d"; exit $r`,
		shellQuote(tmpBin), shellQuote(cfgRemote))
	if out, err := s.sshRun(gw, testCmd); err != nil {
		why := strings.TrimSpace(out)
		if why == "" {
			why = err.Error()
		}
		return fmt.Errorf("Mihomo refused the new config: %s", why)
	}

	unit := fmt.Sprintf(`[Unit]
Description=pvm Mihomo proxy core (%s)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
DynamicUser=yes
StateDirectory=pvm-mihomo-%s
# The config holds node credentials and stays root-only; systemd hands
# the dynamic user a private copy under %%d.
LoadCredential=config:/etc/pvm/mihomo/%s.yaml
ExecStart=/usr/local/bin/pvm-mihomo -d /var/lib/pvm-mihomo-%s -f %%d/config
Restart=always
RestartSec=3
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadOnlyPaths=/etc/pvm/mihomo

[Install]
WantedBy=multi-user.target
`, name, name, name, name)
	unitB64 := base64.StdEncoding.EncodeToString([]byte(unit))
	conf := "/etc/pvm/mihomo/" + name + ".yaml"
	// the core reads its config when it starts, so a running one restarts
	installCmd := fmt.Sprintf(
		"sudo install -m 0755 %s /usr/local/bin/pvm-mihomo && rm -f %s && "+
			"sudo install -d -m 0700 -o root -g root /etc/pvm/mihomo && "+
			"{ ! sudo test -f %s || sudo cp -p %s %s.prev; } && "+
			"sudo install -m 0600 -o root -g root %s %s && rm -f %s && "+
			"echo %s | base64 -d | sudo tee /etc/systemd/system/pvm-mihomo-%s.service >/dev/null && "+
			"sudo systemctl daemon-reload && sudo systemctl enable pvm-mihomo-%s.service && "+
			"sudo systemctl restart pvm-mihomo-%s.service && "+
			"sleep 1 && sudo systemctl is-active --quiet pvm-mihomo-%s.service && sudo rm -f %s.prev",
		shellQuote(tmpBin), shellQuote(tmpBin),
		conf, conf, conf,
		shellQuote(cfgRemote), conf, shellQuote(cfgRemote),
		unitB64, name, name, name, name, conf)
	out, err := s.sshRun(gw, installCmd)
	if err != nil {
		why := strings.TrimSpace(out)
		if why == "" {
			// the core ran and stopped: its own last error says why
			jout, _ := s.sshRun(gw, fmt.Sprintf("sudo journalctl -u pvm-mihomo-%s.service -n 30 -o cat --no-pager | tac | grep -i -m1 'fatal\\|error'", name))
			why = "Mihomo did not start with the new config"
			if line := strings.TrimSpace(jout); line != "" {
				why += ": " + line
			}
		}
		// a new unit left behind would restart-loop on the gateway
		restore := fmt.Sprintf("if sudo test -f %s.prev; then sudo mv %s.prev %s && sudo systemctl restart pvm-mihomo-%s.service; else %s; fi", conf, conf, conf, name, mihomoUninstallCmd(name))
		if cout, cerr := s.sshRun(gw, restore); cerr != nil {
			return fmt.Errorf("install mihomo service: %v: %s; putting back the gateway's previous state also failed: %v %s", err, why, cerr, strings.TrimSpace(cout))
		}
		return errors.New(why)
	}
	if announce {
		return s.pushGatewayConfig(clusterID)
	}
	return nil
}

func mihomoUninstallCmd(name string) string {
	return fmt.Sprintf("sudo systemctl disable --now pvm-mihomo-%s.service; sudo rm -f /etc/systemd/system/pvm-mihomo-%s.service /etc/pvm/mihomo/%s.yaml /etc/pvm/mihomo/%s.yaml.prev && sudo systemctl daemon-reload", name, name, name, name)
}

// mihomoView is what `pvm exit nodes` shows: never the link.
type mihomoView struct {
	Name         string                   `json:"name"`
	Nodes        []string                 `json:"nodes"`
	Skipped      []proxyimport.Skip       `json:"skipped"`
	Selected     string                   `json:"selected"`
	Chain        []string                 `json:"chain"`
	File         string                   `json:"file,omitempty"`
	Subscription *exit.MihomoSubscription `json:"subscription,omitempty"`
	// NextUpdate is when the daemon next downloads the subscription;
	// absent when it is updated only by hand.
	NextUpdate *time.Time `json:"next_update,omitempty"`
	// Health is the last test of the nodes, absent before the first.
	Health *nodeTestView `json:"health,omitempty"`
}

func (s *Server) handleMihomoNodes(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !exit.ValidName(name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name"))
		return
	}
	e, err := s.loadMihomoExit(name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	src, err := s.loadMihomoSource(name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	v := mihomoView{
		Name: name, Nodes: src.Names(), Skipped: src.Skipped,
		Selected: e.Mihomo.Selected, Chain: e.Mihomo.Hops(), File: e.Mihomo.File, Subscription: e.Mihomo.Subscription,
	}
	if sub := e.Mihomo.Subscription; sub != nil {
		if next := sub.NextUpdate(); !next.IsZero() {
			v.NextUpdate = &next
		}
	}
	if rep := s.loadNodeReport(name); rep != nil {
		hv := healthView(name, e.Mihomo.Hops(), src.Names(), rep)
		v.Health = &hv
	}
	writeJSON(w, 200, v)
}

// subscriptionResult is what an update did.
type subscriptionResult struct {
	Name    string   `json:"name"`
	Host    string   `json:"host"`
	Nodes   int      `json:"nodes"`
	Changed bool     `json:"changed"`
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
}

func (s *Server) handleMihomoUpdate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !exit.ValidName(name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name"))
		return
	}
	s.mihomoMu.Lock()
	defer s.mihomoMu.Unlock()
	res, err := s.updateSubscription(r.Context(), name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// updateSubscription downloads the subscription of exit name again and
// applies it, and records the outcome in the exit. The caller holds
// mihomoMu.
func (s *Server) updateSubscription(ctx context.Context, name string) (subscriptionResult, error) {
	e, err := s.loadMihomoExit(name)
	if err != nil {
		return subscriptionResult{}, err
	}
	if e.Mihomo.Subscription == nil {
		return subscriptionResult{}, errCode(400, "exit %s does not come from a subscription; import its file again instead", name)
	}
	res, err := s.refreshSubscription(ctx, e)
	if serr := s.changeMihomo(name, func(m *exit.MihomoSpec) {
		if m.Subscription == nil {
			return
		}
		m.Subscription.UpdatedAt = time.Now().UTC()
		if err != nil {
			m.Subscription.Error = err.Error()
			return
		}
		m.Subscription.Error = ""
		m.Subscription.Added, m.Subscription.Removed, m.Subscription.Kept = res.Added, res.Removed, res.Kept
	}); serr != nil {
		return res, errors.Join(err, serr)
	}
	return res, err
}

func (s *Server) refreshSubscription(ctx context.Context, e *exit.Entry) (subscriptionResult, error) {
	sub := e.Mihomo.Subscription
	res := subscriptionResult{Name: e.Name, Host: sub.Host}
	link, err := os.ReadFile(mihomoLinkPath(s.P.Home, e.Name))
	if err != nil {
		return res, errCode(409, "the subscription link of exit %s is missing; import it again: pvm exit import %s --subscription -", e.Name, e.Name)
	}
	raw, err := downloadSubscription(ctx, strings.TrimSpace(string(link)))
	if err != nil {
		return res, errCode(502, "%v", err)
	}
	fresh, err := proxyimport.Parse(e.Name, raw)
	if err != nil {
		return res, errCode(502, "the subscription from %s: %v", sub.Host, err)
	}
	old, err := s.loadMihomoSource(e.Name)
	if err != nil {
		return res, err
	}
	merged, added, removed, kept := proxyimport.Refresh(old, sub.Kept, fresh, e.Mihomo.Hops())
	res.Nodes, res.Added, res.Removed, res.Kept = len(fresh.Proxies), added, removed, kept
	was, _ := json.Marshal(old.Proxies)
	now, _ := json.Marshal(merged.Proxies)
	if string(was) == string(now) {
		return res, nil
	}
	res.Changed = true
	rendered, err := proxyimport.BuildMihomoConfig(merged, e.Mihomo.Selected, chainArg(e.Mihomo.Hops()), e.Mihomo.Port)
	if err != nil {
		return res, err
	}
	if err := s.deployMihomo(e.Name, rendered, false); err != nil {
		return res, errCode(502, "apply the update on the gateway: %v; the exit keeps its previous nodes", err)
	}
	return res, s.saveMihomoSource(e.Name, merged)
}

// handleMihomoSet changes the chain of a Mihomo exit, or how often its
// subscription is updated.
func (s *Server) handleMihomoSet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !exit.ValidName(name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name"))
		return
	}
	var req struct {
		Chain       []string `json:"chain"`
		UpdateEvery string   `json:"update_every"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(req.Chain) == 0 && req.UpdateEvery == "" {
		writeErr(w, 400, errors.New("nothing to change: give a chain or an update interval"))
		return
	}
	s.mihomoMu.Lock()
	defer s.mihomoMu.Unlock()
	if err := s.setMihomo(name, req.Chain, req.UpdateEvery); err != nil {
		writeCodeErr(w, err)
		return
	}
	e, err := s.loadMihomoExit(name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"name": name, "selected": e.Mihomo.Selected, "chain": e.Mihomo.Hops(), "subscription": e.Mihomo.Subscription})
}

func (s *Server) setMihomo(name string, hops []string, every string) error {
	e, err := s.loadMihomoExit(name)
	if err != nil {
		return err
	}
	sub := e.Mihomo.Subscription
	if every != "" {
		if sub == nil {
			return errCode(400, "exit %s does not come from a subscription, so it has no updates", name)
		}
		if _, ok := exit.UpdateIntervals[every]; !ok {
			return errCode(400, "invalid --update-every %q (want off, 6h, 12h, 24h or 7d)", every)
		}
	}
	for i, n := range hops {
		if strings.TrimSpace(n) == "" || slices.Contains(hops[:i], n) {
			return errCode(400, "the chain names each node once: %q", strings.Join(hops, ","))
		}
	}
	var kept []string
	if len(hops) > 0 && !slices.Equal(hops, e.Mihomo.Hops()) {
		src, err := s.loadMihomoSource(name)
		if err != nil {
			return err
		}
		// a kept node the chain leaves is gone: the subscription has
		// dropped it
		var gone []string
		if sub != nil {
			for _, n := range sub.Kept {
				if slices.Contains(hops, n) {
					kept = append(kept, n)
				} else {
					gone = append(gone, n)
				}
			}
		}
		src.Drop(gone)
		rendered, err := proxyimport.BuildMihomoConfig(src, hops[len(hops)-1], chainArg(hops), e.Mihomo.Port)
		if err != nil {
			return errCode(400, "%v; see the nodes with pvm exit nodes %s", err, name)
		}
		if err := s.deployMihomo(name, rendered, false); err != nil {
			return errCode(502, "apply the chain on the gateway: %v; the exit keeps its previous chain", err)
		}
		if len(gone) > 0 {
			if err := s.saveMihomoSource(name, src); err != nil {
				return err
			}
		}
	} else if sub != nil {
		kept = sub.Kept
	}
	return s.changeMihomo(name, func(m *exit.MihomoSpec) {
		if len(hops) > 0 {
			m.Selected, m.Chain = hops[len(hops)-1], chainArg(hops)
		}
		if m.Subscription != nil {
			m.Subscription.Kept = kept
			if every != "" {
				m.Subscription.Every = every
			}
		}
	})
}

func (s *Server) handleMihomoRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !exit.ValidName(name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name"))
		return
	}
	s.mihomoMu.Lock()
	defer s.mihomoMu.Unlock()
	if cl := s.Clusters.Get(1); cl != nil {
		if gw, err := s.getSpec(cl.Gateway); err == nil {
			_, _ = s.sshRun(gw, mihomoUninstallCmd(name))
		}
	}
	_ = os.Remove(mihomoSourcePath(s.P.Home, name))
	_ = os.Remove(mihomoLinkPath(s.P.Home, name))
	_ = os.Remove(mihomoHealthPath(s.P.Home, name))
	writeJSON(w, 200, map[string]any{"removed": name})
}

// runMihomoUpdates downloads the subscriptions of Mihomo exits again as
// often as each asks, and checks their nodes every nodeCheckEvery, while
// the gateway that runs them is up.
func (s *Server) runMihomoUpdates(ctx context.Context) {
	wait := 2 * time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 10 * time.Minute
		s.updateDueSubscriptions(ctx, time.Now())
		s.checkDueNodes(ctx, time.Now())
	}
}

func (s *Server) updateDueSubscriptions(ctx context.Context, now time.Time) {
	entries, err := exit.ListEntries(s.exitsDir())
	if err != nil {
		log.Printf("subscription updates: %v", err)
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if !e.IsMihomo() || e.Mihomo == nil || e.Mihomo.Subscription == nil || !e.Mihomo.Subscription.UpdateDue(now) {
			continue
		}
		// nothing uses the exits while the gateway is down
		if s.mihomoDeploy == nil {
			if _, _, err := s.mihomoGateway(); err != nil {
				return
			}
		}
		s.mihomoMu.Lock()
		res, err := s.updateSubscription(ctx, e.Name)
		s.mihomoMu.Unlock()
		if err != nil {
			log.Printf("exit %s: subscription update failed: %v", e.Name, err)
			continue
		}
		kept := ""
		if len(res.Kept) > 0 {
			kept = fmt.Sprintf("; the chain keeps %q, gone from the subscription", res.Kept)
		}
		log.Printf("exit %s: subscription updated from %s: %d nodes, %d added, %d removed%s", e.Name, res.Host, res.Nodes, len(res.Added), len(res.Removed), kept)
	}
}
