# scripts/build-wails-installer.ps1
param([switch]$BundleWebView2, [switch]$BundleConverter, [string]$PortableDir)
$ErrorActionPreference = "Stop"
Set-StrictMode -Version 2.0
# Windows PowerShell 5.1 can default to TLS 1.0/1.1, which Microsoft and GitHub reject.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
# Windows PowerShell repaints its progress bar per chunk, which turns the 280 MB
# converter download into minutes of CPU time.
$ProgressPreference = "SilentlyContinue"
# bun passes pwsh 7's PSModulePath through, and Windows PowerShell then autoloads
# pwsh's incompatible core modules (e.g. Microsoft.PowerShell.Security) and fails.
if ($PSVersionTable.PSEdition -eq "Desktop") {
  $env:PSModulePath = ($env:PSModulePath -split ";" | Where-Object { $_ -notmatch "\\PowerShell\\" }) -join ";"
}
$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$webviewSource = Join-Path $root "build\webview2"
$bootstrapperSource = Join-Path $root "build\webview2-bootstrapper\MicrosoftEdgeWebview2Setup.exe"
$bootstrapperDownload = "$bootstrapperSource.download"
$converterSource = Join-Path $root "build\backend\pt-converter.exe"
$converterDownload = "$converterSource.download"
$appVersion = (Get-Content -Raw (Join-Path $root "package.json") | ConvertFrom-Json).version
if ($appVersion -notmatch '^(\d+\.\d+\.\d+)(-[0-9A-Za-z.-]+)?$') { throw "package.json version '$appVersion' is not x.y.z[-prerelease]" }
# VIProductVersion needs four numeric parts, so a prerelease suffix cannot be appended to.
$appVersionResource = "$($Matches[1]).0"
$converterVersion = "v1.0.4"
$converterSHA256 = "8547e02b14e8c8a1c2aaa4fe38798605918c86e66325655acf98b363de8958dc"
$stage = Join-Path $root "build\wails\staging"
$winmlFiles = @("onnxruntime.dll", "DirectML.dll", "Microsoft.Windows.AI.MachineLearning.dll", "license.txt", "ThirdPartyNotices.txt")
$setupOutput = Join-Path $root "build\wails\Label-Labs-Setup.exe"

# Windows PowerShell 5.1 throws on transient network errors; retry a few times.
function Invoke-Download([string]$uri, [string]$outFile) {
  for ($attempt = 1; ; $attempt++) {
    try { Invoke-WebRequest $uri -OutFile $outFile -UseBasicParsing; return }
    catch {
      if ($attempt -ge 3) { throw "Download failed after $attempt attempts ($uri): $($_.Exception.Message)" }
      Write-Warning "Download attempt $attempt failed ($uri): $($_.Exception.Message). Retrying."
      Start-Sleep -Seconds (5 * $attempt)
    }
  }
}
# NSIS from PATH or its default install folder. The electron-builder cache is a
# last resort for machines that only have the copy it downloaded.
# StrictMode throws on .Source of a null lookup, so test the command before reading it.
$makensisCommand = Get-Command makensis.exe -ErrorAction SilentlyContinue
$makensis = if ($makensisCommand) { $makensisCommand.Source } else { $null }
if (-not $makensis) {
  $makensis = @("${env:ProgramFiles(x86)}\NSIS\makensis.exe", "$env:ProgramFiles\NSIS\makensis.exe") |
    Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
}
if (-not $makensis) {
  $makensis = Get-ChildItem (Join-Path $env:LOCALAPPDATA "electron-builder\Cache") -Recurse -Filter makensis.exe -ErrorAction SilentlyContinue |
    Select-Object -First 1 -ExpandProperty FullName
}
if (-not $makensis) { throw "NSIS compiler (makensis.exe) not found. Install NSIS (https://nsis.sourceforge.io) or add it to PATH." }

if ($BundleConverter) {
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $converterSource) | Out-Null
  $stagedHash = if (Test-Path -LiteralPath $converterSource -PathType Leaf) {
    (Get-FileHash -LiteralPath $converterSource -Algorithm SHA256).Hash.ToLowerInvariant()
  } else { "" }
  if ($stagedHash -ne $converterSHA256) {
    try {
      Invoke-Download "https://github.com/P-0001/pt-converter/releases/download/$converterVersion/pt-converter.exe" $converterDownload
      $downloadHash = (Get-FileHash -LiteralPath $converterDownload -Algorithm SHA256).Hash.ToLowerInvariant()
      if ($downloadHash -ne $converterSHA256) { throw "pt-converter SHA-256 mismatch: got $downloadHash, expected $converterSHA256" }
      Move-Item -LiteralPath $converterDownload -Destination $converterSource -Force
    }
    finally { Remove-Item -LiteralPath $converterDownload -Force -ErrorAction SilentlyContinue }
  }
}

# Microsoft republishes the Evergreen bootstrapper behind a stable link, so a pinned
# hash would break every release; the Authenticode signature is what stays stable.
function Assert-MicrosoftSigned([string]$path) {
  $signature = Get-AuthenticodeSignature -LiteralPath $path
  if ($signature.Status -ne "Valid" -or $signature.SignerCertificate.Subject -notmatch "O=Microsoft Corporation") {
    throw "WebView2 bootstrapper is not validly signed by Microsoft ($($signature.Status)): $path"
  }
}

if (-not $BundleWebView2) {
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $bootstrapperSource) | Out-Null
  if (Test-Path -LiteralPath $bootstrapperSource -PathType Leaf) {
    Assert-MicrosoftSigned $bootstrapperSource
  } else {
    try {
      Invoke-Download "https://go.microsoft.com/fwlink/p/?LinkId=2124703" $bootstrapperDownload
      Assert-MicrosoftSigned $bootstrapperDownload
      Move-Item -LiteralPath $bootstrapperDownload -Destination $bootstrapperSource -Force
    }
    finally { Remove-Item -LiteralPath $bootstrapperDownload -Force -ErrorAction SilentlyContinue }
  }
}

Push-Location $root
try {
  & powershell -ExecutionPolicy Bypass -File (Join-Path $root "scripts\build-wails.ps1")
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

  if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
  New-Item -ItemType Directory -Force -Path $stage | Out-Null
  $hostExe = Join-Path $root "build\wails\labellabs-wails.exe"
  if (-not (Test-Path -LiteralPath $hostExe -PathType Leaf)) { throw "Wails host missing after build: $hostExe" }
  Copy-Item $hostExe $stage
  # Windows ML runtime + notices, produced beside the exe by build-wails.ps1.
  foreach ($name in $winmlFiles) {
    $src = Join-Path $root "build\wails\$name"
    if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "Windows ML file missing after build: $src" }
    Copy-Item $src $stage
  }
  $hasConverter = Test-Path -LiteralPath $converterSource -PathType Leaf
  if ($hasConverter) {
    $stagedHash = (Get-FileHash -LiteralPath $converterSource -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($stagedHash -ne $converterSHA256) { throw "Staged pt-converter SHA-256 mismatch: got $stagedHash, expected $converterSHA256 ($converterVersion). Delete $converterSource or rebuild with -BundleConverter." }
    Copy-Item $converterSource (Join-Path $stage "pt-converter.exe")
  }

  # Default installer embeds the ~2 MB WebView2 bootstrapper and runs it only if the
  # machine has no runtime. -BundleWebView2 ships the offline runtime instead, at ~+400 MB.
  $defines = @("/DROOT=$root", "/DAPPVERSION=$appVersion", "/DAPPVERSION_RESOURCE=$appVersionResource")
  if ($hasConverter) { $defines += "/DBUNDLE_CONVERTER" }
  if (-not $BundleWebView2) {
    Copy-Item $bootstrapperSource (Join-Path $stage "MicrosoftEdgeWebview2Setup.exe")
  }
  if ($BundleWebView2) {
    if (-not (Test-Path $webviewSource)) { throw "Bundled WebView2 runtime missing: $webviewSource. Stage the fixed runtime there, or drop -BundleWebView2 to build the online installer." }
    Copy-Item $webviewSource (Join-Path $stage "webview2") -Recurse
    # A runtime copied out of an installed EdgeWebView carries payload the app never
    # loads: ResiliencyLinks duplicates the whole tree, EBWebView is a local browser
    # profile (never ship it), Installer is the Edge updater, WidevineCdm is DRM, and
    # 167 of the 168 locale packs are dead weight for an English-only UI.
    $stagedWebview = Join-Path $stage "webview2"
    foreach ($prune in "ResiliencyLinks", "EBWebView", "Installer", "WidevineCdm") {
      $path = Join-Path $stagedWebview $prune
      if (Test-Path $path) { Remove-Item $path -Recurse -Force }
    }
    Get-ChildItem (Join-Path $stagedWebview "Locales") -File -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -ne "en-US.pak" } | Remove-Item -Force
    if (-not (Test-Path (Join-Path $stagedWebview "msedgewebview2.exe"))) {
      throw "Staged WebView2 runtime has no msedgewebview2.exe: $stagedWebview"
    }
    $defines += "/DBUNDLE_WEBVIEW2"
    Write-Host "Bundling the offline WebView2 runtime from $webviewSource" -ForegroundColor Yellow
  }

  # Portable layout for a zip: everything staged except the WebView2 bootstrapper. The
  # exe finds webview2\ and pt-converter.exe beside itself, so no installer is needed.
  if ($PortableDir) {
    if (Test-Path -LiteralPath $PortableDir) { Remove-Item -LiteralPath $PortableDir -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $PortableDir | Out-Null
    Get-ChildItem -LiteralPath $stage | Where-Object { $_.Name -ne "MicrosoftEdgeWebview2Setup.exe" } |
      Copy-Item -Destination $PortableDir -Recurse
  }

  # Drop any previous installer so a silent makensis failure cannot leave a stale one behind.
  Remove-Item -LiteralPath $setupOutput -Force -ErrorAction SilentlyContinue
  & $makensis $defines (Join-Path $root "build\nsis\labellabs.nsi")
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  if (-not (Test-Path -LiteralPath $setupOutput -PathType Leaf)) { throw "makensis succeeded but produced no installer: $setupOutput" }
  Write-Host "Wails installer built: $setupOutput" -ForegroundColor Green
}
finally {
  Pop-Location
  # The installer embeds the staged files; leaving ~400 MB of them behind helps nobody.
  if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
}
