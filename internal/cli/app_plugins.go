package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
)

func resolvePublicKeyArg(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if fi, err := os.Stat(raw); err == nil && !fi.IsDir() {
		b, err := os.ReadFile(raw)
		if err != nil {
			return "", fmt.Errorf("read public key %s: %w", raw, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return raw, nil
}

func resolvePluginNamespace(ns string) (string, error) {
	switch strings.TrimSpace(ns) {
	case "", "package", apps.NamespacePackage:
		return apps.NamespacePackage, nil
	case "index", apps.NamespaceIndex:
		return apps.NamespaceIndex, nil
	default:
		return "", fmt.Errorf("invalid namespace %q (want package or index)", ns)
	}
}

func cmdAppSource(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	if len(args) == 0 {
		return fatalf("usage: pvm app source ls | add <name> <url> --key <key-or-file> | rm <name> | sync [<name>]")
	}
	switch args[0] {
	case "ls", "list":
		if len(args) > 1 {
			return fatalf("usage: pvm app source ls [--json]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var list []apps.Source
		if err := c.Get("/v1/apps/sources", &list); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(list))
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tBUILTIN\tAPPS\tSYNCED\tFINGERPRINT\tURL")
		for _, s := range list {
			bi := "no"
			if s.Builtin {
				bi = "yes"
			}
			synced := s.SyncedAt
			if synced == "" {
				synced = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", s.Name, bi, s.AppCount, synced, s.Fingerprint, s.URL)
		}
		tw.Flush()
		return 0

	case "add":
		fs := newFlagSet("app source add", "<name> <url> --key <key-or-file> [--json]")
		keyArg := fs.String("key", "", "OpenSSH public key string or path to .pub file")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() != 2 || strings.TrimSpace(*keyArg) == "" {
			return failErr(fmt.Errorf("usage: pvm app source add <name> <url> --key <key-or-file> [--json]"))
		}
		pubKey, err := resolvePublicKeyArg(*keyArg)
		if err != nil {
			return failErr(err)
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var out apps.Source
		if err := c.Post("/v1/apps/sources", map[string]string{
			"name":       fs.Arg(0),
			"url":        fs.Arg(1),
			"public_key": pubKey,
		}, &out); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(out))
		}
		fmt.Printf("added source %s (%s)\n", out.Name, out.Fingerprint)
		return 0

	case "rm", "remove":
		if len(args) != 2 {
			return failErr(fmt.Errorf("usage: pvm app source rm <name> [--json]"))
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var out map[string]any
		if err := c.Delete("/v1/apps/sources/"+url.PathEscape(args[1]), &out); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(out))
		}
		fmt.Printf("removed source %s\n", args[1])
		return 0

	case "sync":
		fs := newFlagSet("app source sync", "[<name>] [--via <exit|group|direct>] [--json]")
		via := fs.String("via", "", "route source sync through an exit, exit group, split-rule group, or direct")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() > 1 {
			return failErr(fmt.Errorf("usage: pvm app source sync [<name>] [--via <exit|group|direct>] [--json]"))
		}
		name := ""
		if fs.NArg() == 1 {
			name = fs.Arg(0)
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var out struct {
			Sources []apps.Source `json:"sources"`
		}
		if err := c.Post("/v1/apps/sources/sync", map[string]string{
			"name": name,
			"via":  strings.TrimSpace(*via),
		}, &out); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(out.Sources))
		}
		for _, s := range out.Sources {
			fmt.Printf("synced %s (%d apps)\n", s.Name, s.AppCount)
		}
		return 0

	default:
		return fatalf("unknown app source subcommand %q (want ls, add, rm, sync)", args[0])
	}
}

func cmdAppPlugin(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	if len(args) == 0 {
		return fatalf("usage: pvm app plugin ls | install | rm | keygen | pack | sign | verify")
	}
	switch args[0] {
	case "ls", "list":
		if len(args) > 1 {
			return fatalf("usage: pvm app plugin ls [--json]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var list []apps.PluginInfo
		if err := c.Get("/v1/apps/plugins", &list); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(list))
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tVERSION\tORIGIN\tINSTALLED\tWINDOW\tNAME")
		for _, pl := range list {
			inst := "no"
			if pl.Installed {
				inst = "yes"
			}
			win := "no"
			if pl.Window {
				win = "yes"
			}
			origin := pl.Origin
			if pl.Overridden != "" {
				origin += " (overrides " + pl.Overridden + ")"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", pl.ID, pl.Version, origin, inst, win, pl.Name)
		}
		tw.Flush()
		return 0

	case "install":
		fs := newFlagSet("app plugin install", "<id|file|url> [--key <key-or-file>] [--allow-unsigned] [--override] [--via <exit|group|direct>] [--json]")
		keyArg := fs.String("key", "", "OpenSSH public key string or path to .pub file")
		allowUnsigned := fs.Bool("allow-unsigned", false, "allow installing an unsigned local .pvmapp archive")
		override := fs.Bool("override", false, "replace a built-in app or plugin from another origin")
		via := fs.String("via", "", "route remote plugin download through an exit, exit group, split-rule group, or direct")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			return failErr(fmt.Errorf("usage: pvm app plugin install <id|file|url> [--key <key-or-file>] [--allow-unsigned] [--override] [--via <exit|group|direct>] [--json]"))
		}
		target := fs.Arg(0)
		if !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "http://") {
			if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
				if abs, err := filepath.Abs(target); err == nil {
					target = abs
				}
			}
		}
		pubKey, err := resolvePublicKeyArg(*keyArg)
		if err != nil {
			return failErr(err)
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var out apps.PluginInfo
		if err := c.Post("/v1/apps/plugins/install", map[string]any{
			"target":         target,
			"public_key":     pubKey,
			"allow_unsigned": *allowUnsigned,
			"override":       *override,
			"via":            strings.TrimSpace(*via),
		}, &out); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(out))
		}
		fmt.Printf("installed plugin %s %s (%s)\n", out.ID, out.Version, out.Origin)
		return 0

	case "rm", "remove":
		if len(args) != 2 {
			return failErr(fmt.Errorf("usage: pvm app plugin rm <id> [--json]"))
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		var out map[string]any
		if err := c.Delete("/v1/apps/plugins/"+url.PathEscape(args[1]), &out); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(out))
		}
		fmt.Printf("removed plugin %s\n", args[1])
		return 0

	case "keygen":
		fs := newFlagSet("app plugin keygen", "--out <path> [--comment <text>]")
		outPath := fs.String("out", "", "path for the generated ECDSA P-384 private key (.pub written alongside)")
		comment := fs.String("comment", "pvm-app-signing-key", "OpenSSH public key comment")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if strings.TrimSpace(*outPath) == "" || fs.NArg() != 0 {
			return failErr(fmt.Errorf("usage: pvm app plugin keygen --out <path> [--comment <text>]"))
		}
		priv, pub, fp, err := apps.GenerateSigningKey(*comment)
		if err != nil {
			return failErr(err)
		}
		if err := os.MkdirAll(filepath.Dir(*outPath), 0o700); err != nil {
			return failErr(err)
		}
		if err := fsutil.AtomicWrite(*outPath, priv, 0o600); err != nil {
			return failErr(err)
		}
		if err := fsutil.AtomicWrite(*outPath+".pub", pub, 0o644); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]string{
				"private_key": *outPath,
				"public_key":  *outPath + ".pub",
				"fingerprint": fp,
			}))
		}
		fmt.Printf("wrote %s and %s.pub\n%s\n%s\n", *outPath, *outPath, fp, strings.TrimSpace(string(pub)))
		return 0

	case "pack":
		fs := newFlagSet("app plugin pack", "<dir> [--out <file>]")
		outPath := fs.String("out", "", "output .pvmapp path (default: <id>_<version>.pvmapp)")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() != 1 {
			return failErr(fmt.Errorf("usage: pvm app plugin pack <dir> [--out <file>]"))
		}
		srcDir := fs.Arg(0)
		dst := *outPath
		if dst == "" {
			raw, err := os.ReadFile(filepath.Join(srcDir, "manifest.json"))
			if err != nil {
				return failErr(fmt.Errorf("read manifest.json: %w", err))
			}
			var man apps.Manifest
			if err := json.Unmarshal(raw, &man); err != nil {
				return failErr(fmt.Errorf("parse manifest.json: %w", err))
			}
			dst = fmt.Sprintf("%s_%s.pvmapp", man.ID, man.Version)
		}
		man, sum, err := apps.PackDir(srcDir, dst)
		if err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"file":    dst,
				"id":      man.ID,
				"version": man.Version,
				"sha256":  sum,
			}))
		}
		fmt.Printf("packed %s (%s %s)\nsha256: %s\n", dst, man.ID, man.Version, sum)
		return 0

	case "sign":
		fs := newFlagSet("app plugin sign", "<file> --key <privkey> [--namespace package|index]")
		keyFile := fs.String("key", "", "path to OpenSSH private key")
		nsArg := fs.String("namespace", "package", "SSHSIG namespace (package or index)")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() != 1 || strings.TrimSpace(*keyFile) == "" {
			return failErr(fmt.Errorf("usage: pvm app plugin sign <file> --key <privkey> [--namespace package|index]"))
		}
		ns, err := resolvePluginNamespace(*nsArg)
		if err != nil {
			return failErr(err)
		}
		priv, err := os.ReadFile(*keyFile)
		if err != nil {
			return failErr(err)
		}
		payload, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return failErr(err)
		}
		sig, err := apps.SignSSHSIG(priv, ns, payload)
		if err != nil {
			return failErr(err)
		}
		sigPath := fs.Arg(0) + ".sig"
		if err := fsutil.AtomicWrite(sigPath, sig, 0o644); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]string{"signature": sigPath, "namespace": ns}))
		}
		fmt.Printf("signed %s (%s)\n", sigPath, ns)
		return 0

	case "verify":
		fs := newFlagSet("app plugin verify", "<file> --key <pubkey-or-file> [--sig <file.sig>] [--namespace package|index]")
		keyArg := fs.String("key", "", "OpenSSH public key string or path to .pub file")
		sigArg := fs.String("sig", "", "path to .sig file (default: <file>.sig)")
		nsArg := fs.String("namespace", "package", "SSHSIG namespace (package or index)")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() != 1 || strings.TrimSpace(*keyArg) == "" {
			return failErr(fmt.Errorf("usage: pvm app plugin verify <file> --key <pubkey-or-file> [--sig <file.sig>] [--namespace package|index]"))
		}
		ns, err := resolvePluginNamespace(*nsArg)
		if err != nil {
			return failErr(err)
		}
		pubKey, err := resolvePublicKeyArg(*keyArg)
		if err != nil {
			return failErr(err)
		}
		sigPath := *sigArg
		if sigPath == "" {
			sigPath = fs.Arg(0) + ".sig"
		}
		payload, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return failErr(err)
		}
		sig, err := os.ReadFile(sigPath)
		if err != nil {
			return failErr(err)
		}
		if err := apps.VerifySSHSIG([]byte(pubKey), ns, payload, sig); err != nil {
			return failErr(err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"verified": true, "file": fs.Arg(0), "namespace": ns}))
		}
		fmt.Printf("verified %s (%s)\n", fs.Arg(0), ns)
		return 0

	default:
		return fatalf("unknown app plugin subcommand %q (want ls, install, rm, keygen, pack, sign, verify)", args[0])
	}
}

func cmdAppUpgrade(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("app upgrade", "[<vm>] [<id>... | --all] [-y|--yes] [--json]")
	all := fs.Bool("all", false, "upgrade all installed catalog/plugin apps in the vm")
	yes := fs.Bool("y", false, "start a stopped vm without asking")
	yesLong := fs.Bool("yes", false, "start a stopped vm without asking")
	if err := fs.Parse(flagsFirst(fs, args)); err != nil {
		return 2
	}
	if !*all && fs.NArg() == 0 {
		return failErr(fmt.Errorf("usage: pvm app upgrade [<vm>] [<id>... | --all] [-y|--yes] [--json]"))
	}
	if *all && fs.NArg() > 1 {
		return failErr(fmt.Errorf("usage: pvm app upgrade [<vm>] --all [-y|--yes] [--json]"))
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return failErr(err)
	}
	var vmName string
	var ids []string
	if *all {
		if fs.NArg() == 1 {
			vmName = fs.Arg(0)
		}
	} else {
		var catalog []catalogApp
		if err := c.Get("/v1/apps/catalog", &catalog); err != nil {
			return failErr(err)
		}
		var list []catalogApp
		vmName, list, err = splitInstallArgs(fs.Args(), catalog)
		if err != nil {
			return failErr(err)
		}
		for _, a := range list {
			ids = append(ids, a.ID)
		}
	}
	if vmName, _, _, err = resolveVM(c, p, vmName); err != nil {
		return failErr(err)
	}
	if err := vmUp(c, vmName, *yes || *yesLong); err != nil {
		return failErr(err)
	}
	if *all {
		var installed []apps.VMAppInfo
		if err := c.Get("/v1/vms/"+vmName+"/apps/installed", &installed); err != nil {
			return failErr(err)
		}
		for _, inst := range installed {
			if inst.CanUpgrade {
				ids = append(ids, inst.ID)
			}
		}
		slices.Sort(ids)
		if len(ids) == 0 {
			if jsonOutput {
				return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"vm": vmName, "upgraded": []string{}}}))
			}
			fmt.Printf("no installed apps to upgrade in %s\n", vmName)
			return 0
		}
	}

	specs := make([]progress.StepSpec, len(ids))
	for i, id := range ids {
		specs[i] = progress.StepSpec{ID: id, Label: id}
	}
	renderer := NewProgressRenderer("Upgrade apps in "+vmName, jsonOutput)
	hist := progress.NewHistory(p.StepTimes(), p.StepTimesLock())
	tr := progress.NewTracker("app_upgrade", vmName, specs, hist, renderer.Emit)

	var upgraded []string
	for i, id := range ids {
		tr.Start(id, "upgrading")
		if err := upgradeAppWithTracker(c, vmName, id, tr); err != nil {
			msg := err.Error()
			if rest := ids[i+1:]; len(rest) > 0 {
				msg += "; not attempted: " + strings.Join(rest, ", ")
			}
			tr.Fail(id, progress.ErrInfo{Code: "app_upgrade_failed", Message: msg, FailedStep: id})
			return 1
		}
		tr.Done(id, "upgraded", false)
		upgraded = append(upgraded, id)
		if !jsonOutput {
			fmt.Printf("upgraded %s in %s\n", id, vmName)
		}
	}
	tr.Complete("completed", map[string]any{"vm": vmName, "upgraded": upgraded})
	return 0
}

func upgradeAppWithTracker(c *daemon.Client, vm, id string, tr *progress.Tracker) error {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/upgrade?events=1", map[string]any{"ids": []string{id}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("upgrade %s in %s: %w", id, vm, err)
		}
		var ev progress.Event
		if json.Unmarshal(raw, &ev) == nil && ev.Type != "" {
			switch ev.Type {
			case progress.EventProgress:
				tr.MergeSteps(ev.Steps, ev.StepID)
			case progress.EventLog:
				tr.Log(ev.StepID, ev.Line)
			case progress.EventError:
				if len(ev.Steps) > 0 {
					tr.MergeSteps(ev.Steps, ev.StepID)
				}
				if ev.Error != nil && ev.Error.Message != "" {
					return errors.New(ev.Error.Message)
				}
				return fmt.Errorf("upgrade %s in %s failed", id, vm)
			case progress.EventResult:
				if len(ev.Steps) > 0 {
					tr.MergeSteps(ev.Steps, ev.StepID)
				}
				return nil
			}
			continue
		}
		var f struct {
			Out   string `json:"out"`
			Done  bool   `json:"done"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return fmt.Errorf("upgrade %s in %s: %w", id, vm, err)
		}
		if f.Out != "" {
			tr.Log(id, f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return errors.New(f.Error)
			}
			return nil
		}
	}
}
