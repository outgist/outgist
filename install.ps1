<#
.SYNOPSIS
  Install sqz from GitHub Releases on Windows.

.DESCRIPTION
  irm https://raw.githubusercontent.com/sqz-dev/sqz/main/install.ps1 | iex

  Environment overrides:
    SQZ_REPO          GitHub owner/repo (default: sqz-dev/sqz)
    SQZ_VERSION       tag such as v0.1.0 (default: latest release)
    SQZ_INSTALL_DIR   target directory (default: %LOCALAPPDATA%\Programs\sqz)
#>
$ErrorActionPreference = "Stop"

$repo = if ($env:SQZ_REPO) { $env:SQZ_REPO } else { "sqz-dev/sqz" }
$version = if ($env:SQZ_VERSION) { $env:SQZ_VERSION } else { "latest" }
$installDir = if ($env:SQZ_INSTALL_DIR) { $env:SQZ_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\sqz" }

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { "amd64" }
  "ARM64" { "arm64" }
  default { throw "sqz install: unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

if ($version -eq "latest") {
  $tag = (Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/$repo/releases/latest" -MaximumRedirection 0 -ErrorAction SilentlyContinue).Headers.Location
  if (-not $tag) {
    throw "sqz install: could not resolve the latest release for $repo"
  }
  $tag = ($tag -split "/")[-1]
} else {
  $tag = $version
}

$verNoV = $tag.TrimStart("v")
$asset = "sqz_${verNoV}_windows_${arch}.zip"
$base = "https://github.com/$repo/releases/download/$tag"
$url = "$base/$asset"
Write-Host "sqz install: downloading $url"

$tmp = Join-Path $env:TEMP ("sqz-install-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  $zip = Join-Path $tmp $asset
  Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $zip

  # Best-effort checksum verification.
  try {
    $sums = Join-Path $tmp "checksums.txt"
    Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $sums
    $want = (Get-Content $sums | Where-Object { $_ -match " $([regex]::Escape($asset))$" } | ForEach-Object { ($_ -split "\s+")[0] } | Select-Object -First 1)
    if ($want) {
      $got = (Get-FileHash -Algorithm SHA256 $zip).Hash.ToLower()
      if ($got -ne $want.ToLower()) { throw "checksum mismatch for $asset" }
    }
  } catch {
    Write-Warning "sqz install: checksum verification skipped ($($_.Exception.Message))"
  }

  Expand-Archive -Path $zip -DestinationPath $tmp -Force
  $bin = Get-ChildItem -Path $tmp -Recurse -Filter "sqz.exe" | Select-Object -First 1
  if (-not $bin) { throw "sqz.exe not found in archive" }

  New-Item -ItemType Directory -Force -Path $installDir | Out-Null
  $dest = Join-Path $installDir "sqz.exe"
  Copy-Item $bin.FullName $dest -Force
  Write-Host "sqz install: installed to $dest"

  $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
  if (($userPath -split ";") -notcontains $installDir) {
    $newPath = if ([string]::IsNullOrEmpty($userPath)) { $installDir } else { "$userPath;$installDir" }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    Write-Host "sqz install: added $installDir to your user PATH (open a new terminal to pick it up)"
  }
  & $dest --version
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
