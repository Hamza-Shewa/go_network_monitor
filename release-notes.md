# usage_monitor Release Notes

## Scope

- Tray icon with live speed; its menu shows network, latency, CPU, memory and GPU.
- Window with a live graph, history of up to 30 days, usage per app, alerts and system load.
- Background service that records traffic per app and keeps history.
- Pop-up when an app uses the network for the first time.

## Use

| Command | What it does |
| --- | --- |
| `usage_monitor` | Starts the tray. Starting it again opens the window. |
| `usage_monitor install` | Installs, updates or repairs the background service. Needs an administrator. When the new version does not start, the old one is put back. |
| `usage_monitor uninstall` | Removes the service. Asks before deleting history. |
| `usage_monitor demo` | Tray and window with made-up traffic. Needs no service. |

The tray menu also installs, repairs and removes the service. Without the service the tray
works, but there is no history, no usage per app and no alerts.

Files:

- Program of the service: `C:\Program Files\UsageMonitor`
- History and service log: `C:\Program Files\UsageMonitor\data` (administrators only)
- Settings: `%APPDATA%\usage_monitor\config.json`
- Logs of the tray and window: `%LOCALAPPDATA%\usage_monitor`

## Known Limits

- Everyone who signs in to this PC can see the traffic of all its apps.
- The sum over all apps is a little lower than the adapter total, because packet
  headers and resent data are not counted.
- When the PC is very busy, Windows can drop trace events. That traffic is missing
  from the history without a notice.
- When history turns out to be damaged, what was not saved yet is lost too. That is
  about a minute, or more when saving failed before.
- Invisible characters are left out of app names, so that a program cannot disguise
  itself. Some Arabic and Persian names may look slightly different.
- VPN traffic shows up under the app and again under the VPN program.
- An app that updates into a new folder counts as a new app and raises an alert.
- The window needs the Microsoft Edge WebView2 Runtime, which is part of Windows 11.
- Packet loss is measured with connection attempts, not with ping.

## Rollback Guidance

1. Run `usage_monitor uninstall` and keep the history when asked.
2. Start the earlier `usage_monitor.exe`. It reads the same `config.json`.
3. A damaged `config.json` is kept as `config.json.damaged`, a damaged `history.db`
   as `history.db.damaged-` and the date.
