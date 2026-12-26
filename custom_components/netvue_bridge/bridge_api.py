"""Client of the Netvue Bridge's API, on this host unless the entry names another.

The bridge holds the list of cameras: Home Assistant follows it at each
update, and sends it the cameras added, changed or removed in Home Assistant.
Adding and deleting a camera are idempotent on the bridge.
"""

import asyncio
from collections.abc import Mapping
from dataclasses import dataclass
import math
from typing import Any, NamedTuple
from urllib.parse import quote, urlsplit

from aiohttp import ClientError, ClientResponse
from homeassistant.core import HomeAssistant
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .const import (
    CAMERA_STATES, CONF_API_TOKEN, CONF_RTSP_PORT, CONF_URL, DEFAULT_RTSP_PORT, LOOPBACK_HOSTS, QUALITY_HD,
    QUALITY_SD,
)
from .rtsp import (
    is_relay_host, rtsp_password, stream_url_from_name, validate_host,
)

# The bridge's API on this host, when the entry names no other.
API_URL = "http://127.0.0.1:8765"
# Revision of the bridge's code (status "revision") this integration was written
# with: the bridge raises it with every change, and CI keeps both equal.
BRIDGE_REVISION = 39
REQUEST_TIMEOUT = 5
DISCOVERY_TIMEOUT = 30
# The bridge talks to the Netvue cloud before it answers: it logs in, or writes
# a setting and reads it back.
CLOUD_TIMEOUT = 30
# The bridge reads one label photo at a time, searches 120 s for the camera and
# retries its binding.
SETUP_LABEL_TIMEOUT = 30
SETUP_SEARCH_TIMEOUT = 130
SETUP_BIND_TIMEOUT = 60


class BridgeError(Exception):
    """The bridge is unreachable, refused the request or answered unexpectedly."""

    def __init__(self, message: str, status: int | None = None, reason: str | None = None) -> None:
        super().__init__(message)
        self.status = status
        # The bridge's {"error": ...}, which tells refusals of one status apart.
        self.reason = reason


@dataclass(frozen=True)
class CameraMetadata:
    """Optional descriptive data, never used as camera identity or logged."""

    serial_number: str | None
    firmware_version: str | None
    capabilities: dict[str, bool]
    wifi_ssid: str | None


class CameraHealth(NamedTuple):
    last_frame_at: str | None
    reconnection_count: int
    downtime_seconds: float
    last_error: str | None
    # Published frames per second; under 3, keyframes only.
    frame_rate: float = 0.0
    # Received video bitrate (None from older bridges) and published resolution
    # (zero before the first SPS).
    bitrate_kbps: float | None = None
    width: int = 0
    height: int = 0


class CloudAccount(NamedTuple):
    """One of the bridge's Netvue accounts; never its password."""

    email: str
    state: str  # connected, authentication_failed, unreachable, or one a newer bridge adds
    error: str | None = None


@dataclass(frozen=True)
class CameraCloud:
    """What the Netvue cloud last gave about the camera through one of the bridge's
    accounts (docs/bridge.md); invalid fields are left out, as from a newer bridge."""

    access: str  # "owner" or "shared": a shared account changes fewer settings
    settings: Mapping[str, dict]  # by key, as the bridge gives them
    firmware_installed: str | None
    firmware_latest: str | None
    wifi_signal_dbm: int | None
    commands: tuple[str, ...] = ()  # those the camera and the account allow now
    upgrade_state: int | None = None  # 1 to 6 while a firmware update runs
    account: str | None = None  # e-mail of the account the camera goes through


class SessionStatus(NamedTuple):
    state: str  # one of CAMERA_STATES
    # The text of an unavailable camera's failure; cause is its code.
    error: str | None
    metadata: CameraMetadata | None = None
    connection_port: int | None = None
    health: CameraHealth | None = None
    # SD stream Frigate detects on: live, reconnecting, unavailable, asleep or
    # stopped; None when the bridge runs without it, or serves it from an SD
    # main stream.
    sub_stream: str | None = None
    quality: str = QUALITY_HD
    # None without a Netvue account on the bridge, or before its first read.
    cloud: CameraCloud | None = None
    # The camera's quality through the Netvue relay; HD from a bridge before 1.13.
    relay_quality: str = QUALITY_HD
    # Read through the Netvue relay now, not on the LAN.
    relayed: bool = False
    # Why the camera is unavailable: the bridge's code (Camera.cause).
    cause: str | None = None


class BridgeAddress(NamedTuple):
    url: str
    token: str = ""
    rtsp_port: int = DEFAULT_RTSP_PORT


def bridge_address(data: Mapping[str, Any]) -> BridgeAddress:
    """The bridge of a config entry's data: its API URL and token, this host's by
    default."""
    return BridgeAddress(data.get(CONF_URL) or API_URL, data.get(CONF_API_TOKEN, ""),
                         data.get(CONF_RTSP_PORT, DEFAULT_RTSP_PORT))


def stream_url(address: BridgeAddress, name: str) -> str:
    """URL where Home Assistant reads a bridge stream: on the loopback for this
    host's bridge, else on the bridge's host, with the RTSP credentials derived
    from its API token."""
    host = urlsplit(address.url).hostname or "127.0.0.1"
    if host in LOOPBACK_HOSTS:
        return stream_url_from_name(name, port=address.rtsp_port)
    return stream_url_from_name(name, host, rtsp_password(address.token) if address.token else "",
                                address.rtsp_port)


def validate_bridge_url(value: str) -> str:
    """http(s)://host[:port], without path or credentials."""
    try:
        parts = urlsplit(value.strip())
        _ = parts.port  # raises ValueError on an invalid port
    except ValueError as exc:
        raise ValueError("Invalid bridge URL") from exc
    if (parts.scheme not in ("http", "https") or not parts.hostname
            or parts.username is not None or parts.path not in ("", "/")
            or parts.query or parts.fragment):
        raise ValueError("Invalid bridge URL")
    return f"{parts.scheme}://{parts.netloc}"


async def async_request(
    hass: HomeAssistant, address: BridgeAddress, method: str, path: str, *,
    ok: tuple[int, ...] = (200,), timeout: float = REQUEST_TIMEOUT, raw: bool = False, **kwargs,
) -> tuple[int, Any]:
    """Return the status and JSON body (None without one) of an accepted response,
    or its bytes when raw."""
    if address.token:
        kwargs["headers"] = {**kwargs.get("headers", {}),
                             "Authorization": f"Bearer {address.token}"}
    session = async_get_clientsession(hass)
    try:
        async with asyncio.timeout(timeout):
            async with session.request(
                method, f"{address.url}/api/v1/{path}", **kwargs
            ) as response:
                if response.status == 401:
                    raise BridgeError("The bridge refused the API token", 401)
                if response.status not in ok:
                    message, reason = await _refusal(response)
                    raise BridgeError(message, response.status, reason)
                if raw:
                    return response.status, await response.read()
                if response.content_type != "application/json":
                    return response.status, None
                try:
                    return response.status, await response.json()
                except (ValueError, ClientError) as exc:
                    raise BridgeError("Bridge returned invalid JSON") from exc
    except (ClientError, TimeoutError) as exc:
        raise BridgeError("Cannot reach the Netvue bridge") from exc


async def _refusal(response: ClientResponse) -> tuple[str, str | None]:
    """The message of a refused request, with the bridge's reason ({"error": ...}),
    and that reason."""
    message = f"Bridge returned HTTP {response.status}"
    try:
        body = await response.json() if response.content_type == "application/json" else None
    except (ValueError, ClientError):
        body = None
    reason = body.get("error") if isinstance(body, dict) else None
    if not isinstance(reason, str) or not reason:
        return message, None
    return f"{message}: {reason}", reason


def _text(value) -> str | None:
    return value if isinstance(value, str) and value else None


def _camera_metadata(data) -> CameraMetadata | None:
    """Ignore unknown/invalid optional fields without rejecting an older bridge."""
    if not isinstance(data, dict):
        return None
    serial = data.get("serial_number")
    firmware = data.get("firmware_version")
    ssid = data.get("wifi_ssid")
    capabilities = data.get("capabilities")
    return CameraMetadata(
        serial_number=_text(serial),
        firmware_version=_text(firmware),
        capabilities={
            key: capabilities[key] for key in ("audio", "flip", "light", "sd_card")
            if isinstance(capabilities, dict) and type(capabilities.get(key)) is bool
        },
        wifi_ssid=ssid if isinstance(ssid, str) else None,
    )


def _camera_cloud(data) -> CameraCloud | None:
    if not isinstance(data, dict) or data.get("access") not in ("owner", "shared"):
        return None
    settings, firmware = data.get("settings"), data.get("firmware")
    firmware = firmware if isinstance(firmware, dict) else {}
    signal, commands, upgrade = data.get("wifi_signal_dbm"), data.get("commands"), firmware.get("upgrade_state")
    return CameraCloud(
        data["access"],
        {key: value for key, value in settings.items() if isinstance(value, dict)}
        if isinstance(settings, dict) else {},
        _text(firmware.get("installed")), _text(firmware.get("latest")),
        signal if type(signal) is int else None,
        tuple(command for command in commands if isinstance(command, str))
        if isinstance(commands, list) else (),
        upgrade if type(upgrade) is int else None,
        _text(data.get("account")),
    )


def _camera_health(health) -> CameraHealth | None:
    if health is None:
        return None
    if not isinstance(health, dict):
        raise BridgeError("Bridge returned invalid camera health")
    frame_rate, bitrate = health.get("frame_rate", 0.0), health.get("bitrate_kbps")
    width, height = health.get("width", 0), health.get("height", 0)
    if ((health.get("last_frame_at") is not None and not isinstance(health["last_frame_at"], str))
            or type(health.get("reconnection_count")) is not int
            or health["reconnection_count"] < 0
            or type(health.get("downtime_seconds")) not in (int, float)
            or not math.isfinite(health["downtime_seconds"])
            or health["downtime_seconds"] < 0
            or (health.get("last_error") is not None
                and not isinstance(health["last_error"], str))
            or any(type(value) not in (int, float) or not math.isfinite(value) or value < 0
                   for value in (frame_rate, 0 if bitrate is None else bitrate))
            or any(type(value) is not int or value < 0 for value in (width, height))):
        raise BridgeError("Bridge returned invalid camera health")
    return CameraHealth(
        health.get("last_frame_at"), health["reconnection_count"],
        health["downtime_seconds"], health.get("last_error"), float(frame_rate),
        None if bitrate is None else float(bitrate), width, height,
    )


def _is_bridge_stream_url(value, stream_name: str) -> bool:
    """The bridge's loopback URL of the stream, on whichever port it serves."""
    try:
        port = urlsplit(value).port if isinstance(value, str) else None
    except ValueError:
        return False
    return bool(port) and value == stream_url_from_name(stream_name, port=port)


def parse_camera(data, host: str, stream_name: str) -> SessionStatus:
    """Session of one bridge camera, checked against the stream HA expects."""
    if (not isinstance(data, dict) or data.get("host") != host
            or data.get("stream_name") != stream_name
            or not _is_bridge_stream_url(data.get("rtsp_url"), stream_name)
            or data.get("state") not in CAMERA_STATES
            or any(key in data and not isinstance(data[key], str) for key in ("error", "cause"))):
        raise BridgeError("Bridge returned inconsistent camera settings")
    port = data.get("connection_port")
    return SessionStatus(
        data["state"], data.get("error"), _camera_metadata(data.get("metadata")),
        port if type(port) is int and 1 <= port <= 65535 else None,
        _camera_health(data.get("health")),
        _sub_stream_state(data.get("sub_stream")),
        QUALITY_SD if data.get("quality") == QUALITY_SD else QUALITY_HD,
        _camera_cloud(data.get("cloud")),
        QUALITY_SD if data.get("relay_quality") == QUALITY_SD else QUALITY_HD,
        data.get("connection") == "relay",
        data.get("cause"),
    )


def _sub_stream_state(data) -> str | None:
    state = data.get("state") if isinstance(data, dict) else None
    return state if state in CAMERA_STATES else None


class BridgeStatus(NamedTuple):
    cameras: dict[str, dict]  # by host, raw (parsed by parse_camera)
    version: str | None
    # None from a bridge older than the field.
    revision: int | None
    # Changes when the bridge loses its data, or is another one; None before 0.24.
    instance_id: str | None = None
    rtsp_port: int = DEFAULT_RTSP_PORT
    # The bridge's Netvue accounts, in the order added.
    accounts: tuple[CloudAccount, ...] = ()


def _account(data) -> CloudAccount | None:
    """An account in a state unknown here, as from a newer bridge, is still an
    account: it keeps its device."""
    if not isinstance(data, dict):
        return None
    email, state = _text(data.get("email")), _text(data.get("state"))
    return CloudAccount(email, state, _text(data.get("error"))) if email and state else None


async def async_get_status(hass: HomeAssistant, address: BridgeAddress) -> BridgeStatus:
    _, data = await async_request(hass, address, "GET", "status")
    cameras = data.get("cameras") if isinstance(data, dict) else None
    if not isinstance(cameras, list) or not all(
            isinstance(camera, dict) and isinstance(camera.get("host"), str)
            and isinstance(camera.get("stream_name"), str)
            for camera in cameras):
        raise BridgeError("Bridge returned an invalid status")
    version, revision, instance = data.get("version"), data.get("revision"), data.get("instance_id")
    port = data.get("rtsp_port", DEFAULT_RTSP_PORT)
    if type(port) is not int or not 1 <= port <= 65535:
        raise BridgeError("Bridge returned an invalid status")
    return BridgeStatus(
        {camera["host"]: camera for camera in cameras},
        version if isinstance(version, str) else None,
        revision if type(revision) is int else None,
        instance if isinstance(instance, str) and instance else None,
        port,
        tuple(account for account in map(_account, data.get("accounts") or ())
              if account is not None) if isinstance(data.get("accounts"), list) else (),
    )


async def async_put_account(
    hass: HomeAssistant, address: BridgeAddress, email: str, password: str
) -> CloudAccount:
    """Give the bridge a Netvue account, or a new password for the one of that
    e-mail, which it keeps once the cloud accepts the login: status 422 when the
    cloud refuses it, 502 when the cloud is unreachable."""
    _, data = await async_request(hass, address, "PUT", "cloud/accounts", timeout=CLOUD_TIMEOUT,
                                  json={"email": email, "password": password})
    return _account(data) or CloudAccount(email, "connected")


async def async_sign_up(
    hass: HomeAssistant, address: BridgeAddress, email: str, password: str, locale: str
) -> CloudAccount:
    """Create a Netvue account, which the bridge then keeps as async_put_account
    does: status 400 "password_rule", 409 "netvue_account_exists", and the
    422 "netvue_signup_refused", and the refusals of async_put_account."""
    _, data = await async_request(hass, address, "POST", "cloud/signup", timeout=CLOUD_TIMEOUT,
                                  json={"email": email, "password": password, "locale": locale})
    return _account(data) or CloudAccount(email, "connected")


async def async_reset_password(hass: HomeAssistant, address: BridgeAddress, email: str) -> None:
    """Have Netvue e-mail the link to its page, where the account's new password
    is chosen: 404 "netvue_no_account" for an e-mail without an account, 502
    "netvue_unreachable"."""
    await async_request(hass, address, "POST", "cloud/password-reset", timeout=CLOUD_TIMEOUT,
                        json={"email": email}, ok=(204,))


async def async_remove_account(hass: HomeAssistant, address: BridgeAddress, email: str) -> None:
    await async_request(hass, address, "DELETE", f"cloud/accounts/{quote(email, safe='')}", ok=(204,))


class Share(NamedTuple):
    """One of a camera's shares, as the account that owns it lists them."""

    id: str
    user: str  # as Netvue names the invitee
    enabled: bool


def _shares_path(host: str) -> str:
    return f"cameras/{quote(host, safe='.')}/cloud/shares"


async def async_get_shares(hass: HomeAssistant, address: BridgeAddress, host: str) -> list[Share]:
    """The camera's shares: status 403 "owner_only" when its account does not own it."""
    _, data = await async_request(hass, address, "GET", _shares_path(host), timeout=CLOUD_TIMEOUT)
    shares = data.get("shares") if isinstance(data, dict) else None
    if not isinstance(shares, list):
        raise BridgeError("Bridge returned invalid shares")
    return [Share(str(item["id"]), str(item["user"]), item.get("enabled") is True) for item in shares
            if isinstance(item, dict) and item.get("id") and item.get("user")]


async def async_add_share(hass: HomeAssistant, address: BridgeAddress, host: str, user: str) -> None:
    """Share the camera with a Netvue user name or e-mail: status 422
    "netvue_no_such_user" or "own_account", 409 "already_shared"."""
    await async_request(hass, address, "POST", _shares_path(host), ok=(201,), timeout=CLOUD_TIMEOUT,
                        json={"user": user})


async def async_set_share(
    hass: HomeAssistant, address: BridgeAddress, host: str, share_id: str, enabled: bool
) -> None:
    await async_request(hass, address, "PUT", f"{_shares_path(host)}/{quote(share_id, safe='')}", ok=(204,),
                        timeout=CLOUD_TIMEOUT, json={"enabled": enabled})


async def async_stop_share(hass: HomeAssistant, address: BridgeAddress, host: str, share_id: str) -> None:
    await async_request(hass, address, "DELETE", f"{_shares_path(host)}/{quote(share_id, safe='')}", ok=(204,),
                        timeout=CLOUD_TIMEOUT)


async def async_leave_share(hass: HomeAssistant, address: BridgeAddress, host: str) -> None:
    """Remove the camera from the shared account that serves it."""
    await async_request(hass, address, "POST", f"cameras/{quote(host, safe='.')}/cloud/leave", ok=(204,),
                        timeout=CLOUD_TIMEOUT)


async def async_set_cloud_setting(
    hass: HomeAssistant, address: BridgeAddress, host: str, key: str, value: Any
) -> None:
    """Change a camera setting through the bridge's Netvue account (docs/bridge.md);
    the bridge answers once it read the change back."""
    await async_request(hass, address, "PUT",
                        f"cameras/{quote(host, safe='.')}/cloud/settings/{quote(key, safe='')}",
                        timeout=CLOUD_TIMEOUT, json={"value": value})


async def async_run_cloud_command(
    hass: HomeAssistant, address: BridgeAddress, host: str, command: str, body: dict | None = None
) -> Any:
    """Send one camera command through the bridge's Netvue account (docs/bridge.md);
    its result, the networks for scan_wifi."""
    _, data = await async_request(
        hass, address, "POST", f"cameras/{quote(host, safe='.')}/cloud/commands/{quote(command, safe='')}",
        timeout=CLOUD_TIMEOUT, **({"json": body} if body is not None else {}))
    result = data.get("result") if isinstance(data, dict) else None
    if command == "scan_wifi":
        networks = result.get("networks") if isinstance(result, dict) else None
        if not isinstance(networks, list) or not all(
                isinstance(network, dict) and isinstance(network.get("ssid"), str)
                and isinstance(network.get("secured"), bool) for network in networks):
            raise BridgeError("Bridge returned invalid Wi-Fi networks")
    return result


async def async_add_camera(
    hass: HomeAssistant, address: BridgeAddress, host: str, stream_name: str, quality: str,
    settings: dict[str, str] | None = None,
) -> dict:
    """Add the camera and start its session; an existing identical one only takes
    the name in `settings`. Returns the bridge's camera."""
    camera = {"host": host, "stream_name": stream_name, "quality": quality, **(settings or {})}
    _, data = await async_request(hass, address, "POST", "cameras", ok=(200, 202), json=camera)
    parse_camera(data, host, stream_name)
    return data


async def async_update_camera(
    hass: HomeAssistant, address: BridgeAddress, host: str, stream_name: str, changes: dict[str, str]
) -> dict:
    """Change the address, quality or name of the camera at
    host, in place: its stream stays. Returns the bridge's camera."""
    _, data = await async_request(hass, address, "PATCH", f"cameras/{quote(host, safe='.')}", json=changes)
    parse_camera(data, changes.get("host", host), stream_name)
    return data


async def async_stop_camera(hass: HomeAssistant, address: BridgeAddress, host: str) -> None:
    """Stop a session, which the bridge then leaves stopped."""
    await async_request(hass, address, "POST", f"cameras/{quote(host, safe='.')}/stop")


async def async_start_camera(
    hass: HomeAssistant, address: BridgeAddress, host: str, stream_name: str
) -> SessionStatus:
    """Restart a stopped or failed session."""
    _, data = await async_request(
        hass, address, "POST", f"cameras/{quote(host, safe='.')}/start", ok=(200, 202))
    return parse_camera(data, host, stream_name)


async def async_delete_camera(hass: HomeAssistant, address: BridgeAddress, host: str) -> None:
    """Stop and forget the camera's session; an absent camera is not an error."""
    await async_request(hass, address, "DELETE", f"cameras/{quote(host, safe='.')}",
                        ok=(200, 404))


async def async_wifi_qr(
    hass: HomeAssistant, address: BridgeAddress, ssid: str, password: str, language: str
) -> bytes:
    """The PNG of the Wi-Fi QR code a camera in setup mode reads; the password only
    passes through the bridge."""
    _, image = await async_request(hass, address, "POST", "wifi-qr", raw=True,
                                   json={"ssid": ssid, "password": password, "language": language})
    return image


async def async_setup_label(hass: HomeAssistant, address: BridgeAddress, photo: bytes) -> str:
    """The serial number the bridge reads from a photo of the camera's label."""
    _, data = await async_request(hass, address, "POST", "setup/label", timeout=SETUP_LABEL_TIMEOUT,
                                  data=photo,
                                  headers={"Content-Type": "application/octet-stream"})
    serial = data.get("serial") if isinstance(data, dict) else None
    if not isinstance(serial, str) or not serial:
        raise BridgeError("Bridge returned an invalid serial number")
    return serial


async def async_setup_search(hass: HomeAssistant, address: BridgeAddress, serial: str) -> str:
    """The address of the camera with that serial: the bridge searches the LAN until
    it answers, 120 s at most (reason "not_found" after)."""
    _, data = await async_request(hass, address, "POST", "setup/search", timeout=SETUP_SEARCH_TIMEOUT,
                                  json={"serial": serial})
    try:
        return validate_host(data["host"])
    except (TypeError, KeyError, ValueError) as exc:
        raise BridgeError("Bridge returned an invalid search result") from exc


async def async_setup_bind(
    hass: HomeAssistant, address: BridgeAddress, serial: str, name: str, time_zone: str, account: str = ""
) -> str:
    """Give the camera of the last search to one of the bridge's Netvue accounts
    (empty: the first added that Netvue accepts), in the time zone given; its
    serial number."""
    _, data = await async_request(hass, address, "POST", "setup/bind", timeout=SETUP_BIND_TIMEOUT,
                                  json={"serial": serial, "name": name, "time_zone": time_zone,
                                        "account": account})
    serial = data.get("serial") if isinstance(data, dict) else None
    if not isinstance(serial, str) or not serial:
        raise BridgeError("Bridge returned an invalid binding")
    return serial


async def async_discover_cameras(hass: HomeAssistant, address: BridgeAddress) -> dict[str, str | None]:
    """Serial number (None if not given) of each camera found by a LAN discovery scan
    of the bridge, by address; no session is started."""
    return (await _async_search(hass, address, "discovery"))[0]


async def async_search_cameras(
    hass: HomeAssistant, address: BridgeAddress
) -> tuple[dict[str, str | None], dict[str, tuple[str, str]]]:
    """The cameras of async_discover_cameras, then the cameras of the bridge's Netvue
    accounts that did not answer on the LAN, which it can read through the Netvue
    cloud's relay: (name, serial number) by relay host. A bridge before 1.13 gives none."""
    return await _async_search(hass, address, "discovery?relay=1")


async def _async_search(hass: HomeAssistant, address: BridgeAddress, path: str):
    _, data = await async_request(hass, address, "POST", path, timeout=DISCOVERY_TIMEOUT)
    if not isinstance(data, dict) or not isinstance(data.get("cameras"), list):
        raise BridgeError("Bridge returned invalid discovery results")
    found: dict[str, str | None] = {}
    for camera in data["cameras"]:
        if not isinstance(camera, dict) or not isinstance(camera.get("host"), str):
            raise BridgeError("Bridge returned invalid discovery results")
        try:
            host = validate_host(camera["host"])
        except ValueError as exc:
            raise BridgeError("Bridge returned invalid discovery results") from exc
        metadata = _camera_metadata(camera.get("metadata"))
        found.setdefault(host, metadata.serial_number if metadata else None)
    relay: dict[str, tuple[str, str]] = {}
    for camera in data.get("relay") or []:
        if (not isinstance(camera, dict) or not is_relay_host(camera.get("host"))
                or not isinstance(camera.get("serial_number"), str)
                or not isinstance(camera.get("name"), str)):
            raise BridgeError("Bridge returned invalid discovery results")
        relay[camera["host"]] = (camera["name"], camera["serial_number"])
    return found, relay
