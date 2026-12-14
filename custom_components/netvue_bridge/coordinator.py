"""One coordinator per bridge: it follows the bridge's cameras and polls them."""

import asyncio
from collections.abc import Mapping
from datetime import timedelta
import logging
import time
from typing import NamedTuple

from homeassistant.config_entries import ConfigEntry, ConfigSubentry
from homeassistant.core import HomeAssistant
from homeassistant.helpers import device_registry as dr, issue_registry as ir
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.update_coordinator import CoordinatorEntity, DataUpdateCoordinator

from .bridge_api import (
    BRIDGE_REVISION, BridgeError, BridgeStatus, CameraMetadata, SessionStatus, async_add_camera,
    async_delete_camera, async_discover_cameras, async_get_status, async_set_turn,
    async_update_camera, bridge_address, parse_camera, stream_url,
)
from .const import (
    BRIDGE_TITLE, CONF_BRIDGE_ID, CONF_FRIGATE, CONF_FRIGATE_CAMERA, CONF_FRIGATE_OFFERED,
    CONF_HOST, ISSUE_FRIGATE_CONFLICT, CONF_QUALITY, CONF_SERIAL, CONF_STREAM_NAME,
    CONF_TURN_API_TOKEN, CONF_TURN_KEY_ID, DOMAIN, QUALITY_HD, QUALITY_SD, SUBENTRY_CAMERA,
    UPDATE_INTERVAL,
)
from .rtsp import async_probe_stream
from .turn import UNAVAILABLE, TurnCredentials, async_get_turn_credentials

_LOGGER = logging.getLogger(__name__)

ISSUE_BRIDGE_OUTDATED = "bridge_outdated"
# Seconds between two LAN searches for cameras no longer at their address.
SEARCH_INTERVAL = 300


class CameraData(NamedTuple):
    session: SessionStatus | None
    rtsp_available: bool
    manager_error: str | None = None


class CameraSettings(NamedTuple):
    title: str
    host: str
    quality: str
    stream_name: str
    frigate: bool


def entry_settings(entry: ConfigEntry) -> tuple[dict, dict[str, CameraSettings]]:
    """What a reload applies: TURN and the cameras, not Frigate's bookkeeping nor
    the bridge's instance id."""
    return {key: value for key, value in entry.data.items() if key != CONF_BRIDGE_ID}, {
        subentry_id: CameraSettings(subentry.title, subentry.data[CONF_HOST],
                                    subentry.data.get(CONF_QUALITY, QUALITY_HD),
                                    subentry.data[CONF_STREAM_NAME],
                                    subentry.data.get(CONF_FRIGATE, True))
        for subentry_id, subentry in entry.subentries.items()
    }


def camera_name(hass: HomeAssistant, entry: ConfigEntry, camera_id: str, title: str) -> str:
    """The camera's name in Home Assistant: its device's, if renamed there, else its title."""
    device = dr.async_get(hass).async_get_device_by_identifier((DOMAIN, camera_id), entry.entry_id)
    return (device.name_by_user if device else None) or title


def bridge_settings(name: str, data: Mapping, frigate_link: bool) -> dict[str, str]:
    """What the bridge keeps of a camera besides its address, stream and quality:
    its name (64 printable characters at most) and, when the bridge links Frigate,
    the link mode of the camera's "Add to Frigate" choice."""
    settings = {"name": "".join(c for c in name if c.isprintable())[:64]}
    if frigate_link:
        # Already in Frigate (added or found by its stream by Home Assistant, or
        # linked): taken on, never added again.
        settings["frigate"] = "" if not data.get(CONF_FRIGATE, True) else (
            "adopt" if data.get(CONF_FRIGATE_OFFERED) else "link")
    return settings


def bridge_quality(camera: Mapping) -> str:
    return QUALITY_SD if camera.get("quality") == QUALITY_SD else QUALITY_HD


async def async_apply_turn(hass: HomeAssistant, entry: ConfigEntry) -> None:
    await async_set_turn(
        hass, entry.data.get(CONF_TURN_KEY_ID, ""), entry.data.get(CONF_TURN_API_TOKEN, ""))


class NetvueCoordinator(DataUpdateCoordinator[dict[str, CameraData]]):
    """The bridge holds the cameras; Home Assistant follows it and holds TURN.

    A camera is a subentry, known by its bridge stream, which never changes.
    Each update reads the bridge: a camera added there gets a subentry, one
    removed there loses it (device and entities included), and a new address,
    quality or name is copied. Adding, changing or removing a camera in Home
    Assistant goes to the bridge (flows, rename listener, update listener);
    nothing else writes there, so a change copied from the bridge is never sent
    back. A bridge with another instance id (another bridge, or one that lost
    its data) first gets the cameras of Home Assistant back: it is followed
    once it has them all, and nothing is removed or added until then. A bridge
    older than this list is only read. The update then sends TURN again to a
    bridge without it and probes every RTSP stream. A failed session is only
    reported: the bridge retries it itself.

    A camera is known by the serial number the bridge reads from it. One that
    no longer answers at its address, or where another camera answers, is
    searched for on the LAN, and its address follows it; its stream keeps its
    name, so Frigate keeps reading it.
    """

    config_entry: ConfigEntry

    def __init__(self, hass: HomeAssistant, entry: ConfigEntry) -> None:
        super().__init__(hass, _LOGGER, name=DOMAIN, config_entry=entry,
                         update_interval=timedelta(seconds=UPDATE_INTERVAL))
        self.settings = entry_settings(entry)
        # By camera subentry id, as loaded: a camera removed since stays until the
        # reload its removal schedules.
        self.cameras = self.settings[1]
        self.turn: TurnCredentials | None = None
        self.bridge_version: str | None = None
        self.frigate_link = False
        self.address = bridge_address(hass, entry.data)
        # The bridge's own device, which the camera devices are linked to.
        self.bridge_identifier = (DOMAIN, f"{entry.entry_id}_bridge")
        self.bridge_device_id: str | None = None
        self._device_metadata: dict[str, dict[str, str]] = {}
        self._bridge_error: str | None = None
        self._turn_unavailable = False
        # TURN sent again since the bridge last had it: a refusing bridge is not
        # asked again.
        self._turn_resent = False
        self._next_search = 0.0
        # Streams of the cameras removed since the load, in the bridge or in Home
        # Assistant: not deleted from the bridge again, nor added back to Home
        # Assistant while the bridge deletes them (see _async_entry_updated).
        self.gone: set[str] = set()
        # The bridge's cameras by stream name, as last read.
        self.bridge_cameras: dict[str, dict] = {}

    @property
    def bridge_connected(self) -> bool:
        """The last read of the bridge API succeeded."""
        return self._bridge_error is None

    def device_info(self, subentry_id: str) -> DeviceInfo:
        return DeviceInfo(
            identifiers={(DOMAIN, subentry_id)},
            name=self.cameras[subentry_id].title, manufacturer="Netvue",
            via_device_id=self.bridge_device_id,
            **self._device_metadata.get(subentry_id, {}),
        )

    async def _async_setup(self) -> None:
        # Before the camera entities: their devices link to it.
        self.bridge_device_id = dr.async_get(self.hass).async_get_or_create(
            config_entry_id=self.config_entry.entry_id,
            identifiers={self.bridge_identifier},
            name=BRIDGE_TITLE, manufacturer="Netvue Bridge",
        ).id

    def _update_device_metadata(self, subentry_id: str, metadata: CameraMetadata) -> None:
        # Missing fields are unknown, not a request to erase last known registry data.
        known = self._device_metadata.setdefault(subentry_id, {})
        if metadata.serial_number is not None:
            known["serial_number"] = metadata.serial_number
        if metadata.firmware_version is not None:
            known["sw_version"] = metadata.firmware_version
        registry = dr.async_get(self.hass)
        device = registry.async_get_device_by_identifier(
            (DOMAIN, subentry_id), self.config_entry.entry_id)
        if device is not None:
            changes = {key: value for key, value in known.items()
                       if getattr(device, key) != value}
            if changes:
                registry.async_update_device(device.id, **changes)

    async def _async_send_cameras(self, status: BridgeStatus, bridge_id: str) -> None:
        """Give a bridge not followed yet the cameras of Home Assistant it lacks, and
        their names to those it has without one (cameras of 0.23 and older); also
        their Frigate choice to those without a link, when the bridge starts linking
        Frigate. Once it has them all, follow it."""
        entry = self.config_entry
        streams = {camera.get("stream_name"): camera for camera in status.cameras.values()}
        sent = True
        for subentry_id, subentry in entry.subentries.items():
            data = subentry.data
            stream_name = data[CONF_STREAM_NAME]
            settings = bridge_settings(camera_name(self.hass, entry, subentry_id, subentry.title),
                                       data, status.frigate_link)
            try:
                if (current := streams.get(stream_name)) is None:
                    camera = await async_add_camera(self.hass, data[CONF_HOST], stream_name,
                                                    data.get(CONF_QUALITY, QUALITY_HD), settings)
                else:
                    changes = {} if current.get("name") else {"name": settings["name"]}
                    if settings.get("frigate") and not (current.get("frigate") or {}).get("mode"):
                        changes["frigate"] = settings["frigate"]
                    if not changes:
                        continue
                    camera = await async_update_camera(self.hass, current["host"], stream_name,
                                                       changes)
            except BridgeError as exc:
                sent = False
                _LOGGER.warning("Unable to give camera %s to the bridge: %s", subentry.title, exc)
            else:
                status.cameras[camera["host"]] = camera
        if sent:
            self.hass.config_entries.async_update_entry(
                entry, data={**entry.data, CONF_BRIDGE_ID: bridge_id})

    def _follow_bridge(self) -> None:
        """Make the camera subentries those of the bridge (see the class)."""
        entry = self.config_entry
        manager = self.hass.config_entries
        registry = dr.async_get(self.hass)
        streams = dict(self.bridge_cameras)
        for subentry_id, subentry in list(entry.subentries.items()):
            camera = streams.pop(subentry.data[CONF_STREAM_NAME], None)
            if camera is None:
                self.gone.add(subentry.data[CONF_STREAM_NAME])
                manager.async_remove_subentry(entry, subentry_id)
                continue
            data = {**subentry.data, CONF_HOST: camera["host"], CONF_QUALITY: bridge_quality(camera)}
            if camera["host"] != subentry.data[CONF_HOST]:
                data.pop(CONF_SERIAL, None)  # learnt again: the camera there may be another one
            if self.frigate_link:
                data[CONF_FRIGATE] = bool((camera.get("frigate") or {}).get("mode"))
            title, name = subentry.title, camera.get("name")
            renamed = name and name != camera_name(self.hass, entry, subentry_id, title)
            manager.async_update_subentry(entry, subentry, title=name if renamed else title, data=data)
            if renamed and (device := registry.async_get_device_by_identifier(
                    (DOMAIN, subentry_id), entry.entry_id)) and device.name_by_user:
                # Renamed in the bridge: the name shows in Home Assistant too.
                registry.async_update_device(device.id, name_by_user=None)
        for stream_name, camera in streams.items():
            if stream_name in self.gone:
                continue
            manager.async_add_subentry(entry, ConfigSubentry(
                data={CONF_HOST: camera["host"], CONF_STREAM_NAME: stream_name,
                      CONF_QUALITY: bridge_quality(camera),
                      # Without the bridge's link, offered to Frigate as by the flow.
                      CONF_FRIGATE: bool((camera.get("frigate") or {}).get("mode"))
                      if self.frigate_link else True},
                subentry_type=SUBENTRY_CAMERA, title=camera.get("name") or stream_name,
                unique_id=stream_name))

    async def async_send_name(self, subentry_id: str) -> None:
        """Give the bridge the camera's name in Home Assistant, renamed on its device
        page; a name the bridge already has is not sent back."""
        entry = self.config_entry
        if (subentry := entry.subentries.get(subentry_id)) is None:
            return
        name = bridge_settings(camera_name(self.hass, entry, subentry_id, subentry.title),
                               {}, False)["name"]
        stream_name = subentry.data[CONF_STREAM_NAME]
        camera = self.bridge_cameras.get(stream_name)
        if camera is None or camera.get("name") == name:
            return
        try:
            self.bridge_cameras[stream_name] = await async_update_camera(
                self.hass, camera["host"], stream_name, {"name": name})
        except BridgeError as exc:
            _LOGGER.warning("Unable to rename camera %s in the bridge: %s", subentry.title, exc)

    def _frigate_status(self, subentry_id: str, current: dict | None) -> None:
        """Store the Frigate camera the bridge linked; report its link conflicts."""
        if (subentry := self.config_entry.subentries.get(subentry_id)) is None:
            return
        issue_id = f"{ISSUE_FRIGATE_CONFLICT}_{subentry_id}"
        if not self.frigate_link:
            ir.async_delete_issue(self.hass, DOMAIN, issue_id)
            return
        linked = (current or {}).get("frigate") or {}
        if linked.get("state") == "linked" and linked.get("key") and (
                subentry.data.get(CONF_FRIGATE_CAMERA) != linked["key"]
                or not subentry.data.get(CONF_FRIGATE_OFFERED)):
            # Frigate's bookkeeping: no reload.
            self.hass.config_entries.async_update_subentry(
                self.config_entry, subentry, data={
                    **subentry.data, CONF_FRIGATE_OFFERED: True, CONF_FRIGATE_CAMERA: linked["key"]})
        # Frigate reading the stream under a camera of its own is left alone, as
        # Home Assistant never takes on a Frigate camera it did not add.
        if linked.get("state") == "conflict" and not str(
                linked.get("error", "")).startswith("stream_in_use:"):
            ir.async_create_issue(
                self.hass, DOMAIN, issue_id, config_entry_id=self.config_entry.entry_id,
                is_fixable=False, severity=ir.IssueSeverity.WARNING,
                translation_key=ISSUE_FRIGATE_CONFLICT,
                translation_placeholders={"camera": subentry.title,
                                          "error": linked.get("error", "")})
        else:
            ir.async_delete_issue(self.hass, DOMAIN, issue_id)

    def _lost_cameras(self, sessions: dict[str, SessionStatus]) -> set[str]:
        """Store each camera's serial number once known; return the cameras no
        longer at their address: unreachable there, or another camera answers."""
        lost = set()
        for subentry_id, session in sessions.items():
            if (subentry := self.config_entry.subentries.get(subentry_id)) is None:
                continue
            known = subentry.data.get(CONF_SERIAL)
            seen = session.metadata.serial_number if session.metadata else None
            if known is None:
                if seen is not None:
                    self.hass.config_entries.async_update_subentry(
                        self.config_entry, subentry, data={**subentry.data, CONF_SERIAL: seen})
            elif seen not in (None, known) or (
                    session.state == "supervising" and session.health is not None
                    and session.health.state == "unavailable"):
                lost.add(subentry_id)
        return lost

    async def _async_follow(self, lost: set[str]) -> None:
        """Give each lost camera the address the LAN search finds it at, if free."""
        if not lost or time.monotonic() < self._next_search:
            return
        self._next_search = time.monotonic() + SEARCH_INTERVAL
        try:
            found = await async_discover_cameras(self.hass)
        except BridgeError as exc:
            _LOGGER.debug("LAN search for cameras that moved failed: %s", exc)
            return
        at = {serial: host for host, serial in found.items() if serial}
        cameras = self.config_entry.subentries
        moves: dict[str, str] = {}
        for subentry_id in lost:
            subentry = cameras.get(subentry_id)
            # Reconfigured during the search, a camera has no serial number yet.
            host = subentry and at.get(subentry.data.get(CONF_SERIAL))
            if host and host != subentry.data[CONF_HOST] and host not in moves.values():
                moves[subentry_id] = host
        # An address still used by a camera that stays is not taken.
        while blocked := {subentry_id for subentry_id, host in moves.items()
                          if any(camera.data[CONF_HOST] == host
                                 for other, camera in cameras.items() if other not in moves)}:
            for subentry_id in blocked:
                del moves[subentry_id]
        # The bridge moves each session, its stream and Frigate link kept; an
        # address another moving camera still holds waits for it to leave.
        while moves:
            pending = {}
            for subentry_id, host in moves.items():
                try:
                    await self._async_move(subentry_id, host, False)
                except BridgeError as exc:
                    if exc.status == 409:
                        pending[subentry_id] = host
                    else:
                        _LOGGER.warning("Unable to move camera %s: %s",
                                        cameras[subentry_id].title, exc)
            if len(pending) == len(moves):
                break
            moves = pending
        # Cameras that swapped addresses: freed first, then added back at their new one.
        try:
            for subentry_id in moves:
                await async_delete_camera(self.hass, cameras[subentry_id].data[CONF_HOST])
            for subentry_id, host in moves.items():
                await self._async_move(subentry_id, host, True)
        except BridgeError as exc:
            _LOGGER.error("Unable to swap the addresses of cameras %s: %s",
                          ", ".join(cameras[subentry_id].title for subentry_id in moves), exc)

    async def _async_move(self, subentry_id: str, host: str, add: bool) -> None:
        subentry = self.config_entry.subentries[subentry_id]
        stream_name = subentry.data[CONF_STREAM_NAME]
        camera = self.bridge_cameras[stream_name]
        if add:
            # A new link would find the camera in Frigate already: it is adopted.
            mode = (camera.get("frigate") or {}).get("mode")
            camera = await async_add_camera(
                self.hass, host, stream_name, bridge_quality(camera),
                {"name": camera.get("name") or "", **({"frigate": "adopt"} if mode else {})})
        else:
            camera = await async_update_camera(
                self.hass, subentry.data[CONF_HOST], stream_name, {"host": host})
        self.bridge_cameras[stream_name] = camera
        _LOGGER.warning("Camera %s found at a new address, %s; following it", subentry.title, host)
        # Its serial number stays: the entry reloads, without learning it again.
        self.hass.config_entries.async_update_subentry(
            self.config_entry, subentry, data={**subentry.data, CONF_HOST: host})

    async def _async_update_turn(self) -> None:
        try:
            turn = await async_get_turn_credentials(self.hass)
            if turn is not None:
                self._turn_resent = False
            elif self.config_entry.data.get(CONF_TURN_API_TOKEN) and not self._turn_resent:
                _LOGGER.info("The Netvue bridge has lost its TURN settings; sending them again")
                try:
                    await async_apply_turn(self.hass, self.config_entry)
                except BridgeError as exc:
                    # A refusal is not repeated; an unreachable bridge is retried.
                    self._turn_resent = exc.status is not None and exc.status < 500
                    raise
                self._turn_resent = True
                turn = await async_get_turn_credentials(self.hass)
        except BridgeError:
            turn = UNAVAILABLE
        if turn is None or turn.usable():
            if self._turn_unavailable and turn is not None:
                _LOGGER.info("Netvue TURN credentials are available again")
            self.turn, self._turn_unavailable = turn, False
        elif not self._turn_unavailable:
            # Credentials still valid stay offered until they expire.
            _LOGGER.warning("Netvue TURN credentials are unavailable; only direct WebRTC may work")
            self._turn_unavailable = True

    async def _async_update_data(self) -> dict[str, CameraData]:
        sessions: dict[str, SessionStatus] = {}
        errors: dict[str, str] = {}
        lost: set[str] = set()
        try:
            status = await async_get_status(self.hass)
        except BridgeError as exc:
            errors = dict.fromkeys(self.cameras, str(exc))
            if self._bridge_error is None:
                _LOGGER.warning("Netvue bridge unavailable: %s", exc)
            self._bridge_error = str(exc)
        else:
            if self._bridge_error is not None:
                _LOGGER.info("Netvue bridge available again")
            self._bridge_error = None
            self.bridge_version = status.version
            self.frigate_link = status.frigate_link
            # Written only when it changes; an unreachable bridge keeps the last one.
            dr.async_get(self.hass).async_update_device(
                self.bridge_device_id, sw_version=status.version)
            # Older than its list API, the bridge is only read: nothing is sent or removed.
            outdated = (status.revision or 0) < BRIDGE_REVISION or status.instance_id is None
            if outdated:
                ir.async_create_issue(
                    self.hass, DOMAIN, ISSUE_BRIDGE_OUTDATED,
                    config_entry_id=self.config_entry.entry_id, is_fixable=False,
                    severity=ir.IssueSeverity.WARNING, translation_key=ISSUE_BRIDGE_OUTDATED)
            else:
                ir.async_delete_issue(self.hass, DOMAIN, ISSUE_BRIDGE_OUTDATED)
                # Linking Frigate, the bridge needs the cameras' Frigate choices once.
                bridge_id = status.instance_id + ("+frigate" if status.frigate_link else "")
                followed = bridge_id == self.config_entry.data.get(CONF_BRIDGE_ID)
                if not followed:
                    await self._async_send_cameras(status, bridge_id)
            self.bridge_cameras = {camera.get("stream_name"): camera
                                   for camera in status.cameras.values()}
            if not outdated and followed:
                self._follow_bridge()
            for subentry_id, camera in self.cameras.items():
                current = self.bridge_cameras.get(camera.stream_name)
                self._frigate_status(subentry_id, current)
                try:
                    if current is None:
                        raise BridgeError("The bridge does not have the camera")
                    sessions[subentry_id] = parse_camera(current, current["host"], camera.stream_name)
                except BridgeError as exc:
                    errors[subentry_id] = str(exc)
            lost = self._lost_cameras(sessions)
            await self._async_update_turn()
            if not outdated:
                await self._async_follow(lost)
        # The RTSP probe does not need the bridge API: a live stream stays visible.
        streams = await asyncio.gather(*(
            async_probe_stream(self.stream_url(camera.stream_name))
            for camera in self.cameras.values()))
        data = {}
        for subentry_id, rtsp_available in zip(self.cameras, streams):
            session = sessions.get(subentry_id)
            # A device keeps the data of its own camera, not of one at its address.
            if session is not None and session.metadata is not None and subentry_id not in lost:
                self._update_device_metadata(subentry_id, session.metadata)
            data[subentry_id] = CameraData(session, rtsp_available, errors.get(subentry_id))
        return data


    def stream_url(self, name: str) -> str:
        """Where Home Assistant reads a stream of this bridge."""
        return stream_url(self.address, name)


class NetvueEntity(CoordinatorEntity[NetvueCoordinator]):
    """An entity of one camera; its unique id keeps the pre-0.6 scheme."""

    _attr_has_entity_name = True

    def __init__(
        self, coordinator: NetvueCoordinator, subentry_id: str, key: str | None = None
    ) -> None:
        super().__init__(coordinator)
        self.subentry_id = subentry_id
        self.camera = coordinator.cameras[subentry_id]
        self._attr_unique_id = subentry_id if key is None else f"{subentry_id}_{key}"

    @property
    def device_info(self) -> DeviceInfo:
        return self.coordinator.device_info(self.subentry_id)

    @property
    def data(self) -> CameraData | None:
        return (self.coordinator.data or {}).get(self.subentry_id)
