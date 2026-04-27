param(
    [string]$Output = "dist\usage_monitor.exe"
)

$ErrorActionPreference = "Stop"

$outputDir = Split-Path -Parent $Output
if ($outputDir) {
    New-Item -ItemType Directory -Force -Path $outputDir | Out-Null
}

go build -o $Output ./cmd/usage_monitor