# Install Tuck on Windows. Verifies the release checksum before installing
# anything.
#
#   irm https://tuck.jokerapi.com/install.ps1 | iex
#
# Environment:
#   TUCK_VERSION=0.3.0          install this version instead of the latest
#   TUCK_BIN_DIR=C:\path\dir    where to put tuck.exe
#                               (default %LOCALAPPDATA%\Programs\tuck)
#   TUCK_NO_MODIFY_PATH=1       do not add that directory to your user PATH
#
# To also check build provenance, download the archive yourself and run
#   gh attestation verify <archive> --repo jokerapi-labs/tuck

# Everything runs inside this script block, so a partial download does nothing.
& {
  Set-StrictMode -Version 3
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  $repo = 'jokerapi-labs/tuck'
  $arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
  }

  $ver = $env:TUCK_VERSION
  if (-not $ver) {
    # The releases/latest page redirects to .../tag/vX.Y.Z; no API rate limit.
    $resp = Invoke-WebRequest -UseBasicParsing -Method Head -Uri "https://github.com/$repo/releases/latest"
    $final = if ($resp.BaseResponse.PSObject.Properties['ResponseUri']) { $resp.BaseResponse.ResponseUri } else { $resp.BaseResponse.RequestMessage.RequestUri }
    $ver = ("$final" -split '/tag/')[-1]
  }
  $ver = "$ver".TrimStart('v')
  if ($ver -notmatch '^[0-9A-Za-z.+-]+$') { throw "could not determine a valid version (got '$ver')" }

  $dir = $env:TUCK_BIN_DIR
  if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\tuck' }
  $base = "https://github.com/$repo/releases/download/v$ver"
  $name = "tuck_${ver}_windows_$arch.zip"
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('tuck-' + [IO.Path]::GetRandomFileName())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    Write-Host "downloading tuck $ver for windows/$arch"
    $zip = Join-Path $tmp $name
    $sums = Join-Path $tmp 'sums.txt'
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile $zip
    Invoke-WebRequest -UseBasicParsing -Uri "$base/tuck_${ver}_checksums.txt" -OutFile $sums

    $want = $null
    foreach ($line in Get-Content -LiteralPath $sums) {
      $f = $line -split '\s+', 2
      if ($f.Count -eq 2 -and ($f[1] -eq $name -or $f[1] -eq "*$name")) { $want = $f[0].ToLowerInvariant(); break }
    }
    if (-not $want) { throw "no checksum for $name in the release" }
    $got = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($got -ne $want) { throw "checksum mismatch for $name (expected $want, got $got)" }

    $x = Join-Path $tmp 'x'
    Expand-Archive -LiteralPath $zip -DestinationPath $x
    $exe = Join-Path $x 'tuck.exe'
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw 'archive does not contain tuck.exe' }

    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $dest = Join-Path $dir 'tuck.exe'
    $next = Join-Path $dir '.tuck.new.exe'
    Copy-Item -LiteralPath $exe -Destination $next -Force
    # A running tuck.exe cannot be overwritten, but it can be renamed.
    if (Test-Path -LiteralPath $dest) {
      Remove-Item -LiteralPath "$dest.old" -Force -ErrorAction SilentlyContinue
      Move-Item -LiteralPath $dest -Destination "$dest.old" -Force
    }
    Move-Item -LiteralPath $next -Destination $dest -Force
    Write-Host "installed tuck $ver to $dest"

    $key = (Get-Item -Path 'HKCU:').OpenSubKey('Environment', $true)
    try {
      $path = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
      $parts = @($path -split ';' | Where-Object { $_ })
      if ($parts -contains $dir) {
        Write-Host 'next: tuck setup'
      } elseif ($env:TUCK_NO_MODIFY_PATH) {
        Write-Host "$dir is not on your PATH; add it to your user Path, then run: tuck setup"
      } else {
        $joined = (@($dir) + $parts) -join ';'
        $key.SetValue('Path', $joined, [Microsoft.Win32.RegistryValueKind]::ExpandString)
        # Setting any user variable broadcasts the change to new terminals.
        [Environment]::SetEnvironmentVariable('TUCK_INSTALL_TMP', '1', 'User')
        [Environment]::SetEnvironmentVariable('TUCK_INSTALL_TMP', $null, 'User')
        $env:Path = "$dir;$env:Path"
        Write-Host "added $dir to your user PATH (TUCK_NO_MODIFY_PATH=1 skips this)"
        Write-Host 'next: tuck setup'
      }
    } finally { $key.Close() }
  } finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
  }
}
