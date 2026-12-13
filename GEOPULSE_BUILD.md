# GeoPulse — Build Spec for Claude Code

> Feed this whole file to Claude Code from the project root: `D:\apps\GeoPulse`.
> Suggested first message: *"Read GEOPULSE_BUILD.md and build the project phase by phase. Stop after each phase so I can test it."*

## 1. What GeoPulse is

GeoPulse is a multi-region **availability and health monitor** for my own social media channels and videos (YouTube first, then Facebook Pages, then TikTok, Vimeo, X, Instagram and Twitch). It answers:

- Is this channel/video/page live, public and playable?
- Is it blocked or restricted in any country?
- Does the page load correctly from different regions of the world (US, EU, Asia, South America)?
- Did anything change since the last check (went private, got region-blocked, embed disabled, removed)?

### Hard rules (enforce in code, document in the README)
- **No view or engagement inflation.** No playing videos, no repeated loads to raise counts, no liking, subscribing, commenting or sharing.
- **No IP rotation to simulate audiences.** Regional checks come from a fixed small set of region agents, one request per check.
- **No account creation or login automation.** Use only official API keys/tokens that I provide.
- A minimum re-check interval per target + region (default 15 min, floor 5 min) is enforced server-side and can't be disabled from the UI.

## 2. Architecture

```
┌───────────────────────────── My machine (Docker Compose) ─────────────────────────────┐
│  geopulse-server (Go)                                                                  │
│   ├─ Web UI: HTMX + Alpine.js + AG Grid  (/, /run, /targets, /admin)                   │
│   ├─ REST/JSON API (/api/...)                                                          │
│   ├─ Scheduler + job queue + worker pool                                               │
│   ├─ SQLite (modernc.org/sqlite, no CGO)                                               │
│   └─ Calls → local "api-checker" (Python) + remote region agents over HTTPS            │
│  api-checker (Python/FastAPI) – YouTube Data API, Meta Graph API, oEmbed calls         │
└────────────────────────────────────────────────────────────────────────────────────────┘
                 │ HTTPS + HMAC-signed requests
   ┌─────────────┼──────────────┬──────────────┬──────────────┐
   ▼             ▼              ▼              ▼              ▼
 agent (iad)   agent (lhr)   agent (fra)   agent (sin)   agent (gru)    ← Fly.io Machines
 Go + Node/Playwright in one Docker image; auto-stop when idle
```

- **API-level checks** (status, region restrictions, metadata) don't depend on location, so they run once centrally in `api-checker`.
- **Network-level checks** (reachability, latency, page render) run on each **region agent**.

## 3. Tech stack

| Layer | Choice |
|---|---|
| Server | Go 1.23+, `net/http` + `chi`, `html/template`, `robfig/cron/v3`, `modernc.org/sqlite` |
| UI | HTMX 2, Alpine.js 3, AG Grid Community (CDN), Chart.js for charts, Leaflet + GeoJSON for the world map |
| API checker | Python 3.12, FastAPI, httpx, `google-api-python-client` |
| Region agent | Go HTTP service + Node 20 + Playwright (Chromium) in one image based on `mcr.microsoft.com/playwright` |
| Deployment | Docker Compose locally; Fly.io for agents (`fly.toml`, multi-region deploy script) |
| Auth | Admin login (bcrypt), secure session cookie, CSRF tokens; HMAC-SHA256 shared secret between server and agents |
| Secrets | API keys encrypted at rest with AES-GCM; master key from `GEOPULSE_MASTER_KEY` env var |

## 4. Targets (inputs)

The `/run` page and the targets page take one item per line, auto-detected:

| Input | Example | Resolves to |
|---|---|---|
| YouTube channel name | `Mammoth Club` | `search.list` (type=channel) → show top 5 matches → I confirm one → channel ID saved |
| YouTube handle / channel URL / ID | `@mammothclub`, `youtube.com/channel/UC...` | channel ID (`channels.list?forHandle=`) |
| YouTube video URL / ID / Shorts | `youtu.be/xyz`, `youtube.com/shorts/xyz` | video ID |
| YouTube playlist | `youtube.com/playlist?list=...` | expands to its videos |
| Facebook Page | `facebook.com/MammothClub` or Page ID | Page (needs a connected Page token, see §7) |
| Facebook video / reel URL | `facebook.com/watch/?v=...`, `facebook.com/reel/...`, `fb.watch/...` | video ID |
| TikTok, Vimeo, X, Instagram, Twitch URL | | platform + ID via oEmbed |

Each line shows a detection badge (e.g. "YouTube · video") before running. Targets can be tagged and grouped (e.g. "Mammoth Club – all").

## 5. Check types

### 5.1 YouTube (central, `api-checker`)
- `videos.list` (part=status,contentDetails,snippet,statistics,liveStreamingDetails):
  privacyStatus, uploadStatus, embeddable, madeForKids, `contentDetails.regionRestriction.allowed/blocked`, `contentRating.ytRating` (age gate), live state, read-only snapshot of view/like/comment counts.
- **Geo matrix:** turn regionRestriction into a per-country table (ISO-3166 list) with available/blocked status, with no network calls needed.
- **Channel sweep:** `channels.list` → uploads playlist → `playlistItems.list` → last N videos (configurable) → `videos.list` in batches of 50.
- **Quota tracker:** count units per call (videos.list = 1, search.list = 100, etc.), show usage against the daily 10,000-unit default, and warn at 80%.

### 5.2 Facebook (central, `api-checker`)
- **Public posts and videos (no token):** Meta oEmbed (`/oembed_video`, `/oembed_post`, `/oembed_page`) confirms a public URL resolves and is embeddable. Respect the tokenless rate limit (1,000 requests/hour per endpoint) with a token bucket.
- **My own Page (Page access token):**
  - `GET /{page-id}?fields=name,link,is_published,fan_count,followers_count`
  - `GET /{page-id}/videos?fields=id,title,permalink_url,created_time,published,status,length,embeddable` (paginate)
  - `GET /{video-id}?fields=status` → `video_status` (ready / processing / expired / error) and the phase statuses
  - Optional: `GET /{video-id}/video_insights` (read-only) for a views snapshot
  - Flag: unpublished, not ready, not embeddable, error, or missing from the Page list.
- Page sweep mirrors the YouTube channel sweep: check the latest N videos and reels on the Page.

### 5.3 Other platforms (central)
oEmbed endpoints: TikTok (`https://www.tiktok.com/oembed`), Vimeo (`https://vimeo.com/api/oembed.json`), X (`https://publish.twitter.com/oembed`), Instagram (Meta oEmbed). Twitch: Helix API if a client ID/secret is configured, otherwise reachability only.

### 5.4 Regional checks (on each agent)
- **Reachability:** a single HTTP GET of the public URL; record status code, final URL after redirects, TTFB, total time, TLS info, and whether the body contains "unavailable" markers (per-platform string list kept in config).
- **Page render (Playwright):** one headless load with **all media requests aborted** (`route` blocks `*.googlevideo.com`, `video.*.fbcdn.net`, `.m3u8/.mp4/.ts/.webm`) and autoplay disabled. Record load time, console errors, consent-wall detection, "video unavailable / not available in your country" detection, and a full-page screenshot (JPEG, quality 60) uploaded back to the server.
- The agent reports its own public IP, country, city and Fly region (looked up once at boot from `FLY_REGION` plus an IP-geo call).

## 6. Concurrency and jobs
- A Go worker pool with configurable parallelism (default 4, max 16).
- Per-platform token-bucket rate limits (configurable in Admin).
- **Batch runs:** paste many lines → one Job with many Tasks (target × region × check type). Live progress over SSE (`hx-ext="sse"`), with cancel and retry-failed buttons.
- Enforce the minimum re-check interval (see §1); skipped tasks show "skipped – too soon".
- Jobs survive a restart (tasks persisted in SQLite with status queued/running/done/failed/skipped).

## 7. Pages

### `/` Dashboard
- KPI tiles: targets monitored, checks in the last 24h, % healthy, regions online, YouTube quota used today, Meta calls this hour.
- AG Grid **Latest status**: one row per target with a column per region (green/amber/red cells), platform, last checked and issue summary. Grouping by tag, CSV export.
- AG Grid **Checks by region / IP**: count of checks per agent region and public IP over a selectable time range.
- Charts: checks per region over time, latency per region (p50/p95), failures over time.
- World map for a selected video showing the YouTube geo matrix (blocked countries in red).
- Row click → drawer with history, screenshots per region and raw JSON.

### `/run`
Multi-line input with detection badges, region multi-select, check-type checkboxes, concurrency slider, and buttons for "Run now" and "Save as schedule".

### `/targets`
CRUD for targets, groups and tags, and per-target schedules.

### `/admin` (login required)
- **Credentials:** YouTube Data API key; Meta App ID / App Secret; Facebook Page access tokens (list of Pages with token expiry shown and a "test token" button); optional Twitch client ID/secret. All encrypted at rest and never shown again after saving (show last 4 chars).
- **Region agents:** list with URL, region, public IP, version, health (ping every 60 s), enable/disable, plus a "Deploy instructions" panel showing the `fly` commands.
- **Limits:** concurrency, per-platform rate limits, minimum re-check interval (≥ 5 min), YouTube quota alarm %.
- **Schedules:** cron expressions per target or group.
- **Alerts:** SMTP email, Discord webhook and Slack webhook. Rules: video became unavailable / private / region-blocked / embed disabled / render failed in ≥ N regions / Page token expiring in < 7 days.
- **Data:** retention days for results and screenshots, JSON/CSV export, DB backup download.
- **Users:** admin password change; optional second read-only viewer account.
- **Audit log** of admin changes.

## 8. Data model (SQLite)

```
users(id, username, password_hash, role, created_at)
settings(key, value_encrypted, updated_at)
credentials(id, platform, label, secret_encrypted, meta_json, expires_at, created_at)
targets(id, platform, kind, external_id, url, display_name, tags, enabled, created_at)
target_groups(id, name) ; target_group_members(group_id, target_id)
agents(id, name, base_url, region, public_ip, country, city, version, enabled, last_seen_at)
schedules(id, target_id NULL, group_id NULL, cron, check_types, regions, enabled)
jobs(id, source, status, created_at, finished_at)
tasks(id, job_id, target_id, agent_id NULL, check_type, status, attempts, error, created_at, finished_at)
check_results(id, task_id, target_id, agent_id NULL, region, public_ip, check_type, status,
              http_code, latency_ms, details_json, screenshot_path, created_at)
alerts(id, rule, target_id, payload_json, sent_at, channel)
audit_log(id, user_id, action, details_json, created_at)
```
Use migrations (`pressly/goose` or embedded SQL files).

## 9. Agent ↔ server protocol
- `POST /check` body `{task_id, url, platform, check_types[], timeout_ms}` → result JSON plus optional screenshot (multipart).
- `GET /health` → `{region, public_ip, country, version, uptime}`.
- Every request carries `X-GeoPulse-Timestamp` and `X-GeoPulse-Signature` = HMAC-SHA256(secret, timestamp + body). Reject anything with clock skew over 60 s.
- The agent refuses URLs whose host isn't on an allowlist of supported platform domains (to prevent SSRF/abuse).

## 10. Project layout

```
GeoPulse/            (D:\apps\GeoPulse)
  cmd/server/main.go
  cmd/agent/main.go
  internal/{config,http,auth,store,migrations,queue,scheduler,checks,agents,alerts,crypto,parse}
  web/templates/{layout,dashboard,run,targets,admin,partials}/*.html
  web/static/{css,js}/
  workers/api-checker/ (FastAPI app, requirements.txt, Dockerfile)
  workers/render/      (Node + Playwright script used by the agent)
  deploy/agent.Dockerfile
  deploy/fly.toml
  deploy/deploy-agents.ps1 and deploy-agents.sh   (create app, set secrets, scale to regions)
  docker-compose.yml   (server + api-checker; optional local agent)
  Makefile / Taskfile.yml
  README.md
```

## 11. Fly.io agent deployment
- One Fly app, e.g. `geopulse-agents`, with one Machine per region: `iad` (US East), `lax` (US West), `lhr` (London), `fra` (Frankfurt), `sin` (Singapore), `syd` (Sydney), `gru` (São Paulo). Regions are configurable.
- VM size `shared-cpu-1x`, 1 GB RAM (Chromium needs it).
- `auto_stop_machines = "stop"`, `auto_start_machines = true`, `min_machines_running = 0` so agents cost almost nothing when idle. The server's health ping should **not** wake stopped machines: mark them "sleeping", not "down".
- Secrets: `fly secrets set GEOPULSE_AGENT_SECRET=...`.
- The deploy script runs `fly launch --no-deploy` (first time), `fly deploy`, then `fly scale count 1 --region <each>`, and prints each agent URL to paste into Admin.

## 12. Build phases (stop after each one for me to test)
1. **Skeleton:** Go server, SQLite + migrations, admin login, layout with HTMX/Alpine/AG Grid, Docker Compose.
2. **YouTube API checks:** api-checker service, credentials in Admin, target parsing incl. channel-name search and confirm, video and channel-sweep checks, results grid.
3. **Jobs and concurrency:** queue, worker pool, rate limits, re-check floor, `/run` with SSE progress.
4. **Region agent:** agent binary + Playwright render (media blocked), local agent in Compose, HMAC auth.
5. **Fly.io deploy:** Dockerfile, fly.toml, deploy scripts, agent registration in Admin.
6. **Facebook:** oEmbed (tokenless) + Page token checks, Page sweep.
7. **Dashboard:** KPIs, charts, world map, drill-down drawer.
8. **Schedules and alerts.**
9. **Other platforms** (TikTok, Vimeo, X, Instagram, Twitch).
10. **Hardening:** tests, retention jobs, backup/export, README.

## 13. Testing requirements
- Unit tests: input parsing/detection for every URL format above, regionRestriction → country matrix, token bucket, re-check floor, HMAC signing.
- Integration tests using recorded API fixtures (no live keys in CI).
- `make dev` runs everything locally with a local agent so I can test without Fly.io.

## 14. README must include
- Windows setup (Docker Desktop, Go, Node, Python) and `make dev`.
- How to get the YouTube Data API key, the Meta app and Page token, and how to deploy agents to Fly.io (copy from the setup section I keep separately).
- The hard rules from §1.
