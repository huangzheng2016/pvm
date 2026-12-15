//go:build darwin

package daemon

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const launchdLabel = "com.huangzheng2016.pvm"

func xmlEscape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// KeepAlive is false on purpose: `pvm daemon stop` must stick.
func launchdPlist(exe, outPath, errPath, pathEnv, pvmHome string) string {
	envDict := "<key>PATH</key><string>" + xmlEscape(pathEnv) + "</string>"
	if pvmHome != "" {
		envDict += "<key>PVM_HOME</key><string>" + xmlEscape(pvmHome) + "</string>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key>
	<array><string>%s</string><string>daemon</string><string>run</string><string>--at-login</string></array>
	<key>EnvironmentVariables</key>
	<dict>%s</dict>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><false/>
	<key>StandardOutPath</key><string>%s</string>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, launchdLabel, xmlEscape(exe), envDict, xmlEscape(outPath), xmlEscape(errPath))
}

type plistValue struct {
	str  string
	list []plistValue
	dict map[string]plistValue
}

func readPlistValue(dec *xml.Decoder, start xml.StartElement) plistValue {
	switch start.Name.Local {
	case "string":
		var s string
		_ = dec.DecodeElement(&s, &start)
		return plistValue{str: s}
	case "array":
		var list []plistValue
		for {
			tok, err := dec.Token()
			if err != nil {
				return plistValue{list: list}
			}
			switch t := tok.(type) {
			case xml.StartElement:
				list = append(list, readPlistValue(dec, t))
			case xml.EndElement:
				if t.Name == start.Name {
					return plistValue{list: list}
				}
			}
		}
	case "dict":
		d := map[string]plistValue{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return plistValue{dict: d}
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local != "key" {
					_ = dec.Skip()
					continue
				}
				var k string
				if dec.DecodeElement(&k, &t) != nil {
					return plistValue{dict: d}
				}
				for {
					vtok, err := dec.Token()
					if err != nil {
						return plistValue{dict: d}
					}
					if vs, ok := vtok.(xml.StartElement); ok {
						d[k] = readPlistValue(dec, vs)
						break
					}
					if _, ok := vtok.(xml.EndElement); ok {
						break
					}
				}
			case xml.EndElement:
				if t.Name == start.Name {
					return plistValue{dict: d}
				}
			}
		}
	default:
		_ = dec.Skip()
		return plistValue{}
	}
}

func parseLaunchdPlist(def string) (exe, outPath, errPath, pathEnv string) {
	dec := xml.NewDecoder(strings.NewReader(def))
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
			root := readPlistValue(dec, se).dict
			if args := root["ProgramArguments"].list; len(args) > 0 {
				exe = args[0].str
			}
			outPath = root["StandardOutPath"].str
			errPath = root["StandardErrorPath"].str
			pathEnv = root["EnvironmentVariables"].dict["PATH"].str
			return
		}
	}
}

func ServiceInstall(p *paths.Paths) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pvmHome, err := servicePVMHomeEnv()
	if err != nil {
		return err
	}
	plist := launchdPlist(exe, p.DaemonLog(), p.DaemonLog(), servicePathEnv(home, "/opt/homebrew/bin"), pvmHome)
	path := filepath.Join(dir, launchdLabel+".plist")
	if err := fsutil.AtomicWrite(path, []byte(plist), 0o644); err != nil {
		return err
	}
	uid := os.Getuid()
	exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, launchdLabel)).Run()
	if out, err := exec.Command("launchctl", "bootstrap", fmt.Sprintf("gui/%d", uid), path).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap: %v\n%s", err, out)
	}
	return nil
}

// ServiceAtLogin reports the launch agent: ServiceNone when there is
// none, ServiceOld when it predates autostart, else ServiceCurrent.
func ServiceAtLogin(p *paths.Paths) (ServiceState, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return ServiceNone, err
	}
	b, err := os.ReadFile(filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"))
	if os.IsNotExist(err) {
		return ServiceNone, nil
	} else if err != nil {
		return ServiceNone, err
	}
	return serviceState(string(b)), nil
}

func ServiceUninstall(p *paths.Paths) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchdLabel)).Run()
	return os.Remove(path)
}

// RefreshLoginService rewrites a launch agent that predates autostart on
// disk only, keeping its program and leaving the running daemon alone.
func RefreshLoginService(p *paths.Paths) (bool, error) {
	if os.Getenv("PVM_HOME") != "" {
		return false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	path := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	def := string(b)
	if serviceState(def) != ServiceOld {
		return false, nil
	}
	exe, outPath, errPath, pathEnv := parseLaunchdPlist(def)
	if exe == "" {
		return false, fmt.Errorf("the launch agent %s names no program; run `pvm daemon install`", path)
	}
	if outPath == "" {
		outPath = p.DaemonLog()
	}
	if errPath == "" {
		errPath = outPath
	}
	if pathEnv == "" {
		pathEnv = servicePathEnv(home, "/opt/homebrew/bin")
	}
	return true, fsutil.AtomicWrite(path, []byte(launchdPlist(exe, outPath, errPath, pathEnv, "")), 0o644)
}

func servicePVMHomeEnv() (string, error) {
	if env := os.Getenv("PVM_HOME"); env != "" {
		return paths.NormalizeHome(env)
	}
	return "", nil
}
