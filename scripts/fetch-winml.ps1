# Fetch the pinned Windows ML (ONNX Runtime) win-x64 natives and their license notices.
# Usage: scripts/fetch-winml.ps1 [-OutDir <dir>]   (default: build\winml\win-x64)
# Writes the output directory to the pipeline. Idempotent. Keep hashes in sync with fetch-winml.sh.
param([string]$OutDir)
$ErrorActionPreference = "Stop"
Set-StrictMode -Version 2.0
# Windows PowerShell 5.1 can default to TLS 1.0/1.1, which NuGet rejects.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$ProgressPreference = "SilentlyContinue"
Add-Type -AssemblyName System.IO.Compression.FileSystem

$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
if (-not $OutDir) { $OutDir = Join-Path $root "build\winml\win-x64" }

$version = "2.5.96"
$nupkgUrl = "https://api.nuget.org/v3-flatcontainer/microsoft.windows.ai.machinelearning/$version/microsoft.windows.ai.machinelearning.$version.nupkg"
$nupkgSHA256 = "35d6e84feb4142e8cecaf36704fa3ab0fc8251d892850fb80e8341f7d09653a3"
# Members under runtimes/win-x64/native/.
$natives = [ordered]@{
  "onnxruntime.dll"                          = "f4904f839c48216fa98c83847a9eb8ded25e3258105630cad98916329a0538ef"
  "DirectML.dll"                             = "82c6e345cc62a9d1e06874aac4e3e1f990432a2baeae5888477933e26b2c0894"
  "Microsoft.Windows.AI.MachineLearning.dll" = "8205a572b36423860a7a584e67d6c4f2dd2ece497ab8a3c82129c114fb6d7be0"
}
# Redistribution notices at the package root; covered by the nupkg hash.
$notices = @("license.txt", "ThirdPartyNotices.txt")

function Get-Sha256([string]$path) { (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() }

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$OutDir = (Resolve-Path -LiteralPath $OutDir).Path

$complete = $true
foreach ($name in $natives.Keys) {
  $p = Join-Path $OutDir $name
  if (-not (Test-Path -LiteralPath $p -PathType Leaf) -or (Get-Sha256 $p) -ne $natives[$name]) { $complete = $false }
}
foreach ($n in $notices) { if (-not (Test-Path -LiteralPath (Join-Path $OutDir $n) -PathType Leaf)) { $complete = $false } }
if ($complete) { $OutDir; return }

$cacheDir = if ($env:WINML_CACHE_DIR) { $env:WINML_CACHE_DIR } else { Join-Path (Split-Path -Parent $OutDir) ".cache" }
New-Item -ItemType Directory -Force -Path $cacheDir | Out-Null
$nupkg = Join-Path $cacheDir "winml-$version.nupkg"

if (-not (Test-Path -LiteralPath $nupkg -PathType Leaf) -or (Get-Sha256 $nupkg) -ne $nupkgSHA256) {
  $tmp = "$nupkg.download"
  try {
    for ($attempt = 1; ; $attempt++) {
      try { Invoke-WebRequest $nupkgUrl -OutFile $tmp -UseBasicParsing; break }
      catch {
        if ($attempt -ge 3) { throw "Download failed after $attempt attempts ($nupkgUrl): $($_.Exception.Message)" }
        Write-Warning "Download attempt $attempt failed: $($_.Exception.Message). Retrying."
        Start-Sleep -Seconds (5 * $attempt)
      }
    }
    $got = Get-Sha256 $tmp
    if ($got -ne $nupkgSHA256) { throw "Windows ML nupkg SHA-256 mismatch: got $got, expected $nupkgSHA256" }
    Move-Item -LiteralPath $tmp -Destination $nupkg -Force
  }
  finally { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
}

$extract = Join-Path $cacheDir ("extract." + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $extract | Out-Null
$zip = [System.IO.Compression.ZipFile]::OpenRead($nupkg)
try {
  $members = @{}
  foreach ($name in $natives.Keys) { $members["runtimes/win-x64/native/$name"] = $name }
  foreach ($n in $notices) { $members[$n] = $n }
  foreach ($entryName in $members.Keys) {
    $entry = $zip.GetEntry($entryName)
    if (-not $entry) { throw "Windows ML nupkg has no member $entryName" }
    [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, (Join-Path $extract $members[$entryName]), $true)
  }
}
finally { $zip.Dispose() }

try {
  foreach ($name in $natives.Keys) {
    $src = Join-Path $extract $name
    $got = Get-Sha256 $src
    if ($got -ne $natives[$name]) { throw "$name SHA-256 mismatch: got $got, expected $($natives[$name])" }
  }
  foreach ($n in ($natives.Keys + $notices)) {
    Move-Item -LiteralPath (Join-Path $extract $n) -Destination (Join-Path $OutDir $n) -Force
  }
}
finally { Remove-Item -LiteralPath $extract -Recurse -Force -ErrorAction SilentlyContinue }
$OutDir
