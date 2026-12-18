# Changelog

All notable changes to GeoView (GeoPulse) are listed here. Versions follow
[Semantic Versioning](https://semver.org/): MAJOR for changes that need you to
do something on upgrade (a config or data migration you must run, a removed
feature), MINOR for new features, PATCH for fixes. The current version is in
the `VERSION` file.

## [Unreleased]

- Notes on VPN connections: type your own note on each connection in the VPN
  connections report (e.g. the VPN app's server name, "Proton US-MI#7");
  shown in Location history and the CSV download.

## [1.1.0] - 2026-12-18

- Locations include the state or province: "VPN: Chicago, Illinois, US" in
  the top bar, region agents, location history and the VPN report.
- Build date and time in the Admin version badge ("Version 1.1.0 · build
  abc1234 · 2026-12-18 08:30"), set when the server is built.
- "VPN: London, GB" location badge in the top bar: where this PC's connection
  appears to be (the local agent follows the VPN), refreshed every minute.
- Audit log filter by kind of entry (e.g. only VPN connections); shows the
  newest 200.
- VPN connections report (Admin → Region agents → Location history, or click
  the "VPN:" badge in the top bar): totals per location (connections, total
  time, share, longest), every connection with how long it lasted, a period
  picker and CSV download.
- Location history also records VPN reconnects: same city, new IP address.
- Admin tables sort by date, newest first (Region agents by last seen); click
  a column heading to sort by it, again to reverse.
- Location history in Admin → Region agents (and the audit log): when each
  VPN location was connected and for how long.
- Version badge next to the Admin heading (version, build commit, and
  "modified" for uncommitted changes).

## [1.0.0] - 2026-12-12

First complete release: all ten phases of the build plan.

- **Wall:** multi-view wall at `/` using each site's own embedded player.
- **Monitoring:** targets from pasted URLs (YouTube, Facebook, Instagram,
  TikTok, Vimeo, X, Twitch), YouTube Data API and Meta Graph checks, region
  restriction matrix, oEmbed and Twitch Helix checks.
- **Runs:** job queue with per-platform token buckets and a re-check floor
  (15 minutes by default, never below 5).
- **Region agents:** local agent and Fly.io agents, HMAC-signed requests,
  reachability and screenshot render checks.
- **Dashboard, schedules and alerts:** world map and charts, cron schedules,
  email, Discord and Slack alerts.
- **Hardening:** retention job, CSV/JSON export, database backup download,
  audit log, tests across Go, Python and Node.
- **Schedules:** "Every 12 hours" preset.
- **Port 8088:** the server listens on 8088 by default (8080 clashed with
  another local app); `start.cmd` checks it is GeoView answering.
- **Versioning:** `VERSION` file, build commit shown in the footer, Admin,
  `/healthz`, `version` commands and on region agents.
