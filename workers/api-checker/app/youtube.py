"""Read-only YouTube Data API v3 client.

Only metadata endpoints are called (videos, channels, playlists, playlistItems,
search). Nothing here plays, rates, comments on or otherwise interacts with
content. The API key travels in the X-Goog-Api-Key header so it never appears
in URLs or logs.
"""

from __future__ import annotations

from typing import Any

import httpx

API_BASE = "https://www.googleapis.com/youtube/v3"

# Quota cost per call, from the YouTube Data API quota calculator.
COST = {"videos": 1, "channels": 1, "playlists": 1, "playlistItems": 1, "search": 100}

VIDEO_PARTS = "snippet,status,contentDetails,statistics,liveStreamingDetails"
CHANNEL_PARTS = "snippet,status,contentDetails,statistics"


class YouTubeError(Exception):
    def __init__(self, status: int, reason: str, message: str, quota_units: int):
        super().__init__(f"{status} {reason}: {message}")
        self.status = status
        self.reason = reason
        self.message = message
        self.quota_units = quota_units


def _int(v: Any) -> int | None:
    try:
        return int(v)
    except (TypeError, ValueError):
        return None


def _thumb(snippet: dict) -> str:
    th = snippet.get("thumbnails") or {}
    for size in ("medium", "high", "default"):
        if size in th and th[size].get("url"):
            return th[size]["url"]
    return ""


def norm_video(item: dict) -> dict:
    sn = item.get("snippet") or {}
    st = item.get("status") or {}
    cd = item.get("contentDetails") or {}
    stats = item.get("statistics") or {}
    live = item.get("liveStreamingDetails")
    rr = cd.get("regionRestriction") or {}
    return {
        "id": item.get("id", ""),
        "found": True,
        "title": sn.get("title", ""),
        "channel_id": sn.get("channelId", ""),
        "channel_title": sn.get("channelTitle", ""),
        "published_at": sn.get("publishedAt"),
        "thumbnail": _thumb(sn),
        "live_broadcast_content": sn.get("liveBroadcastContent", "none"),
        "privacy_status": st.get("privacyStatus"),
        "upload_status": st.get("uploadStatus"),
        "failure_reason": st.get("failureReason"),
        "rejection_reason": st.get("rejectionReason"),
        "embeddable": st.get("embeddable"),
        "made_for_kids": st.get("madeForKids"),
        "public_stats_viewable": st.get("publicStatsViewable"),
        "license": st.get("license"),
        # None = no restriction. An "allowed": [] list means blocked everywhere,
        # so keep the difference between a missing key and an empty list.
        "region_restriction": {"allowed": rr.get("allowed"), "blocked": rr.get("blocked")} if rr else None,
        "yt_rating": (cd.get("contentRating") or {}).get("ytRating"),
        "duration": cd.get("duration"),
        "definition": cd.get("definition"),
        "stats": {
            "views": _int(stats.get("viewCount")),
            "likes": _int(stats.get("likeCount")),
            "comments": _int(stats.get("commentCount")),
        },
        "live": {
            "actual_start": live.get("actualStartTime"),
            "actual_end": live.get("actualEndTime"),
            "scheduled_start": live.get("scheduledStartTime"),
            "concurrent_viewers": _int(live.get("concurrentViewers")),
        }
        if live
        else None,
    }


def not_found_video(video_id: str) -> dict:
    return {"id": video_id, "found": False}


def norm_channel(item: dict) -> dict:
    sn = item.get("snippet") or {}
    st = item.get("status") or {}
    cd = item.get("contentDetails") or {}
    stats = item.get("statistics") or {}
    return {
        "id": item.get("id", ""),
        "found": True,
        "title": sn.get("title", ""),
        "handle": sn.get("customUrl", ""),
        "description": (sn.get("description") or "")[:300],
        "thumbnail": _thumb(sn),
        "country": sn.get("country", ""),
        "privacy_status": st.get("privacyStatus"),
        "is_linked": st.get("isLinked"),
        "made_for_kids": st.get("madeForKids"),
        "uploads_playlist_id": (cd.get("relatedPlaylists") or {}).get("uploads", ""),
        "subscriber_count": _int(stats.get("subscriberCount")),
        "hidden_subscriber_count": stats.get("hiddenSubscriberCount"),
        "video_count": _int(stats.get("videoCount")),
        "view_count": _int(stats.get("viewCount")),
    }


class YouTube:
    """One instance per request; counts the quota units it spends."""

    def __init__(self, client: httpx.AsyncClient, api_key: str):
        self._client = client
        self._key = api_key
        self.quota_units = 0

    async def _get(self, resource: str, params: dict) -> dict:
        self.quota_units += COST[resource]
        r = await self._client.get(
            f"{API_BASE}/{resource}", params=params, headers={"X-Goog-Api-Key": self._key}
        )
        if r.status_code != 200:
            reason, message = "http_error", r.reason_phrase
            try:
                err = r.json().get("error") or {}
                message = err.get("message") or message
                errs = err.get("errors") or []
                # google.rpc.ErrorInfo (e.g. API_KEY_INVALID, SERVICE_DISABLED) is
                # more specific than the legacy errors[].reason ("badRequest").
                info = [d.get("reason") for d in err.get("details") or []
                        if isinstance(d, dict) and d.get("reason")]
                if info:
                    reason = info[0]
                elif errs and errs[0].get("reason"):
                    reason = errs[0]["reason"]
                elif err.get("status"):
                    reason = err["status"]
            except ValueError:
                pass
            raise YouTubeError(r.status_code, reason, message, self.quota_units)
        return r.json()

    async def videos(self, ids: list[str]) -> list[dict]:
        """Status of each video, in input order; missing ones come back found=False."""
        uniq = list(dict.fromkeys(ids))
        found: dict[str, dict] = {}
        for i in range(0, len(uniq), 50):
            batch = uniq[i : i + 50]
            data = await self._get("videos", {"part": VIDEO_PARTS, "id": ",".join(batch), "maxResults": 50})
            for item in data.get("items") or []:
                found[item["id"]] = norm_video(item)
        return [found.get(v, not_found_video(v)) for v in uniq]

    async def channel(self, by: str, value: str) -> dict | None:
        assert by in ("id", "forHandle", "forUsername")
        data = await self._get("channels", {"part": CHANNEL_PARTS, by: value})
        items = data.get("items") or []
        return norm_channel(items[0]) if items else None

    async def channels_by_ids(self, ids: list[str]) -> dict[str, dict]:
        out: dict[str, dict] = {}
        for i in range(0, len(ids), 50):
            data = await self._get("channels", {"part": CHANNEL_PARTS, "id": ",".join(ids[i : i + 50])})
            for item in data.get("items") or []:
                out[item["id"]] = norm_channel(item)
        return out

    async def search_channels(self, query: str, max_results: int = 5) -> list[dict]:
        data = await self._get(
            "search", {"part": "snippet", "type": "channel", "q": query, "maxResults": max_results}
        )
        ids = [it["id"]["channelId"] for it in data.get("items") or [] if (it.get("id") or {}).get("channelId")]
        if not ids:
            return []
        details = await self.channels_by_ids(ids)
        return [details[c] for c in ids if c in details]

    async def playlist(self, playlist_id: str) -> dict | None:
        data = await self._get("playlists", {"part": "snippet,contentDetails,status", "id": playlist_id})
        items = data.get("items") or []
        if not items:
            return None
        it = items[0]
        sn = it.get("snippet") or {}
        return {
            "id": it.get("id", playlist_id),
            "title": sn.get("title", ""),
            "channel_id": sn.get("channelId", ""),
            "channel_title": sn.get("channelTitle", ""),
            "privacy_status": (it.get("status") or {}).get("privacyStatus"),
            "item_count": _int((it.get("contentDetails") or {}).get("itemCount")),
        }

    async def playlist_video_ids(self, playlist_id: str, max_items: int) -> list[str]:
        ids: list[str] = []
        token = None
        while len(ids) < max_items:
            params = {"part": "contentDetails", "playlistId": playlist_id, "maxResults": 50}
            if token:
                params["pageToken"] = token
            data = await self._get("playlistItems", params)
            for it in data.get("items") or []:
                vid = (it.get("contentDetails") or {}).get("videoId")
                if vid:
                    ids.append(vid)
            token = data.get("nextPageToken")
            if not token:
                break
        return ids[:max_items]

    async def channel_sweep(self, channel_id: str, max_videos: int) -> dict:
        ch = await self.channel("id", channel_id)
        if ch is None:
            return {"channel": {"id": channel_id, "found": False}, "videos": []}
        vids: list[dict] = []
        if ch["uploads_playlist_id"]:
            try:
                ids = await self.playlist_video_ids(ch["uploads_playlist_id"], max_videos)
            except YouTubeError as e:
                if e.status != 404:  # a channel with no uploads has no uploads playlist
                    raise
                ids = []
            if ids:
                vids = await self.videos(ids)
        return {"channel": ch, "videos": vids}
