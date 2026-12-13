'use strict';
const test = require('node:test');
const assert = require('node:assert');
const { isMedia, hostAllowed } = require('./render.js');

const req = (url, type = 'other') => ({ url: () => url, resourceType: () => type });

test('media requests are recognised', () => {
  assert.ok(isMedia(req('https://example.com/x', 'media')));
  assert.ok(isMedia(req('https://rr3---sn-abc.googlevideo.com/videoplayback?id=1')));
  assert.ok(isMedia(req('https://video-lhr8-1.xx.fbcdn.net/v/t42/abc.mp4?x=1')));
  assert.ok(isMedia(req('https://cdn.example.com/live/index.m3u8')));
  assert.ok(isMedia(req('https://cdn.example.com/seg/chunk-12.m4s')));
  assert.ok(!isMedia(req('https://i.ytimg.com/vi/x/hqdefault.jpg', 'image')));
  assert.ok(!isMedia(req('https://www.youtube.com/watch?v=x', 'document')));
  assert.ok(!isMedia(req('https://static.xx.fbcdn.net/rsrc.php/app.js', 'script')));
});

test('host allowlist matches domains and subdomains only', () => {
  const allowed = ['youtube.com', 'consent.google.com'];
  assert.ok(hostAllowed('www.youtube.com', allowed));
  assert.ok(hostAllowed('youtube.com', allowed));
  assert.ok(hostAllowed('consent.google.com', allowed));
  assert.ok(!hostAllowed('evil-youtube.com', allowed));
  assert.ok(!hostAllowed('google.com', allowed));
  assert.ok(hostAllowed('anything.example', []));
});
