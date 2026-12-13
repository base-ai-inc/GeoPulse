"""api-checker tests against recorded YouTube API fixtures (no live key needed)."""

from __future__ import annotations

import json
from pathlib import Path

import httpx
import pytest
import respx
from fastapi.testclient import TestClient

from app.main import create_app
from app.youtube import API_BASE

FIX = Path(__file__).parent / "fixtures"
TOKEN = "test-token-0123456789abcdef"
HEADERS = {"Authorization": f"Bearer {TOKEN}", "X-YouTube-Api-Key": "AIzaTEST"}


def fixture(name: str) -> dict:
    return json.loads((FIX / name).read_text(encoding="utf-8"))


@pytest.fixture()
def client(monkeypatch):
    monkeypatch.setenv("GEOPULSE_CHECKER_TOKEN", TOKEN)
    with TestClient(create_app()) as c:
        yield c


def test_health_is_public(client):
    assert client.get("/health").json()["ok"] is True


def test_requires_token(client):
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1"]}, headers={"X-YouTube-Api-Key": "k"})
    assert r.status_code == 401
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1"]},
                    headers={"Authorization": "Bearer wrong-token-xxxxxxxx", "X-YouTube-Api-Key": "k"})
    assert r.status_code == 401


def test_requires_api_key(client):
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1"]}, headers={"Authorization": f"Bearer {TOKEN}"})
    assert r.status_code == 400


def test_rejects_bad_video_id(client):
    r = client.post("/youtube/videos", json={"video_ids": ["../etc/passwd"]}, headers=HEADERS)
    assert r.status_code == 422


@respx.mock
def test_videos_normalized_and_missing(client):
    route = respx.get(f"{API_BASE}/videos").mock(return_value=httpx.Response(200, json=fixture("videos_mixed.json")))
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1", "AAAAAAAAAA2", "AAAAAAAAAA9"]}, headers=HEADERS)
    assert r.status_code == 200
    body = r.json()
    assert body["quota_units"] == 1
    v1, v2, v9 = body["videos"]
    assert v1["region_restriction"] == {"allowed": None, "blocked": ["DE", "FR"]}
    assert v1["stats"]["views"] == 1234
    assert v2["region_restriction"]["allowed"] == ["US"]
    assert v2["yt_rating"] == "ytAgeRestricted"
    assert v2["embeddable"] is False
    assert v9 == {"id": "AAAAAAAAAA9", "found": False}
    # API key goes in a header, never the URL.
    req = route.calls.last.request
    assert req.headers["X-Goog-Api-Key"] == "AIzaTEST"
    assert "AIzaTEST" not in str(req.url)


@respx.mock
def test_videos_batches_of_50(client):
    route = respx.get(f"{API_BASE}/videos").mock(return_value=httpx.Response(200, json={"items": []}))
    ids = [f"A{i:010d}" for i in range(120)]
    r = client.post("/youtube/videos", json={"video_ids": ids}, headers=HEADERS)
    assert r.status_code == 200
    assert route.call_count == 3
    assert r.json()["quota_units"] == 3


@respx.mock
def test_resolve_handle(client):
    route = respx.get(f"{API_BASE}/channels").mock(return_value=httpx.Response(200, json=fixture("channel.json")))
    r = client.post("/youtube/resolve-channel", json={"handle": "examplechannel"}, headers=HEADERS)
    ch = r.json()["channel"]
    assert ch["id"] == "UCaaaaaaaaaaaaaaaaaaaaaa"
    assert ch["uploads_playlist_id"] == "UUaaaaaaaaaaaaaaaaaaaaaa"
    assert route.calls.last.request.url.params["forHandle"] == "@examplechannel"


@respx.mock
def test_resolve_unknown_channel(client):
    respx.get(f"{API_BASE}/channels").mock(return_value=httpx.Response(200, json={"items": []}))
    r = client.post("/youtube/resolve-channel", json={"handle": "@nobody-here"}, headers=HEADERS)
    assert r.json()["channel"] is None


@respx.mock
def test_search_costs_101_units(client):
    respx.get(f"{API_BASE}/search").mock(return_value=httpx.Response(200, json=fixture("search_channels.json")))
    respx.get(f"{API_BASE}/channels").mock(return_value=httpx.Response(200, json=fixture("channel.json")))
    r = client.post("/youtube/search-channels", json={"query": "Example Channel"}, headers=HEADERS)
    body = r.json()
    assert body["quota_units"] == 101
    assert body["channels"][0]["subscriber_count"] == 42


@respx.mock
def test_channel_sweep_paginates(client):
    respx.get(f"{API_BASE}/channels").mock(return_value=httpx.Response(200, json=fixture("channel.json")))
    respx.get(f"{API_BASE}/playlistItems").mock(side_effect=[
        httpx.Response(200, json=fixture("playlist_items_page1.json")),
        httpx.Response(200, json=fixture("playlist_items_page2.json")),
    ])
    respx.get(f"{API_BASE}/videos").mock(return_value=httpx.Response(200, json=fixture("videos_mixed.json")))
    r = client.post("/youtube/channel-sweep", json={"channel_id": "UCaaaaaaaaaaaaaaaaaaaaaa", "max_videos": 25}, headers=HEADERS)
    body = r.json()
    assert [v["id"] for v in body["videos"]] == ["AAAAAAAAAA1", "AAAAAAAAAA2", "AAAAAAAAAA3"]
    assert body["videos"][2]["found"] is False
    assert body["quota_units"] == 4  # channels + 2 playlistItems pages + videos


@respx.mock
def test_quota_error_is_reported(client):
    respx.get(f"{API_BASE}/videos").mock(return_value=httpx.Response(403, json=fixture("error_quota.json")))
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1"]}, headers=HEADERS)
    assert r.status_code == 502
    body = r.json()
    assert body["error"]["reason"] == "quotaExceeded"
    assert body["quota_units"] == 1


@respx.mock
def test_invalid_key_reason_from_error_info(client):
    respx.get(f"{API_BASE}/videos").mock(return_value=httpx.Response(400, json=fixture("error_key_invalid.json")))
    r = client.post("/youtube/test-key", headers=HEADERS)
    assert r.status_code == 502
    assert r.json()["error"]["reason"] == "API_KEY_INVALID"


@respx.mock
def test_network_error(client):
    respx.get(f"{API_BASE}/videos").mock(side_effect=httpx.ConnectTimeout("boom"))
    r = client.post("/youtube/videos", json={"video_ids": ["AAAAAAAAAA1"]}, headers=HEADERS)
    assert r.status_code == 504
