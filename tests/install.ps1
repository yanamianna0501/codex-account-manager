# Run in a fresh Windows PowerShell process. No network or persistent PATH changes.
$ErrorActionPreference = 'Stop'
$root = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
$env:LOCALAPPDATA = $root
$env:CAM_ADD_TO_PATH = '0'
$env:PROCESSOR_ARCHITEW6432 = ''
$env:PROCESSOR_ARCHITECTURE = 'ARM64'
$expectedAsset = 'codex-account-manager-windows-arm64.exe'
$expectedBase = 'https://github.com/yanamianna0501/codex-account-manager/releases/latest/download'
$dest = Join-Path $root 'Programs\codex-account-manager\codex-account-manager.exe'
$entry = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  $expectedAsset"
function Invoke-WebRequest {
    param([switch]$UseBasicParsing, $Uri, $OutFile)
    if ($Uri -ceq "$expectedBase/$expectedAsset") { [IO.File]::WriteAllText($OutFile, $payload) }
    elseif ($Uri -ceq "$expectedBase/SHA256SUMS.txt") { [IO.File]::WriteAllText($OutFile, $manifest) }
    else { throw "Unexpected URL $Uri" }
}
try {
    $env:PROCESSOR_ARCHITEW6432 = 'AMD64'
    $plan = & ./scripts/install.ps1 -DryRun
    if ($plan -notcontains "Download $expectedBase/codex-account-manager-windows-amd64.exe") { throw 'Wrong architecture' }
    if (Test-Path $root) { throw 'Dry run wrote files' }
    $env:PROCESSOR_ARCHITEW6432 = ''
    $payload = 'abc'
    $manifest = $entry
    Invoke-Expression (Get-Content -Raw ./scripts/install.ps1)
    & ./scripts/install.ps1
    if (($env:Path -split ';') -notcontains (Split-Path $dest)) { throw 'Missing session PATH' }
    foreach ($manifest in @("$entry.bak", "$entry`n$entry", $entry)) {
        if ($manifest -eq $entry) { $payload = 'corrupt' }
        try {
            & ./scripts/install.ps1
            throw 'Unexpected install success'
        } catch {
            if ($_.Exception.Message -notmatch 'SHA-256') { throw }
        }
        if ([IO.File]::ReadAllText($dest) -ne 'abc') { throw 'Previous install changed' }
    }
    Write-Host 'PowerShell installer tests passed'
} finally {
    if (Test-Path $root) { Remove-Item -LiteralPath $root -Recurse -Force }
}
