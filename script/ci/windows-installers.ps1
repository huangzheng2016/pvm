# Installs the Windows installers silently and checks what they leave:
# a fresh NSIS install with `pvm qemu install`, an MSI over the same state,
# and an MSI upgrade from an older MSI. Every uninstall must remove the
# program and keep the user's data and QEMU builds.
#
#   windows-installers.ps1 -New <dir> -Version <tag> -Old <dir> -Skill <SKILL.md> -Xpra <6.5>
#
# <dir> holds pvm_windows_amd64_setup.exe and .msi; -Old holds the older
# release's MSI.
param(
  [Parameter(Mandatory)] [string] $New,
  [Parameter(Mandatory)] [string] $Version,
  [Parameter(Mandatory)] [string] $Old,
  [Parameter(Mandatory)] [string] $Skill,
  [Parameter(Mandatory)] [string] $Xpra
)
$ErrorActionPreference = 'Stop'
# msiexec fails on mixed separators such as D:\a\_temp/new\x.msi
$New, $Old, $Skill = ($New, $Old, $Skill | ForEach-Object { (Resolve-Path $_).Path })
$Dir = Join-Path $env:LOCALAPPDATA 'pvm'
$Pvm = Join-Path $Dir 'pvm.exe'
$Key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\pvm'
$Logs = Join-Path $env:RUNNER_TEMP 'installer-logs'
New-Item -ItemType Directory -Force $Logs | Out-Null
$script:Fail = 0

function Check($name, $ok) {
  if ($ok) { Write-Host "  PASS $name" } else { Write-Host "::error::$name"; $script:Fail++ }
}
function Run($exe, $argList, $sec) {
  $o = Join-Path $Logs ([guid]::NewGuid().ToString() + '.out')
  try {
    $p = Start-Process -FilePath $exe -ArgumentList $argList -PassThru -NoNewWindow -RedirectStandardOutput $o -RedirectStandardError "$o.err"
  } catch {
    Write-Host "  cannot run $exe`: $_"
    return @{ Code = -1; Text = '' }
  }
  if (-not $p.WaitForExit($sec * 1000)) {
    $p.Kill()
    Write-Host "  timeout: $exe $argList"
    return @{ Code = -1; Text = '' }
  }
  $t = (Get-Content $o -Raw -ErrorAction SilentlyContinue) + (Get-Content "$o.err" -Raw -ErrorAction SilentlyContinue)
  return @{ Code = $p.ExitCode; Text = "$t".Trim() }
}
function Pvm($hm, $argList, $sec = 120) {
  $env:PVM_HOME = $hm
  $env:PVM_BACKEND = 'native'
  $r = Run $Pvm $argList $sec
  Write-Host "  > pvm $argList (exit $($r.Code))"
  $r.Text -split "`r?`n" | Where-Object { $_ } | ForEach-Object { Write-Host "    $_" }
  return $r
}
function Msi($verb, $file, $hm) {
  $a = @($verb, "`"$file`"", '/qn', '/l*v', "`"$Logs\msi-$([guid]::NewGuid().ToString().Substring(0, 8)).log`"")
  if ($hm) { $a += "PVMHOME=`"$hm`"" }
  return (Run 'msiexec.exe' $a 900).Code
}
function Installed() {
  (Test-Path $Pvm) -and (Test-Path (Join-Path $Dir 'pvm-desktop.exe')) -and (Test-Path (Join-Path $Dir 'xpra\Xpra.exe'))
}
function Uninstalled() {
  for ($i = 0; $i -lt 120 -and ((Test-Path $Key) -or (Test-Path $Pvm)); $i++) { Start-Sleep 1 }
  Check 'program removed' (-not (Test-Path $Pvm))
  Check 'uninstall entry removed' (-not (Test-Path $Key))
  if ($CheckExplorerMenu) {
    Check 'Explorer menu removed' ((-not (Test-Path 'HKCU:\Software\Classes\Directory\shell\pvm.workspace')) -and (-not (Test-Path 'HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace')))
    Check 'Explorer menu pref removed' ($null -eq (Get-ItemProperty -Path 'HKCU:\Software\pvm' -Name 'ExplorerMenu' -ErrorAction Ignore).ExplorerMenu)
  }
}
$CheckExplorerMenu = [version](($Version.TrimStart('v') -split '-')[0]) -gt [version]'2.0.0'
function Program($hm) {
  Check 'pvm, PVM Desktop and Xpra installed' (Installed)
  if (-not (Installed)) { return }
  if ($CheckExplorerMenu) {
    Check 'Explorer context menu registered' ((Test-Path 'HKCU:\Software\Classes\Directory\shell\pvm.workspace\command') -and (Test-Path 'HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace\command'))
  }
  Check "pvm version is $Version" ((Pvm $hm @('version') 30).Text -like "$Version*")
  $env:PVM_HOME = $hm
  $skillOut = & $Pvm skill | Out-String
  $want = (Get-Content $Skill -Raw) -replace "`r`n", "`n"
  Check 'pvm skill matches SKILL.md' (($skillOut -replace "`r`n", "`n").Trim() -eq $want.Trim())
  $v = (& (Join-Path $Dir 'xpra\Xpra_cmd.exe') --version | Select-Object -Last 1)
  Check "bundled Xpra client is $Xpra.x ($v)" ("$v" -like "xpra v$Xpra.*")
}
$Build = 'runtime\qemu\builds\*\x86_64\bin\qemu-system-x86_64.exe'

Write-Host '== NSIS: fresh install, pvm qemu install, uninstall'
$h = Join-Path $env:RUNNER_TEMP 'h1'
$env:PVM_HOME = $h
Check 'installer exit 0' ((Run "$New\pvm_windows_amd64_setup.exe" @('/S') 600).Code -eq 0)
Program $h
Check 'no QEMU placed by the installer' (-not (Test-Path "$h\runtime\qemu"))
Check 'Start menu shortcut' (Test-Path "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\PVM Desktop.lnk")
Check 'qemu check says not set up (exit 3)' ((Pvm $h @('qemu', 'check', '--default')).Code -eq 3)
Check 'pvm qemu install' ((Pvm $h @('qemu', 'install', '-y') 900).Code -eq 0)
Check 'qemu check passes' ((Pvm $h @('qemu', 'check', '--default') 300).Code -eq 0)
New-Item -ItemType Directory -Force "$h\vms\keep" | Out-Null
Set-Content "$h\vms\keep\marker" 'x'
Run (Join-Path $Dir 'uninstall.exe') @('/S') 300 | Out-Null
Uninstalled
Check 'data kept' (Test-Path "$h\vms\keep\marker")
Check 'QEMU build kept' (Test-Path "$h\$Build")

Write-Host '== MSI: install over the same data, uninstall'
Check 'msi exit 0' ((Msi '/i' "$New\pvm_windows_amd64_setup.msi" $h) -eq 0)
Program $h
if ($CheckExplorerMenu) {
  New-Item -Path 'HKCU:\Software\pvm' -Force | Out-Null
  Set-ItemProperty -Path 'HKCU:\Software\pvm' -Name 'ExplorerMenu' -Value '0'
  Remove-Item 'HKCU:\Software\Classes\Directory\shell\pvm.workspace','HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace' -Recurse -Force -ErrorAction Ignore
  Check 'msi reinstall exit 0' ((Msi '/i' "$New\pvm_windows_amd64_setup.msi" $h) -eq 0)
  Check 'Explorer menu stays off across MSI reinstall' ((-not (Test-Path 'HKCU:\Software\Classes\Directory\shell\pvm.workspace')) -and (-not (Test-Path 'HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace')))
}
Check 'qemu check passes with the kept build' ((Pvm $h @('qemu', 'check', '--default') 300).Code -eq 0)
Check 'msi uninstall exit 0' ((Msi '/x' "$New\pvm_windows_amd64_setup.msi" $null) -eq 0)
Uninstalled
Check 'data kept' (Test-Path "$h\vms\keep\marker")
Check 'QEMU build kept' (Test-Path "$h\$Build")

Write-Host '== MSI: upgrade from the older MSI, uninstall'
$h = Join-Path $env:RUNNER_TEMP 'h2'
Check 'older msi exit 0' ((Msi '/i' "$Old\pvm_windows_amd64_setup.msi" $h) -eq 0)
Check 'msi upgrade exit 0' ((Msi '/i' "$New\pvm_windows_amd64_setup.msi" $null) -eq 0)
Program $h
$installs = @(Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall', 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall' -ErrorAction SilentlyContinue |
    Get-ItemProperty | Where-Object { $_.DisplayName -like 'pvm*' })
$installs | ForEach-Object { Write-Host "  installed: $($_.DisplayName) $($_.DisplayVersion)" }
Check "the older MSI was replaced, not installed beside ($($installs.Count) entries)" ($installs.Count -le 1)
Check 'msi uninstall exit 0' ((Msi '/x' "$New\pvm_windows_amd64_setup.msi" $null) -eq 0)
Uninstalled
# on a missing path, -Recurse takes the last part as a name to find
# under the parent, such as Xpra's own pycache\...\pvm folder
$left = @(if (Test-Path $Dir) { Get-ChildItem $Dir -Recurse -Force })
$left | Select-Object -First 20 | ForEach-Object { Write-Host "  left: $($_.FullName)" }
Check "nothing left in the install folder ($($left.Count))" ($left.Count -eq 0)

Write-Host "failures: $script:Fail"
exit $script:Fail
