# explorer-menu.ps1: sync or remove the "Create PVM workspace" Explorer
# context menu entries under HKCU, respecting HKCU\Software\pvm\ExplorerMenu.
param(
    [Parameter(Mandatory)][ValidateSet('install', 'uninstall')][string]$Action,
    [string]$DesktopExe = ''
)
$ErrorActionPreference = 'Stop'

$menuKeys = @(
    'HKCU:\Software\Classes\Directory\shell\pvm.workspace',
    'HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace'
)
$prefsKey = 'HKCU:\Software\pvm'

function Remove-MenuKeys {
    foreach ($k in $menuKeys) {
        if (Test-Path $k) {
            Remove-Item -Path $k -Recurse -Force -ErrorAction Ignore
        }
    }
}

if ($Action -eq 'uninstall') {
    Remove-MenuKeys
    if (Test-Path $prefsKey) {
        Remove-ItemProperty -Path $prefsKey -Name 'ExplorerMenu' -ErrorAction Ignore
        $item = Get-Item -Path $prefsKey -ErrorAction Ignore
        if ($item -and $item.ValueCount -eq 0 -and $item.SubKeyCount -eq 0) {
            Remove-Item -Path $prefsKey -ErrorAction Ignore
        }
    }
    exit 0
}

$pref = (Get-ItemProperty -Path $prefsKey -Name 'ExplorerMenu' -ErrorAction Ignore).ExplorerMenu
if ("$pref" -eq '0') {
    Remove-MenuKeys
    exit 0
}

if ([string]::IsNullOrWhiteSpace($DesktopExe)) {
    throw 'DesktopExe is required for install'
}
$exe = [System.IO.Path]::GetFullPath($DesktopExe)
# %V\. prevents drive roots (e.g. C:\) from escaping the closing quote.
$cmdLine = "`"$exe`" --workspace `"%V\.`""
$icon = "$exe,0"

foreach ($k in $menuKeys) {
    New-Item -Path $k -Force | Out-Null
    Set-ItemProperty -Path $k -Name '(Default)' -Value 'Create PVM workspace'
    Set-ItemProperty -Path $k -Name 'MUIVerb' -Value 'Create PVM workspace'
    Set-ItemProperty -Path $k -Name 'Icon' -Value $icon
    $ck = "$k\command"
    New-Item -Path $ck -Force | Out-Null
    Set-ItemProperty -Path $ck -Name '(Default)' -Value $cmdLine
}
