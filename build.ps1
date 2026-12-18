param(
    [string]$Output = "dist\usage_monitor.exe"
)

$ErrorActionPreference = "Stop"

$outputDir = Split-Path -Parent $Output
if ($outputDir) {
    New-Item -ItemType Directory -Force -Path $outputDir | Out-Null
}

# windowsgui: the app lives in the tray, so it must not open a console window.
go build -trimpath -ldflags "-H windowsgui -s -w" -o $Output ./cmd/usage_monitor
if ($LASTEXITCODE -ne 0) {
    throw "go build failed with exit code $LASTEXITCODE"
}
