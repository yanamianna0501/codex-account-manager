# Install the latest Windows release. Use -AddToPath to persist the user PATH.
param([switch]$AddToPath, [switch]$DryRun)

& {
    $ErrorActionPreference = 'Stop'
    $machine = $env:PROCESSOR_ARCHITEW6432
    if (!$machine) { $machine = $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($machine) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw "Unsupported Windows architecture: $machine" }
    }

    $base = 'https://github.com/yanamianna0501/codex-account-manager/releases/latest/download'
    $asset = "codex-account-manager-windows-$arch.exe"
    $dir = Join-Path $env:LOCALAPPDATA 'Programs\codex-account-manager'
    $dest = Join-Path $dir 'codex-account-manager.exe'
    if ($DryRun) {
        Write-Output "Download $base/$asset"
        Write-Output "Verify against $base/SHA256SUMS.txt"
        Write-Output "Install to $dest"
        return
    }

    $stage = Join-Path $dir ([guid]::NewGuid().ToString())
    [void][IO.Directory]::CreateDirectory($stage)
    try {
        $binary = Join-Path $stage $asset
        $sums = Join-Path $stage 'SHA256SUMS.txt'
        Write-Host "Downloading $asset..."
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $binary
        Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS.txt" -OutFile $sums

        $pattern = '^([0-9A-Fa-f]{64})\s+\*?' + [regex]::Escape($asset) + '$'
        $hashes = @(foreach ($line in Get-Content -LiteralPath $sums) {
            if ($line -cmatch $pattern) { $Matches[1] }
        })
        if ($hashes.Count -ne 1) { throw "Missing or ambiguous SHA-256 entry for $asset" }
        if ((Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash -ne $hashes[0]) {
            throw "SHA-256 mismatch for $asset"
        }
        if ([IO.File]::Exists($dest)) {
            [IO.File]::Replace($binary, $dest, (Join-Path $stage "previous.exe"))
        } else {
            [IO.File]::Move($binary, $dest)
        }
    } finally {
        Remove-Item -LiteralPath $stage -Recurse -Force
    }

    if ($AddToPath -or $env:CAM_ADD_TO_PATH -eq '1') {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (($userPath -split ';') -notcontains $dir) {
            $newPath = (@($userPath, $dir) | Where-Object { $_ }) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        }
    }
    if (($env:Path -split ';') -notcontains $dir) { $env:Path += ";$dir" }
    Write-Host "Verified SHA-256 and installed $dest"
    Write-Host 'Run codex-account-manager --open'
}
