$ErrorActionPreference = 'Stop'

if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -and $env:PROCESSOR_ARCHITEW6432 -ne 'AMD64') {
    throw 'CFAS installer requires Windows x64.'
}

$base = $env:CFAS_RELEASE_URL
if (-not $base) { $base = 'https://github.com/evesfect/cfas/releases/latest/download' }
$dest = $env:CFAS_INSTALL_DIR
if (-not $dest) { $dest = Join-Path $env:LOCALAPPDATA 'CFAS\bin' }
$asset = 'cfas-windows-amd64.zip'
$work = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $work | Out-Null
try {
    $sums = Join-Path $work 'SHA256SUMS'
    $archive = Join-Path $work $asset
    Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $archive
    $pattern = '^([a-fA-F0-9]{64})\s+' + [regex]::Escape($asset) + '$'
    $entry = @(Get-Content -LiteralPath $sums | Where-Object { $_ -match $pattern })
    $actual = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash
    if ($entry.Count -ne 1 -or ($entry[0] -split '\s+')[0] -ne $actual) {
        throw "SHA-256 mismatch for $asset."
    }

    $stage = Join-Path $work 'unpacked'
    Expand-Archive -LiteralPath $archive -DestinationPath $stage
    $bins = 'cfas.exe', 'workreg.exe', 'validator.exe' | ForEach-Object { Join-Path $stage $_ }
    foreach ($bin in $bins) {
        if (-not (Test-Path -LiteralPath $bin -PathType Leaf)) { throw "Missing release file: $bin" }
    }
    New-Item -ItemType Directory -Path $dest -Force | Out-Null
    Copy-Item -LiteralPath $bins -Destination $dest -Force

    if (-not $env:CFAS_INSTALL_DIR) {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (($userPath -split ';') -notcontains $dest) {
            $updatedPath = (@($userPath, $dest) | Where-Object { $_ }) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $updatedPath, 'User')
        }
        Write-Output 'Open a new terminal to use CFAS.'
    }
    Write-Output "Installed CFAS to $dest"
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
