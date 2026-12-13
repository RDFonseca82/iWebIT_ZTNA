param(
    [string]$IdSync = "",
    [string]$Repository = "RDFonseca82/iWebIT_ZTNA",
    [string]$Version = "latest"
)

$ErrorActionPreference = "Stop"
if ([string]::IsNullOrWhiteSpace($IdSync)) {
    $IdSync = Read-Host "IdSync da empresa"
}
if ([string]::IsNullOrWhiteSpace($IdSync)) {
    throw "IdSync is required."
}

if ($Version -eq "latest") {
    $release = Invoke-RestMethod -Headers @{ Accept = "application/vnd.github+json" } -Uri "https://api.github.com/repos/$Repository/releases/latest"
    $Version = $release.tag_name
}

$base = "https://github.com/$Repository/releases/download/$Version"
$temp = Join-Path ([System.IO.Path]::GetTempPath()) ("iwebit-ztna-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $temp | Out-Null
try {
    $msi = Join-Path $temp "iwebit-ztna_windows_amd64.msi"
    $checksums = Join-Path $temp "checksums.txt"
    Invoke-WebRequest -UseBasicParsing -Uri "$base/iwebit-ztna_windows_amd64.msi" -OutFile $msi
    Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $checksums

    $expected = ((Get-Content $checksums | Where-Object { $_ -match "iwebit-ztna_windows_amd64\.msi$" }) -split "\s+")[0]
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash.ToLowerInvariant()
    if ([string]::IsNullOrWhiteSpace($expected) -or $actual -ne $expected.ToLowerInvariant()) {
        throw "Windows MSI checksum validation failed."
    }

    $arguments = @("/i", $msi, "/qn", "/norestart", "IDSYNC=$IdSync")
    $process = Start-Process -FilePath "msiexec.exe" -ArgumentList $arguments -Wait -PassThru
    if ($process.ExitCode -ne 0) {
        throw "MSI installation failed with exit code $($process.ExitCode)."
    }

    $agentExecutable = Join-Path ${env:ProgramFiles} "iWebIT ZTNA\iwebit-ztna-client.exe"
    if (Test-Path -LiteralPath $agentExecutable) {
        Start-Process -FilePath $agentExecutable -WorkingDirectory (Split-Path -Parent $agentExecutable)
    }

    Write-Host "Installed iWebIT ZTNA Windows Agent from MSI."
    Write-Host "O agente será registado como pendente. Um administrador deve associá-lo a uma gateway no Portal antes de poder iniciar sessão."
}
finally {
    Remove-Item -LiteralPath $temp -Recurse -Force -ErrorAction SilentlyContinue
}
