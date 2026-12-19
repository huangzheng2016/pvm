//go:build windows

package daemon

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"unicode/utf16"

	"github.com/huangzheng2016/pvm/internal/fido2"
)

const winPasskeyVerifyPS = `
$ErrorActionPreference = 'Stop'
$title = $env:PVM_PK_TITLE
$msg   = $env:PVM_PK_MSG

function Await-WinRT($op, $resultType) {
    $asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
        $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and
        $_.GetParameters()[0].ParameterType.Name -like 'IAsyncOperation*'
    })[0].MakeGenericMethod($resultType)
    $task = $asTask.Invoke($null, @($op))
    $task.Wait() | Out-Null
    return $task.Result
}

$useFallback = $false
try {
    [void][System.Reflection.Assembly]::LoadWithPartialName('System.Runtime.WindowsRuntime')
    $ucvType = [Windows.Security.Credentials.UI.UserConsentVerifier, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $availEnum = [Windows.Security.Credentials.UI.UserConsentVerifierAvailability, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $resEnum = [Windows.Security.Credentials.UI.UserConsentVerificationResult, Windows.Security.Credentials.UI, ContentType = WindowsRuntime]
    $avail = Await-WinRT ($ucvType::CheckAvailabilityAsync()) $availEnum
    if ($avail.ToString() -eq 'Available') {
        $res = Await-WinRT ($ucvType::RequestVerificationAsync($msg)) $resEnum
        if ($res.ToString() -eq 'Verified') { exit 0 }
        exit 2
    }
    $useFallback = $true
} catch {
    $useFallback = $true
}

if ($useFallback) {
    Add-Type -AssemblyName System.Windows.Forms
    $ans = [System.Windows.Forms.MessageBox]::Show(
        $msg + [Environment]::NewLine + [Environment]::NewLine + 'Allow this request?',
        $title,
        [System.Windows.Forms.MessageBoxButtons]::YesNo,
        [System.Windows.Forms.MessageBoxIcon]::Warning,
        [System.Windows.Forms.MessageBoxDefaultButton]::Button2,
        [System.Windows.Forms.MessageBoxOptions]::DefaultDesktopOnly
    )
    if ($ans -eq [System.Windows.Forms.DialogResult]::Yes) { exit 0 }
}
exit 2
`

func encodeUTF16LEBase64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func hostVerifyPasskey(ctx context.Context, req fido2.VerifyRequest) (bool, error) {
	title, msg := formatPasskeyPrompt(req)
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Sta",
		"-EncodedCommand", encodeUTF16LEBase64(winPasskeyVerifyPS),
	)
	cmd.Env = append(os.Environ(),
		"PVM_PK_TITLE="+title,
		"PVM_PK_MSG="+msg,
	)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}
