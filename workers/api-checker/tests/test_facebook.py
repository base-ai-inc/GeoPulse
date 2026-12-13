"""api-checker Facebook tests against mocked Graph API responses."""

from __future__ import annotations

import hashlib
import hmac

import httpx
import pytest
import respx
from fastapi.testclient import TestClient

from app.facebook import GRAPH, VERSION
from app.main import create_app

TOKEN = "test-token-0123456789abcdef"
APP_ID = "1234567890"
SECRET = "0123456789abcdef0123456789abcdef"
APP_TOKEN = f"{APP_ID}|{SECRET}"
PAGE_TOKEN = "EAAPageTokenForTests0123456789"
G = f"{GRAPH}/{VERSION}"


def hdr(token: str, secret: str = "") -> dict:
    h = {"Authorization": f"Bearer {TOKEN}", "X-Meta-Token": token}
    if secret:
        h["X-Meta-App-Secret"] = secret
    return h


@pytest.fixture()
def client(monkeypatch):
    monkeypatch.setenv("GEOPULSE_CHECKER_TOKEN", TOKEN)
    with TestClient(create_app()) as c:
        yield c


def test_needs_meta_token(client):
    r = client.post("/facebook/test-app", json={"app_id": APP_ID}, headers={"Authorization": f"Bearer {TOKEN}"})
    assert r.status_code == 400


@respx.mock
def test_test_app_sends_token_in_header_not_url(client):
    route = respx.get(f"{G}/{APP_ID}").mock(return_value=httpx.Response(200, json={"id": APP_ID, "name": "GeoPulse"}))
    r = client.post("/facebook/test-app", json={"app_id": APP_ID}, headers=hdr(APP_TOKEN))
    assert r.status_code == 200
    assert r.json() == {"app": {"id": APP_ID, "name": "GeoPulse"}, "quota_units": 1}
    req = route.calls.last.request
    assert req.headers["Authorization"] == "Bearer " + APP_TOKEN
    assert SECRET not in str(req.url)
    assert "appsecret_proof" not in str(req.url)  # app tokens take no proof


@respx.mock
def test_graph_error_maps_to_reason(client):
    respx.get(f"{G}/{APP_ID}").mock(return_value=httpx.Response(400, json={
        "error": {"message": "Invalid OAuth access token.", "type": "OAuthException", "code": 190}}))
    r = client.post("/facebook/test-app", json={"app_id": APP_ID}, headers=hdr(APP_TOKEN))
    assert r.status_code == 502
    assert r.json()["error"]["reason"] == "fb_190"
    assert r.json()["quota_units"] == 1


@respx.mock
def test_oembed_found_and_not_found(client):
    url = "https://www.facebook.com/watch/?v=123"
    respx.get(f"{G}/oembed_video").mock(side_effect=[
        httpx.Response(200, json={"type": "video", "provider_name": "Facebook", "html": "<iframe></iframe>", "width": 500}),
        httpx.Response(400, json={"error": {"message": "Unsupported get request.", "code": 100, "error_subcode": 33}}),
    ])
    r = client.post("/facebook/oembed", json={"url": url, "kind": "video"}, headers=hdr(APP_TOKEN))
    assert r.status_code == 200 and r.json()["oembed"]["found"] is True and r.json()["oembed"]["has_html"] is True
    r = client.post("/facebook/oembed", json={"url": url, "kind": "video"}, headers=hdr(APP_TOKEN))
    assert r.status_code == 200
    assert r.json()["oembed"] == {"found": False, "code": 100, "subcode": 33, "message": "Unsupported get request."}


def test_oembed_refuses_other_hosts(client):
    r = client.post("/facebook/oembed", json={"url": "https://evil.example/watch?v=1", "kind": "video"}, headers=hdr(APP_TOKEN))
    assert r.status_code == 422
    r = client.post("/facebook/oembed", json={"url": "http://www.facebook.com/x", "kind": "page"}, headers=hdr(APP_TOKEN))
    assert r.status_code == 422


@respx.mock
def test_video_status_with_appsecret_proof(client):
    route = respx.get(f"{G}/555").mock(return_value=httpx.Response(200, json={
        "id": "555", "title": "Launch", "permalink_url": "/MammothClub/videos/555/", "published": True,
        "embeddable": False, "status": {"video_status": "ready", "processing_phase": {"status": "complete"}}}))
    r = client.post("/facebook/video", json={"video_id": "555"}, headers=hdr(PAGE_TOKEN, SECRET))
    v = r.json()["video"]
    assert v["found"] and v["video_status"] == "ready" and v["processing_phase"] == "complete"
    assert v["permalink_url"] == "https://www.facebook.com/MammothClub/videos/555/"
    assert v["embeddable"] is False
    proof = hmac.new(SECRET.encode(), PAGE_TOKEN.encode(), hashlib.sha256).hexdigest()
    assert route.calls.last.request.url.params["appsecret_proof"] == proof
    assert PAGE_TOKEN not in str(route.calls.last.request.url)


@respx.mock
def test_video_not_visible_is_soft(client):
    respx.get(f"{G}/556").mock(return_value=httpx.Response(400, json={
        "error": {"message": "Object with ID '556' does not exist", "code": 100, "error_subcode": 33}}))
    r = client.post("/facebook/video", json={"video_id": "556"}, headers=hdr(PAGE_TOKEN, SECRET))
    assert r.status_code == 200 and r.json()["video"]["found"] is False


@respx.mock
def test_page_sweep_paginates_and_tolerates_reels_error(client):
    respx.get(f"{G}/42").mock(return_value=httpx.Response(200, json={
        "id": "42", "name": "Mammoth Club", "link": "https://www.facebook.com/MammothClub", "is_published": True,
        "fan_count": 10, "followers_count": 12}))
    vids = respx.get(f"{G}/42/videos").mock(side_effect=[
        httpx.Response(200, json={"data": [{"id": "1", "status": {"video_status": "ready"}}],
                                  "paging": {"cursors": {"after": "A"}, "next": "https://graph.facebook.com/next"}}),
        httpx.Response(200, json={"data": [{"id": "2", "status": {"video_status": "processing"}}],
                                  "paging": {"cursors": {"after": "B"}}}),
    ])
    respx.get(f"{G}/42/video_reels").mock(return_value=httpx.Response(403, json={
        "error": {"message": "Requires pages_read_engagement", "code": 200}}))
    r = client.post("/facebook/page-sweep", json={"page_id": "42", "max_videos": 5}, headers=hdr(PAGE_TOKEN, SECRET))
    body = r.json()
    assert r.status_code == 200
    assert [v["id"] for v in body["videos"]] == ["1", "2"]
    assert body["reels"] == [] and "pages_read_engagement" in body["reels_error"]
    assert body["page"]["name"] == "Mammoth Club"
    assert vids.calls[1].request.url.params["after"] == "A"
    assert body["quota_units"] == 4


@respx.mock
def test_inspect_page_token(client):
    respx.get(f"{G}/debug_token").mock(return_value=httpx.Response(200, json={"data": {
        "is_valid": True, "type": "PAGE", "app_id": APP_ID, "profile_id": "42", "expires_at": 0, "scopes": ["pages_read_engagement"]}}))
    respx.get(f"{G}/me").mock(return_value=httpx.Response(200, json={"id": "42", "name": "Mammoth Club", "link": "https://www.facebook.com/MammothClub"}))
    r = client.post("/facebook/inspect-token", json={"input_token": PAGE_TOKEN, "app_id": APP_ID}, headers=hdr(APP_TOKEN, SECRET))
    body = r.json()
    assert body["token"]["type"] == "PAGE" and body["token"]["expires_at"] == 0
    assert body["pages"] == [{"id": "42", "name": "Mammoth Club", "link": "https://www.facebook.com/MammothClub", "access_token": PAGE_TOKEN}]


@respx.mock
def test_inspect_user_token_returns_page_tokens(client):
    user_token = "EAAUserShortLived0123456789"
    respx.get(f"{G}/debug_token").mock(return_value=httpx.Response(200, json={"data": {
        "is_valid": True, "type": "USER", "app_id": APP_ID, "user_id": "7", "expires_at": 1700000000}}))
    ex = respx.get(f"{G}/oauth/access_token").mock(return_value=httpx.Response(200, json={"access_token": "EAALongLived", "expires_in": 5183944}))
    acc = respx.get(f"{G}/me/accounts").mock(return_value=httpx.Response(200, json={"data": [
        {"id": "42", "name": "Mammoth Club", "access_token": "EAAPage42"},
        {"id": "43", "name": "No token"}]}))
    r = client.post("/facebook/inspect-token", json={"input_token": user_token, "app_id": APP_ID}, headers=hdr(APP_TOKEN, SECRET))
    body = r.json()
    assert [p["id"] for p in body["pages"]] == ["42"]
    assert body["pages"][0]["access_token"] == "EAAPage42"
    assert ex.calls.last.request.url.params["fb_exchange_token"] == user_token
    assert acc.calls.last.request.headers["Authorization"] == "Bearer EAALongLived"


@respx.mock
def test_inspect_token_from_other_app_stops(client):
    respx.get(f"{G}/debug_token").mock(return_value=httpx.Response(200, json={"data": {
        "is_valid": True, "type": "USER", "app_id": "999"}}))
    r = client.post("/facebook/inspect-token", json={"input_token": PAGE_TOKEN, "app_id": APP_ID}, headers=hdr(APP_TOKEN, SECRET))
    assert r.status_code == 200 and r.json()["pages"] == []
