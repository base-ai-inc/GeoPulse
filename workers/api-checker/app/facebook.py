"""Read-only Meta Graph API client for Facebook checks.

Only reads metadata: oEmbed (is a public URL embeddable?), token inspection,
a Page's own details and its videos. Nothing here posts, likes, comments,
plays or otherwise interacts with content.

Access tokens travel in the Authorization header, never in URLs, except
debug_token's input_token, which the API only accepts as a parameter. httpx
request logging is turned off in main.py so that never reaches a log.
"""

from __future__ import annotations

import hashlib
import hmac
import os
from typing import Any

import httpx

GRAPH = "https://graph.facebook.com"
VERSION = os.getenv("GEOPULSE_META_GRAPH_VERSION", "v24.0")

PAGE_FIELDS = "id,name,link,is_published,fan_count,followers_count"
VIDEO_FIELDS = "id,title,description,permalink_url,created_time,published,status,length,embeddable"

# Graph error codes that mean "this object isn't there or isn't visible",
# which is a check result rather than a broken setup.
NOT_FOUND_CODES = {100, 803}


class FacebookError(Exception):
    def __init__(self, status: int, code: int, subcode: int | None, type_: str, message: str, calls: int):
        super().__init__(f"{status} #{code}: {message}")
        self.status = status
        self.code = code
        self.subcode = subcode
        self.type = type_
        self.message = message
        self.calls = calls


def _video(item: dict) -> dict:
    st = item.get("status") or {}

    def phase(name: str) -> str | None:
        p = st.get(name) or {}
        return p.get("status")

    return {
        "id": str(item.get("id", "")),
        "found": True,
        "title": item.get("title") or (item.get("description") or "")[:120],
        "permalink_url": _abs(item.get("permalink_url")),
        "created_time": item.get("created_time"),
        "published": item.get("published"),
        "embeddable": item.get("embeddable"),
        "length": item.get("length"),
        "video_status": st.get("video_status"),
        "uploading_phase": phase("uploading_phase"),
        "processing_phase": phase("processing_phase"),
        "publishing_phase": phase("publishing_phase"),
    }


def _abs(link: str | None) -> str | None:
    if link and link.startswith("/"):
        return "https://www.facebook.com" + link
    return link


class Facebook:
    def __init__(self, http: httpx.AsyncClient, token: str, app_secret: str = ""):
        self.http = http
        self.token = token
        self.app_secret = app_secret
        self.calls = 0

    def _proof(self, token: str) -> str | None:
        # appsecret_proof ties a user/Page token to our app; app tokens don't take one.
        if not self.app_secret or "|" in token:
            return None
        return hmac.new(self.app_secret.encode(), token.encode(), hashlib.sha256).hexdigest()

    async def get(self, path: str, params: dict[str, Any] | None = None, token: str | None = None) -> dict:
        token = token or self.token
        p = dict(params or {})
        proof = self._proof(token)
        if proof:
            p["appsecret_proof"] = proof
        self.calls += 1
        r = await self.http.get(f"{GRAPH}/{VERSION}/{path}", params=p, headers={"Authorization": "Bearer " + token})
        try:
            data = r.json()
        except ValueError:
            data = {}
        err = data.get("error") if isinstance(data, dict) else None
        if r.status_code != 200 or err:
            err = err or {}
            raise FacebookError(r.status_code, int(err.get("code") or 0), err.get("error_subcode"),
                                err.get("type", ""), err.get("message", f"HTTP {r.status_code}"), self.calls)
        return data

    # ---------- app ----------

    async def app_info(self, app_id: str) -> dict:
        d = await self.get(app_id, {"fields": "id,name"})
        return {"id": str(d.get("id", "")), "name": d.get("name", "")}

    async def debug_token(self, input_token: str) -> dict:
        d = (await self.get("debug_token", {"input_token": input_token})).get("data") or {}
        return {
            "is_valid": bool(d.get("is_valid")),
            "type": (d.get("type") or "").upper(),
            "app_id": str(d.get("app_id", "")),
            "profile_id": str(d.get("profile_id", "") or ""),
            "user_id": str(d.get("user_id", "") or ""),
            # 0 means it never expires.
            "expires_at": d.get("expires_at"),
            "data_access_expires_at": d.get("data_access_expires_at"),
            "scopes": d.get("scopes") or [],
            "error": (d.get("error") or {}).get("message"),
        }

    async def exchange_user_token(self, app_id: str, user_token: str) -> dict:
        """Swap a short-lived user token for a long-lived one (about 60 days)."""
        self.calls += 1
        r = await self.http.get(f"{GRAPH}/{VERSION}/oauth/access_token", params={
            "grant_type": "fb_exchange_token", "client_id": app_id,
            "client_secret": self.app_secret, "fb_exchange_token": user_token,
        })
        try:
            data = r.json()
        except ValueError:
            data = {}
        if r.status_code != 200 or "error" in data:
            e = data.get("error") or {}
            raise FacebookError(r.status_code, int(e.get("code") or 0), e.get("error_subcode"),
                                e.get("type", ""), e.get("message", f"HTTP {r.status_code}"), self.calls)
        return {"access_token": data.get("access_token", ""), "expires_in": data.get("expires_in")}

    async def my_pages(self, user_token: str) -> list[dict]:
        """Pages the user manages, each with its own Page token."""
        out: list[dict] = []
        d = await self.get("me/accounts", {"fields": "id,name,link,access_token", "limit": 100}, token=user_token)
        for p in d.get("data") or []:
            if p.get("access_token"):
                out.append({"id": str(p.get("id", "")), "name": p.get("name", ""), "link": p.get("link"),
                            "access_token": p["access_token"]})
        return out

    async def me(self) -> dict:
        d = await self.get("me", {"fields": "id,name"})
        return {"id": str(d.get("id", "")), "name": d.get("name", "")}

    # ---------- checks ----------

    async def oembed(self, kind: str, url: str) -> dict:
        """kind is video, post or page. Soft-fails (found=False) when Meta says
        the URL isn't there, isn't public or can't be embedded."""
        try:
            d = await self.get(f"oembed_{kind}", {"url": url, "omitscript": "true"})
        except FacebookError as e:
            if e.code in NOT_FOUND_CODES:
                return {"found": False, "code": e.code, "subcode": e.subcode, "message": e.message}
            raise
        return {
            "found": True,
            "type": d.get("type"),
            "provider_name": d.get("provider_name"),
            "author_name": d.get("author_name"),
            "width": d.get("width"),
            "height": d.get("height"),
            "has_html": bool(d.get("html")),
        }

    async def instagram_oembed(self, url: str) -> dict:
        """Meta's Instagram oEmbed (needs the app's "oEmbed Read" feature).
        Soft-fails like oembed() when the post isn't public or is gone."""
        try:
            d = await self.get("instagram_oembed", {"url": url, "omitscript": "true"})
        except FacebookError as e:
            if e.code in NOT_FOUND_CODES:
                return {"found": False, "code": e.code, "subcode": e.subcode, "message": e.message}
            raise
        return {
            "found": bool(d.get("html")),
            "type": d.get("type"),
            "provider_name": d.get("provider_name"),
            "author_name": d.get("author_name"),
            "thumbnail_url": d.get("thumbnail_url"),
            "has_html": bool(d.get("html")),
        }

    async def video(self, video_id: str) -> dict:
        try:
            d = await self.get(video_id, {"fields": VIDEO_FIELDS})
        except FacebookError as e:
            if e.code in NOT_FOUND_CODES:
                return {"id": video_id, "found": False, "code": e.code, "message": e.message}
            raise
        return _video(d)

    async def page_sweep(self, page_id: str, max_videos: int) -> dict:
        page = await self.get(page_id, {"fields": PAGE_FIELDS})
        out: dict[str, Any] = {
            "page": {
                "id": str(page.get("id", "")),
                "found": True,
                "name": page.get("name", ""),
                "link": page.get("link"),
                "is_published": page.get("is_published"),
                "fan_count": page.get("fan_count"),
                "followers_count": page.get("followers_count"),
            },
            "videos": [],
            "reels": [],
        }
        out["videos"] = await self._list(f"{page_id}/videos", max_videos)
        try:
            out["reels"] = await self._list(f"{page_id}/video_reels", max_videos)
        except FacebookError as e:
            # Reels need extra permissions on some Pages; videos are still useful.
            out["reels_error"] = e.message
        return out

    async def _list(self, path: str, max_items: int) -> list[dict]:
        items: list[dict] = []
        params: dict[str, Any] = {"fields": VIDEO_FIELDS, "limit": min(max_items, 100)}
        after = None
        while len(items) < max_items:
            if after:
                params["after"] = after
            d = await self.get(path, params)
            items.extend(_video(v) for v in d.get("data") or [])
            after = ((d.get("paging") or {}).get("cursors") or {}).get("after")
            if not after or not (d.get("paging") or {}).get("next"):
                break
        return items[:max_items]
