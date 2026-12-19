//go:build windows

package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const (
	notifyAppID    = "pvm.Desktop"
	notifyAUMIDKey = `Software\Classes\AppUserModelId\pvm.Desktop`
)

func clientProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

const windowsToastWorkerScript = `
$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('pvm.Desktop')
while ($null -ne ($line = [Console]::In.ReadLine())) {
  if ([string]::IsNullOrWhiteSpace($line)) { continue }
  try {
    $raw = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))
    $obj = $raw | ConvertFrom-Json
    $t = [System.Security.SecurityElement]::Escape([string]$obj.title)
    $b = [System.Security.SecurityElement]::Escape([string]$obj.body)
    $xmlStr = "<toast><visual><binding template='ToastGeneric'><text>$t</text><text>$b</text></binding></visual></toast>"
    $doc = New-Object Windows.Data.Xml.Dom.XmlDocument
    $doc.LoadXml($xmlStr)
    $toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
    $notifier.Show($toast)
  } catch {
  }
}
`

type hostNotifier struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func newHostNotifier() *hostNotifier { return &hostNotifier{} }

func ensureWindowsNotifyAUMID() {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, notifyAUMIDKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.SetStringValue("DisplayName", "PVM")
}

func (n *hostNotifier) ensureWorker() error {
	if n.stdin != nil {
		return nil
	}
	ensureWindowsNotifyAUMID()
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsToastWorkerScript)
	fsutil.ConfigureHiddenCmd(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		return err
	}
	n.cmd = cmd
	n.stdin = in
	return nil
}

func (n *hostNotifier) Show(title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.ensureWorker(); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}{Title: title, Body: body})
	if err != nil {
		return err
	}
	line := base64.StdEncoding.EncodeToString(raw) + "\n"
	if _, err := io.WriteString(n.stdin, line); err != nil {
		n.resetLocked()
		return fmt.Errorf("write toast worker: %w", err)
	}
	return nil
}

func (n *hostNotifier) resetLocked() {
	if n.stdin != nil {
		_ = n.stdin.Close()
		n.stdin = nil
	}
	if n.cmd != nil {
		_ = n.cmd.Process.Kill()
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}

func (n *hostNotifier) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stdin != nil {
		_ = n.stdin.Close()
		n.stdin = nil
	}
	if n.cmd != nil {
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}
