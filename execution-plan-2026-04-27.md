# Project Summary

Build `usage_monitor`, a Go-based network and system performance monitor that reports bandwidth usage, latency, packet loss, CPU, and memory in near real time, with Windows taskbar/tray visibility for current speed and usage.

# Goals, Non-Goals, Constraints

Goals:

- Provide live network telemetry with a responsive UI/state model.
- Show current network speed and usage in a Windows-visible surface.
- Monitor CPU and memory alongside network health for a single operational view.
- Keep the implementation testable and easy to extend.

Non-goals:

- Deep packet inspection or DPI classification.
- Full endpoint security or EDR features.
- Multi-host fleet management in the first release.

Constraints:

- Target Windows first for tray/taskbar integration.
- Keep the design compatible with future cross-platform expansion.
- Favor explicit boundaries between capture, aggregation, presentation, and persistence.

# Assumptions And Open Questions

- Assumption: the first deliverable is a local desktop app, not a client-server system.
- Assumption: near real-time updates are sufficient; sub-second UI refresh is not required everywhere.
- Assumption: packet-loss and latency metrics can be derived from active probes and interface counters where available.
- Decided (2026-12-18): the tray icon shows the speed now; text beside the clock comes later.
- Decided (2026-12-18): history charts are part of the app, recorded per app by a background service.

# Architecture And System Analysis

Domain model and bounded contexts:

- Telemetry collection: network interfaces, CPU, memory, probe results.
- Aggregation: normalize raw samples into display-ready metrics.
- Presentation: tray/taskbar UI, alert states, and live status text.
- Configuration: poll interval, selected interfaces, thresholds, and startup behavior.

Data model and key entities:

- `MetricSample`: timestamped CPU, memory, bandwidth, latency, packet-loss values.
- `InterfaceSnapshot`: per-interface traffic counters and status.
- `AlertRule`: threshold and severity for warning states.
- `AppConfig`: persisted user preferences and UI behavior.

API contracts and integration boundaries:

- Internal service interfaces should separate collectors from aggregators and UI rendering.
- If a local HTTP status endpoint is introduced later, keep it read-only and transport-only.

Security and authorization model:

- Single-user local app; no remote auth in v1.
- Treat any future local API as read-only by default and bind to localhost only.

Observability and operational readiness:

- Structured logs for startup, collector failures, and probe degradation.
- Health indicators for collector staleness and permission failures.
- Graceful shutdown for pollers, timers, and UI event loops.

Scalability and failure modes:

- Handle missing counters, permission denial, and transient interface resets without crashing.
- Avoid blocking UI updates on slow probes.
- Keep sampling and rendering decoupled so higher refresh rates do not destabilize collection.

# Delivery Plan By Phase

## Phase 1: Scope and foundation

Objective: define the product shape, finalize Windows-first behaviors, and establish the initial Go project structure.

Inputs:

- User requirements from `todo.txt`.
- Current empty Go module.

Task checklist:

- [x] Capture product scope and release assumptions [Owner: Backend] [Est: 0.5d]
- [x] Define initial bounded contexts and data entities [Owner: Backend] [Est: 0.5d]
- [x] Write the execution plan in the project root [Owner: Backend] [Est: 0.5d]
- [x] Confirm the Windows tray/taskbar presentation approach [Owner: Product/Backend] [Est: 0.5d]

Exit criteria:

- Scope is documented.
- Core entities and boundaries are identified.
- The execution plan exists in the repository root.

Risks:

- Taskbar expectations may be ambiguous and affect UI architecture.

## Phase 2: Core telemetry engine

Objective: collect stable network, CPU, and memory data on a fixed schedule.

Inputs:

- Runtime plan from Phase 1.
- Target OS telemetry APIs or Go libraries.

Task checklist:

- [x] Select telemetry libraries or native OS hooks [Owner: Backend] [Est: 1d]
- [x] Create the telemetry domain and service skeleton [Owner: Backend] [Est: 0.5d]
- [x] Implement network interface sampling [Owner: Backend] [Est: 1.5d]
- [x] Implement CPU and memory sampling [Owner: Backend] [Est: 1d]
- [x] Add latency probing strategy [Owner: Backend] [Est: 0.5d]
- [x] Add packet-loss probing strategy [Owner: Backend] [Est: 0.5d]
- [x] Normalize raw samples into `MetricSample` [Owner: Backend] [Est: 1d]

Exit criteria:

- Samples are collected on schedule.
- Telemetry failures are reported without process exit.

Risks:

- OS-specific APIs may require platform guards or elevated permissions.

## Phase 3: Aggregation, rules, and state

Objective: convert raw samples into a stable UI model with thresholds and alert states.

Inputs:

- Telemetry samples from Phase 2.

Task checklist:

- [x] Build aggregation service for current-speed and usage calculations [Owner: Backend] [Est: 1d]
- [x] Add alert evaluation for threshold breaches [Owner: Backend] [Est: 0.5d]
- [x] Model stale-data and degraded-state handling [Owner: Backend] [Est: 0.5d]
- [x] Define refresh cadence and smoothing strategy [Owner: Backend] [Est: 0.5d]

Exit criteria:

- A single state object can drive the UI.
- Alert transitions are deterministic.

Risks:

- Over-smoothing can hide spikes; under-smoothing can make the UI noisy.

## Phase 4: Windows presentation layer

Objective: surface live status in a Windows-friendly tray/taskbar experience.

Inputs:

- Aggregated state from Phase 3.

Task checklist:

- [x] Choose the desktop UI framework for Windows integration [Owner: Backend] [Est: 1d]
- [x] Implement tray icon and quick-status menu [Owner: Backend] [Est: 1.5d]
- [ ] Add taskbar-visible current speed and usage display (the tray icon shows speed; text beside the clock is not built) [Owner: Backend] [Est: 1.5d]
- [x] Render degraded/alert states clearly [Owner: Backend] [Est: 0.5d]
- [x] Wire user actions for pause, resume, and quit [Owner: Backend] [Est: 0.5d]

Exit criteria:

- The app is visible from the Windows shell.
- The current network state is readable at a glance.

Risks:

- Tray/taskbar APIs may vary by framework and Windows version.

## Phase 5: Configuration, persistence, and startup

Objective: make the app configurable and reliable across restarts.

Inputs:

- UI model and platform integration from previous phases.

Task checklist:

- [ ] Define config schema and defaults (probe target and poll interval only; adapters, thresholds and startup are missing) [Owner: Backend] [Est: 0.5d]
- [x] Persist user settings locally [Owner: Backend] [Est: 1d]
- [x] Add startup bootstrap and graceful shutdown [Owner: Backend] [Est: 1d]
- [x] Add logging for startup and collector lifecycle [Owner: Backend] [Est: 0.5d]

Exit criteria:

- Config survives restarts.
- Startup and shutdown are predictable.

Risks:

- Poor config validation can create hard-to-debug startup failures.

## Phase 6: Validation and release readiness

Objective: verify behavior, harden failure handling, and prepare the first release.

Inputs:

- Integrated application from Phases 2-5.

Task checklist:

- [x] Add unit tests for aggregation and threshold logic [Owner: Backend] [Est: 1d]
- [x] Add tests for telemetry failure fallback paths [Owner: Backend] [Est: 1d]
- [x] Add smoke checks for startup and shutdown [Owner: Backend] [Est: 0.5d]
- [x] Validate Windows packaging or distribution approach [Owner: Backend] [Est: 1d]
- [x] Prepare release notes and rollback guidance [Owner: Backend] [Est: 0.5d]

Exit criteria:

- Core behavior is covered by tests.
- A repeatable release path exists.

Risks:

- Platform packaging can become the longest-lead item if deferred too late.

# Engineering Checklist

- [x] Translate the todo into an execution plan [Owner: Backend] [Est: 0.5d]
- [x] Break the work into phases [Owner: Backend] [Est: 0.5d]
- [x] Break each phase into smaller tasks [Owner: Backend] [Est: 0.5d]
- [x] Add checklist syntax for tracking progress [Owner: Backend] [Est: 0.5d]
- [x] Store the plan in the project root [Owner: Backend] [Est: 0.5d]
- [x] Start Phase 2 implementation after Windows presentation choices are confirmed [Owner: Backend] [Est: 0.5d]
- [x] Validate the first telemetry sample loop [Owner: Backend] [Est: 0.5d]
- [x] Finish the telemetry engine spike and validate the sample loop [Owner: Backend] [Est: 1d]
- [x] Verify tray UI startup and shell visibility [Owner: Backend] [Est: 0.5d]
- [x] Add a repeatable Windows build script [Owner: Backend] [Est: 0.5d]
- [x] Fix tray icon payload for Windows systray [Owner: Backend] [Est: 0.5d]
- [x] Show usage in GB and add GPU telemetry to the shell summary [Owner: Backend] [Est: 1d]

# Review of 2026-12-18

These items were marked done but did not work. They do now:

- [x] GPU usage and memory (always showed 0).
- [x] Network totals (VPN traffic was counted twice; Mbps was too low by 5%).
- [x] Latency (failed checks counted as 0 ms) and packet loss, which also blocked updates for up to 10 seconds.
- [x] Stale-data handling (old numbers stayed on screen) and logging of collector failures.
- [x] Tray icon (each change leaked a handle and a temporary file) and shutdown with Ctrl+C.
- [x] Startup with a damaged config file.
- [x] Windows build (the app opened a console window).

# Phase 7: Traffic per app

- [x] Background service that records traffic per app
- [x] History per minute (7 days) and per hour (2 years)
- [x] Pop-up when an app uses the network for the first time
- [x] Window with live graph, history, apps, alerts and system load
- [x] Check the installed service on a real machine (100 MB download counted as 100.15 MB; history kept over an update; alert for an unknown program)

Not started:

- [ ] Block apps (firewall)
- [ ] Show the hosts and countries apps talk to
- [ ] Data limits
- [ ] List devices on the network
- [ ] Settings screen
- [ ] Speed as text beside the clock
- [ ] Start the tray with Windows
- [ ] Installer package

# Risk Register

- Windows shell integration may require a framework decision that affects all UI work.
- Telemetry accuracy may differ across adapters and privilege levels.
- Packet-loss and latency estimation can be misleading if probe strategy is too simple.
- Packaging and distribution may require extra tooling beyond the initial implementation.

# Test And Quality Strategy

- Unit test aggregation math, alert thresholds, and state transitions.
- Add collector fakes for error, timeout, and missing-interface scenarios.
- Add smoke tests for startup, refresh loop, and graceful shutdown.
- Keep `gofmt` and `go test ./...` as the baseline quality gate once code exists.

# Release And Rollout Plan

- Release to a single Windows machine first.
- Validate live metrics, tray visibility, and shutdown behavior before wider use.
- Keep rollback simple by preserving the previous binary and config schema.

# Post-Launch Iteration Plan

- Add interface selection and alert customization.
- Add auto-start and silent background mode if users need it.
- Expand platform support after Windows behavior is stable.
