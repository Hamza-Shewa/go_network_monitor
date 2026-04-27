# usage_monitor Release Notes

## Scope

- Live network telemetry with CPU and memory monitoring.
- Windows tray-based current status display.
- Local config persistence and repeatable Windows build output.

## Known Limits

- Tray shell visibility still needs a manual Windows desktop verification pass.
- Historical charts and long-term trend reporting are not included yet.
- Packet-loss probing is basic and may need refinement on unstable networks.

## Rollback Guidance

If a build or runtime regression appears:

1. Keep the last known-good `dist\usage_monitor.exe`.
2. Restore the previous `config.json` from the user's config directory if the new build changes behavior unexpectedly.
3. Rebuild with `build.ps1` only after the regression is isolated.
