"""GeoPulse api-checker: a small internal FastAPI service the Go server calls
for location-independent API checks: YouTube Data API and Meta Graph API
(Facebook oEmbed, Page token inspection, Page and video status).

Every request needs `Authorization: Bearer $GEOPULSE_CHECKER_TOKEN`. Platform
keys and tokens are passed per request (X-YouTube-Api-Key, X-Meta-Token,
X-Meta-App-Secret) and are never stored or logged here; the Go server keeps
them encrypted at rest.
"""

from __future__ import annotations

import hmac
import logging
import os
import re
from contextlib import asynccontextmanager
from pathlib import Path

import httpx
from fastapi import Depends, FastAPI, Header, HTTPException, Request
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field, field_validator, model_validator

from urllib.parse import urlsplit

from .facebook import Facebook, FacebookError
from .platforms import OEmbed, PlatformError, Twitch, host_ok
from .youtube import YouTube, YouTubeError

def _version() -> str:
    """GEOPULSE_VERSION (set by dev.ps1, make and docker compose), else the
    repository's VERSION file when run from a checkout, else "dev"."""
    if v := os.getenv("GEOPULSE_VERSION", "").strip():
        return v
    try:
        return (Path(__file__).resolve().parents[3] / "VERSION").read_text().strip() or "dev"
    except (OSError, IndexError):
        return "dev"


VERSION = _version()

# httpx logs full request lines at INFO; keep it quiet.
logging.getLogger("httpx").setLevel(logging.WARNING)

VIDEO_ID = re.compile(r"^[A-Za-z0-9_-]{11}$")
CHANNEL_ID = re.compile(r"^UC[A-Za-z0-9_-]{22}$")
PLAYLIST_ID = re.compile(r"^[A-Za-z0-9_-]{10,64}$")
HANDLE = re.compile(r"^@?[A-Za-z0-9._\-·]{3,100}$")
USERNAME = re.compile(r"^[A-Za-z0-9]{1,60}$")
FB_ID = re.compile(r"^[0-9]{1,25}$")
FB_HOSTS = {"facebook.com", "www.facebook.com", "m.facebook.com", "web.facebook.com", "fb.watch", "fb.com", "www.fb.com"}


# ---------- request models ----------


class VideosReq(BaseModel):
    video_ids: list[str] = Field(min_length=1, max_length=500)

    @field_validator("video_ids")
    @classmethod
    def _ids(cls, v: list[str]) -> list[str]:
        for vid in v:
            if not VIDEO_ID.match(vid):
                raise ValueError(f"invalid video id: {vid!r}")
        return v


class ResolveChannelReq(BaseModel):
    handle: str | None = None
    channel_id: str | None = None
    username: str | None = None

    @model_validator(mode="after")
    def _one(self) -> "ResolveChannelReq":
        given = [x for x in (self.handle, self.channel_id, self.username) if x]
        if len(given) != 1:
            raise ValueError("give exactly one of handle, channel_id, username")
        if self.handle and not HANDLE.match(self.handle):
            raise ValueError("invalid handle")
        if self.channel_id and not CHANNEL_ID.match(self.channel_id):
            raise ValueError("invalid channel id")
        if self.username and not USERNAME.match(self.username):
            raise ValueError("invalid username")
        return self


class SearchReq(BaseModel):
    query: str = Field(min_length=1, max_length=100)
    max_results: int = Field(default=5, ge=1, le=10)


class PlaylistReq(BaseModel):
    playlist_id: str
    max_items: int = Field(default=200, ge=1, le=500)

    @field_validator("playlist_id")
    @classmethod
    def _pid(cls, v: str) -> str:
        if not PLAYLIST_ID.match(v):
            raise ValueError("invalid playlist id")
        return v


class SweepReq(BaseModel):
    channel_id: str
    max_videos: int = Field(default=25, ge=1, le=200)

    @field_validator("channel_id")
    @classmethod
    def _cid(cls, v: str) -> str:
        if not CHANNEL_ID.match(v):
            raise ValueError("invalid channel id")
        return v


def _fb_id(v: str) -> str:
    if not FB_ID.match(v):
        raise ValueError("invalid Facebook id")
    return v


class FBAppReq(BaseModel):
    app_id: str

    @field_validator("app_id")
    @classmethod
    def _id(cls, v: str) -> str:
        return _fb_id(v)


class FBInspectReq(BaseModel):
    input_token: str = Field(min_length=20, max_length=1000)
    app_id: str

    @field_validator("app_id")
    @classmethod
    def _id(cls, v: str) -> str:
        return _fb_id(v)


class FBOEmbedReq(BaseModel):
    url: str = Field(max_length=500)
    kind: str

    @field_validator("url")
    @classmethod
    def _url(cls, v: str) -> str:
        u = urlsplit(v)
        if u.scheme != "https" or (u.hostname or "").lower() not in FB_HOSTS:
            raise ValueError("only https Facebook URLs")
        return v

    @field_validator("kind")
    @classmethod
    def _kind(cls, v: str) -> str:
        if v not in ("video", "post", "page"):
            raise ValueError("kind must be video, post or page")
        return v


class FBVideoReq(BaseModel):
    video_id: str

    @field_validator("video_id")
    @classmethod
    def _id(cls, v: str) -> str:
        return _fb_id(v)


class FBSweepReq(BaseModel):
    page_id: str
    max_videos: int = Field(default=25, ge=1, le=200)

    @field_validator("page_id")
    @classmethod
    def _id(cls, v: str) -> str:
        return _fb_id(v)


TWITCH_LOGIN = re.compile(r"^[A-Za-z0-9_]{1,25}$")
TWITCH_VIDEO = re.compile(r"^[0-9]{1,20}$")
TWITCH_CLIP = re.compile(r"^[A-Za-z0-9_-]{1,100}$")
TWITCH_CLIENT = re.compile(r"^[A-Za-z0-9]{10,64}$")


class OEmbedReq(BaseModel):
    platform: str
    url: str = Field(max_length=500)

    @model_validator(mode="after")
    def _check(self) -> "OEmbedReq":
        if self.platform not in ("tiktok", "vimeo", "x"):
            raise ValueError("platform must be tiktok, vimeo or x")
        if not host_ok(self.platform, self.url):
            raise ValueError(f"only https {self.platform} URLs")
        return self


class IGOEmbedReq(BaseModel):
    url: str = Field(max_length=500)

    @field_validator("url")
    @classmethod
    def _url(cls, v: str) -> str:
        if not host_ok("instagram", v):
            raise ValueError("only https Instagram URLs")
        return v


class TwitchReq(BaseModel):
    kind: str
    id: str

    @model_validator(mode="after")
    def _check(self) -> "TwitchReq":
        pat = {"channel": TWITCH_LOGIN, "video": TWITCH_VIDEO, "clip": TWITCH_CLIP}.get(self.kind)
        if pat is None:
            raise ValueError("kind must be channel, video or clip")
        if not pat.match(self.id):
            raise ValueError("invalid Twitch id")
        return self


# ---------- app ----------


def create_app() -> FastAPI:
    token = os.environ.get("GEOPULSE_CHECKER_TOKEN", "")

    @asynccontextmanager
    async def lifespan(app: FastAPI):
        app.state.http = httpx.AsyncClient(
            timeout=httpx.Timeout(15.0, connect=5.0),
            limits=httpx.Limits(max_connections=20),
            headers={"User-Agent": f"GeoPulse-api-checker/{VERSION}"},
        )
        yield
        await app.state.http.aclose()

    app = FastAPI(title="GeoPulse api-checker", version=VERSION, lifespan=lifespan,
                  docs_url=None, redoc_url=None, openapi_url=None)

    def require_token(authorization: str = Header(default="")) -> None:
        if len(token) < 16:
            raise HTTPException(503, "GEOPULSE_CHECKER_TOKEN is not configured (min 16 chars)")
        given = authorization[7:] if authorization.startswith("Bearer ") else ""
        if not hmac.compare_digest(given.encode(), token.encode()):
            raise HTTPException(401, "invalid token")

    def youtube(request: Request, x_youtube_api_key: str = Header(default="")) -> YouTube:
        key = x_youtube_api_key.strip()
        if not key or len(key) > 200:
            raise HTTPException(400, "X-YouTube-Api-Key header is required")
        return YouTube(request.app.state.http, key)

    def facebook(request: Request, x_meta_token: str = Header(default=""),
                 x_meta_app_secret: str = Header(default="")) -> Facebook:
        tok = x_meta_token.strip()
        if not tok or len(tok) > 1000:
            raise HTTPException(400, "X-Meta-Token header is required")
        return Facebook(request.app.state.http, tok, x_meta_app_secret.strip())

    @app.exception_handler(FacebookError)
    async def _fb_error(_: Request, e: FacebookError) -> JSONResponse:
        return JSONResponse(
            status_code=502,
            content={
                "error": {"upstream_status": e.status, "reason": f"fb_{e.code}", "message": e.message},
                "quota_units": e.calls,
            },
        )

    def twitch(request: Request, x_twitch_client_id: str = Header(default=""),
               x_twitch_client_secret: str = Header(default="")) -> Twitch:
        cid, sec = x_twitch_client_id.strip(), x_twitch_client_secret.strip()
        if not TWITCH_CLIENT.match(cid) or not TWITCH_CLIENT.match(sec):
            raise HTTPException(400, "X-Twitch-Client-Id and X-Twitch-Client-Secret headers are required")
        return Twitch(request.app.state.http, cid, sec)

    @app.exception_handler(PlatformError)
    async def _platform_error(_: Request, e: PlatformError) -> JSONResponse:
        return JSONResponse(
            status_code=502,
            content={
                "error": {"upstream_status": e.status, "reason": f"{e.platform}_{e.reason}", "message": e.message},
                "quota_units": e.calls,
            },
        )

    @app.exception_handler(YouTubeError)
    async def _yt_error(_: Request, e: YouTubeError) -> JSONResponse:
        return JSONResponse(
            status_code=502,
            content={
                "error": {"upstream_status": e.status, "reason": e.reason, "message": e.message},
                "quota_units": e.quota_units,
            },
        )

    @app.exception_handler(httpx.HTTPError)
    async def _net_error(_: Request, e: httpx.HTTPError) -> JSONResponse:
        return JSONResponse(
            status_code=504,
            content={"error": {"upstream_status": 0, "reason": "network", "message": type(e).__name__}, "quota_units": 0},
        )

    @app.get("/health")
    async def health() -> dict:
        return {"ok": True, "version": VERSION}

    auth = [Depends(require_token)]

    @app.post("/youtube/test-key", dependencies=auth)
    async def test_key(yt: YouTube = Depends(youtube)) -> dict:
        # One 1-unit call against a long-lived public video ("Me at the zoo").
        vids = await yt.videos(["jNQXAC9IVRw"])
        return {"ok": True, "sample_found": vids[0]["found"], "quota_units": yt.quota_units}

    @app.post("/youtube/videos", dependencies=auth)
    async def videos(req: VideosReq, yt: YouTube = Depends(youtube)) -> dict:
        return {"videos": await yt.videos(req.video_ids), "quota_units": yt.quota_units}

    @app.post("/youtube/resolve-channel", dependencies=auth)
    async def resolve_channel(req: ResolveChannelReq, yt: YouTube = Depends(youtube)) -> dict:
        if req.handle:
            h = req.handle if req.handle.startswith("@") else "@" + req.handle
            ch = await yt.channel("forHandle", h)
        elif req.channel_id:
            ch = await yt.channel("id", req.channel_id)
        else:
            ch = await yt.channel("forUsername", req.username)
        return {"channel": ch, "quota_units": yt.quota_units}

    @app.post("/youtube/search-channels", dependencies=auth)
    async def search_channels(req: SearchReq, yt: YouTube = Depends(youtube)) -> dict:
        return {"channels": await yt.search_channels(req.query, req.max_results), "quota_units": yt.quota_units}

    @app.post("/youtube/playlist", dependencies=auth)
    async def playlist(req: PlaylistReq, yt: YouTube = Depends(youtube)) -> dict:
        info = await yt.playlist(req.playlist_id)
        ids = await yt.playlist_video_ids(req.playlist_id, req.max_items) if info else []
        return {"playlist": info, "video_ids": ids, "quota_units": yt.quota_units}

    @app.post("/youtube/channel-sweep", dependencies=auth)
    async def channel_sweep(req: SweepReq, yt: YouTube = Depends(youtube)) -> dict:
        out = await yt.channel_sweep(req.channel_id, req.max_videos)
        out["quota_units"] = yt.quota_units
        return out

    # ---------- Facebook (Meta Graph API, read-only) ----------

    @app.post("/facebook/test-app", dependencies=auth)
    async def fb_test_app(req: FBAppReq, fb: Facebook = Depends(facebook)) -> dict:
        return {"app": await fb.app_info(req.app_id), "quota_units": fb.calls}

    @app.post("/facebook/inspect-token", dependencies=auth)
    async def fb_inspect(req: FBInspectReq, fb: Facebook = Depends(facebook)) -> dict:
        """X-Meta-Token is the app token (app_id|secret). A Page token comes
        back as one Page; a user token is swapped for a long-lived one and
        turned into the never-expiring Page tokens of the Pages it manages."""
        info = await fb.debug_token(req.input_token)
        out: dict = {"token": info, "pages": []}
        if not info["is_valid"] or info["app_id"] != req.app_id:
            out["quota_units"] = fb.calls
            return out
        if info["type"] == "PAGE":
            me = await fb.get("me", {"fields": "id,name,link"}, token=req.input_token)
            out["pages"] = [{"id": str(me.get("id", "")), "name": me.get("name", ""), "link": me.get("link"),
                             "access_token": req.input_token}]
        elif info["type"] == "USER":
            long = await fb.exchange_user_token(req.app_id, req.input_token)
            out["user_token_expires_in"] = long["expires_in"]
            out["pages"] = await fb.my_pages(long["access_token"] or req.input_token)
        out["quota_units"] = fb.calls
        return out

    @app.post("/facebook/oembed", dependencies=auth)
    async def fb_oembed(req: FBOEmbedReq, fb: Facebook = Depends(facebook)) -> dict:
        return {"oembed": await fb.oembed(req.kind, req.url), "quota_units": fb.calls}

    @app.post("/facebook/video", dependencies=auth)
    async def fb_video(req: FBVideoReq, fb: Facebook = Depends(facebook)) -> dict:
        return {"video": await fb.video(req.video_id), "quota_units": fb.calls}

    @app.post("/facebook/page-sweep", dependencies=auth)
    async def fb_sweep(req: FBSweepReq, fb: Facebook = Depends(facebook)) -> dict:
        out = await fb.page_sweep(req.page_id, req.max_videos)
        out["quota_units"] = fb.calls
        return out

    @app.post("/instagram/oembed", dependencies=auth)
    async def ig_oembed(req: IGOEmbedReq, fb: Facebook = Depends(facebook)) -> dict:
        return {"oembed": await fb.instagram_oembed(req.url), "quota_units": fb.calls}

    # ---------- TikTok, Vimeo, X (public oEmbed, no key) ----------

    @app.post("/oembed", dependencies=auth)
    async def oembed(req: OEmbedReq, request: Request) -> dict:
        oe = OEmbed(request.app.state.http)
        return {"oembed": await oe.check(req.platform, req.url), "quota_units": oe.calls}

    # ---------- Twitch (Helix, app token) ----------

    @app.post("/twitch/test", dependencies=auth)
    async def twitch_test(tw: Twitch = Depends(twitch)) -> dict:
        out = await tw.test()
        out["quota_units"] = tw.calls
        return out

    @app.post("/twitch/check", dependencies=auth)
    async def twitch_check(req: TwitchReq, tw: Twitch = Depends(twitch)) -> dict:
        if req.kind == "channel":
            out = {"channel": await tw.channel(req.id.lower())}
        elif req.kind == "video":
            out = {"video": await tw.video(req.id)}
        else:
            out = {"clip": await tw.clip(req.id)}
        out["quota_units"] = tw.calls
        return out

    return app


app = create_app()
