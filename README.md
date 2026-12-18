# GeoView

GeoView is a multi-view wall for a big screen: a grid of panels, each showing a live channel or page (news, markets, entertainment) through that site's own embedded player. You set the grid and the links in **Admin → Wall**, then open the wall full screen.

It grew out of GeoPulse, which is still included (Dashboard, Run and Targets pages). Internal names (the `geopulse` Go module, `GEOPULSE_*` settings in `.env`, the Docker service names) are unchanged so existing setups keep working.

## The wall

- **Open it:** sign in and go to `/` (or `/view`). A read-only viewer account can open the wall but not edit it, which suits a TV browser.
- **Set it up:** Admin → Wall. Choose 1–6 columns and 1–6 rows (up to 36 panels), give each panel a title and a link, reorder with ↑ ↓, and save. Links are checked when you save; nothing is saved if any link is wrong.
- **Loop:** tick **Loop** on a panel to start its video again when it ends, using the player's own loop option (a playlist repeats as a whole). It works for YouTube videos and playlists and for Vimeo; live streams don't end, and Twitch and web pages have no loop, so their box is greyed out. The box in the column header ticks or clears all of them.
- **Links that work:**
  - YouTube: a video, live video, Short or playlist link; a `/channel/UC…` link or `@handle` shows that channel's current live stream (`@handle` needs the YouTube API key in Admin → Credentials, 1 quota unit per save).
  - Twitch: `twitch.tv/<channel>` or `twitch.tv/videos/<id>`.
  - Vimeo: `vimeo.com/<number>` or a live event link.
  - Any other https page. Many sites (CNBC, most news homepages) refuse to be shown inside another page, so those panels stay blank; use the site's embed or widget link instead.
- **On the wall:**
  - Panels start muted (browsers only autoplay muted video). Click 🔈 on a panel, or press its number 1–9, to give it the sound; the others are muted. This works for YouTube and Vimeo; for Twitch and web pages use the player's own controls.
  - `M` or `0` mutes everything, `F` toggles full screen, `L` hides the labels and toolbar for an edge-to-edge picture, `Esc` shrinks an enlarged panel.
  - Each panel has ⤢ enlarge, ↻ reload and ↗ open-original buttons.
- Videos play in your own browser through the official players, exactly as if you opened each one yourself. GeoView doesn't sign in to any account, reload panels on a timer or run anything in the background.

## GeoPulse monitoring

GeoPulse checks whether my own social media channels, videos and pages are up and available in each region: YouTube first, then Facebook Pages, TikTok, Vimeo, X, Instagram and Twitch. It answers four questions:

- Is the channel, video or page live, public and playable?
- Is it blocked or restricted in any country?
- Does the page load correctly from the US, the EU, Asia and South America?
- Did anything change since the last check (went private, region-blocked, embed disabled, removed)?

The full spec is in [GEOPULSE_BUILD.md](GEOPULSE_BUILD.md).

## Hard rules

These rules are enforced in code, not only described here.

- **No view or engagement inflation.** The GeoPulse checks never play videos and never load a page repeatedly to raise its counts. (The wall plays only what you are watching, in your own browser.) It never likes, subscribes, comments or shares.
- **No IP rotation to simulate audiences.** Regional checks come from a small, fixed set of region agents, with one request per check.
- **No account creation or login automation.** GeoPulse only uses official API keys and tokens that you provide.
- **Minimum re-check interval.** Each target and region is checked at most once every 15 minutes by default. The server enforces a 5-minute floor that the UI can't turn off.

## Status

| Phase | What | State |
|---|---|---|
| 1 | Skeleton: Go server, SQLite and migrations, admin login, layout, Docker Compose | ✅ done |
| 2 | YouTube API checks: api-checker, credentials, input detection, channel search and confirm, video and channel-sweep checks, geo matrix, quota tracker | ✅ done |
| — | GeoView wall: Admin → Wall (grid + links), full-screen `/view` with sound focus, enlarge, labels toggle, keyboard shortcuts | ✅ done |
| 3 | Jobs and concurrency: persistent queue, worker pool, per-platform rate limits, re-check floor, `/run` with live progress (SSE), cancel and retry | ✅ done |
| 4 | Region agent: agent binary, Playwright render with media blocked, local agent in Compose, HMAC auth, optional visible browser window | ✅ done |
| 5 | Region agents on Fly.io: `fly.toml`, deploy script, one-click registration of every region, per-request region routing | ✅ done |
| — | Wall Loop: per-panel switch to replay a video or playlist when it ends | ✅ done |
| 6 | Facebook: Meta app and Page tokens in Admin, oEmbed public checks, Page sweep, video status, hourly Meta call budget | ✅ done |
| — | VPN location testing: the local agent follows this PC's IP country (`local-de` while a VPN app is set to Germany) | ✅ done |
| 7 | Dashboard: per-region status grid with tag grouping, activity and latency charts, YouTube geo world map, drill-down drawer | ✅ done |
| 8 | Schedules and alerts: cron schedules (Admin, or Save as schedule on Run), alerts by email, Discord and Slack | ✅ done |
| 9 | Other platforms: TikTok, Vimeo and X through public oEmbed, Instagram through the Meta app, Twitch through the Helix API | ✅ done |
| 10 | Hardening: retention job, JSON/CSV export, database backup download, README pass, more tests | ✅ done |

## Windows setup

1. Install the tools. Open a new terminal afterwards so PATH updates.
   ```powershell
   winget install GoLang.Go
   winget install Docker.DockerDesktop
   winget install Python.Python.3.12     # the api-checker
   winget install OpenJS.NodeJS.LTS      # the render worker
   ```
2. Create your `.env` file with fresh secrets. If you already have a `.env`, running this again only adds what's missing (such as `GEOPULSE_CHECKER_TOKEN`, `GEOPULSE_AGENT_SECRET` and `GEOPULSE_LOCAL_AGENT_URL`):
   ```powershell
   go mod tidy
   .\scripts\dev.ps1 init
   ```
   If PowerShell says "running scripts is disabled on this system", run `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` once, or call the script as `powershell -ExecutionPolicy Bypass -File .\scripts\dev.ps1 init`.
   Open `.env` and set `GEOPULSE_ADMIN_PASSWORD` (at least 10 characters, with at least one number and one special character). **Back up `GEOPULSE_MASTER_KEY`.** Without it, stored API keys and tokens can't be decrypted.
3. Run GeoPulse:
   - **With Docker:** `make dev`, or `.\scripts\dev.ps1 dev` if you don't have make. This starts the server, the api-checker and a local region agent. Then open http://localhost:8088.
   - **Without Docker, one step:** double-click `start.cmd` in the project folder (or run `.\start.cmd`). It opens the api-checker, agent and server in three windows and opens your browser once the server answers. If GeoView is already running it just opens the browser. Stop a service with Ctrl+C in its window.
   - **Without Docker, by hand:** run each command in its own terminal:
     ```powershell
     .\scripts\dev.ps1 checker    # api-checker on 127.0.0.1:8090 (creates a Python venv the first time)
     .\scripts\dev.ps1 agent      # region agent on 127.0.0.1:8081, renders with your installed Edge
     .\scripts\dev.ps1 run        # server on http://localhost:8088
     ```
     The database goes in `.\data\geopulse.db`.
4. Sign in with the admin username and password from `.env`. If you left the password empty, a generated one is printed in the server log once.
5. Go to **Admin → Credentials**, paste your YouTube Data API key and choose **Save & test**. Then add targets on the **Targets** page.

Other commands:

```powershell
.\scripts\dev.ps1 test                       # Go, api-checker and render-worker tests (no live key or browser needed)
go run ./cmd/server reset-password admin     # set a new password if you are locked out
```

## Starting automatically

`start.cmd` starts whatever isn't running (api-checker, local agent, server), so it's safe to run at any time. To start GeoView when you sign in to Windows, register it with Task Scheduler once:

```powershell
Register-ScheduledTask -TaskName "GeoView start" -Action (New-ScheduledTaskAction -Execute "D:\apps\GeoPulse\start.cmd" -WorkingDirectory "D:\apps\GeoPulse") -Trigger (New-ScheduledTaskTrigger -AtLogOn -User "$env:USERDOMAIN\$env:USERNAME")
```

Change the paths if the project lives elsewhere. Remove it with `Unregister-ScheduledTask -TaskName "GeoView start"`. Updates need a restart: Ctrl+C in the service's window, then `start.cmd` again (when the api-checker changed, restart that window too).

## Configuration (`.env`)

| Variable | Default | Notes |
|---|---|---|
| `GEOPULSE_MASTER_KEY` | — (required) | 32 bytes, base64. Encrypts credentials and settings with AES-GCM. The server refuses to start if it doesn't match the database. |
| `GEOPULSE_ADMIN_USER` / `GEOPULSE_ADMIN_PASSWORD` | `admin` / generated | Only used when the database has no users yet. |
| `GEOPULSE_CHECKER_TOKEN` | — (required) | Shared secret between the server and the api-checker, 16+ characters. |
| `GEOPULSE_API_CHECKER_URL` | `http://127.0.0.1:8090` | Docker Compose sets `http://api-checker:8090`. |
| `GEOPULSE_AGENT_SECRET` | — (required for regional checks) | HMAC secret shared by the server and every region agent, 32+ characters. Without it regional checks are skipped. |
| `GEOPULSE_LOCAL_AGENT_URL` | — | The agent on this machine, registered automatically as "Local agent". `http://127.0.0.1:8081` for `dev.ps1 agent`; Docker Compose sets `http://agent:8081`. |
| `GEOPULSE_SECURE_COOKIES` | `false` | Set to `true` when the server is behind HTTPS. |
| `GEOPULSE_ADDR` | `:8088` | 8088 rather than the common 8080, which other local apps often take |
| `GEOPULSE_DATA_DIR` | `data` | The SQLite database and render screenshots (`screenshots/YYYY-MM/`). |
| `GEOPULSE_SESSION_TTL_HOURS` | `168` | |

## YouTube checks

**Adding targets.** Paste one item per line on the **Targets** page. Each line gets a detection badge while you type:

- **Videos:** URLs, `youtu.be` links, Shorts, live links or bare IDs.
- **Channels:** handles (`@name`), `/channel/UC…` URLs or IDs, and legacy `/user/` and `/c/` URLs.
- **Playlists:** these are expanded into their videos, up to 200, and each video is tagged `playlist: <title>`.
- **Channel names (plain text):** these are searched, and you pick the right match from the top 5.
- **Facebook:** Pages, videos, reels, posts and `fb.watch` links are detected and saved; see "Facebook checks" below.
- **Other platforms:** TikTok, Vimeo, X, Instagram and Twitch have their own API checks; see “Other platforms” below.

**What a check reports.**

- **Videos:** privacy (private fails, unlisted is noted) and upload status (processing, failed, rejected or deleted). Also whether embedding is disabled, any region blocks, age restriction, made-for-kids, and live state. View, like and comment counts are saved as a read-only snapshot.
- **Channels:** the channel's own status plus a sweep of its latest N uploads (Admin → Limits, default 25).
- **Geo matrix:** a video's `regionRestriction` is turned into a 249-country table on the target's page. This needs no extra API calls.

**Quota.** Each call is counted against the daily YouTube quota, which resets at midnight Pacific time:

| Call | Units |
|---|---|
| `videos.list` (per 50 videos) | 1 |
| `channels.list` | 1 |
| `playlistItems.list` | 1 |
| Channel-name search (`search.list` + details) | 101 |

The dashboard and Admin show usage against the daily limit (10,000 by default) and warn at 80%. When the budget is used up, GeoPulse stops calling the API instead of failing on every request.

**Re-check floor.** A target can't be API-checked again within the minimum re-check interval: 15 minutes by default, never less than 5. A request that comes too soon is reported as "skipped – too soon".

### Getting a YouTube Data API key

1. Open https://console.cloud.google.com/ and create a project, for example "GeoPulse".
2. Go to **APIs & Services → Library**, search for **YouTube Data API v3** and click **Enable**.
3. Go to **APIs & Services → Credentials → Create credentials → API key**.
4. Click the new key and set **API restrictions → Restrict key → YouTube Data API v3**, then save. Skip "Application restrictions": GeoPulse calls the API from your server, not from a browser.
5. Paste the key into GeoPulse under **Admin → Credentials** and choose **Save & test**. The test uses 1 unit.

The api-checker sends the key to Google in the `X-Goog-Api-Key` header, so it never appears in a URL or a log. GeoPulse stores it encrypted and shows only its last 4 characters.

## Facebook checks

Facebook checks run centrally through the api-checker, using the Meta Graph API read-only. Nothing is posted, liked or played.

**Setup (Admin → Credentials).**

1. **Meta app.** Create an app at developers.facebook.com/apps, add the **oEmbed Read** feature, and paste the **App ID** and **App Secret**. GeoPulse tests them before saving.
2. **Pages.** In the Graph API Explorer, pick your app, add `pages_show_list` and `pages_read_engagement` (and `pages_read_user_content` for reels), generate a token, and paste it. A user token is swapped for a Page token per Page you manage; those don't expire. GeoPulse stores the Page tokens encrypted, adds each Page as a target, and doesn't keep the pasted token. A Page token can be pasted directly too.

**What a check reports.**

- **Page with a token:** whether it's published, plus a sweep of its latest N videos and reels (same N as YouTube): processing status, unpublished, embedding off. A Page token that expires within 7 days is a warning.
- **Page without a token:** Meta oEmbed, which shows whether the Page loads publicly.
- **Video or reel:** if it belongs to one of your Pages, its status through that Page's token, plus oEmbed for the public view. A video Meta can't embed for an anonymous visitor fails: it's deleted, not public, restricted, or has embedding off.
- **Post:** oEmbed.

**Limits.** GeoPulse makes at most 900 Meta calls per clock hour, under Meta's own limits; the count is on the dashboard and in Admin. The per-minute rate is under Admin → Limits. The Graph API version defaults to `v24.0`; set `GEOPULSE_META_GRAPH_VERSION` for the api-checker to change it.

## Other platforms

TikTok, Vimeo, X, Instagram and Twitch links get a central API check, plus reachability and render from the region agents like every other target. All of these checks are read-only: nothing is played, followed, liked or posted.

| Platform | Central check | Needs | Targets with an API check |
|---|---|---|---|
| TikTok | public oEmbed (`tiktok.com/oembed`); `vm.tiktok.com` short links are followed, on TikTok hosts only | nothing | videos, photo posts, short links, profiles |
| Vimeo | public oEmbed (`vimeo.com/api/oembed.json`) | nothing | videos |
| X | public oEmbed (`publish.x.com/oembed`) | nothing | posts |
| Instagram | Meta's Instagram oEmbed | the Meta app (with **oEmbed Read**); counts against the Meta hourly budget | posts, reels |
| Twitch | Helix API with an app token: channel exists and is live, video public or private, clip exists | a Twitch app (Admin → Credentials) | channels, videos, clips |

Vimeo showcases and profiles on X, Instagram and Vimeo have no public API, so they get reachability and render only. The detection list on Targets and Run says so beside the badge.

**What a check reports.** A link that loads publicly is OK. A deleted, private or restricted one fails with the same issue codes YouTube uses (`unavailable`, `private`, `embed_disabled`), so the alert rules cover these platforms too. A protected X account counts as private. A Vimeo video whose embedding is limited to certain sites is a warning.

**Twitch app.** At dev.twitch.tv/console/apps, register an app (OAuth redirect URL `http://localhost`, category Analytics Tool, client type Confidential), then click **New Secret**. Paste the Client ID and Secret in Admin → Credentials → Twitch app. GeoPulse tests them before saving, stores the secret encrypted and shows only the last 4 characters. The api-checker keeps the app token in memory only.

**Limits.** These platforms share the “Other platforms” rate under Admin → Limits (default 30 calls a minute). The minimum re-check interval applies as everywhere else.

## API keys

Every key is pasted in **Admin → Credentials**, tested before it's saved, stored encrypted with `GEOPULSE_MASTER_KEY`, and shown afterwards only by its last 4 characters.

| Key | Needed for | How to get it |
|---|---|---|
| YouTube Data API key | YouTube API checks, channels, playlists | “Getting a YouTube Data API key” under YouTube checks |
| Meta app (App ID + Secret) and Page tokens | Facebook and Instagram API checks | “Facebook checks” |
| Twitch app (Client ID + Secret) | Twitch API checks (optional) | “Other platforms” |
| Fly.io account | region agents in the cloud (optional) | “Region agents on Fly.io” |

TikTok, Vimeo and X need no key.

## Runs and the job queue

- **Start a run** on `/run`: paste channels, videos, playlists or pages (each line gets a detection badge), and/or tick "every enabled target". Pick check types and regions and a per-run concurrency, then **Run now**. The Targets page's **Check selected / Check all** buttons and a target's **Check now** also start a run and open it.
- **Jobs and tasks:** a run is one job with one task per target × check type (× region for regional checks). Tasks are stored in SQLite as queued / running / done / failed / skipped / cancelled, so a restart re-queues anything that was interrupted and carries on.
- **Worker pool:** at most *Worker concurrency* tasks run at once across all runs (Admin → Limits, default 4, max 16); a run's own concurrency caps its share. Up to 50 YouTube videos from one run share a single `videos.list` call (1 quota unit).
- **Rate limits:** a token bucket per platform (YouTube, Facebook and Instagram, everything else), in calls per minute, set in Admin → Limits. Bursts of about 10 seconds' worth are allowed, then calls are spaced out.
- **Re-check floor:** a task whose target was checked within the minimum interval is finished as "skipped – too soon (next check allowed at HH:MM)". Checks that errored (network, quota, API down) don't count toward the interval, so **Retry failed** can re-run them, up to 5 attempts per task.
- **Live progress:** the run's grid updates as tasks finish, over Server-Sent Events (`/api/jobs/{id}/events`). **Cancel** stops queued tasks; running ones finish.
- Regional check types (reachability, page render) run on region agents; see below. With no agent registered their tasks are shown as skipped with that reason.

## Schedules and alerts

**Schedules** (Admin → Schedules) start a run on the queue at set times, the same as pressing **Run**. A schedule checks one of these:
- a hand-picked list, made with **Save as schedule…** on the Run page;
- every enabled target with a tag, looked up each time it runs;
- every enabled target.

Pick a preset (every hour, every 6 hours, daily or weekdays at 09:00, Mondays) or type a cron expression such as `30 8 * * 1-5`. Times are this PC's local time. The form shows the next three runs.
- A schedule can't fire more often than the minimum re-check interval (Admin → Limits, 15 minutes by default, never below 5). Each target is still skipped if it was checked too recently.
- If the previous run is still going, that time is skipped. After the server has been off, a missed schedule runs once, not once per missed time.
- **Run now** starts a run without moving the timer. **Pause** stops a schedule without deleting it.

**Alerts** (Admin → Alerts) go to email (SMTP), a Discord webhook and/or a Slack webhook. A message is sent when a problem **starts**, not on every check. Optionally, a second message is sent when it clears. The rules:
- **Became unavailable:** removed, deleted, rejected, or not public on Facebook.
- **Became private.**
- **Region-blocked:** alerts again when the list of blocked countries changes.
- **Embedding disabled.**
- **Page render failed in at least N regions:** uses the newest render per region in the last 24 hours.
- **Facebook Page token expires within 7 days.**

How alerts behave:
- New results are looked at every minute, and one message per channel lists everything that changed.
- Problems that already existed when alerts were first switched on are recorded quietly.
- A check that itself failed (network, quota) never starts or clears an alert.
- Every delivery, including failures and "no channel set up", is listed under **Recent alerts**. **Test** buttons send a test message to each channel.

Channel setup:
- **Gmail:** server `smtp.gmail.com`, port 587. Use an **app password** (myaccount.google.com/apppasswords, which needs 2-step verification), not your normal password.
- **Discord:** channel → Edit channel → Integrations → Webhooks → New webhook → Copy webhook URL.
- **Slack:** api.slack.com/apps → Create app → Incoming Webhooks.

Safety:
- The SMTP password and webhook addresses are stored encrypted and never shown again.
- Only `discord.com` and `hooks.slack.com` webhook addresses are accepted.
- Mail needs TLS (STARTTLS on 587, or TLS on 465). The only exception is a mail server on this PC.

## Dashboard

The **Dashboard** page (`/dashboard`) shows everything at a glance. Viewers can see it too.

- **KPI tiles:** targets monitored, checks in the last 24 hours, % healthy, regions online, YouTube quota used today and Meta calls this hour.
- **Latest status:** one row per target and one column per region. Each cell is the worst of that region's newest results (one per check type) from the last 30 days, and `central` is the API check. The row's **Status** is the worst of its cells. **Group by tag** lists each target under each of its tags, and **Export CSV** saves the grid. Click a row to open the drawer.
- **Drawer:** the latest API check, a card per region with its screenshot (render checks), status, city and raw JSON, the last 50 results, and the raw JSON of the API check. Clicking a YouTube video also moves the world map to it.
- **Activity charts:** checks per region, failures (failing plus check errors) per region, and latency p50/p95 per region, for the last 24 hours (hourly), 7 days (6-hourly) or 30 days (daily). A region keeps its colour while the page is open. Past eight regions, the quietest fold into "Other", which the latency chart leaves out because percentiles can't be combined. **Show as table** lists the same numbers.
- **World map:** pick a YouTube video to see where it's available (green) or blocked (red), from its latest API check. Dots mark the countries your agents or VPN actually checked from: green if OK, red if a check there failed. Very small countries are too small to see on the map, so the line above it lists every blocked country.

The charts and map load Chart.js, d3-geo and the world-atlas map data from jsdelivr, like the other page libraries.

## Region agents

A region agent is a small Go service (`cmd/agent`) that loads a target **once** from where it runs and reports what a visitor there would get. The server signs every request to it; agents never contact the server.

**Checks.**

- **Reachability:** one HTTPS GET with timing (time to first byte, total), TLS details and the redirect chain. 404/410 and 5xx fail; 403/429 warn ("refused from this region"). For YouTube watch pages the result comes from YouTube's own `playabilityStatus` in the page (OK, unplayable here, unavailable, sign-in required); other pages are matched against known "not available" texts.
- **Page render:** the Node worker in `workers/render` opens the page once in Chromium/Edge with every media request aborted (video and audio files, HLS/DASH segments, `googlevideo.com` and similar), `play()` disabled and audio muted. It reports the final URL, load time, console errors, any cookie-consent wall and YouTube's playability verdict, and saves a full-page JPEG screenshot (max 4000 px tall). Nothing ever plays, and nothing is clicked or typed.
- **Visible window (optional):** on the Run page, "Show the browser window while rendering" opens the render in a real window for about 4 seconds so you can watch it. Media stays blocked. Only agents started with `GEOPULSE_AGENT_ALLOW_HEADED=1` (the `dev.ps1 agent` default) honour it; others render headless and note that.

**Results.** Each target's page has a **Regions** section with the newest reachability and render result per region, including the screenshot (click to open full size). Runs show regional tasks with their region in the grid.

**Fly.io.** See "Region agents on Fly.io" below.

**Testing from another country with a VPN.** The local agent runs with `GEOPULSE_AGENT_REGION=auto`, so its region follows this PC's public IP country: `local-us` normally, `local-de` while your VPN app is connected to Germany. Switch country in the VPN app, click **Detect location** on the agent in Admin → Region agents (or wait up to 2 minutes), then run checks for that `local-…` region. Each country keeps its own results and re-check timer. The top bar shows the current location (“VPN: London, GB”), and **Admin → Region agents → Location history** lists when each location was connected (including reconnects in the same city with a new IP) and for how long (also in the audit log, kept 365 days). **Admin → VPN connections** (`/admin/vpn`, or click the top-bar badge) totals it per location — connections, total time, share and longest — for a chosen period, with a CSV download. GeoPulse never starts or switches the VPN itself. If the country changes while a run is queued, its tasks are refused rather than filed under the wrong country, and if the IP lookup fails the agent refuses checks until it knows where it is.

**Safety.** Agents only load https URLs on the supported platforms' domains (plus Google's consent pages on redirect), refuse IP literals and anything that resolves to a private, loopback or link-local address, and accept only requests signed with `GEOPULSE_AGENT_SECRET` (HMAC-SHA256 over timestamp and body, 60-second window, replays rejected). `/healthz` is the only unsigned endpoint. Each check is one page load, subject to the same re-check floor as API checks.

**Managing agents.** **Admin → Region agents** lists every agent with its region, location, public IP, status and what it can do (reachability, render, visible window). Add an agent by its base URL (https, or http for localhost/Compose names); it is pinged at once and every 60 seconds. Agents on `*.fly.dev` are marked auto-sleep and never pinged, so they aren't woken up; they show as "sleeping" after 5 idle minutes. Disable an agent to stop sending it work.

**Running the agent.**

| How | Command | Browser |
|---|---|---|
| Windows, no Docker | `.\scripts\dev.ps1 agent` | your installed Edge (or Chrome); nothing is downloaded |
| Docker Compose | `.\scripts\dev.ps1 dev` | Chromium in the official Playwright image |

| Agent variable | Default | Notes |
|---|---|---|
| `GEOPULSE_AGENT_SECRET` | — (required) | Must equal the server's. |
| `GEOPULSE_AGENT_ADDR` | `:8081` | `dev.ps1 agent` uses `127.0.0.1:8081`. |
| `GEOPULSE_AGENT_REGION` | `FLY_REGION`, else `local` | The region name shown in GeoPulse. `auto` makes it follow the public IP country (`local-de` while a VPN app is set to Germany); the local agent uses `auto`. |
| `GEOPULSE_RENDER_CMD` | `node workers/render/render.js` | `off` disables render checks. |
| `GEOPULSE_RENDER_CHANNEL` | — | `msedge` or `chrome` to drive an installed browser; empty uses Playwright's own Chromium (Docker). |
| `GEOPULSE_AGENT_ALLOW_HEADED` | `0` | `1` lets jobs ask for a visible window. Leave off on servers. |
| `GEOPULSE_AGENT_MAX_RENDERS` | `2` | Renders running at once. |
| `GEOPULSE_AGENT_GEOIP_URL` | `https://ipinfo.io/json` | Looked up once at start to show the agent's public IP and city. `off` skips it. |

The render worker uses `playwright-core` 1.65.2, and the agent image is `mcr.microsoft.com/playwright:v1.65.2-noble`; upgrade both together. Older Playwright versions can't drive current Edge/Chrome.

**Without a YouTube API key**, video links are still saved (by the ID in the link), so reachability and render work; the API check and channel/playlist resolution need the key.

## Region agents on Fly.io

One Fly app (default `geopulse-agents`) runs one small Machine per region: by default all six regions Fly.io offers: `iad` (US East), `sjc` (US West), `lhr` (London), `fra` (Frankfurt), `sin` (Singapore) and `nrt` (Tokyo). Fly cut its region list in 2026; run `fly platform regions` to see the current one. Machines stop when idle and start when a check arrives, so you pay for seconds of use; GeoPulse never pings them, so it doesn't keep them awake.

**Deploy.**

1. Create a Fly.io account at https://fly.io (a card is required), then install flyctl and sign in:
   ```powershell
   iwr https://fly.io/install.ps1 -useb | iex
   ```
   ```powershell
   fly auth login
   ```
2. From the GeoPulse folder, run the deploy script. It creates the app the first time, sets `GEOPULSE_AGENT_SECRET` from your `.env` (piped in, never on the command line), builds the image on Fly's builders (no local Docker), deploys, and places one Machine in each region:
   ```powershell
   .\scripts\fly-deploy.ps1 -App geopulse-agents -Regions iad,sjc,lhr,fra,sin,nrt
   ```
   App names are global on Fly; if `geopulse-agents` is taken, use your own, like `geopulse-agents-yourname`. On macOS/Linux: `scripts/fly-deploy.sh <app> <regions>`.
3. In GeoPulse open **Admin → Region agents → Fly.io agents**, enter the same app name, tick the same regions and choose **Add Fly agents**. Each one is pinged once (that starts its Machine for a few seconds) to confirm the region and fill in its city and public IP.

**How routing works.** Every region shares `https://<app>.fly.dev`. GeoPulse adds the `Fly-Prefer-Region` header to each request, and the agent reports the region it runs in (`FLY_REGION`). If another region answers (Fly does that when a region has no Machine), the answer is refused and the agent is marked down with a hint, so a result is never stored under the wrong region.

**Changing regions.** Run the script again with the new list, add any new regions in Admin, and remove the old ones there. Rerunning the script also redeploys the latest agent code.

**Cost.** Each Machine is `shared-cpu-1x` with 1 GB of memory (Chromium needs it), billed only while running. A check wakes one Machine for roughly 5–30 seconds; it stops again a few minutes after the last request.

The files are `deploy/fly.toml`, `deploy/agent.Dockerfile`, `scripts/fly-deploy.ps1` and `scripts/fly-deploy.sh`. Fly agents never open visible browser windows (`GEOPULSE_AGENT_ALLOW_HEADED=0`) and run one render at a time.

## Data: retention, export and backup

All of it is under **Admin → Data**, admin only.

- **Retention.** A cleanup runs a minute after the server starts and every 6 hours. It deletes check results, finished runs and sent alerts older than *Keep results* (default 90 days, 7–3650), and screenshot files older than *Keep screenshots* (default 30 days, never longer than results; the result rows stay without the picture). Screenshot files nothing points to any more are removed too, as are expired sessions and audit entries older than 365 days. A run that is still going is never deleted. **Clean up now** runs it at once; the card shows what the last pass removed. The re-check floor and alerts only look at recent results, so cleaning never changes what's checked next.
- **Export.** Check results from the last 1, 7, 30, 90 or 365 days (or everything kept) as CSV for Excel or as JSON with each check's full details, and the target list as CSV or JSON. Downloads stream, so large histories don't load into memory.
- **Backup.** **Download backup** saves a complete copy of the database, made with SQLite's `VACUUM INTO` so it's consistent while GeoView keeps running. It holds targets, history, schedules, settings, accounts (password hashes) and the encrypted credentials. Screenshot files are separate, in `data\screenshots`.
- **Restore.** Stop the server, rename `data\geopulse.db` to keep it, delete `geopulse.db-wal` and `geopulse.db-shm` if present, copy the backup in as `data\geopulse.db`, and start again. Use the same `.env`: credentials in the backup can only be decrypted with the `GEOPULSE_MASTER_KEY` that wrote them. Keep backups and `.env` somewhere safe, and apart.

## Security notes

- Passwords are hashed with bcrypt (cost 12). After 10 failed logins in 15 minutes, logins from that IP are refused for a while.
- Sessions are stored on the server. The cookie is `HttpOnly` and `SameSite=Lax`, and the database stores only a SHA-256 of the token.
- Every POST needs a CSRF token. Cross-origin POSTs are rejected.
- Responses carry a strict CSP and anti-framing headers.
- Backups, exports and every Admin form are admin-only; the read-only viewer sees none of them. Admin changes, exports, backups and cleanups are written to the audit log (Admin → Audit log), kept for 365 days.
- CSV exports prefix cells that start with `=`, `+`, `-` or `@` with `'` so spreadsheet apps don't run them as formulas.
- Docker Compose publishes the port on `127.0.0.1` only. The api-checker and the local agent have no published ports. Every call to the api-checker needs the shared bearer token, and every call to an agent is HMAC-signed (timestamp, random nonce and body; replays inside the 60-second window are refused).

## Testing

```powershell
.\scripts\dev.ps1 test     # or: make test
```

This runs the Go tests (`go test ./...`), the api-checker tests (pytest) and the render-worker tests (node). None of them need a live key, a browser or network access: platform APIs are replaced by recorded responses. They cover input detection for every URL format, the regionRestriction → country matrix, the token bucket, the re-check floor, HMAC signing and replay protection, schedules, alert rules and delivery, retention, export and backup, plus the pages and forms end to end against a test server.

## Versioning

The version is in the `VERSION` file (Semantic Versioning: MAJOR.MINOR.PATCH) and is the only place it's set. Go embeds it into the server and agent, and the api-checker reads it too. The git commit is added at build time, so a build reads like `1.1.0 (91438f2)`, with `, modified` when it was built from uncommitted changes. The build date and time are added too (in UTC, shown in local time); without them the executable's file time is used.

Where to see it: the page footer (`v1.1.0`), the Admin page header (version, commit, and build date and time), `/healthz` (version only, since that page is public), the region agents table in Admin, and on the command line:

```powershell
.\scripts\dev.ps1 version     # or: make version
```

To release a new version:

1. Change `VERSION` (for example `1.0.0` → `1.1.0` for a new feature, `1.0.1` for a fix).
2. Move the notes under `[Unreleased]` in `CHANGELOG.md` to a new heading with the version and date.
3. Commit, then tag it: `git tag -a v1.1.0 -m "GeoView 1.1.0"` and `git push origin main --tags`.
4. Restart the server and agent (and redeploy the Fly agents) so they report the new version.

## Layout

```
cmd/server            server binary (serve, genkey, reset-password, healthcheck)
cmd/agent             region agent binary (healthcheck, version)
internal/config       env and .env loading
internal/crypto       AES-GCM secret box
internal/store        SQLite access (modernc.org/sqlite, no CGO)
internal/migrations   embedded SQL migrations
internal/auth         login, sessions, CSRF, rate limiting
internal/http         routes, handlers, templates
internal/parse        input detection for every supported URL format
internal/checker      Go client for the api-checker
internal/checks       platform checks, geo matrix, issue classification, re-check floor
internal/jobs         job queue, worker pool, token-bucket rate limits, progress events
internal/scheduler    cron schedules that start runs
internal/alerts       alert rules and email, Discord and Slack delivery
version.go            version from the VERSION file plus the git commit
internal/maintenance  retention job (old results, screenshots, runs, alerts, sessions)
internal/wall         GeoView wall: grid config, link → embedded-player conversion
internal/agentproto   server ↔ agent messages and HMAC signing
internal/agent        the agent: URL allowlist, reachability, render runner
internal/agents       server side: agent registry, health pings, Fly.io registration and routing, regional tasks, screenshots
web/templates         HTMX + Alpine.js + AG Grid pages
web/static            CSS, JS, images
workers/api-checker   Python/FastAPI service for YouTube, Meta, TikTok/Vimeo/X oEmbed and Twitch calls (tests use recorded fixtures)
workers/render        Node + playwright-core page-render worker (media blocked)
deploy/               server and agent Dockerfiles, fly.toml for the agents
scripts/              dev.ps1 (Windows tasks), fly-deploy.ps1 / fly-deploy.sh
```
