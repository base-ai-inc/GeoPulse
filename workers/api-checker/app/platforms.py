"""Read-only checks for TikTok, Vimeo, X and Twitch.

TikTok, Vimeo and X are checked through their public oEmbed endpoints: one
GET that answers "does this public URL resolve and embed?" without a key.
Twitch uses the Helix API with an app access token (client credentials) when
the user has registered a Twitch app; the client secret is passed per request
and the app token is cached in memory only, keyed by a hash of the client ID.

Nothing here plays, follows, likes or otherwise interacts with content.
"""

from __future__ import annotations

import hashlib
import time
from typing import Any
from urllib.parse import urljoin, urlsplit

import httpx

OEMBED = {
    "tiktok": "https://www.tiktok.com/oembed",
    "vimeo": "https://vimeo.com/api/oembed.json",
    "x": "https://publish.x.com/oembed",  # publish.twitter.com 301s here
}

# Hosts a target URL may have, per platform (and the only hosts a TikTok short
# link may redirect to).
HOSTS = {
    "tiktok": {"tiktok.com", "www.tiktok.com", "m.tiktok.com", "vm.tiktok.com", "vt.tiktok.com"},
    "vimeo": {"vimeo.com", "www.vimeo.com", "player.vimeo.com"},
    "x": {"x.com", "www.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com", "mobile.x.com"},
    "instagram": {"instagram.com", "www.instagram.com"},
}
TIKTOK_SHORT = {"vm.tiktok.com", "vt.tiktok.com"}

TWITCH_TOKEN_URL = "https://id.twitch.tv/oauth2/token"
HELIX = "https://api.twitch.tv/helix"


class PlatformError(Exception):
    """A platform API call failed in a way that isn't a check result."""

    def __init__(self, platform: str, status: int, reason: str, message: str, calls: int):
        super().__init__(f"{platform} {status}: {message}")
        self.platform = platform
        self.status = status
        self.reason = reason
        self.message = message
        self.calls = calls


def host_ok(platform: str, url: str) -> bool:
    u = urlsplit(url)
    return u.scheme == "https" and (u.hostname or "").lower() in HOSTS.get(platform, set())


def _clip(s: Any, n: int = 200) -> str | None:
    if not isinstance(s, str) or not s:
        return None
    return s if len(s) <= n else s[: n - 1] + "…"


def _message(r: httpx.Response) -> str:
    try:
        d = r.json()
    except ValueError:
        return f"HTTP {r.status_code}"
    if isinstance(d, dict):
        for k in ("message", "status_msg", "error"):
            v = d.get(k)
            if isinstance(v, str) and v:
                return _clip(v) or ""
    return f"HTTP {r.status_code}"


class OEmbed:
    """Tokenless oEmbed for TikTok, Vimeo and X."""

    def __init__(self, http: httpx.AsyncClient):
        self.http = http
        self.calls = 0

    async def resolve_tiktok_short(self, url: str) -> str:
        """Follows a vm./vt.tiktok.com link by hand, at most 5 hops, staying on
        TikTok hosts. Returns the final URL (unchanged when it isn't short)."""
        for _ in range(5):
            if (urlsplit(url).hostname or "").lower() not in TIKTOK_SHORT:
                return url
            self.calls += 1
            r = await self.http.get(url, follow_redirects=False)
            loc = r.headers.get("location")
            if r.status_code not in (301, 302, 303, 307, 308) or not loc:
                return url
            nxt = urljoin(url, loc)
            if not host_ok("tiktok", nxt):
                raise PlatformError("tiktok", r.status_code, "redirect", "short link points outside tiktok.com", self.calls)
            url = nxt.split("?")[0]
        return url

    async def check(self, platform: str, url: str) -> dict:
        resolved = url
        if platform == "tiktok":
            resolved = await self.resolve_tiktok_short(url)
        params = {"url": resolved}
        if platform == "x":
            params.update({"omit_script": "1", "dnt": "true"})
        if platform == "vimeo":
            params["width"] = "640"
        self.calls += 1
        r = await self.http.get(OEMBED[platform], params=params)
        out: dict[str, Any] = {"found": False, "code": r.status_code}
        if resolved != url:
            out["resolved_url"] = resolved
        if r.status_code == 429:
            raise PlatformError(platform, 429, "rate_limited", "rate limit reached", self.calls)
        if 300 <= r.status_code < 400:
            # Endpoint moved: an error to fix here, not a missing video.
            raise PlatformError(platform, r.status_code, "upstream", "oEmbed endpoint redirected to " + (r.headers.get("location") or "?"), self.calls)
        if r.status_code >= 500:
            raise PlatformError(platform, r.status_code, "upstream", _message(r), self.calls)
        data: Any = None
        if r.status_code == 200:
            try:
                data = r.json()
            except ValueError:
                data = None
        # TikTok answers 200 with {"code": ..., "message": ...} or 400 for a
        # missing or private video.
        if not isinstance(data, dict) or not (data.get("html") or data.get("title") or data.get("author_name")):
            out["message"] = _message(r)
            return out
        out.update({
            "found": True,
            "type": data.get("type"),
            "title": _clip(data.get("title")),
            "author_name": _clip(data.get("author_name"), 100),
            "author_url": data.get("author_url"),
            "provider_name": data.get("provider_name"),
            "thumbnail_url": data.get("thumbnail_url"),
            "has_html": bool(data.get("html")),
        })
        if platform == "vimeo":
            out["video_id"] = data.get("video_id")
            out["duration"] = data.get("duration")
            out["is_plus"] = data.get("is_plus")
            out["account_type"] = data.get("account_type")
        if platform == "tiktok":
            out["embed_product_id"] = data.get("embed_product_id")
            out["embed_type"] = data.get("embed_type")
        return out


# App tokens cached per client ID hash: {hash: (token, expires_at)}.
_twitch_tokens: dict[str, tuple[str, float]] = {}


def _cid_hash(client_id: str, secret: str) -> str:
    return hashlib.sha256((client_id + "\0" + secret).encode()).hexdigest()


class Twitch:
    """Twitch Helix API with an app access token (read-only public data)."""

    def __init__(self, http: httpx.AsyncClient, client_id: str, secret: str):
        self.http = http
        self.client_id = client_id
        self.secret = secret
        self.calls = 0

    async def _token(self, fresh: bool = False) -> str:
        key = _cid_hash(self.client_id, self.secret)
        hit = _twitch_tokens.get(key)
        if hit and not fresh and hit[1] > time.time() + 60:
            return hit[0]
        self.calls += 1
        r = await self.http.post(TWITCH_TOKEN_URL, data={
            "client_id": self.client_id, "client_secret": self.secret, "grant_type": "client_credentials",
        })
        if r.status_code in (400, 401, 403):
            raise PlatformError("twitch", r.status_code, "auth", "Twitch rejected the client ID or secret (" + _message(r) + ")", self.calls)
        if r.status_code != 200:
            raise PlatformError("twitch", r.status_code, "upstream", _message(r), self.calls)
        d = r.json()
        tok = d.get("access_token") or ""
        _twitch_tokens[key] = (tok, time.time() + float(d.get("expires_in") or 3600))
        return tok

    async def get(self, path: str, params: dict[str, Any]) -> list[dict]:
        for attempt in (0, 1):
            tok = await self._token(fresh=attempt == 1)
            self.calls += 1
            r = await self.http.get(f"{HELIX}/{path}", params=params,
                                    headers={"Client-Id": self.client_id, "Authorization": "Bearer " + tok})
            if r.status_code == 401 and attempt == 0:
                continue  # the cached token was revoked or expired early
            if r.status_code == 429:
                raise PlatformError("twitch", 429, "rate_limited", "Twitch rate limit reached", self.calls)
            if r.status_code == 401:
                raise PlatformError("twitch", 401, "auth", "Twitch rejected the app token (" + _message(r) + ")", self.calls)
            if r.status_code == 404 or r.status_code == 400:
                return []
            if r.status_code != 200:
                raise PlatformError("twitch", r.status_code, "upstream", _message(r), self.calls)
            return (r.json() or {}).get("data") or []
        return []

    async def test(self) -> dict:
        users = await self.get("users", {"login": "twitch"})
        return {"ok": True, "sample_found": bool(users)}

    async def channel(self, login: str) -> dict:
        users = await self.get("users", {"login": login})
        if not users:
            return {"found": False, "login": login}
        u = users[0]
        out: dict[str, Any] = {
            "found": True,
            "id": u.get("id"),
            "login": u.get("login"),
            "display_name": u.get("display_name"),
            "broadcaster_type": u.get("broadcaster_type"),
            "type": u.get("type"),
            "thumbnail": u.get("profile_image_url"),
            "live": False,
        }
        streams = await self.get("streams", {"user_id": u.get("id")})
        if streams:
            s = streams[0]
            out.update({"live": s.get("type") == "live", "stream_title": _clip(s.get("title")),
                        "game_name": s.get("game_name"), "started_at": s.get("started_at"),
                        "viewer_count": s.get("viewer_count")})
        return out

    async def video(self, video_id: str) -> dict:
        vids = await self.get("videos", {"id": video_id})
        if not vids:
            return {"found": False, "id": video_id}
        v = vids[0]
        return {
            "found": True,
            "id": v.get("id"),
            "title": _clip(v.get("title")),
            "user_login": v.get("user_login"),
            "user_name": v.get("user_name"),
            "viewable": v.get("viewable"),
            "type": v.get("type"),
            "duration": v.get("duration"),
            "created_at": v.get("created_at"),
            "thumbnail": v.get("thumbnail_url"),
            "view_count": v.get("view_count"),
        }

    async def clip(self, clip_id: str) -> dict:
        clips = await self.get("clips", {"id": clip_id})
        if not clips:
            return {"found": False, "id": clip_id}
        c = clips[0]
        return {
            "found": True,
            "id": c.get("id"),
            "title": _clip(c.get("title")),
            "broadcaster_name": c.get("broadcaster_name"),
            "creator_name": c.get("creator_name"),
            "duration": c.get("duration"),
            "created_at": c.get("created_at"),
            "thumbnail": c.get("thumbnail_url"),
            "view_count": c.get("view_count"),
        }
