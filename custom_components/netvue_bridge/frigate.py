"""Offer each Netvue camera to Frigate once, after Frigate's "Add Camera" wizard.

Frigate is the entry of its Home Assistant integration chosen in the bridge
entry, reached at its URL; without one, nothing goes to Frigate. A camera whose
bridge stream Frigate already reads, under any name, is not added again, and a
camera is offered only once: one removed from Frigate later does not come back.

A camera's bridge stream, named when the camera is added, never changes,
whatever its address or name. The camera's name in Frigate, given or found, is
kept, and found again by its bridge stream each time Frigate starts, in case the
camera was renamed there. Frigate shows each camera it reads under its name in
Home Assistant (its friendly name): the Frigate name, which its recordings and
entities use, stays. A camera Frigate refuses, or takes without its go2rtc
stream, has a repair until it is offered; each load, and each Frigate start,
tries again. The stream Frigate detects each camera on is read at each Frigate
start too. Choosing another Frigate instance offers the cameras to it.

For a bridge on another host, the RTSP password in Frigate's URLs of those
streams follows the bridge's token, also checked at each Frigate start.

Frigate's AI (provider, model, prompt, JSON answer) is set in Frigate alone
(https://github.com/mtx26/ha-blueprints/blob/main/docs/frigate-ai.md).
Nothing else is changed in Frigate.
"""

import asyncio
from collections.abc import Awaitable, Callable
import logging
import re
from typing import NamedTuple
from urllib.parse import SplitResult, urlsplit

from aiohttp import ClientError, ClientResponseError
from homeassistant.components import mqtt
from homeassistant.config_entries import ConfigEntry, ConfigSubentry
from homeassistant.core import CALLBACK_TYPE, Event, HomeAssistant, callback
from homeassistant.helpers import device_registry as dr, issue_registry as ir
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.util import slugify
from homeassistant.util.hass_dict import HassKey

from .const import (
    CONF_FRIGATE, CONF_FRIGATE_CAMERA, CONF_FRIGATE_ENTRY, CONF_FRIGATE_OFFERED, CONF_STREAM_NAME,
    DOMAIN, QUALITY_SD,
)
from . import bridge_api
from .bridge_api import BridgeError
from .coordinator import NetvueConfigEntry, camera_name
from .rtsp import RTSP_USER

_LOGGER = logging.getLogger(__name__)

FRIGATE_DOMAIN = "frigate"
# The bridges' additions, one at a time: Home Assistant loads the bridges together,
# and each addition reads Frigate's names before it takes one.
_ADDING: HassKey[asyncio.Lock] = HassKey(f"{DOMAIN}_frigate_adding")
REQUEST_TIMEOUT = 10
# Frigate says it is online before its API answers (HTTP 500 meanwhile), and a
# Raspberry Pi or a NAS takes minutes to start it: one try every 10 s, 5 minutes
# when each try fails at once, up to 10 when each one times out.
STARTUP_ATTEMPTS = 30
STARTUP_RETRY_DELAY = 10
# Camera subentry data: the camera was added to Frigate or found there, and its
# name in Frigate.
# Repair of a camera Frigate refused, followed by "_" and the camera subentry id.
ISSUE_FRIGATE_REFUSED = "frigate_refused"
# Repair of an entry of 0.24 or older among several Frigate entries: choose one.
ISSUE_FRIGATE_CHOICE = "frigate_choice"
# Frigate's MQTT topics start with its `mqtt.topic_prefix`, this by default.
DEFAULT_TOPIC_PREFIX = "frigate"


class FrigateError(Exception):
    """Frigate refused or answered unexpectedly."""

    def __init__(self, message: str, status: int | None = None) -> None:
        super().__init__(message)
        self.status = status


def frigate_name(camera: ConfigSubentry) -> str:
    """Name of the camera in Frigate: kept when offered, else `Entrée` → `entree`."""
    return (camera.data.get(CONF_FRIGATE_CAMERA) or slugify(camera.title)
            or camera.data[CONF_STREAM_NAME])


# The camera's clock (top left) and logo (top right) change the image every
# second; without masks, Frigate takes them for motion.
MOTION_MASKS = {
    "timestamp": {"friendly_name": "Timestamp", "coordinates": "0.02,0.02,0.37,0.02,0.37,0.13,0.02,0.13"},
    "logo": {"friendly_name": "Netvue logo", "coordinates": "0.8,0.02,0.98,0.02,0.98,0.13,0.8,0.13"},
}


def frigate_camera(title: str, name: str, stream_url: str, sub_stream: bool) -> dict:
    """Detection on the bridge's `_sd` stream (640×360) and recording of the main
    stream, or both on the HD main stream (detected at 1280×720) without the
    substream. Tracked objects and detection rate are Frigate's own settings
    (`objects.track`, `detect.fps`), as for any camera. The size is given: without
    it Frigate probes the stream, and falls back to 1280×720 until its restart when
    the stream is not published yet."""
    if sub_stream:
        inputs = [{"path": f"{stream_url}_sd", "roles": ["detect"]},
                  {"path": stream_url, "roles": ["record"]}]
        size = {"width": 640, "height": 360}
    else:
        inputs = [{"path": stream_url, "roles": ["detect", "record"]}]
        size = {"width": 1280, "height": 720}
    camera = {
        "enabled": True,
        "ffmpeg": {
            "inputs": inputs,
            "output_args": {"record": "preset-record-generic-audio-copy"},
        },
        # Frigate 0.18 leaves detection off unless asked.
        "detect": {"enabled": True, **size},
        "motion": {"mask": MOTION_MASKS},
    }
    if title != name:
        camera["friendly_name"] = title
    return camera


def go2rtc_sources(name: str, stream_url: str) -> list[str]:
    # The wizard's recipe for two-way cameras: the microphone opens its own
    # connection (go2rtc 1.9.14 cannot add it to a playing one), and WebRTC
    # needs the camera's AAC as Opus.
    return [f"{stream_url}#backchannel=0", stream_url, f"ffmpeg:{name}#audio=opus"]


def _has_sub_stream(entry: NetvueConfigEntry, camera: ConfigSubentry) -> bool:
    """Whether the bridge serves the camera's `_sd` stream: all but an HD camera of
    a bridge with NETVUE_SUB_STREAM=0 (an SD camera's is its main stream). Assumed
    while its session is unknown."""
    data = entry.runtime_data.data.get(camera.subentry_id)
    session = data.session if data is not None else None
    return session is None or session.quality == QUALITY_SD or session.sub_stream is not None


class _BridgeStreams(NamedTuple):
    """Where Frigate reads a bridge's streams: on its RTSP port, with any host (None) or
    with one of `hosts`."""

    port: int
    hosts: frozenset[str] | None = None


def _bridge_streams(hass: HomeAssistant, entry: NetvueConfigEntry) -> _BridgeStreams:
    """Any host, unless another bridge of this Home Assistant has the same RTSP port:
    then only the host Netvue Bridge writes (bridge_api.stream_url), as two homes can
    each have a camera at the same address, so a stream of the same name."""
    address = bridge_api.bridge_address(entry.data)
    if not any(bridge_api.bridge_address(other.data).rtsp_port == address.rtsp_port
               for other in hass.config_entries.async_entries(DOMAIN, include_ignore=False)
               if other.entry_id != entry.entry_id):
        return _BridgeStreams(address.rtsp_port)
    host = urlsplit(address.url).hostname or "127.0.0.1"
    loopback = host in bridge_api.LOOPBACK_HOSTS
    return _BridgeStreams(address.rtsp_port,
                          frozenset(bridge_api.LOOPBACK_HOSTS if loopback else (host,)))


def _bridge_url(source, bridge: _BridgeStreams) -> SplitResult | None:
    """A source on the bridge's streams, whatever options it uses."""
    if not isinstance(source, str):
        return None
    try:
        url = urlsplit(source.removeprefix("ffmpeg:").split("#")[0])
        url_port = url.port
    except ValueError:
        return None
    return url if (url.scheme == "rtsp" and url_port == bridge.port
                   and (bridge.hosts is None or url.hostname in bridge.hosts)) else None


def _bridge_path(source, bridge: _BridgeStreams) -> str | None:
    return url.path if (url := _bridge_url(source, bridge)) else None


def _camera_reading(config: dict, stream_name: str, bridge: _BridgeStreams) -> str | None:
    """Name of the Frigate camera that reads the bridge stream, None if none does."""
    paths = {f"/{stream_name}", f"/{stream_name}_sd"}
    for name, camera in (config.get("cameras") or {}).items():
        if any(_bridge_path(item.get("path"), bridge) in paths
               for item in camera.get("ffmpeg", {}).get("inputs", [])):
            return name
    # shortcut: a go2rtc stream stands for the camera of the same name, as
    # Frigate names a camera's live stream.
    return _stream_reading(config, stream_name, bridge)


def _stream_reading(config: dict, stream_name: str, bridge: _BridgeStreams) -> str | None:
    """Name of the go2rtc stream that reads the bridge stream, None if none does."""
    paths = {f"/{stream_name}", f"/{stream_name}_sd"}
    for name, stream in ((config.get("go2rtc") or {}).get("streams") or {}).items():
        if any(_bridge_path(source, bridge) in paths
               for source in (stream if isinstance(stream, list) else [stream])):
            return name
    return None


async def async_add_to_frigate(
    hass: HomeAssistant, entry: NetvueConfigEntry, cameras: list[ConfigSubentry]
) -> None:
    """Add to Frigate, if installed, the cameras not offered yet, one at a time."""
    cameras = [camera for camera in cameras if not camera.data.get(CONF_FRIGATE_OFFERED)
               and camera.data.get(CONF_FRIGATE, True)]
    frigate = frigate_entry(hass, entry)
    # The repairs of cameras neither refused again nor left untried go: offered,
    # removed, or without Frigate.
    with ir.async_refresh_issues(hass, DOMAIN, issue_id_pattern=f"{ISSUE_FRIGATE_REFUSED}_",
                                 config_entry_id=entry.entry_id):
        if not cameras or frigate is None:
            return
        request = _requester(hass, frigate)
        # Each camera starts from Frigate's configuration as the previous one left it.
        async with hass.data.setdefault(_ADDING, asyncio.Lock()):
            added = [await _async_add_camera(hass, entry, camera, request) for camera in cameras]
    if any(added):
        # The Frigate integration creates the entities of the new cameras on reload.
        hass.config_entries.async_schedule_reload(frigate.entry_id)


async def _async_add_camera(
    hass: HomeAssistant, entry: NetvueConfigEntry, camera: ConfigSubentry,
    request: Callable[..., Awaitable[dict]],
) -> bool:
    """Add the camera, or the go2rtc stream it lacks, unless Frigate reads its stream;
    True if Frigate got either."""
    stream_name = camera.data[CONF_STREAM_NAME]
    # Where Home Assistant reads it. shortcut: 127.0.0.1 for a bridge HA reaches on
    # its loopback, which only a Frigate on the bridge's host network can read;
    # give HA the bridge's LAN URL and token (Connection) for another Frigate.
    address = bridge_api.bridge_address(entry.data)
    stream_url = bridge_api.stream_url(address, stream_name)
    name = frigate_name(camera)
    bridge = _bridge_streams(hass, entry)
    created = completing = False

    def offered(in_frigate: str) -> None:
        _remember(hass, entry, camera, {CONF_FRIGATE_OFFERED: True,
                                        CONF_FRIGATE_CAMERA: in_frigate})

    try:
        async with asyncio.timeout(REQUEST_TIMEOUT):
            config = await _async_config(request)
            streams = (config.get("go2rtc") or {}).get("streams") or {}
            reading = _camera_reading(config, stream_name, bridge)
            # Added under this name, but cut off before its go2rtc stream, or taken by a
            # Frigate that answered too late: only the stream is added.
            completing = (reading == name and name not in streams
                          and _stream_reading(config, stream_name, bridge) is None)
            if reading is not None and not completing:
                offered(reading)
                return False
            if not completing:
                if name in (config.get("cameras") or {}) or name in streams:
                    raise FrigateError(f"a Frigate camera or go2rtc stream is already named {name}")
                # The wizard's calls: the camera starts at once; go2rtc gets its first
                # source now and all of them at Frigate's next restart.
                await request("PUT", "config/set", json={
                    "requires_restart": 1,
                    "update_topic": f"config/cameras/{name}/add",
                    "config_data": {"cameras": {
                        name: frigate_camera(camera.title, name, stream_url,
                                             _has_sub_stream(entry, camera))}},
                })
                created = True
            sources = go2rtc_sources(name, stream_url)
            await request("PUT", "config/set", json={
                "requires_restart": 0,
                "config_data": {"go2rtc": {"streams": {name: sources}}},
            })
            await request("PUT", f"go2rtc/streams/{name}", params={"src": sources[0]})
    except asyncio.CancelledError:
        # The entry unloads: the next load adds the missing stream.
        if created or completing:
            _missing_stream(camera, name, "interrupted")
        raise
    except (ClientError, TimeoutError, ValueError, FrigateError) as exc:
        reason = _reason(exc)
        if created or completing:
            _missing_stream(camera, name, reason)
            _refused(hass, entry, camera, f"go2rtc {name}: {reason}")
        elif isinstance(exc, FrigateError) and (exc.status or 0) < 500:
            # Frigate's internal port needs no login; its authenticated port is refused.
            _LOGGER.warning("Camera %s was not added to Frigate (%s)", camera.title, reason)
            _refused(hass, entry, camera, reason)
        else:
            # Starting, unreachable or too slow, Frigate tells nothing; it may even have
            # taken the camera (see `completing`).
            _LOGGER.warning("Camera %s is not in Frigate yet (%s); tried again at the next load "
                            "or, with MQTT, when Frigate starts",
                            camera.title, reason)
            ir.async_keep_issue(hass, DOMAIN, f"{ISSUE_FRIGATE_REFUSED}_{camera.subentry_id}")
        return created
    else:
        _LOGGER.info("Camera %s added to Frigate as %s", camera.title, name)
    offered(name)
    return True


def _missing_stream(camera: ConfigSubentry, name: str, reason: str) -> None:
    _LOGGER.warning(
        "Camera %s is in Frigate as %s, but not its go2rtc stream (%s); "
        "tried again at the next load or, with MQTT, when Frigate starts", camera.title, name, reason,
    )


def _refused(hass: HomeAssistant, entry: NetvueConfigEntry, camera: ConfigSubentry, error: str) -> None:
    """The camera's repair, until Frigate has it (see async_add_to_frigate)."""
    ir.async_create_issue(
        hass, DOMAIN, f"{ISSUE_FRIGATE_REFUSED}_{camera.subentry_id}",
        config_entry_id=entry.entry_id, is_fixable=False, severity=ir.IssueSeverity.WARNING,
        translation_key=ISSUE_FRIGATE_REFUSED,
        translation_placeholders={"camera": camera.title, "error": error})


async def async_sync_frigate(hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
    """Find each camera offered to Frigate again by its bridge stream, under a new name
    or one not stored yet, then show it in Frigate under its name in Home Assistant,
    and give Frigate the bridge's RTSP password."""
    if (frigate := frigate_entry(hass, entry)) is None:
        return
    request = _requester(hass, frigate)
    try:
        config = await _async_starting_config(request)
    except (ClientError, TimeoutError, ValueError, FrigateError) as exc:
        _LOGGER.warning("Frigate's camera names were not checked (%s)", _reason(exc))
        return
    names = {}
    bridge = _bridge_streams(hass, entry)
    for camera in list(entry.subentries.values()):
        if not camera.data.get(CONF_FRIGATE_OFFERED):
            continue
        reading = _camera_reading(config, camera.data[CONF_STREAM_NAME], bridge)
        if reading is None:
            continue
        if reading != camera.data.get(CONF_FRIGATE_CAMERA):
            _LOGGER.info("Camera %s is now %s in Frigate", camera.title, reading)
            _remember(hass, entry, camera, {CONF_FRIGATE_CAMERA: reading})
        # Found by a go2rtc stream alone, the camera has no settings to change.
        if (settings := (config.get("cameras") or {}).get(reading)) is None:
            continue
        # As Frigate shows a camera without a friendly name: `front_door` → "Front Door".
        shown = settings.get("friendly_name") or reading.replace("_", " ").title()
        if (name := camera_name(hass, entry, camera.subentry_id, camera.title)) != shown:
            names[reading] = {"friendly_name": name}
    if names:
        try:
            async with asyncio.timeout(REQUEST_TIMEOUT):
                # Applied at once, without restarting Frigate.
                await request("PUT", "config/set", json={
                    "requires_restart": 0, "config_data": {"cameras": names}})
        except (ClientError, TimeoutError, ValueError, FrigateError) as exc:
            _LOGGER.warning("Frigate did not take the cameras' new names (%s)", _reason(exc))
    await _async_follow_token(hass, entry, request, config)


# The RTSP password a bridge token gives (rtsp.rtsp_password).
_DERIVED_PASSWORD = re.compile(r"[0-9a-f]{32}")


async def _async_follow_token(hass: HomeAssistant, entry: NetvueConfigEntry,
                              request: Callable[..., Awaitable[dict]], config: dict) -> None:
    """Give Frigate's URLs of the bridge streams of the cameras offered to it the RTSP
    password of the bridge's token: it changes with the token, which Home Assistant
    asks for again (reauthentication, Reconfigure), and Frigate keeps the URLs it was
    given (#78). Only for a bridge on another host: Frigate reads this host's bridge
    without credentials. Only URLs on the bridge's host with the user `netvue` and
    another password derived from a token: a `{FRIGATE_*}` variable in a go2rtc source
    is left alone, as Frigate gives camera inputs with their variables replaced."""
    offered = [camera.data[CONF_STREAM_NAME] for camera in entry.subentries.values()
               if camera.data.get(CONF_FRIGATE_OFFERED)]
    address = bridge_api.bridge_address(entry.data)
    if not offered or not (given := urlsplit(bridge_api.stream_url(address, offered[0]))).password:
        return
    paths = {f"/{name}{suffix}" for name in offered for suffix in ("", "_sd")}
    # The camera inputs Netvue Bridge writes (frigate_camera), with the token's password.
    exact = {f"{bridge_api.stream_url(address, name)}{suffix}"
             for name in offered for suffix in ("", "_sd")}

    def ours(source) -> SplitResult | None:
        """A URL of an offered camera's stream on this bridge, with the user `netvue`."""
        url = _bridge_url(source, _BridgeStreams(address.rtsp_port))
        return url if (url is not None and url.hostname == given.hostname
                       and url.path in paths and url.username == RTSP_USER) else None

    def current(source) -> str | None:
        """The source with the token's password, None if it keeps its own."""
        url = ours(source)
        if (url is None or url.password == given.password
                or not _DERIVED_PASSWORD.fullmatch(url.password or "")):
            return None
        return source.replace(f"{RTSP_USER}:{url.password}@", f"{RTSP_USER}:{given.password}@", 1)

    try:
        async with asyncio.timeout(REQUEST_TIMEOUT):
            # GET config hides the credentials; the admin's raw_paths gives them.
            raw = await _async_config(request, "config/raw_paths")
            inputs, go2rtc, live = {}, {}, set()
            for name, camera in (raw.get("cameras") or {}).items():
                set_paths = [item.get("path") for item in camera["ffmpeg"]["inputs"]]
                if not any(found := [current(path) for path in set_paths]):
                    continue
                # A camera's inputs are written together, and raw_paths gives the value
                # of a {FRIGATE_*} variable, in any form: only inputs exactly as Netvue
                # Bridge writes them, so that no other secret is written.
                if not all((new or path) in exact for path, new in zip(set_paths, found)):
                    _LOGGER.warning("Frigate camera %s reads another source or a bridge URL "
                                    "set by hand: give its bridge URLs the new RTSP password "
                                    "by hand", name)
                    continue
                items = (((config.get("cameras") or {}).get(name) or {})
                         .get("ffmpeg", {}).get("inputs") or [])
                # Each input's settings come from config, its path from raw_paths.
                if ([item.get("roles") for item in items]
                        != [item.get("roles") for item in camera["ffmpeg"]["inputs"]]):
                    _LOGGER.warning("Frigate camera %s changed while Netvue Bridge read it: "
                                    "its new RTSP password at the next sync", name)
                    continue
                # Each input as set: its arguments too, but not the default empty ones.
                inputs[name] = [
                    {**{key: value for key, value in item.items() if value != []},
                     "path": new or path}
                    for item, path, new in zip(items, set_paths, found, strict=True)]
            for name, stream in ((raw.get("go2rtc") or {}).get("streams") or {}).items():
                sources = stream if isinstance(stream, list) else [stream]
                if any(found := [current(source) for source in sources]):
                    go2rtc[name] = [new or source for new, source in zip(found, sources)]
                    if found[0]:
                        live.add(name)
            if not inputs and not go2rtc:
                return
            # Never a token the bridge refuses: Frigate may have a newer one, set by hand.
            await bridge_api.async_get_status(hass, address)
    except BridgeError:
        # Home Assistant shows the bridge unavailable, or asks for its new token.
        return
    except (ClientError, KeyError, TimeoutError, ValueError, FrigateError) as exc:
        _LOGGER.warning("Frigate did not take the bridge's new RTSP password (%s); "
                        "tried again at its next start", _reason(exc))
        return

    done, failed = [], []

    async def apply(name: str, *calls: tuple[str, str, dict]) -> None:
        """One camera or stream at a time: a change Frigate refuses holds back no other."""
        try:
            async with asyncio.timeout(REQUEST_TIMEOUT):
                for method, path, kwargs in calls:
                    await request(method, path, **kwargs)
        except (ClientError, TimeoutError, ValueError, FrigateError) as exc:
            failed.append(f"{name}: {_reason(exc)}")
        else:
            done.append(name)

    for name, items in inputs.items():
        # Frigate restarts the camera's ffmpeg processes, not itself.
        await apply(name, ("PUT", "config/set", {"json": {
            "requires_restart": 0, "update_topic": f"config/cameras/{name}/ffmpeg",
            "config_data": {"cameras": {name: {"ffmpeg": {"inputs": items}}}}}}))
    for name, sources in go2rtc.items():
        # go2rtc takes a stream's first source now, all of them at Frigate's next restart.
        await apply(name, ("PUT", "config/set", {"json": {
            "requires_restart": 0, "config_data": {"go2rtc": {"streams": {name: sources}}}}}),
            *([("PUT", f"go2rtc/streams/{name}", {"params": {"src": sources[0]}})]
              if name in live else []))
    if failed:
        _LOGGER.warning("Frigate did not take the bridge's new RTSP password (%s); "
                        "tried again at its next start", "; ".join(failed))
    if done:
        _LOGGER.info("Frigate has the bridge's new RTSP password (%s)", ", ".join(done))


async def _async_config(request: Callable[..., Awaitable[dict]], path: str = "config") -> dict:
    """Frigate's configuration, or its `raw_paths`: refused unless its cameras, their
    inputs and the go2rtc streams have Frigate's shape, which the rest relies on."""
    config = await request("GET", path)
    cameras, go2rtc = config.get("cameras") or {}, config.get("go2rtc") or {}
    if not (isinstance(cameras, dict) and isinstance(go2rtc, dict)
            and isinstance(go2rtc.get("streams") or {}, dict)
            and isinstance(config.get("mqtt") or {}, dict)
            and all(isinstance(camera, dict) and isinstance(ffmpeg := camera.get("ffmpeg", {}), dict)
                    and isinstance(inputs := ffmpeg.get("inputs", []), list)
                    and all(isinstance(item, dict) for item in inputs)
                    for camera in cameras.values())):
        raise FrigateError(f"GET /api/{path}: invalid response")
    return config


async def _async_starting_config(request: Callable[..., Awaitable[dict]]) -> dict:
    """Frigate's configuration, waiting for its API while Frigate starts."""
    for _ in range(STARTUP_ATTEMPTS - 1):
        try:
            async with asyncio.timeout(REQUEST_TIMEOUT):
                return await _async_config(request)
        except FrigateError as exc:
            # A refusal (its authenticated port, a wrong URL) does not pass with time.
            if (exc.status or 0) < 500:
                raise
        except (ClientError, TimeoutError, ValueError):
            pass
        await asyncio.sleep(STARTUP_RETRY_DELAY)
    async with asyncio.timeout(REQUEST_TIMEOUT):
        return await _async_config(request)


async def async_listen_frigate_start(hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
    """Check the camera names and the RTSP password again, and offer the cameras not
    offered yet, each time the chosen Frigate starts, if MQTT is set up: on
    `<its MQTT topic prefix>/available`."""
    # A Frigate chosen or enabled later reloads this entry, or is followed at the next load.
    if (frigate := frigate_entry(hass, entry)) is None or not await mqtt.async_wait_for_mqtt_client(hass):
        return
    try:
        config = await _async_starting_config(_requester(hass, frigate))
    except (ClientError, TimeoutError, ValueError, FrigateError) as exc:
        config = {}
        _LOGGER.warning("Frigate's MQTT topic prefix was not read (%s): following %s/available",
                        _reason(exc), DEFAULT_TOPIC_PREFIX)
    prefix = (config.get("mqtt") or {}).get("topic_prefix") or DEFAULT_TOPIC_PREFIX

    @callback
    def frigate_available(message: mqtt.ReceiveMessage) -> None:
        # Renaming a camera in Frigate restarts it; the retained message also
        # covers a rename while Home Assistant was stopped, and each load of the
        # entry.
        if message.payload == "online":
            # In the background: unloading the entry cancels its retries.
            entry.async_create_background_task(hass, started(), f"{DOMAIN}_frigate_sync")

    async def started() -> None:
        # The sync waits for Frigate's API; then the cameras Frigate could not take
        # while it was starting or away are offered to it.
        await async_sync_frigate(hass, entry)
        await async_add_to_frigate(hass, entry, list(entry.subentries.values()))

    entry.async_on_unload(await mqtt.async_subscribe(hass, f"{prefix}/available", frigate_available))


@callback
def async_listen_renames(hass: HomeAssistant, entry: NetvueConfigEntry) -> CALLBACK_TYPE:
    """Give the bridge and Frigate the new name of a camera renamed on its device page."""

    @callback
    def device_updated(event: Event[dr.EventDeviceRegistryUpdatedData]) -> None:
        if (event.data["action"] == "update" and "name_by_user" in event.data["changes"]
                and (device := dr.async_get(hass).async_get(event.data["device_id"]))
                and (camera_id := next((camera_id for camera_id in entry.subentries
                                        if (DOMAIN, camera_id) in device.identifiers), None))):
            entry.async_create_background_task(
                hass, entry.runtime_data.async_send_name(camera_id), f"{DOMAIN}_rename")
            entry.async_create_background_task(
                hass, async_sync_frigate(hass, entry), f"{DOMAIN}_frigate_sync")

    return hass.bus.async_listen(dr.EVENT_DEVICE_REGISTRY_UPDATED, device_updated)


def frigate_entries(hass: HomeAssistant) -> list[ConfigEntry]:
    """The Frigate integration's entries the cameras can go to: enabled, with a URL."""
    return [frigate for frigate in hass.config_entries.async_entries(
        FRIGATE_DOMAIN, include_ignore=False, include_disabled=False) if frigate.data.get("url")]


def frigate_entry(hass: HomeAssistant, entry: NetvueConfigEntry) -> ConfigEntry | None:
    """The Frigate entry chosen in the bridge entry, None if none or no longer usable."""
    frigate = hass.config_entries.async_get_entry(entry.data.get(CONF_FRIGATE_ENTRY) or "")
    return frigate if frigate in frigate_entries(hass) else None


@callback
def async_choose_frigate(hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
    """Up to 0.24 the cameras went to the first Frigate entry, without a choice: an
    entry from then takes the only one; among several, a repair asks which."""
    if CONF_FRIGATE_ENTRY in entry.data:
        return
    entries = frigate_entries(hass)
    hass.config_entries.async_update_entry(entry, data={
        **entry.data, CONF_FRIGATE_ENTRY: entries[0].entry_id if len(entries) == 1 else ""})
    if len(entries) > 1:
        # Persistent: it stays until the choice is made in the bridge entry's settings.
        ir.async_create_issue(
            hass, DOMAIN, f"{ISSUE_FRIGATE_CHOICE}_{entry.entry_id}", config_entry_id=entry.entry_id,
            is_fixable=False, is_persistent=True, severity=ir.IssueSeverity.WARNING,
            translation_key=ISSUE_FRIGATE_CHOICE, translation_placeholders={"bridge": entry.title})


@callback
def async_forget_frigate(hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
    """Another Frigate instance is chosen: what the cameras were in the previous one
    says nothing of it, so the next load offers them to it. Nothing leaves the
    previous one."""
    for camera in list(entry.subentries.values()):
        hass.config_entries.async_update_subentry(entry, camera, data={
            key: value for key, value in camera.data.items()
            if key not in (CONF_FRIGATE_OFFERED, CONF_FRIGATE_CAMERA)})


def _reason(exc: Exception) -> str:
    """Why a Frigate call failed, without its URL: a go2rtc source in it (`src=`) can
    hold the bridge's RTSP password."""
    if isinstance(exc, FrigateError):
        return str(exc)
    if isinstance(exc, ClientResponseError):
        return f"HTTP {exc.status}"
    return type(exc).__name__


def _requester(hass: HomeAssistant, frigate: ConfigEntry) -> Callable[..., Awaitable[dict]]:
    """Frigate API calls at the URL of its integration, returning the JSON object."""
    url = str(frigate.data["url"]).rstrip("/")
    session = async_get_clientsession(hass)

    async def request(method: str, path: str, **kwargs) -> dict:
        # Frigate's nginx keeps its GET answers 5 s: the configuration read must be
        # the one Netvue Bridge just wrote.
        async with session.request(method, f"{url}/api/{path}",
                                   headers={"X-Cache-Bypass": "1"}, **kwargs) as response:
            if response.status != 200:
                raise FrigateError(f"{method} /api/{path}: HTTP {response.status}",
                                   response.status)
            data = await response.json(content_type=None)
            if not isinstance(data, dict):
                raise FrigateError(f"{method} /api/{path}: invalid response")
            return data

    return request


def _remember(hass: HomeAssistant, entry: NetvueConfigEntry, camera: ConfigSubentry,
              data: dict) -> None:
    """Store Frigate data on the camera, unless it was removed meanwhile."""
    if (current := entry.subentries.get(camera.subentry_id)) is not None:
        hass.config_entries.async_update_subentry(
            entry, current, data={**current.data, **data})
