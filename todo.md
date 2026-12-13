# GeoView — your action items

Tick items off as you go. Items marked **[now]** block testing the current phase, and the others are needed before the phase named.

## Setup (from Phase 1, still open)

When I checked, Go, Docker and Python were not installed on this PC. I build and test with temporary portable copies that aren't on your PATH.

- [ ] **[now]** Install the tools, then open a **new** PowerShell so PATH updates:
  ```powershell
  winget install GoLang.Go
  ```
  ```powershell
  winget install Python.Python.3.12
  ```
  ```powershell
  winget install Docker.DockerDesktop
  ```
  Docker Desktop is optional and needs WSL 2. Without it, use the two-terminal setup below.
- [ ] **[now]** Allow local PowerShell scripts for your user account, so `.\scripts\dev.ps1` can run. Windows blocks scripts by default. `RemoteSigned` runs scripts on your own disk but still blocks unsigned ones downloaded from the internet:
  ```powershell
  Set-ExecutionPolicy -Scope CurrentUser RemoteSigned
  ```
  If you'd rather not change it, prefix each command instead, for example `powershell -ExecutionPolicy Bypass -File .\scripts\dev.ps1 init`.
- [ ] **[now]** Back up `GEOPULSE_MASTER_KEY` from your `.env` in your password manager.
- [ ] Optional: `git init`, so each phase can be committed and rolled back.
- [ ] To start everything without Docker, double-click **`start.cmd`** in `D:\apps\GeoPulse`. It opens the three service windows (api-checker, agent, server) and then your browser. To restart the server after an update, press Ctrl+C in the "GeoView server" window and run `start.cmd` again.

## Try the GeoView wall

- [ ] **[now]** Start GeoView (see "Start GeoPulse" below; the wall only needs `.\scripts\dev.ps1 run`), sign in and open **Admin → Wall**.
- [ ] **[now]** Pick columns × rows, paste a link per panel and choose **Save wall**. For 24/7 news, paste the live video's own YouTube link (open the channel's live stream, copy the address).
- [ ] **[now]** Choose **Open wall ↗**, then **Full screen** (or press `F`). Click 🔈 on a panel or press its number to hear it.
- [ ] Optional: for the big TV, create the read-only viewer in **Admin → Users** and sign in with that on the TV's browser. To open it from another PC on your network, tell me and I'll make GeoView listen on your network address.

## Phase 2: test YouTube checks

- [ ] **[now]** Add the new api-checker secret to your existing `.env`. This only appends `GEOPULSE_CHECKER_TOKEN` and leaves everything else alone:
  ```powershell
  .\scripts\dev.ps1 init
  ```
- [ ] **[now]** Create the YouTube Data API key. The README section "Getting a YouTube Data API key" walks through it:
  1. Go to https://console.cloud.google.com/ and create a project.
  2. Enable **YouTube Data API v3**.
  3. Go to **Credentials → Create credentials → API key**.
  4. Restrict the key to **YouTube Data API v3**.
- [ ] **[now]** Start GeoPulse:
  - Docker: `.\scripts\dev.ps1 dev`, then open http://localhost:8080
  - No Docker: run each command in its own terminal:
    ```powershell
    .\scripts\dev.ps1 checker
    ```
    ```powershell
    .\scripts\dev.ps1 run
    ```
- [ ] **[now]** In **Admin → Credentials**, check for the green "api-checker reachable" label. Then paste the key and choose **Save & test**.
- [ ] **[now]** On **Targets**, paste a mix and choose **Add & resolve**:
  - your channel name (pick the right match from the list)
  - your `@handle`
  - 2–3 video URLs
  - one Short
  - one playlist
- [ ] **[now]** Select some rows and choose **Check selected**, or choose **Check all YouTube & Facebook**. Then:
  - open a video's page to see its status and the geo table
  - open the channel's page to see the latest-uploads sweep
  - click check again to confirm it says "skipped – too soon"
- [ ] Optional: run all tests (Go + Python):
  ```powershell
  .\scripts\dev.ps1 test
  ```

## Phase 3: test runs and the queue

- [ ] **[now]** Restart GeoView so the new database migration runs (`.\scripts\dev.ps1 checker` and `.\scripts\dev.ps1 run`, or `.\scripts\dev.ps1 dev` with Docker).
- [ ] **[now]** On **Run**, paste a few videos, your channel and a playlist, and choose **Run now**. Watch the progress bar and grid fill in live, then open a target from the grid.
- [ ] **[now]** Choose **Run now** again with the same lines: every API task should finish as "skipped – too soon".
- [ ] **[now]** On **Targets**, select rows and choose **Check selected**: it now opens the run on `/run` instead of waiting.
- [ ] Optional: in **Admin → Limits**, try a worker concurrency of 1 and a YouTube rate limit of 6 per minute, run ~10 channels, and watch them go one at a time; **Cancel** part-way. Put the limits back afterwards.
- [ ] Optional: stop the server in the middle of a big run and start it again; the run carries on.

## Phase 4: test the region agent

- [ ] **[now]** Add the agent secret to your existing `.env`. This only appends `GEOPULSE_AGENT_SECRET` and `GEOPULSE_LOCAL_AGENT_URL`:
  ```powershell
  .\scripts\dev.ps1 init
  ```
- [ ] **[now]** Start GeoView with the agent. Without Docker, run each in its own terminal (the agent installs `playwright-core` the first time and uses your Edge; no browser download):
  ```powershell
  .\scripts\dev.ps1 checker
  ```
  ```powershell
  .\scripts\dev.ps1 agent
  ```
  ```powershell
  .\scripts\dev.ps1 run
  ```
  With Docker: `.\scripts\dev.ps1 dev` (builds the agent image; the first build downloads about 2 GB).
- [ ] **[now]** Open **Admin → Region agents**: "Local agent" should be **online**, region `local`, able to do reachability, render and visible window. Its city and public IP come from a one-time ipinfo.io lookup; set `GEOPULSE_AGENT_GEOIP_URL=off` before `dev.ps1 agent` if you'd rather skip that.
- [ ] **[now]** On **Run**, paste 2–3 of your video links, tick **Reachability** and **Page render**, and choose **Run now**. Then open a video from the grid: its **Regions** section shows both results, how many media requests were blocked, and a screenshot.
- [ ] **[now]** Run one more video with **Show the browser window while rendering** ticked. An Edge window opens for about 4 seconds, with the video not playing, then closes. The result says "visible window".
- [ ] **[now]** Run the same lines again: the regional tasks finish as "skipped – too soon".
- [ ] Optional: stop the agent terminal and wait a minute; the agent shows **down** in Admin, and new regional tasks end as "check error" until you start it again (they can be retried).
- [ ] Optional: run all tests (Go, Python, render worker):
  ```powershell
  .\scripts\dev.ps1 test
  ```
- [ ] Tell me "start phase 5" when you're happy. Phase 5 deploys agents to Fly.io regions, so you need the Fly.io items below first.

## Wall Loop: try it

- [ ] **[now]** Restart isn't needed: the server in your Terminal panel already runs the new code. In **Admin → Wall**, tick **Loop** on a panel with a YouTube video, playlist or Vimeo link (the box in the header ticks all of them) and choose **Save wall**. On the wall that panel starts again from the beginning when the video ends. Live streams, Twitch and web pages can't loop, so their box is greyed out.

## Phase 5: put agents on Fly.io

- [ ] **[now]** Create a Fly.io account at https://fly.io and add a payment method. Fly requires a card even for tiny usage.
- [ ] **[now]** Install flyctl, then open a **new** PowerShell so PATH updates, and sign in:
  ```powershell
  iwr https://fly.io/install.ps1 -useb | iex
  ```
  ```powershell
  fly auth login
  ```
- [ ] **[now]** Pick your regions. The defaults are iad, lax, lhr, fra, sin, syd and gru; Admin → Region agents → Fly.io agents lists the others.
- [ ] **[now]** From `D:\apps\GeoPulse`, deploy. The first build takes a few minutes. If it says the name is taken, use `-App geopulse-agents-<something of yours>`:
  ```powershell
  powershell -ExecutionPolicy Bypass -File .\scripts\fly-deploy.ps1 -App geopulse-agents -Regions iad,lax,lhr,fra,sin,syd,gru
  ```
- [ ] **[now]** In **Admin → Region agents → Fly.io agents**, enter the same app name and regions and choose **Add Fly agents**. Each should show **online** with its own city and IP, then **sleeping** after 5 idle minutes.
- [ ] **[now]** On **Run**, paste 2–3 video links, tick **Reachability** and **Page render**, leave the regions unticked (all of them) and choose **Run now**. Open a video: its **Regions** section has a row and screenshot per region. A video that's blocked in some countries is a good test.
- [ ] Optional: in the Fly dashboard (fly.io → your app → Machines), watch Machines start for a check and stop a few minutes later.

## Phase 6: connect Facebook

- [ ] **[now]** Your api-checker, agent and server in the Terminal panel were restarted with the new code; nothing to restart.
- [ ] **[now]** Create the Meta app: go to https://developers.facebook.com/apps, **Create app** (the *Other* use case and *Business* type if asked), and add the **oEmbed Read** feature. Admin → Credentials → **How to create the Meta app** has the steps.
- [ ] **[now]** In **Admin → Credentials → Meta app**, paste the **App ID** and **App Secret** (App settings → Basic) and choose **Save & test**.
- [ ] **[now]** Get a token in the Graph API Explorer (https://developers.facebook.com/tools/explorer/): pick your app, add `pages_show_list` and `pages_read_engagement` (plus `pages_read_user_content` for reels), choose **Generate Access Token** and tick your Page(s). Paste it into **Admin → Credentials → Facebook Pages** and choose **Connect Pages**. Your Pages appear in the list ("never expires") and on Targets.
- [ ] **[now]** On **Targets**, select your Page and a few of its video or reel links (paste them first), and choose **Check selected**. The Page shows its latest videos and reels; each video shows its status and whether it embeds publicly.
- [ ] Optional: tick **Reachability** and **Page render** on **Run** for a Facebook link to see it from each region.

## VPN location testing: try it

- [ ] **[now]** The local agent already follows your location: Admin → Region agents shows it as `local-us` (Kansas City).
- [ ] Install Proton VPN: download the Windows app from protonvpn.com (the official site only), run the installer, and create or sign in to your Proton account in the app. The free plan picks a server for you; choosing a country or a city such as Denver needs a paid plan (VPN Plus).
- [ ] In the Proton VPN app, open **Countries**, pick one (for example Germany) and click **Connect**. For Denver: **United States**, expand it, and pick a Denver server if the list has one.
- [ ] In GeoView, click **Detect location** on the local agent (Admin → Region agents); its region becomes, for example, `local-de`. Denver stays `local-us` (regions are by country), so only the city label changes.
- [ ] Disconnect in the Proton VPN app when you're done; click **Detect location** again and the agent goes back to `local-us`.
- [ ] On **Run**, tick that `local-…` region and **Reachability** or **Page render**, and run a video you know is blocked or allowed there. Its **Regions** section shows the result with the country it ran from.

## Phase 7: try the dashboard

- [ ] **[now]** Restart the server so it picks up the new pages: press Ctrl+C in the "GeoView server" window, then double-click `start.cmd`. Then press Ctrl+F5 on the dashboard once, so the browser drops its cached stylesheet.
- [ ] **[now]** Open **Dashboard**. **Latest status** has a column per region. Tick **Group by tag**, then click a row: the drawer shows its history, screenshots per region and raw JSON.
- [ ] **[now]** Under **Activity**, switch between 24 hours, 7 days and 30 days. If you haven't run many checks yet, run some on **Run** with Reachability or Page render first.
- [ ] **[now]** Under **World map**, pick a video that's blocked somewhere: its blocked countries are red, and dots show where your checks ran from.
- [ ] Finish the VPN setup (see the section above), then run a check through it and look for the new country's dot on the map and its `local-…` column in **Latest status**.

## Phase 8: try schedules and alerts

- [ ] **[now]** Restart the server so it picks up phase 8: press Ctrl+C in the "GeoView server" window, then double-click `start.cmd`. Press Ctrl+F5 once on Admin.
- [ ] **[now]** Set up at least one alert channel in **Admin → Alerts**:
  - Gmail: server `smtp.gmail.com`, port `587`, your address as username, From and To, and an **app password** from myaccount.google.com/apppasswords (needs 2-step verification).
  - Discord: channel → Edit channel → Integrations → Webhooks → New webhook → Copy webhook URL.
  - Slack: api.slack.com/apps → Create app → Incoming Webhooks.
  - Then **Save alert settings** and press the **Test** button for each channel. Check the message arrived.
- [ ] **[now]** Add a schedule in **Admin → Schedules** (for example, every enabled target, every 6 hours), or on **Run**: paste links, then **Save as schedule…**. Try **Run now**.
- [ ] Optional: to get alerts as phone notifications, install the Discord or Slack app on your phone and turn on notifications for the alert channel. Email to your phone works too.
- [x] Tell me "start phase 9" when you're happy.

## Phase 9: try the other platforms

- [ ] **[now]** Restart **both** the api-checker and the server (the api-checker has new endpoints this time): press Ctrl+C in the "GeoView api-checker" window and in the "GeoView server" window, close those two windows, then double-click `start.cmd`. Press Ctrl+F5 once on Targets.
- [ ] **[now]** On **Targets**, paste a few of your TikTok, Vimeo, X or Instagram links, click **Add & resolve**, then **Check all**. Each gets an API result; profiles on X, Instagram and Vimeo say "reachability and render only".
- [ ] Optional, for Twitch: create a Twitch app at dev.twitch.tv/console/apps (redirect URL `http://localhost`, category Analytics Tool), click **New Secret**, and paste the Client ID and Secret in **Admin → Credentials → Twitch app**. The instructions are also on that card. Without it, Twitch gets reachability and render only.
- [ ] Instagram's API check uses your Meta app from phase 6. If Instagram results say the app is missing a feature, add **oEmbed Read** to the app.
- [x] Tell me "start phase 10" when you're happy.

## Phase 10: try data, export and backup

- [ ] **[now]** Restart the server so it picks up phase 10: press Ctrl+C in the "GeoView server" window, then double-click `start.cmd`. Press Ctrl+F5 once on Admin. (If you haven't restarted the api-checker since phase 9, close that window too before running `start.cmd`.)
- [ ] **[now]** Open **Admin → Data**. Check the retention settings: results are kept 90 days and screenshots 30 days by default. Change them if you want and click **Save retention**.
- [ ] **[now]** Click **Download backup** and keep the file somewhere safe, away from this PC (a USB stick or cloud drive). Keep a copy of your `.env` file separately too: the backup's credentials can only be read with the `GEOPULSE_MASTER_KEY` in it.
- [ ] Try **Results CSV** and open it in Excel.
- [ ] Optional: make a habit of downloading a backup now and then (for example monthly).
- [ ] Say "c-p" to commit and push phase 10 to GitHub.
