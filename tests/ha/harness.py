"""Isolated Home Assistant harness: real core, real flows/registries, fake local bridge.

The Home Assistant version is pinned in requirements-homeassistant-<version>.txt.
pytest-homeassistant-custom-component is deliberately not used: its latest
release pins homeassistant==2026.2.3 and does not import with 2026.11.x.
Every test gets a fresh HA instance in a temporary config directory, a
loopback fake bridge manager and a patched RTSP probe; no real camera, network
or production Home Assistant is involved.
"""

import asyncio
import copy
import re
import socket
import tempfile
import unittest
from typing import NamedTuple
from unittest.mock import AsyncMock, patch

from aiohttp import web
from aiohttp.resolver import ThreadedResolver
from homeassistant import bootstrap, config_entries, core, loader
from homeassistant.auth import auth_manager_from_config
from homeassistant.data_entry_flow import EVENT_DATA_ENTRY_FLOW_PROGRESSED, FlowResultType
from homeassistant.helpers import entity_registry as er

from custom_components.netvue_bridge import bridge_api
from custom_components.netvue_bridge.const import DOMAIN, SUBENTRY_CAMERA

HOST = "192.168.10.2"
STREAM_NAME = "netvue_192_168_10_2"
# Frigate's REGEX_RTSP_CAMERA_USER_PASS (frigate/const.py, 0.18.4).
_CREDENTIALS = re.compile(r"://[a-zA-Z0-9_-]+:\S+@")


class Camera(NamedTuple):
    """A camera: the bridge config entry and the camera's subentry id."""

    entry: config_entries.ConfigEntry
    id: str


class _Resolver(ThreadedResolver):
    async def real_close(self) -> None:  # HA closes its resolver through this hook
        await self.close()


class FakeBridge:
    """Minimal Netvue Bridge session manager (same contract as the Go API). On another
    loopback address than 127.0.0.1, it stands for a bridge on another host, whose
    streams need the RTSP credentials (bridge_api.stream_url)."""

    def __init__(self, host: str = "127.0.0.1") -> None:
        self.host = host
        self.cameras: dict[str, dict] = {}
        # What the camera at an address advertises, read again by a new session.
        self._advertised: dict[str, dict] = {}
        self.added: list[dict] = []  # bodies of the camera additions
        self.updated: list[tuple[str, dict]] = []  # address and body of the camera changes
        # Status "instance_id": a new one stands for a bridge that lost its data.
        self.instance_id = "bridge-1"
        self.discovered: list[str | dict] = []
        self.relay: list[dict] = []  # the accounts' cameras the search did not find
        self.requests: list[tuple[str, str]] = []
        self.status_override: int | None = None
        # Status of the deletions only, as a bridge that refuses them.
        self.refuse_delete: int | None = None
        # Reason given with status_override, as the bridge's {"error": ...}.
        self.error: str | None = None
        # Status and error of the requests refused, by method and path, as a bridge
        # that fails one call only.
        self.refuse: dict[tuple[str, str], tuple[int, str]] = {}
        # Seconds each answer waits once the request is applied, as a slow bridge.
        self.latency = 0.0
        # Bearer token the bridge requires, as with NETVUE_API_TOKEN_FILE.
        self.api_token: str | None = None
        # Fields of GET /status naming the bridge; {} for a bridge older than them.
        self.version = {"version": "dev", "revision": bridge_api.BRIDGE_REVISION}
        # Status "rtsp_port", where the streams are read (--rtsp-listen); None for a
        # bridge older than it.
        self.rtsp_port: int | None = 8554
        # The `_sd` substream of HD cameras; False as with NETVUE_SUB_STREAM=0.
        self.sub_stream = True
        # Status "accounts": the Netvue accounts, {email, state[, error]}. A camera's
        # cloud data goes in its "cloud" field, its account in cloud["account"].
        self.accounts: list[dict] = []
        # Bodies of the Netvue accounts sent; the status and error of a refused one.
        self.account_bodies: list[dict] = []
        self.cloud_refusal: tuple[int, str] | None = None
        # Bodies of the sign-ups sent, refused as the accounts by cloud_refusal.
        self.signup_bodies: list[dict] = []
        # A camera's shares by address ({id, user, enabled}); each change asked
        # (address, POST, PUT, DELETE or LEAVE, share id, body); the status and
        # error of a refused one.
        self.shares: dict[str, list[dict]] = {}
        self.share_changes: list[tuple[str, str, str | None, dict | None]] = []
        self.share_refusal: tuple[int, str] | None = None
        # Address, key and body of each camera setting written.
        self.setting_writes: list[tuple[str, str, dict]] = []
        # Address, command and body of each camera command sent; scan_wifi's networks.
        self.command_runs: list[tuple[str, str, dict | None]] = []
        self.wifi_networks: list[dict] = []
        # Setting up a reset camera (#132): the serial of each label photo it reads
        # (None: another QR code) and the photos sent, the Wi-Fi QR codes asked,
        # the cameras on the LAN ({host, serial}) and the searches asked, the
        # bindings asked, and the status and error of a refused search or binding.
        # A photo's serial, None when its code is not a label's, or the bridge's refusal.
        self.label_photos: dict[bytes, str | None | tuple[int, str]] = {}
        self.labels_read: list[bytes] = []
        self.qr_requests: list[dict] = []
        self.setup_found: list[dict] = []
        self.searches: list[dict] = []
        self.search_refusal: tuple[int, str] | None = None
        self.bindings: list[dict] = []
        self.bind_refusal: tuple[int, str] | None = None
        self.restart()
        self.port = _free_port(host)
        self._runner: web.AppRunner | None = None

    @property
    def url(self) -> str:
        return f"http://{self.host}:{self.port}"

    @web.middleware
    async def _authenticate(self, request, handler):
        if self.api_token and request.headers.get("Authorization") != f"Bearer {self.api_token}":
            self.requests.append((request.method, request.path))
            return web.json_response({"error": "missing or invalid API token"}, status=401)
        return await handler(request)

    @web.middleware
    async def _slow(self, request, handler):
        response = await handler(request)
        await asyncio.sleep(self.latency)
        return response

    async def start(self) -> None:
        app = web.Application(middlewares=[self._authenticate, self._slow])
        base = "/api/v1/cameras"
        app.router.add_get("/api/v1/status", self._status)
        app.router.add_post("/api/v1/discovery", self._discovery)
        app.router.add_post(base, self._create)
        app.router.add_get(base + "/{host}", self._get)
        app.router.add_post(base + "/{host}/start", self._start)
        app.router.add_post(base + "/{host}/stop", self._stop)
        app.router.add_patch(base + "/{host}", self._update)
        app.router.add_delete(base + "/{host}", self._delete)
        app.router.add_put("/api/v1/cloud/accounts", self._put_account)
        app.router.add_delete("/api/v1/cloud/accounts/{email}", self._delete_account)
        app.router.add_post("/api/v1/cloud/signup", self._sign_up)
        app.router.add_put(base + "/{host}/cloud/settings/{key}", self._put_setting)
        app.router.add_post(base + "/{host}/cloud/commands/{command}", self._run_command)
        app.router.add_get(base + "/{host}/cloud/shares", self._shares)
        app.router.add_post(base + "/{host}/cloud/shares", self._shares)
        app.router.add_put(base + "/{host}/cloud/shares/{id}", self._shares)
        app.router.add_delete(base + "/{host}/cloud/shares/{id}", self._shares)
        app.router.add_post(base + "/{host}/cloud/leave", self._shares)
        app.router.add_post("/api/v1/wifi-qr", self._wifi_qr)
        app.router.add_post("/api/v1/setup/label", self._setup_label)
        app.router.add_post("/api/v1/setup/search", self._setup_search)
        app.router.add_post("/api/v1/setup/bind", self._setup_bind)
        self._runner = web.AppRunner(app)
        await self._runner.setup()
        await web.TCPSite(self._runner, self.host, self.port).start()

    def restart(self) -> None:
        """Simulate a bridge restart: it starts the cameras of its cameras file again
        (address, stream name, quality, name)."""
        self.cameras = {
            host: {key: camera[key] for key in ("host", "stream_name", "quality", "rtsp_url",
                                                "name") if key in camera}
            | {"state": "live"}
            for host, camera in self.cameras.items()}

    async def stop(self) -> None:
        """Make the manager unreachable (connection refused)."""
        if self._runner is not None:
            await self._runner.cleanup()
            self._runner = None

    def _forced(self, request):
        self.requests.append((request.method, request.path))
        if self.status_override is not None:
            if self.error is not None:
                return web.json_response({"error": self.error}, status=self.status_override)
            return web.Response(status=self.status_override)
        if (refusal := self.refuse.get((request.method, request.path))) is not None:
            return web.json_response({"error": refusal[1]}, status=refusal[0])
        return None

    async def _status(self, request):
        return self._forced(request) or web.json_response(
            {"cameras": [self.cameras[host] for host in sorted(self.cameras)],
             "instance_id": self.instance_id, "accounts": self.accounts, **self.version,
             **({} if self.rtsp_port is None else {"rtsp_port": self.rtsp_port})})

    async def _discovery(self, request):
        return self._forced(request) or web.json_response(
            {"cameras": [{"host": host} if isinstance(host, str) else host
                         for host in self.discovered],
             **({"relay": self.relay} if request.query.get("relay") == "1" else {})})

    async def _create(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        data = await request.json()
        self.added.append(dict(data))
        # Like Manager.AddCamera: idempotent, 409 on another stream name or quality,
        # or on a stream name another address uses; 400 on an unknown field.
        if set(data) - {"host", "stream_name", "quality", "name"}:
            return web.json_response({"error": "invalid camera request"}, status=400)
        data.setdefault("quality", "hd")
        name = data.pop("name", None)
        if (existing := self.cameras.get(data["host"])) is not None:
            if (existing["stream_name"], existing.get("quality", "hd")) != (data["stream_name"], data["quality"]):
                return web.json_response({"error": "conflict"}, status=409)
            if name is not None:
                existing["name"] = name
            return web.json_response(existing)
        if any(camera["stream_name"] == data["stream_name"] for camera in self.cameras.values()):
            return web.json_response({"error": "conflict"}, status=409)
        camera = {**data, "rtsp_url": f"rtsp://127.0.0.1:{self.rtsp_port or 8554}/{data['stream_name']}",
                  "state": "live", **self._sub_stream(data.get("quality", "hd")),
                  **self._advertised.pop(data["host"], {})}
        if name is not None:
            camera["name"] = name
        self.cameras[data["host"]] = camera
        return web.json_response(camera, status=202)

    async def _update(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        host = request.match_info["host"]
        data = await request.json()
        self.updated.append((host, dict(data)))
        # Like Manager.UpdateCamera: in place, the stream kept; 409 on a taken address.
        if (camera := self.cameras.get(host)) is None:
            return web.json_response({"error": "camera not found"}, status=404)
        if set(data) - {"host", "quality", "relay_quality", "name"}:
            return web.json_response({"error": "invalid camera request"}, status=400)
        new_host = data.get("host", host)
        if new_host != host and new_host in self.cameras:
            return web.json_response({"error": "conflict"}, status=409)
        if new_host != host:
            # Learnt again from the camera at the new address.
            del self.cameras[host]
            for key in ("metadata", "connection_port", "health"):
                camera.pop(key, None)
            camera.update(host=new_host, **self._advertised.pop(new_host, {}))
        camera["quality"] = data.get("quality", camera.get("quality", "hd"))
        if camera["quality"] == "sd":
            camera.pop("sub_stream", None)  # one SD session serves both streams
        if "relay_quality" in data:
            camera["relay_quality"] = data["relay_quality"]
        if "name" in data:
            camera["name"] = data["name"]
        self.cameras[new_host] = camera
        return web.json_response(camera)

    async def _put_account(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        if self.cloud_refusal is not None:
            status, error = self.cloud_refusal
            return web.json_response({"error": error}, status=status)
        body = await request.json()
        self.account_bodies.append(body)
        # Like the bridge: the account of the same e-mail, case ignored, is replaced.
        account = {"email": body["email"], "state": "connected"}
        self.accounts = [*(old for old in self.accounts if old["email"].lower() != body["email"].lower()),
                         account]
        return web.json_response(account)

    async def _sign_up(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        if self.cloud_refusal is not None:
            status, error = self.cloud_refusal
            return web.json_response({"error": error}, status=status)
        body = await request.json()
        self.signup_bodies.append(body)
        account = {"email": body["email"], "state": "connected"}
        self.accounts.append(account)
        return web.json_response(account)

    async def _delete_account(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        email = request.match_info["email"].lower()
        if not any(account["email"].lower() == email for account in self.accounts):
            return web.json_response({"error": "unknown_account"}, status=404)
        self.accounts = [account for account in self.accounts if account["email"].lower() != email]
        for camera in self.cameras.values():
            if (camera.get("cloud") or {}).get("account", "").lower() == email:
                camera.pop("cloud")
        return web.Response(status=204)

    async def _put_setting(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        host, key = request.match_info["host"], request.match_info["key"]
        body = await request.json()
        self.setting_writes.append((host, key, body))
        # Like the bridge: 404 for a setting the camera's cloud does not offer,
        # 403 for one the account may not change; else the camera, read back.
        camera = self.cameras.get(host) or {}
        setting = (camera.get("cloud") or {}).get("settings", {}).get(key)
        if setting is None:
            return web.json_response({"error": "setting not offered"}, status=404)
        if not setting.get("writable"):
            return web.json_response({"error": "owner_only"}, status=403)
        setting["value"] = body["value"]
        return web.json_response(camera)

    async def _run_command(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        host, command = request.match_info["host"], request.match_info["command"]
        body = await request.json() if request.can_read_body else None
        self.command_runs.append((host, command, body))
        # Like the bridge: 404 for a command the camera's cloud does not offer now.
        camera = self.cameras.get(host) or {}
        if command not in (camera.get("cloud") or {}).get("commands", []):
            return web.json_response({"error": "setting not offered"}, status=404)
        result = {"networks": self.wifi_networks} if command == "scan_wifi" else None
        return web.json_response({"result": result})

    async def _shares(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        if self.share_refusal is not None:
            status, error = self.share_refusal
            return web.json_response({"error": error}, status=status)
        host, share_id = request.match_info["host"], request.match_info.get("id")
        shares = self.shares.setdefault(host, [])
        if request.method == "GET":
            return web.json_response({"shares": shares})
        if request.method in ("PUT", "DELETE") and all(share["id"] != share_id for share in shares):
            return web.json_response({"error": "unknown_share"}, status=404)
        body = await request.json() if request.can_read_body else None
        leave = request.path.endswith("/leave")
        self.share_changes.append((host, "LEAVE" if leave else request.method, share_id, body))
        if leave:
            # Like the bridge: the camera's cloud data is gone once left.
            self.cameras[host].pop("cloud", None)
        elif request.method == "POST":
            share = {"id": str(7000 + len(self.share_changes)), "user": body["user"], "enabled": True}
            shares.append(share)
            return web.json_response(share, status=201)
        elif request.method == "PUT":
            next(share for share in shares if share["id"] == share_id)["enabled"] = body["enabled"]
        else:
            shares[:] = [share for share in shares if share["id"] != share_id]
        return web.Response(status=204)

    async def _wifi_qr(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        self.qr_requests.append(await request.json())
        return web.Response(body=b"\x89PNG\r\n\x1a\nQR", content_type="image/png")

    async def _setup_label(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        photo = await request.read()
        self.labels_read.append(photo)
        if photo not in self.label_photos:
            return web.json_response({"error": "label_unreadable"}, status=422)
        if (serial := self.label_photos[photo]) is None:
            return web.json_response({"error": "not_a_label"}, status=422)
        if isinstance(serial, tuple):
            return web.json_response({"error": serial[1]}, status=serial[0])
        return web.json_response({"serial": serial})

    def _found(self, serial) -> dict | None:
        return next((camera for camera in self.setup_found
                     if isinstance(serial, str) and camera["serial"].lower() == serial.lower()), None)

    async def _setup_search(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        body = await request.json()
        self.searches.append(body)
        if not any(account["state"] in ("connected", "unreachable") for account in self.accounts):
            return web.json_response({"error": "cloud_account_needed"}, status=409)
        if self.search_refusal is not None:
            status, error = self.search_refusal
            return web.json_response({"error": error}, status=status)
        if (camera := self._found(body.get("serial"))) is None:
            return web.json_response({"error": "not_found"}, status=404)
        return web.json_response(camera)

    async def _setup_bind(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        body = await request.json()
        self.bindings.append(body)
        name = body.get("name")
        if not isinstance(name, str) or not name.strip() or len(name) > 64 or not name.isprintable():
            return web.json_response({"error": "invalid camera name"}, status=400)
        if self.bind_refusal is not None:
            status, error = self.bind_refusal
            return web.json_response({"error": error}, status=status)
        if (camera := self._found(body.get("serial"))) is None:
            return web.json_response({"error": "not_found"}, status=404)
        return web.json_response({"serial": camera["serial"]})

    def add(self, host: str, stream_name: str, **fields) -> None:
        """A camera added in the bridge's web page."""
        self.cameras[host] = {"host": host, "stream_name": stream_name, "quality": "hd",
                              "rtsp_url": f"rtsp://127.0.0.1:{self.rtsp_port or 8554}/{stream_name}",
                              "state": "live", **self._sub_stream(fields.get("quality", "hd")),
                              **fields}

    def _sub_stream(self, quality: str) -> dict:
        return {"sub_stream": {"state": "reconnecting"}} if self.sub_stream and quality == "hd" else {}

    async def _get(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        camera = self.cameras.get(request.match_info["host"])
        return web.json_response(camera) if camera else web.Response(status=404)

    async def _start(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        camera = self.cameras.get(request.match_info["host"])
        if camera is None:
            return web.Response(status=404)
        camera.update(state="reconnecting")
        camera.pop("error", None)
        camera.pop("cause", None)
        return web.json_response(camera, status=202)

    async def _stop(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        camera = self.cameras.get(request.match_info["host"])
        if camera is None:
            return web.Response(status=404)
        camera.update(state="stopped")
        return web.json_response(camera)

    async def _delete(self, request):
        if (forced := self._forced(request)) is not None:
            return forced
        if self.refuse_delete is not None:
            return web.Response(status=self.refuse_delete)
        host = request.match_info["host"]
        found = self.cameras.pop(host, None)
        if found:
            self._advertised[host] = {key: found[key] for key in ("metadata", "connection_port")
                                      if key in found}
        return web.Response(status=200 if found else 404)


class FakeFrigate:
    """The Frigate API calls of Netvue Bridge (Frigate 0.18)."""

    def __init__(self) -> None:
        self.config = {"cameras": {}, "go2rtc": {}}
        self.requests: list[tuple[str, str, dict | None, dict]] = []
        self.cache_bypass: list[str | None] = []  # X-Cache-Bypass of each request
        self.status = 200
        self.failures = 0  # next requests answered HTTP 500, as Frigate starting
        self.refusals = 0  # next changes answered HTTP 400, as a configuration Frigate refuses
        self.drops = 0  # next requests cut off without an answer, as Frigate's API not up yet
        self.hold: asyncio.Event | None = None  # answers wait for it once received
        self.keeps = False  # True: keeps what config/set sets, as Frigate does
        self.port = _free_port()
        self._runner: web.AppRunner | None = None

    async def start(self) -> None:
        app = web.Application()
        app.router.add_route("*", "/api/{path:.*}", self._handle)
        self._runner = web.AppRunner(app)
        await self._runner.setup()
        await web.TCPSite(self._runner, "127.0.0.1", self.port).start()

    async def stop(self) -> None:
        """Make Frigate unreachable (connection refused)."""
        if self._runner is not None:
            await self._runner.cleanup()
            self._runner = None

    async def _handle(self, request):
        body = await request.json() if request.can_read_body else None
        self.requests.append((request.method, request.match_info["path"], body,
                              dict(request.query)))
        self.cache_bypass.append(request.headers.get("X-Cache-Bypass"))
        if self.hold is not None:
            await self.hold.wait()
        if self.drops:
            self.drops -= 1
            request.transport.close()
            return web.Response()
        if self.failures:
            self.failures -= 1
            return web.Response(status=500)
        if self.status != 200:
            return web.Response(status=self.status)
        if self.refusals and request.method != "GET":
            self.refusals -= 1
            return web.Response(status=400)
        if request.method == "GET":
            if request.match_info["path"] == "config/raw_paths":
                return web.json_response(self._raw_paths())
            return web.json_response(self._masked())
        if self.keeps and request.match_info["path"] == "config/set":
            self._keep(body["config_data"])
        return web.json_response({"success": True})

    def _keep(self, data: dict) -> None:
        cameras = self.config.setdefault("cameras", {})
        for name, settings in (data.get("cameras") or {}).items():
            cameras[name] = {**cameras.get(name, {}), **settings}
        if streams := (data.get("go2rtc") or {}).get("streams"):
            self.config.setdefault("go2rtc", {}).setdefault("streams", {}).update(streams)

    def _streams(self) -> dict:
        return (self.config.get("go2rtc") or {}).get("streams") or {}

    def _masked(self) -> dict:
        """GET /api/config: the credentials of the camera inputs and go2rtc sources
        hidden, as Frigate's clean_camera_user_pass does."""
        config = copy.deepcopy(self.config)
        if not isinstance(config, dict):
            return config  # an answer that is not Frigate's, as another service at its URL

        def mask(source):
            return _CREDENTIALS.sub("://*:*@", source) if isinstance(source, str) else source

        try:
            for camera in (config.get("cameras") or {}).values():
                for item in camera.get("ffmpeg", {}).get("inputs", []):
                    item["path"] = mask(item.get("path"))
            if streams := self._streams():
                config["go2rtc"]["streams"] = {
                    name: [mask(item) for item in stream] if isinstance(stream, list) else mask(stream)
                    for name, stream in streams.items()}
        except (AttributeError, TypeError):
            return copy.deepcopy(self.config)  # an object, but not Frigate's configuration
        return config

    def _raw_paths(self) -> dict:
        """GET /api/config/raw_paths (admin): the camera inputs and go2rtc streams as set."""
        return {"cameras": {
            name: {"ffmpeg": {"inputs": [{"path": item.get("path"), "roles": item.get("roles")}
                                         for item in camera.get("ffmpeg", {}).get("inputs", [])]}}
            for name, camera in (self.config.get("cameras") or {}).items()},
            "go2rtc": {"streams": self._streams()}}


class HassTestCase(unittest.IsolatedAsyncioTestCase):
    """Fresh real HomeAssistant per test; assert on states, registries and the bridge.
    The helpers also wait for the background tasks, such as offering cameras to Frigate."""

    async def asyncSetUp(self) -> None:
        self.bridge = FakeBridge()
        await self.bridge.start()
        self.rtsp_available = True
        self._tmp = tempfile.TemporaryDirectory(prefix="netvue-ha-test-")
        patches = [
            patch.object(bridge_api, "API_URL", self.bridge.url),
            patch("custom_components.netvue_bridge.coordinator.async_probe_stream",
                  side_effect=self._probe),
            # http must never bind port 8123 (it would clash with a real HA on this host).
            patch("homeassistant.components.http.HomeAssistantHTTP.async_bind",
                  new_callable=AsyncMock),
            patch("homeassistant.components.http.HomeAssistantHTTP.start",
                  new_callable=AsyncMock),
            patch("homeassistant.components.http.async_get_source_ip",
                  new=AsyncMock(return_value="127.0.0.1")),
            # HA would otherwise open a real mDNS (zeroconf) socket for its DNS resolver.
            patch("homeassistant.helpers.aiohttp_client._async_make_resolver",
                  side_effect=lambda _hass: _Resolver()),
        ]
        for item in patches:
            item.start()
            self.addCleanup(item.stop)
        hass = self.hass = core.HomeAssistant(self._tmp.name)
        loader.async_setup(hass)
        hass.config.skip_pip = True
        hass.config.components.add("homeassistant")
        hass.config_entries = config_entries.ConfigEntries(hass, {"homeassistant": {}})
        await bootstrap.async_load_base_functionality(hass)
        hass.auth = await auth_manager_from_config(hass, [], [])
        hass.set_state(core.CoreState.running)
        self.addAsyncCleanup(self._cleanup)

    async def _probe(self, _url: str) -> bool:
        return self.rtsp_available

    async def _cleanup(self) -> None:
        await self.hass.async_stop(force=True)
        await self.bridge.stop()
        await asyncio.get_running_loop().shutdown_default_executor()
        self._tmp.cleanup()

    # -- helpers ---------------------------------------------------------
    async def setup_bridge(self, frigate: str | None = None, bridge: "FakeBridge | None" = None):
        """Add the bridge entry through the config flow, as a user would. `frigate`:
        the id of the Frigate entry chosen; by default the only one, as the form
        suggests it. `bridge`: another bridge than this host's, by its URL and token."""
        flow = self.hass.config_entries.flow
        result = await flow.async_init(DOMAIN, context={"source": "user"})
        if frigate is None:
            entries = self.hass.config_entries.async_entries(
                "frigate", include_ignore=False, include_disabled=False)
            frigate = entries[0].entry_id if len(entries) == 1 else ""
        user_input = {"frigate": {"frigate_entry": frigate}} if frigate else {}
        if bridge is not None:
            user_input["connection"] = {"url": bridge.url, "api_token": bridge.api_token or ""}
        result = await flow.async_configure(result["flow_id"], user_input)
        assert result["type"] == "create_entry", result
        await self.hass.async_block_till_done(wait_background_tasks=True)
        return result["result"]

    async def add_bridge(self, host: str = "127.0.0.2",
                         token: str = "0123456789abcdef-token") -> "FakeBridge":
        """Another bridge, as on another host: its own address, identity and API token."""
        bridge = FakeBridge(host)
        bridge.api_token, bridge.instance_id = token, f"bridge-{host}"
        await bridge.start()
        self.addAsyncCleanup(bridge.stop)
        return bridge

    @property
    def bridge_entry(self):
        """The first bridge entry added."""
        entries = self.hass.config_entries.async_entries(DOMAIN)
        return entries[0] if entries else None

    async def camera_flow(self, user_input: dict | None = None, entry=None):
        """Open the "Add camera" flow of a bridge entry (the first by default) for
        an installed camera (and submit it if asked)."""
        manager = self.hass.config_entries.subentries
        result = await manager.async_init(
            ((entry or self.bridge_entry).entry_id, SUBENTRY_CAMERA), context={"source": "user"})
        result = await self.advance(
            await manager.async_configure(result["flow_id"], {"next_step_id": "installed"}))
        if user_input is not None:
            result = await manager.async_configure(result["flow_id"], user_input)
        return result

    async def advance(self, result):
        """Wait for the bridge through the progress steps of a subentry flow, as
        the frontend does: told that the flow moved on, it asks for the next step."""
        manager = self.hass.config_entries.subentries
        while result["type"] is FlowResultType.SHOW_PROGRESS:
            moved = []
            remove = self.hass.bus.async_listen(
                EVENT_DATA_ENTRY_FLOW_PROGRESSED, core.callback(lambda event: moved.append(event)))
            await self.hass.async_block_till_done(wait_background_tasks=True)
            remove()
            assert [event.data["flow_id"] for event in moved] == [result["flow_id"]], (result, moved)
            result = await manager.async_configure(result["flow_id"])
        return result

    async def create_entry(self, host: str = HOST, name: str = "Test") -> Camera:
        """Add a camera (and the bridge entry first if needed), as a user would."""
        if self.bridge_entry is None:
            # A camera the bridge already has comes with the bridge, under the
            # name the bridge gives it: nothing is left to add.
            if host in self.bridge.cameras:
                self.bridge.cameras[host].setdefault("name", name)
            await self.setup_bridge()
            await self.hass.async_block_till_done(wait_background_tasks=True)
        entry = self.bridge_entry
        if not any(subentry.data["host"] == host for subentry in entry.subentries.values()):
            result = await self.camera_flow({"name": name, "host": host})
            assert result["type"] == "create_entry", result
            await self.hass.async_block_till_done(wait_background_tasks=True)
        entry = self.bridge_entry
        subentry_id = next(subentry_id for subentry_id, subentry in entry.subentries.items()
                           if subentry.data["host"] == host)
        return Camera(entry, subentry_id)

    def entity_id(self, camera: Camera, domain: str, suffix: str | None = None) -> str:
        """Resolve an entity by unique id (entity names are translated)."""
        unique_id = camera.id if suffix is None else f"{camera.id}_{suffix}"
        found = er.async_get(self.hass).async_get_entity_id(domain, DOMAIN, unique_id)
        assert found is not None, f"no {domain} entity {unique_id}"
        return found

    async def start_frigate(self) -> None:
        """A fake Frigate API in `self.frigate`, stopped after the test."""
        self.frigate = FakeFrigate()
        await self.frigate.start()
        self.addAsyncCleanup(self.frigate.stop)

    async def add_frigate_entry(self, frigate: "FakeFrigate | None" = None):
        """The Frigate integration's entry, at the URL of `frigate` (`self.frigate` by default)."""
        entry = config_entries.ConfigEntry(
            data={"url": f"http://127.0.0.1:{(frigate or self.frigate).port}/"}, domain="frigate",
            title="Frigate", version=1, minor_version=1, source="user", options={},
            unique_id=None, discovery_keys={}, subentries_data=(),
        )
        # The Frigate integration is not installed here: its setup fails, its entry stays.
        await self.hass.config_entries.async_add(entry)
        await self.hass.async_block_till_done(wait_background_tasks=True)
        return entry

    def state(self, camera: Camera, domain: str, suffix: str | None = None):
        return self.hass.states.get(self.entity_id(camera, domain, suffix))

    async def refresh(self, _camera: Camera | None = None) -> None:
        await self.bridge_entry.runtime_data.async_refresh()
        await self.hass.async_block_till_done(wait_background_tasks=True)


def _free_port(host: str = "127.0.0.1") -> int:
    with socket.socket() as sock:
        sock.bind((host, 0))
        return sock.getsockname()[1]
