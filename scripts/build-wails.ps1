# Builds the Wails host for Windows, then stages the Windows ML runtime (onnxruntime.dll,
# DirectML.dll, Microsoft.Windows.AI.MachineLearning.dll) and its notices beside the exe.
param()
$ErrorActionPreference = "Stop"
Set-StrictMode -Version 2.0
$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$version = (Get-Content -Raw (Join-Path $root "package.json") | ConvertFrom-Json).version
# The update check reads GitHub Releases of owner/repo, derived from package.json "repository".
$repoUrl = (Get-Content -Raw (Join-Path $root "package.json") | ConvertFrom-Json).repository.url
if ($repoUrl -notmatch 'github\.com[/:]([A-Za-z0-9._-]+/[A-Za-z0-9._-]+?)(\.git)?/?$') { throw "package.json repository.url is not a github.com owner/repo URL" }
$releaseRepo = $Matches[1]
$outputDir = Join-Path $root "build\wails"
$output = Join-Path $outputDir "labellabs-wails.exe"
$frontendOutput = Join-Path $root "build\minified\src"
$embeddedFrontend = Join-Path $root "backend\internal\frontend\assets\app"
$hostPackage = Join-Path $root "backend\cmd\labellabs-wails"
$iconResource = Join-Path $hostPackage "rsrc_windows_amd64.syso"
$goVersion = (& go env GOVERSION)
if ($LASTEXITCODE -ne 0 -or -not $goVersion) { throw "go env GOVERSION failed; is Go installed and on PATH?" }
$goVersion = "$goVersion".Trim()
# The version is interpolated into -ldflags and the NSIS VERSIONINFO, so reject anything odd.
if ($version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') { throw "package.json version '$version' is not x.y.z[-prerelease]" }
$wailsVersion = "v3.1.0"

New-Item -ItemType Directory -Force -Path $outputDir | Out-Null
# bun resolves package.json from the working directory, so always run from the repo root.
Push-Location $root
try {
  & bun run minify
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  if (-not (Test-Path -LiteralPath $frontendOutput)) { throw "Minified frontend missing after bun run minify: $frontendOutput" }

  # Explorer, shortcuts and the taskbar read the icon from the exe's resources, not the
  # window icon set at runtime. go build links any .syso in the package, so stage one
  # for this build only. Run before GOOS/GOARCH are set so go-winres builds for the host.
  & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest none `
    --icon (Join-Path $root "build\icon.ico") --out (Join-Path $hostPackage "rsrc")
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

  # Go embed patterns cannot reach outside their package tree. Stage the generated
  # frontend beneath its embed package only for the duration of compilation so the executable
  # contains the complete HTML/CSS/JS application without duplicating source files.
  if (Test-Path $embeddedFrontend) { Remove-Item $embeddedFrontend -Recurse -Force }
  Copy-Item $frontendOutput $embeddedFrontend -Recurse -Force
  $env:CGO_ENABLED = "0"
  $env:GOOS = "windows"
  $env:GOARCH = "amd64"
  # Drop any previous exe so a failed build can never be mistaken for a fresh one.
  Remove-Item -LiteralPath $output -Force -ErrorAction SilentlyContinue
  Set-Location (Join-Path $root "backend")
  & go build -buildvcs=false -trimpath `
    -ldflags "-s -w -H windowsgui -X main.version=$version -X main.releaseRepo=$releaseRepo" `
    -o $output `
    .\cmd\labellabs-wails
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
finally {
  Pop-Location
  if (Test-Path $embeddedFrontend) { Remove-Item $embeddedFrontend -Recurse -Force }
  if (Test-Path $iconResource) { Remove-Item $iconResource -Force }
}

@{
  appVersion = $version
  goVersion = $goVersion
  wailsVersion = $wailsVersion
  webview2Deployment = "system"
} | ConvertTo-Json | Set-Content (Join-Path $outputDir "labellabs-wails.build.json") -Encoding utf8

# The runtime is no longer embedded in the exe; it must sit beside it (portable zip and installer).
$winmlDir = & (Join-Path $root "scripts\fetch-winml.ps1")
if (-not $winmlDir) { throw "fetch-winml.ps1 returned no directory" }
$winmlDir = @($winmlDir)[-1]
foreach ($name in "onnxruntime.dll", "DirectML.dll", "Microsoft.Windows.AI.MachineLearning.dll", "license.txt", "ThirdPartyNotices.txt") {
  Copy-Item -LiteralPath (Join-Path $winmlDir $name) -Destination (Join-Path $outputDir $name) -Force
}
Write-Host "Wails host built: $output" -ForegroundColor Green
