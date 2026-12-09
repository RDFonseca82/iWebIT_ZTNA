param(
    [string]$ControlPlaneUrl = "",
    [string]$ConnectorKey = "",
    [string]$Repository = "RDFonseca82/iWebIT_ZTNA",
    [string]$Version = "latest"
)

$ErrorActionPreference = "Stop"
if ([string]::IsNullOrWhiteSpace($ControlPlaneUrl) -or [string]::IsNullOrWhiteSpace($ConnectorKey)) {
    throw "ControlPlaneUrl and ConnectorKey are required."
}

if ($Version -eq "latest") {
    $release = Invoke-RestMethod -Headers @{ Accept = "application/vnd.github+json" } -Uri "https://api.github.com/repos/$Repository/releases/latest"
    $Version = $release.tag_name
}

$base = "https://github.com/$Repository/releases/download/$Version"
$temp = Join-Path ([System.IO.Path]::GetTempPath()) ("iwebit-ztna-" + [guid]::NewGuid().ToString("N"))
$install = Join-Path $env:ProgramFiles "iWebIT\ZTNA"
New-Item -ItemType Directory -Force -Path $temp, $install | Out-Null
try {
    $zip = Join-Path $temp "iwebit-ztna_windows_amd64.zip"
    $checksums = Join-Path $temp "checksums.txt"
    Invoke-WebRequest -UseBasicParsing -Uri "$base/iwebit-ztna_windows_amd64.zip" -OutFile $zip
    Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $checksums

    $expected = ((Get-Content $checksums | Where-Object { $_ -match "iwebit-ztna_windows_amd64\.zip$" }) -split "\s+")[0]
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLowerInvariant()
    if ([string]::IsNullOrWhiteSpace($expected) -or $actual -ne $expected.ToLowerInvariant()) {
        throw "Windows client checksum validation failed."
    }

    Expand-Archive -LiteralPath $zip -DestinationPath $temp -Force
    Copy-Item -LiteralPath (Join-Path $temp "iwebit-ztna-client.exe") -Destination (Join-Path $install "iwebit-ztna-client.exe") -Force
    [Environment]::SetEnvironmentVariable("IWEBIT_ZTNA_CONTROL_PLANE_URL", $ControlPlaneUrl, "Machine")
    [Environment]::SetEnvironmentVariable("IWEBIT_ZTNA_CONNECTOR_KEY", $ConnectorKey, "Machine")
    Write-Host "Installed iWebIT ZTNA Windows client in $install"
    Write-Host "Start iwebit-ztna-client.exe to authenticate with password and MFA."
}
finally {
    Remove-Item -LiteralPath $temp -Recurse -Force -ErrorAction SilentlyContinue
}
