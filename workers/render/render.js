// GeoPulse render worker.
// Reads one JSON job on stdin, loads the page once in Chromium with every
// media request aborted and HTMLMediaElement.play() disabled, and writes one
// JSON line with the result (and a JPEG screenshot, base64) on stdout.
// It never plays video or audio, never clicks or types, and never signs in.
'use strict';

const MEDIA_PATH = /\.(m3u8|mp4|m4s|m4a|m4v|ts|webm|mpd|mp3|aac|ogg|opus|flv|mov)(\?|$)/i;
const MEDIA_HOST = [/(^|\.)googlevideo\.com$/i, /^video[^.]*\..*fbcdn\.net$/i, /(^|\.)vod-adaptive\.akamaized\.net$/i, /(^|\.)ttvnw\.net$/i];

function isMedia(req) {
  if (req.resourceType() === 'media') return true;
  let u;
  try { u = new URL(req.url()); } catch (_) { return false; }
  return MEDIA_PATH.test(u.pathname) || /videoplayback/.test(u.pathname) || MEDIA_HOST.some((r) => r.test(u.hostname));
}

function hostAllowed(host, allowed) {
  if (!allowed || allowed.length === 0) return true;
  host = host.toLowerCase();
  return allowed.some((d) => host === d || host.endsWith('.' + d));
}

// Runs in every page before its scripts: playback is impossible.
function disablePlayback() {
  const refuse = function () {
    try { this.pause(); this.muted = true; this.removeAttribute('autoplay'); } catch (_) { /* ignore */ }
    return Promise.reject(new DOMException('Playback disabled by GeoPulse', 'NotAllowedError'));
  };
  Object.defineProperty(HTMLMediaElement.prototype, 'play', { value: refuse, configurable: false, writable: false });
  Object.defineProperty(HTMLMediaElement.prototype, 'autoplay', { get: () => false, set: () => {}, configurable: false });
}

function readStdin() {
  return new Promise((resolve, reject) => {
    let data = '';
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (c) => { data += c; if (data.length > 1e6) reject(new Error('input too large')); });
    process.stdin.on('end', () => resolve(data));
    process.stdin.on('error', reject);
  });
}

function emit(obj) {
  process.stdout.write(JSON.stringify(obj) + '\n');
}

async function run(input) {
  const { chromium } = require('playwright-core');
  const out = { ok: false, error: '', http_status: 0, final_url: '', title: '', load_ms: 0, console_errors: [],
    consent_wall: false, marker: '', playability: null, blocked_media: 0, screenshot: '', headed: !!input.headed };
  const timeout = Math.max(5000, Math.min(60000, input.timeout_ms || 30000));
  const browser = await chromium.launch({
    headless: !input.headed,
    channel: input.channel || undefined,
    args: ['--autoplay-policy=document-user-activation-required', '--mute-audio'],
  });
  try {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 800 },
      userAgent: input.user_agent || undefined,
      locale: 'en-US',
      serviceWorkers: 'block',
      acceptDownloads: false,
      permissions: [],
    });
    await context.addInitScript(disablePlayback);
    const page = await context.newPage();
    page.on('console', (m) => { if (m.type() === 'error' && out.console_errors.length < 20) out.console_errors.push(m.text().slice(0, 300)); });
    page.on('pageerror', (e) => { if (out.console_errors.length < 20) out.console_errors.push(String(e && e.message || e).slice(0, 300)); });
    page.on('dialog', (d) => d.dismiss().catch(() => {}));
    await page.route('**/*', (route) => {
      const req = route.request();
      if (isMedia(req)) { out.blocked_media++; return route.abort('blockedbyclient'); }
      if (req.isNavigationRequest() && req.frame() === page.mainFrame()) {
        let host = '';
        try { host = new URL(req.url()).hostname; } catch (_) { /* ignore */ }
        if (!hostAllowed(host, input.allowed_domains)) return route.abort('blockedbyclient');
      }
      return route.continue();
    });

    const start = Date.now();
    const resp = await page.goto(input.url, { waitUntil: 'domcontentloaded', timeout });
    out.http_status = resp ? resp.status() : 0;
    await page.waitForLoadState('load', { timeout: Math.max(1000, timeout - (Date.now() - start)) }).catch(() => {});
    out.load_ms = Date.now() - start;
    await page.waitForTimeout(1500); // let client-side rendering settle

    out.final_url = page.url();
    out.title = (await page.title().catch(() => '')).slice(0, 300);
    const info = await page.evaluate(() => {
      const r = window.ytInitialPlayerResponse && window.ytInitialPlayerResponse.playabilityStatus;
      return {
        text: document.body ? document.body.innerText.slice(0, 200000) : '',
        height: Math.max(document.documentElement.scrollHeight, document.body ? document.body.scrollHeight : 0),
        playability: r ? { status: r.status || '', reason: r.reason || '' } : null,
      };
    }).catch(() => ({ text: '', height: 800, playability: null }));
    out.playability = info.playability;
    const lower = info.text.toLowerCase();
    let host = '';
    try { host = new URL(out.final_url).hostname; } catch (_) { /* ignore */ }
    out.consent_wall = host.startsWith('consent.') || (input.consent_markers || []).some((m) => lower.includes(m.toLowerCase()));
    out.marker = (input.markers || []).find((m) => lower.includes(m.toLowerCase())) || '';

    const height = Math.min(Math.max(800, info.height || 800), input.max_height || 4000);
    const shot = await page.screenshot({ type: 'jpeg', quality: 60, fullPage: true, clip: { x: 0, y: 0, width: 1280, height } });
    out.screenshot = shot.toString('base64');
    out.ok = true;
    if (input.headed && input.hold_ms) await page.waitForTimeout(Math.min(input.hold_ms, 10000));
  } catch (e) {
    out.error = String(e && e.message || e).split('\n')[0].slice(0, 300);
  } finally {
    await browser.close().catch(() => {});
  }
  return out;
}

if (require.main === module) {
  (async () => {
    let input;
    try {
      input = JSON.parse(await readStdin());
    } catch (e) {
      emit({ ok: false, error: 'bad input: ' + e.message });
      process.exit(2);
    }
    const guard = setTimeout(() => {
      emit({ ok: false, error: 'render worker timed out' });
      process.exit(3);
    }, Math.min(60000, input.timeout_ms || 30000) + (input.hold_ms || 0) + 15000);
    const out = await run(input);
    clearTimeout(guard);
    emit(out);
    process.exit(0);
  })();
}

module.exports = { isMedia, hostAllowed, MEDIA_PATH };
