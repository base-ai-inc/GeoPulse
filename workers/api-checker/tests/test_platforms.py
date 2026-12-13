"""api-checker tests for TikTok, Vimeo, X, Instagram and Twitch against mocked APIs."""

from __future__ import annotations

import httpx
import pytest
import respx
from fastapi.testclient import TestClient

from app import platforms
from app.facebook import GRAPH, VERSION
from app.main import create_app

TOKEN = "test-token-0123456789abcdef"
AUTH = {"Authorization": f"Bearer {TOKEN}"}
CID = "abcdefghij0123456789abcdefghij"
SECRET = "secret0123456789abcdefghijklmn"
TW = {**AUTH, "X-Twitch-Client-Id": CID, "X-Twitch-Client-Secret": SECRET}


@pytest.fixture()
def client(monkeypatch):
    monkeypatch.setenv("GEOPULSE_CHECKER_TOKEN", TOKEN)
    platforms._twitch_tokens.clear()
    with TestClient(create_app()) as c:
        yield c


def test_oembed_rejects_other_hosts(client):
    for body in ({"platform": "vimeo", "url": "https://evil.example/123"},
                 {"platform": "x", "url": "http://x.com/a/status/1"},
                 {"platform": "myspace", "url": "https://myspace.com/a"}):
        assert client.post("/oembed", json=body, headers=AUTH).status_code == 422


@respx.mock
def test_vimeo_found_and_missing(client):
    route = respx.get(platforms.OEMBED["vimeo"]).mock(side_effect=[
        httpx.Response(200, json={"type": "video", "title": "Launch", "author_name": "Mammoth", "html": "<iframe>",
                                  "video_id": 76979871, "duration": 62}),
        httpx.Response(404, text="404 Not Found"),
        httpx.Response(403, json={"domain_status_code": 403}),
    ])
    r = client.post("/oembed", json={"platform": "vimeo", "url": "https://vimeo.com/76979871"}, headers=AUTH).json()
    assert r["oembed"]["found"] is True and r["oembed"]["title"] == "Launch" and r["quota_units"] == 1
    assert route.calls.last.request.url.params["url"] == "https://vimeo.com/76979871"
    r = client.post("/oembed", json={"platform": "vimeo", "url": "https://vimeo.com/1"}, headers=AUTH).json()
    assert r["oembed"] == {"found": False, "code": 404, "message": "HTTP 404"}
    r = client.post("/oembed", json={"platform": "vimeo", "url": "https://vimeo.com/2"}, headers=AUTH).json()
    assert r["oembed"]["found"] is False and r["oembed"]["code"] == 403


@respx.mock
def test_tiktok_short_link_resolved_on_tiktok_only(client):
    respx.get("https://vm.tiktok.com/ZMabc123/").mock(return_value=httpx.Response(
        301, headers={"Location": "https://www.tiktok.com/@mammothclub/video/7234567890123456789?_r=1"}))
    oe = respx.get(platforms.OEMBED["tiktok"]).mock(return_value=httpx.Response(200, json={
        "title": "Big news", "author_name": "Mammoth Club", "html": "<blockquote>", "embed_product_id": "7234567890123456789"}))
    r = client.post("/oembed", json={"platform": "tiktok", "url": "https://vm.tiktok.com/ZMabc123/"}, headers=AUTH).json()
    assert r["oembed"]["found"] is True
    assert r["oembed"]["resolved_url"] == "https://www.tiktok.com/@mammothclub/video/7234567890123456789"
    assert oe.calls.last.request.url.params["url"] == r["oembed"]["resolved_url"]
    assert r["quota_units"] == 2

    respx.get("https://vm.tiktok.com/ZMevil/").mock(return_value=httpx.Response(
        302, headers={"Location": "https://evil.example/phish"}))
    r = client.post("/oembed", json={"platform": "tiktok", "url": "https://vm.tiktok.com/ZMevil/"}, headers=AUTH)
    assert r.status_code == 502 and r.json()["error"]["reason"] == "tiktok_redirect"


@respx.mock
def test_tiktok_error_body_is_not_found(client):
    respx.get(platforms.OEMBED["tiktok"]).mock(return_value=httpx.Response(400, json={"code": 400, "message": "Something went wrong"}))
    r = client.post("/oembed", json={"platform": "tiktok", "url": "https://www.tiktok.com/@a/video/1"}, headers=AUTH).json()
    assert r["oembed"]["found"] is False and r["oembed"]["message"] == "Something went wrong"


@respx.mock
def test_x_rate_limit_is_an_error(client):
    route = respx.get(platforms.OEMBED["x"]).mock(return_value=httpx.Response(429))
    r = client.post("/oembed", json={"platform": "x", "url": "https://x.com/a/status/1"}, headers=AUTH)
    assert r.status_code == 502 and r.json()["error"]["reason"] == "x_rate_limited"
    assert route.calls.last.request.url.params["dnt"] == "true"


@respx.mock
def test_moved_endpoint_is_an_error_not_missing(client):
    respx.get(platforms.OEMBED["vimeo"]).mock(return_value=httpx.Response(301, headers={"Location": "https://elsewhere.example/"}))
    r = client.post("/oembed", json={"platform": "vimeo", "url": "https://vimeo.com/1"}, headers=AUTH)
    assert r.status_code == 502 and r.json()["error"]["reason"] == "vimeo_upstream"


@respx.mock
def test_instagram_oembed_uses_meta_app_token(client):
    route = respx.get(f"{GRAPH}/{VERSION}/instagram_oembed").mock(return_value=httpx.Response(
        200, json={"html": "<blockquote>", "provider_name": "Instagram", "thumbnail_url": "https://x/y.jpg"}))
    h = {**AUTH, "X-Meta-Token": "1234567890|0123456789abcdef0123456789abcdef"}
    r = client.post("/instagram/oembed", json={"url": "https://www.instagram.com/p/C1a2B3c4D5e/"}, headers=h).json()
    assert r["oembed"]["found"] is True and r["quota_units"] == 1
    assert "0123456789abcdef0123456789abcdef" not in str(route.calls.last.request.url)
    bad = client.post("/instagram/oembed", json={"url": "https://www.facebook.com/x"}, headers=h)
    assert bad.status_code == 422


def test_twitch_needs_credentials(client):
    assert client.post("/twitch/test", headers=AUTH).status_code == 400
    r = client.post("/twitch/check", json={"kind": "channel", "id": "bad name!"}, headers=TW)
    assert r.status_code == 422


@respx.mock
def test_twitch_channel_live_and_token_cached(client):
    tok = respx.post(platforms.TWITCH_TOKEN_URL).mock(return_value=httpx.Response(200, json={"access_token": "apptok", "expires_in": 3600}))
    users = respx.get(f"{platforms.HELIX}/users").mock(return_value=httpx.Response(200, json={"data": [
        {"id": "42", "login": "mammothclub", "display_name": "MammothClub", "broadcaster_type": "affiliate"}]}))
    respx.get(f"{platforms.HELIX}/streams").mock(return_value=httpx.Response(200, json={"data": [
        {"type": "live", "title": "Live!", "viewer_count": 12}]}))
    r = client.post("/twitch/check", json={"kind": "channel", "id": "MammothClub"}, headers=TW).json()
    assert r["channel"]["found"] is True and r["channel"]["live"] is True and r["quota_units"] == 3
    req = users.calls.last.request
    assert req.headers["Client-Id"] == CID and req.headers["Authorization"] == "Bearer apptok"
    assert req.url.params["login"] == "mammothclub"
    assert SECRET not in str(req.url)
    # The second check reuses the cached app token.
    client.post("/twitch/check", json={"kind": "channel", "id": "mammothclub"}, headers=TW)
    assert tok.call_count == 1


@respx.mock
def test_twitch_missing_video_and_bad_secret(client):
    respx.post(platforms.TWITCH_TOKEN_URL).mock(return_value=httpx.Response(200, json={"access_token": "t", "expires_in": 3600}))
    respx.get(f"{platforms.HELIX}/videos").mock(return_value=httpx.Response(404, json={"message": "Not Found"}))
    r = client.post("/twitch/check", json={"kind": "video", "id": "2012345678"}, headers=TW).json()
    assert r["video"] == {"found": False, "id": "2012345678"}

    platforms._twitch_tokens.clear()
    respx.post(platforms.TWITCH_TOKEN_URL).mock(return_value=httpx.Response(403, json={"message": "invalid client secret"}))
    r = client.post("/twitch/test", headers=TW)
    assert r.status_code == 502 and r.json()["error"]["reason"] == "twitch_auth"


@respx.mock
def test_twitch_retries_once_on_revoked_token(client):
    respx.post(platforms.TWITCH_TOKEN_URL).mock(return_value=httpx.Response(200, json={"access_token": "t2", "expires_in": 3600}))
    respx.get(f"{platforms.HELIX}/clips").mock(side_effect=[
        httpx.Response(401, json={"message": "Invalid OAuth token"}),
        httpx.Response(200, json={"data": [{"id": "Slug", "title": "Wow", "broadcaster_name": "M"}]}),
    ])
    r = client.post("/twitch/check", json={"kind": "clip", "id": "Slug"}, headers=TW).json()
    assert r["clip"]["found"] is True
