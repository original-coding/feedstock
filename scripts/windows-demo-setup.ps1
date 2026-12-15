<#
.SYNOPSIS
  feedstock Windows demo bootstrap: trust the tracked test CA and verify WSL2 reachability.

.DESCRIPTION
  Run this from Windows PowerShell (default CA install does NOT need admin):

    powershell -NoProfile -ExecutionPolicy Bypass -File "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\scripts\windows-demo-setup.ps1"

  What it does:
    1. Installs docker\certs\test-ca.crt (under the repo or the deployed app root) into the CURRENT USER's Trusted Root store
       using certutil (silent; no UI prompt). Removes obsolete `feedstock local CA`
       / old `feedstock Test CA` entries if present.
    2. Verifies the Windows -> WSL2 ports (default 8443 center, 9443/9444 connectors). WSL2
       localhost forwarding normally works out of the box; if a port is unreachable
       and the shell is elevated, it adds a netsh portproxy rule (Windows 127.0.0.1 -> WSL IP).
    3. Verifies HTTPS from Windows with the Windows trust store (.NET TLS stack),
       so you know the CA is accepted before opening the browser.
    4. Prints next steps (fully restart Chrome/Edge, open https://localhost:<CenterPort>/).

  Options:
    -Remove            Remove the feedstock test CA from CurrentUser\Root and delete portproxy rules.
    -NoPortProxy       Skip portproxy changes even if a port is unreachable.
    -WslIp <ip>        Override auto-detected WSL IP (used only for portproxy fallback).
    -CenterPort <n>    Center port (default 8443; standalone demo deployment uses 8543).
    -ConnectorPorts <a,b>  Connector ports, comma-separated (default 9443,9444; standalone demo uses 9543,9544).

  Standalone deployment (docs/demo-deploy.md): run `./demo.sh windows` in the deployment directory,
  or call this script from Windows PowerShell with -CenterPort/-ConnectorPorts.

  The test CA is tracked at docker/certs/test-ca.crt (CN=feedstock Test CA, valid 20 years).
  You only need to run this once per Windows user; subsequent dev-up/demo-up/e2e runs
  reuse the same CA and only re-sign leaf certificates, so the browser keeps trusting it.

  Note: private CA has no CRL/OCSP endpoint, so `curl.exe` on Windows may need
  `--ssl-no-revoke` for its Schannel check; browsers and .NET do not require it.
#>
[CmdletBinding()]
param(
  [switch]$Remove,
  [switch]$NoPortProxy,
  [string]$WslIp = '',
  [int]$CenterPort = 8443,
  [int[]]$ConnectorPorts = @(9443, 9444)
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
$caPath = Join-Path $repoRoot 'docker\certs\test-ca.crt'
$centerPort = $CenterPort
$connectorPorts = @($ConnectorPorts)
if ($centerPort -lt 1 -or $centerPort -gt 65535) { Write-Error "Invalid -CenterPort: $centerPort"; exit 1 }
if ($connectorPorts.Count -lt 1) { Write-Error "-ConnectorPorts must contain at least one port"; exit 1 }
foreach ($cp in $connectorPorts) {
  if ($cp -lt 1 -or $cp -gt 65535) { Write-Error "Invalid connector port: $cp"; exit 1 }
}
$ports = @($centerPort) + $connectorPorts

function Test-IsAdmin {
  $id = [Security.Principal.WindowsIdentity]::GetCurrent()
  $p = New-Object Security.Principal.WindowsPrincipal($id)
  return $p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Get-FeedstockCerts {
  return @(Get-ChildItem Cert:\CurrentUser\Root -ErrorAction SilentlyContinue | Where-Object { $_.Subject -like '*feedstock*' })
}

function Remove-CertByThumbprint {
  param([string]$Thumbprint)
  # certutil -user -delstore is silent and does not require elevation for CurrentUser stores.
  & certutil.exe -user -delstore Root $Thumbprint 2>$null | Out-Null
  return ($LASTEXITCODE -eq 0)
}

function Remove-ObsoleteCerts {
  $removed = 0
  foreach ($c in (Get-FeedstockCerts)) {
    if ($c.Subject -like '*feedstock local CA*' -or $c.Subject -like '*feedstock Test CA*') {
      if (Remove-CertByThumbprint -Thumbprint $c.Thumbprint) { $removed++ }
    }
  }
  return $removed
}

function Test-TcpPort {
  param([int]$Port)
  $client = New-Object System.Net.Sockets.TcpClient
  try {
    $iar = $client.BeginConnect('127.0.0.1', $Port, $null, $null)
    if (-not $iar.AsyncWaitHandle.WaitOne(1500, $false)) { return $false }
    $client.EndConnect($iar)
    return $true
  } catch {
    return $false
  } finally {
    $client.Close()
  }
}

function Ensure-PortProxy {
  param([int[]]$NeededPorts)
  if ($NoPortProxy) {
    Write-Host "  [skip] portproxy disabled by -NoPortProxy"
    return
  }
  if (-not (Test-IsAdmin)) {
    Write-Host "  [warn] one or more ports are not reachable from Windows, but this shell is NOT elevated."
    Write-Host "         Re-run this script in an Administrator PowerShell to add portproxy, or run inside WSL:"
    Write-Host "         google-chrome https://localhost:$centerPort/"
    return
  }
  $ip = $WslIp
  if (-not $ip) {
    try {
      $out = (& wsl hostname -I 2>$null | Out-String).Trim()
      if ($out) { $ip = ($out -split '\s+')[0] }
    } catch { }
  }
  if (-not $ip -or $ip -notmatch '^\d+\.\d+\.\d+\.\d+$') {
    Write-Host "  [warn] cannot determine WSL IP; pass -WslIp <wsl-ip> (from 'wsl hostname -I')."
    return
  }
  Write-Host "  Adding portproxy 127.0.0.1:<port> -> ${ip}:<port> for: $($NeededPorts -join ', ')"
  foreach ($p in $NeededPorts) {
    & netsh interface portproxy delete v4tov4 listenaddress=127.0.0.1 listenport=$p 2>$null | Out-Null
    & netsh interface portproxy add v4tov4 listenaddress=127.0.0.1 listenport=$p connectaddress=$ip connectport=$p | Out-Null
  }
}

function Test-CenterHttps {
  try {
    $r = Invoke-WebRequest -UseBasicParsing -Uri "https://localhost:$centerPort/api/v1/health" -TimeoutSec 8
    return [int]$r.StatusCode
  } catch {
    $resp = $_.Exception.Response
    if ($resp) { return [int]$resp.StatusCode }
    return 0
  }
}

function Test-ConnectorTls {
  param([int]$Port)
  try {
    $r = Invoke-WebRequest -UseBasicParsing -Method Post -Uri "https://localhost:$Port/v1/files/content?file_id=00000000-0000-4000-8000-000000000000" -TimeoutSec 8
    return [int]$r.StatusCode
  } catch {
    $resp = $_.Exception.Response
    if ($resp) { return [int]$resp.StatusCode }  # any HTTP response means TLS trust succeeded
    return 0
  }
}

function Remove-PortProxy {
  if (-not (Test-IsAdmin)) {
    Write-Host "  [warn] skipping portproxy removal (not elevated)."
    return
  }
  foreach ($p in $ports) {
    & netsh interface portproxy delete v4tov4 listenaddress=127.0.0.1 listenport=$p 2>$null | Out-Null
  }
  Write-Host "  Removed feedstock portproxy rules (if any)."
}

Write-Host "== feedstock Windows demo setup =="
Write-Host "  repo: $repoRoot"
Write-Host "  CA:   $caPath"
Write-Host "  ports: center=$centerPort connectors=$($connectorPorts -join ',')"

if ($Remove) {
  $removed = 0
  foreach ($c in (Get-FeedstockCerts)) {
    if ($c.Subject -like '*feedstock local CA*' -or $c.Subject -like '*feedstock Test CA*') {
      if (Remove-CertByThumbprint -Thumbprint $c.Thumbprint) {
        $removed++
        Write-Host "  Removed: $($c.Subject) [$($c.Thumbprint)]"
      }
    }
  }
  if ($removed -eq 0) { Write-Host "  No feedstock test CA found in CurrentUser\Root." }
  Remove-PortProxy
  Write-Host "Done (-Remove)."
  exit 0
}

if (-not (Test-Path -LiteralPath $caPath)) {
  Write-Error "CA file not found: $caPath`nRun from the repository's scripts directory or pass a repo that contains docker/certs/test-ca.crt."
  exit 1
}
$cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2($caPath)
$sha256 = ([Security.Cryptography.SHA256]::Create().ComputeHash($cert.RawData) | ForEach-Object { $_.ToString('X2') }) -join ':'
Write-Host "  subject: $($cert.Subject)"
Write-Host "  notAfter: $($cert.NotAfter.ToString('yyyy-MM-dd'))"
Write-Host "  sha256: $sha256"

# 1) Trusted Root (CurrentUser) via certutil + local temp copy (silent, no prompt).
$existing = @(Get-FeedstockCerts)
$already = @($existing | Where-Object { $_.Thumbprint -eq $cert.Thumbprint -and $_.Subject -like '*feedstock Test CA*' }).Count -gt 0
$obsolete = @($existing | Where-Object { $_.Thumbprint -ne $cert.Thumbprint -or $_.Subject -notlike '*feedstock Test CA*' })
if ($obsolete.Count -gt 0) {
  $n = 0
  foreach ($c in $obsolete) { if (Remove-CertByThumbprint -Thumbprint $c.Thumbprint) { $n++ } }
  Write-Host "  Removed obsolete feedstock CA(s): $n"
}
if ($already) {
  Write-Host "  [ok] test CA already trusted by CurrentUser (thumbprint $($cert.Thumbprint))"
} else {
  $localCa = Join-Path $env:TEMP 'feedstock-test-ca.crt'
  Copy-Item -LiteralPath $caPath -Destination $localCa -Force
  & certutil.exe -user -addstore -f Root $localCa 2>$null | Out-Null
  if ($LASTEXITCODE -ne 0) {
    Write-Error "certutil failed to add the test CA (exit $LASTEXITCODE). Try running this script normally (CurrentUser) or manually import $caPath."
    exit 1
  }
  Remove-Item -LiteralPath $localCa -Force -ErrorAction SilentlyContinue
  $installed = @(Get-FeedstockCerts | Where-Object { $_.Thumbprint -eq $cert.Thumbprint }).Count -gt 0
  if (-not $installed) {
    Write-Error "Test CA import reported success but was not found in CurrentUser\Root."
    exit 1
  }
  Write-Host "  [ok] installed test CA into CurrentUser\Root (thumbprint $($cert.Thumbprint))"
}

# 2) WSL2 port reachability (usually works via WSL2 localhost forwarding; portproxy is a fallback).
$unreachable = @()
foreach ($p in $ports) {
  if (Test-TcpPort -Port $p) {
    Write-Host "  [ok] Windows -> 127.0.0.1:$p reachable"
  } else {
    Write-Host "  [warn] Windows -> 127.0.0.1:$p NOT reachable"
    $unreachable += $p
  }
}
if ($unreachable.Count -gt 0) {
  Ensure-PortProxy -NeededPorts $unreachable
  Start-Sleep -Milliseconds 500
  foreach ($p in $unreachable) {
    if (Test-TcpPort -Port $p) { Write-Host "  [ok] 127.0.0.1:$p reachable after portproxy" }
    else { Write-Host "  [warn] 127.0.0.1:$p still unreachable; make sure the demo stack is running in WSL (bash scripts/demo-up.sh)." }
  }
}

# 3) Verify HTTPS with the Windows trust store (.NET TLS; ignore certificate chain revocation for private CA).
$centerCode = Test-CenterHttps
if ($centerCode -eq 200) {
  Write-Host "  [ok] HTTPS center trusted (https://localhost:$centerPort/api/v1/health -> 200)"
} elseif ($centerCode -gt 0) {
  Write-Host "  [warn] HTTPS center check returned HTTP $centerCode (expected 200). Is the stack running?"
} else {
  Write-Host "  [warn] HTTPS center check failed (TLS/network). Make sure the demo stack is running and the test CA is installed."
}
foreach ($p in $connectorPorts) {
  $code = Test-ConnectorTls -Port $p
  if ($code -gt 0) {
    Write-Host "  [ok] HTTPS connector :$p trusted (unauthenticated probe -> HTTP $code)"
  } else {
    Write-Host "  [warn] HTTPS connector :$p TLS check failed. Is the connector container running? Is the test CA installed?"
  }
}

Write-Host ""
Write-Host "Next steps:"
Write-Host "  1. FULLY close and restart Chrome/Edge (all windows; or open chrome://restart / edge://restart)."
Write-Host "  2. Open https://localhost:$centerPort/ and reload any tab that was open before the CA was installed."
Write-Host "  3. Demo accounts: admin/DemoAdmin123, zhangwei|lina|wangqiang|chenjing/DemoUser123"
Write-Host "  Note: the test CA is stable (tracked in git). Re-running dev-up/demo-up/e2e will NOT require reinstall."
Write-Host "        To remove it later: run this script with -Remove."
