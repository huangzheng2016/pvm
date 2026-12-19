//go:build darwin

package desktop

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const launchAgentLabel = "com.huangzheng2016.pvm.desktop"

func hostSystem(p *paths.Paths) system {
	return system{
		openTerminal:    openTerminal,
		openFolder:      openFolder,
		appAtLogin:      appAtLogin,
		setAppAtLogin:   setAppAtLogin,
		daemonAtLogin:   func() (bool, error) { return daemonServiceAtLogin(p) },
		daemonTaskOld:   func() bool { return daemonServiceOld(p) },
		explorerMenu:    func() (bool, error) { return false, nil },
		setExplorerMenu: func(bool) error { return errors.New("Windows Explorer integration is only supported on Windows") },
		launchInstaller: func(_, path string) error { return openFolder(filepath.Dir(path)) },
	}
}

func openFolder(path string) error {
	if fi, err := os.Stat(path); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	if out, err := exec.Command("open", path).CombinedOutput(); err != nil {
		return fmt.Errorf("open %s: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func openTerminal(dir string, args []string) error {
	pvm, err := pvmPath()
	if err != nil {
		return err
	}
	script := terminalScript(dir, append([]string{pvm}, args...))
	if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
		return fmt.Errorf("open Terminal: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// terminalScript asks Terminal.app to open a window in dir running argv.
func terminalScript(dir string, argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = posixQuote(a)
	}
	cmd := strings.Join(words, " ")
	if dir != "" {
		cmd = "cd " + posixQuote(dir) + " && " + cmd
	}
	return "tell application \"Terminal\"\nactivate\ndo script " + appleScriptString(cmd) + "\nend tell"
}

func appleScriptString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}

func launchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

func appAtLogin() (bool, error) {
	path, err := launchAgentPath()
	if err != nil {
		return false, err
	}
	return readLaunchAgent(path)
}

func setAppAtLogin(on bool) error {
	path, err := launchAgentPath()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.AtomicWrite(path, launchAgentPlist(exe), 0o644)
}

func xmlString(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func launchAgentPlist(exe string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`, xmlString(launchAgentLabel), xmlString(exe)))
}

// readLaunchAgent reports whether path is this app's enabled launch agent.
func readLaunchAgent(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	props, err := parsePlistDict(raw)
	if err != nil {
		return false, err
	}
	return props["Label"] == launchAgentLabel && props["RunAtLoad"] == "true", nil
}

// parsePlistDict reads the scalar top-level keys of a plist <dict>.
func parsePlistDict(raw []byte) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	props := map[string]string{}
	var key, elem string
	var text bytes.Buffer
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return props, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			elem = t.Name.Local
			text.Reset()
			if key != "" && (elem == "true" || elem == "false") {
				props[key] = elem
				key = ""
			}
		case xml.CharData:
			if elem == "key" || elem == "string" {
				text.Write(t)
			}
		case xml.EndElement:
			switch elem {
			case "key":
				key = strings.TrimSpace(text.String())
			case "string":
				if key != "" {
					props[key] = text.String()
					key = ""
				}
			}
			elem = ""
		}
	}
}
