"""One coordinator per bridge: it follows the bridge's cameras and polls them."""

import asyncio
from collections.abc import Iterable, Mapping
from datetime import timedelta
import logging
import time
from typing import NamedTuple

from homeassistant.config_entries import ConfigEntry, ConfigSubentry
from homeassistant.const import EntityCategory
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import ConfigEntryError, HomeAssistantError, ServiceValidationError
from homeassistant.helpers import device_registry as dr, entity_registry as er, issue_registry as ir
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.network import NoURLAvailableError, get_url
from homeassistant.helpers.update_coordinator import CoordinatorEntity, DataUpdateCoordinator
from yarl import URL

from .bridge_api import (
    BRIDGE_REVISION, CAMERA_STATES, LOOPBACK_HOSTS, BridgeError, BridgeStatus, CameraCloud, CameraMetadata,
    CloudAccount, SessionStatus,
    async_add_camera,
    async_delete_camera, async_discover_cameras, async_get_status, async_run_cloud_command, async_set_cloud_setting,
    async_update_camera,
    bridge_address, parse_camera, stream_url,
)
from .const import (
    CONF_BRIDGE_ID, CONF_DELETED_STREAMS, CONF_FOLLOWED_STREAMS, CONF_FRIGATE,
    CONF_HOST, CONF_QUALITY, CONF_RTSP_PORT, CONF_SERIAL, CONF_STREAM_NAME, DOMAIN, QUALITY_HD, QUALITY_SD, SUBENTRY_CAMERA, UPDATE_INTERVAL,
)
from .rtsp import async_probe_stream

_LOGGER = logging.getLogger(__name__)

ISSUE_BRIDGE_OUTDATED = "bridge_outdated"
ISSUE_ACCOUNT_REFUSED = "account_refused"
# Seconds between two LAN searches for cameras no longer at their address.
SEARCH_INTERVAL = 300
# The bridge's unavailable: Home Assistant keeps unavailable for an entity it
# cannot read, which a camera without video must not be mistaken for.
NO_VIDEO = "no_video"
STATES = tuple(NO_VIDEO if state == "unavailable" else state for state in CAMERA_STATES)
# Only Home Assistant cannot read the stream: its own cause, next to the bridge's.
STREAM_UNAVAILABLE = "stream_unavailable"
# The bridge's cause codes (SessionCause, and invalid_settings from its manager).
CAUSES = ("authentication_failed", "camera_refused", "connection_failed", "relay_unavailable", "invalid_data",
          "video_interrupted", "publication_failed", "invalid_settings", STREAM_UNAVAILABLE, "other")


type NetvueConfigEntry = ConfigEntry[NetvueCoordinator]


class CameraData(NamedTuple):
    session: SessionStatus | None
    rtsp_available: bool
    manager_error: str | None = None

    @property
    def resting(self) -> bool:
        """Asleep or stopped by the user: no stream expected, no problem."""
        return self.session is not None and self.session.state in ("asleep", "stopped")

    @property
    def state(self) -> str | None:
        """One of STATES: the bridge's, and no_video as well when Home Assistant
        cannot read a stream the bridge says it publishes (while it reconnects,
        the stream may be closed); None without the bridge's camera."""
        if self.session is None:
            return None
        state = self.session.state
        if state == "unavailable" or state in ("live", "degraded") and not self.rtsp_available:
            return NO_VIDEO
        return state

    @property
    def cause(self) -> str | None:
        """Why the camera has no video, one of CAUSES: the bridge's code (other
        for one unknown here), or stream_unavailable when only Home Assistant
        cannot read the stream."""
        if self.state != NO_VIDEO:
            return None
        if self.session.state != "unavailable":
            return STREAM_UNAVAILABLE
        return self.session.cause if self.session.cause in CAUSES else "other"

    @property
    def unavailable(self) -> bool:
        """The camera should film and gives Home Assistant no video."""
        if self.session is None:
            return not self.rtsp_available
        return self.state == NO_VIDEO


class CameraSettings(NamedTuple):
    title: str
    host: str
    quality: str
    stream_name: str
    frigate: bool


def entry_settings(entry: NetvueConfigEntry) -> tuple[dict, dict[str, CameraSettings]]:
    """What a reload applies: the connection, the Frigate instance and the cameras, not
    Frigate's bookkeeping, the bridge's instance id nor the camera list bookkeeping."""
    return {key: value for key, value in entry.data.items()
            if key not in (CONF_BRIDGE_ID, CONF_DELETED_STREAMS, CONF_FOLLOWED_STREAMS)}, {
        subentry_id: CameraSettings(subentry.title, subentry.data[CONF_HOST],
                                    subentry.data.get(CONF_QUALITY, QUALITY_HD),
                                    subentry.data[CONF_STREAM_NAME],
                                    subentry.data.get(CONF_FRIGATE, True))
        for subentry_id, subentry in entry.subentries.items()
    }


def _streams(entry: NetvueConfigEntry) -> list[str]:
    return sorted(subentry.data[CONF_STREAM_NAME] for subentry in entry.subentries.values())


def record_removed_cameras(hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
    """Note for deletion from the bridge the cameras followed but without a subentry
    now: removed in Home Assistant, also while the entry was not loaded (see
    NetvueCoordinator._async_delete_removed)."""
    streams = _streams(entry)
    deleted = entry.data.get(CONF_DELETED_STREAMS, [])
    removed = [stream_name for stream_name in entry.data.get(CONF_FOLLOWED_STREAMS, streams)
               if stream_name not in streams and stream_name not in deleted]
    data = {**entry.data, CONF_FOLLOWED_STREAMS: streams}
    if removed:
        data[CONF_DELETED_STREAMS] = [*deleted, *removed]
    hass.config_entries.async_update_entry(entry, data=data)


def camera_name(hass: HomeAssistant, entry: NetvueConfigEntry, camera_id: str, title: str) -> str:
    """The camera's name in Home Assistant: its device's, if renamed there, else its title."""
    device = dr.async_get(hass).async_get_device_by_identifier((DOMAIN, camera_id), entry.entry_id)
    return (device.name_by_user if device else None) or title


def bridge_settings(name: str) -> dict[str, str]:
    """What the bridge keeps of a camera besides its address, stream and quality:
    its name, 64 printable characters at most."""
    return {"name": "".join(c for c in name if c.isprintable())[:64]}


def bridge_quality(camera: Mapping) -> str:
    return QUALITY_SD if camera.get("quality") == QUALITY_SD else QUALITY_HD


class NetvueCoordinator(DataUpdateCoordinator[dict[str, CameraData]]):
    """The bridge holds the cameras; Home Assistant follows it.

    A camera is a subentry, known by its bridge stream, which never changes.
    Each update reads the bridge: a camera added there gets a subentry, one
    removed there loses it (device and entities included), and a new address,
    quality or name is copied. Adding, changing or removing a camera in Home
    Assistant goes to the bridge (flows, rename listener, update listener);
    nothing else writes there, so a change copied from the bridge is never sent
    back. A bridge with another instance id (another bridge, or one that lost
    its data) first gets the cameras of Home Assistant back: it is followed
    once it has them all, and nothing is removed or added until then. A bridge
    older than this list is only read. The update then probes every RTSP stream. A failed session is only
    reported: the bridge retries it itself.

    A camera is known by the serial number the bridge reads from it. One that
    no longer answers at its address, or where another camera answers, is
    searched for on the LAN, and its address follows it; its stream keeps its
    name, so Frigate keeps reading it.
    """

    config_entry: NetvueConfigEntry

    def __init__(self, hass: HomeAssistant, entry: NetvueConfigEntry) -> None:
        super().__init__(hass, _LOGGER, name=DOMAIN, config_entry=entry,
                         update_interval=timedelta(seconds=UPDATE_INTERVAL))
        self.settings = entry_settings(entry)
        # By camera subentry id, as loaded: a camera removed since stays until the
        # reload its removal schedules.
        self.cameras = self.settings[1]
        self.bridge_version: str | None = None
        self.address = bridge_address(entry.data)
        # The bridge's own device, which the camera devices are linked to.
        self.bridge_identifier = (DOMAIN, f"{entry.entry_id}_bridge")
        self.bridge_device_id: str | None = None
        self._device_metadata: dict[str, dict[str, str]] = {}
        self._bridge_error: str | None = None
        self._next_search = 0.0
        # The bridge's cameras by stream name, as last read.
        self.bridge_cameras: dict[str, dict] = {}
        # Streams the bridge refused to take back (see _async_send_cameras).
        self._unsent: set[str] = set()
        # Streams the bridge refused to delete (see _async_delete_removed).
        self._undeleted: set[str] = set()
        # What the Netvue cloud offers for each camera with cloud data: its setting
        # keys, as at the first refresh, when the entities are made (see _cloud_grew).
        self.cloud_offered: dict[str, frozenset[str]] = {}
        # The bridge's Netvue accounts, as last read.
        self.accounts: tuple[CloudAccount, ...] = ()

    @property
    def bridge_connected(self) -> bool:
        """The last read of the bridge API succeeded."""
        return self._bridge_error is None

    def account_identifier(self, email: str) -> tuple[str, str]:
        """The device of one of the bridge's Netvue accounts; an e-mail is one
        account whatever its case, as for the bridge."""
        return DOMAIN, f"{self.config_entry.entry_id}_account_{email.lower()}"

    def account(self, email: str | None) -> CloudAccount | None:
        return next((account for account in self.accounts
                     if email is not None and account.email.lower() == email.lower()), None)

    def account_cameras(self, email: str) -> dict[str, list[str]]:
        """The titles of the cameras the account serves, by its access to them."""
        cameras: dict[str, list[str]] = {"owner": [], "shared": []}
        for subentry_id, data in (self.data or {}).items():
            cloud = data.session.cloud if data.session else None
            if cloud is not None and (cloud.account or "").lower() == email.lower():
                cameras[cloud.access].append(self.cameras[subentry_id].title)
        return cameras

    def _sync_account_devices(self) -> dict[str, str]:
        """A device per account, under the bridge; that of an account gone goes
        with it. Returns each account's device id, by e-mail."""
        registry = dr.async_get(self.hass)
        entry_id = self.config_entry.entry_id
        kept, device_ids = set(), {}
        for account in self.accounts:
            kept.add(identifier := self.account_identifier(account.email))
            device_ids[account.email] = registry.async_get_or_create(
                config_entry_id=entry_id, identifiers={identifier}, name=account.email,
                manufacturer="Netvue", model="Netvue account", entry_type=dr.DeviceEntryType.SERVICE,
                via_device_id=self.bridge_device_id).id
        prefix = f"{entry_id}_account_"
        for device in dr.async_entries_for_config_entry(registry, entry_id):
            if any(domain == DOMAIN and key.startswith(prefix) for domain, key in device.identifiers) \
                    and not device.identifiers & kept:
                registry.async_remove_device(device.id)
        return device_ids

    def _sync_account_issues(self, device_ids: dict[str, str]) -> None:
        """A repair per refused account, which takes its new password: the bridge
        no longer tries a refused one, only the user can. Named after the
        account's device: the downloaded diagnostics list issue ids unredacted."""
        entry = self.config_entry
        prefix = f"{ISSUE_ACCOUNT_REFUSED}_"
        refused = set()
        for account in self.accounts:
            if account.state == "authentication_failed":
                refused.add(issue_id := prefix + device_ids[account.email])
                ir.async_create_issue(
                    self.hass, DOMAIN, issue_id, config_entry_id=entry.entry_id, is_fixable=True,
                    severity=ir.IssueSeverity.ERROR, translation_key=ISSUE_ACCOUNT_REFUSED,
                    translation_placeholders={"email": account.email, "bridge": entry.title},
                    data={"entry_id": entry.entry_id, "email": account.email})
        for (domain, issue_id), issue in list(ir.async_get(self.hass).issues.items()):
            if domain == DOMAIN and issue.config_entry_id == entry.entry_id \
                    and issue_id.startswith(prefix) and issue_id not in refused:
                ir.async_delete_issue(self.hass, DOMAIN, issue_id)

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
            name=self.config_entry.title, manufacturer="Netvue Bridge", model="Netvue Bridge",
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

    async def _async_send_cameras(self, status: BridgeStatus) -> None:
        """Give a bridge not followed yet the cameras of Home Assistant it lacks, and
        their names to those it has without one (cameras of 0.23 and older). Once
        it has them all, follow it."""
        entry = self.config_entry
        streams = {camera.get("stream_name"): camera for camera in status.cameras.values()}
        sent = True
        for subentry_id, subentry in entry.subentries.items():
            data = subentry.data
            stream_name = data[CONF_STREAM_NAME]
            settings = bridge_settings(camera_name(self.hass, entry, subentry_id, subentry.title))
            try:
                if (current := streams.get(stream_name)) is None:
                    camera = await async_add_camera(self.hass, self.address, data[CONF_HOST], stream_name,
                                                    data.get(CONF_QUALITY, QUALITY_HD), settings)
                elif current.get("name"):
                    continue
                else:
                    camera = await async_update_camera(self.hass, self.address, current["host"], stream_name,
                                                       settings)
            except BridgeError as exc:
                sent = False
                # Sent again at each update: logged once.
                level = logging.DEBUG if stream_name in self._unsent else logging.WARNING
                self._unsent.add(stream_name)
                _LOGGER.log(level, "Unable to give camera %s to the bridge: %s", subentry.title, exc)
            else:
                self._unsent.discard(stream_name)
                status.cameras[camera["host"]] = camera
        if sent:
            self.hass.config_entries.async_update_entry(
                entry, data={**entry.data, CONF_BRIDGE_ID: status.instance_id})

    async def _async_delete_removed(self) -> None:
        """Delete from the bridge the cameras removed in Home Assistant, again at each
        update until it accepts: one it still has would come back (see _follow_bridge)."""
        entry = self.config_entry
        handled = set()
        for stream_name in list(entry.data.get(CONF_DELETED_STREAMS, [])):
            camera = self.bridge_cameras.get(stream_name)
            # Added back meanwhile, the camera stays.
            if camera is not None and stream_name not in {
                    subentry.data[CONF_STREAM_NAME] for subentry in entry.subentries.values()}:
                try:
                    # Where the bridge has the stream: another camera may now be at its address.
                    await async_delete_camera(self.hass, self.address, camera["host"])
                except BridgeError as exc:
                    level = logging.DEBUG if stream_name in self._undeleted else logging.WARNING
                    self._undeleted.add(stream_name)
                    _LOGGER.log(level, "Unable to remove camera %s from the bridge, retried at each update: %s",
                                camera.get("name") or stream_name, exc)
                    continue
                self.bridge_cameras.pop(stream_name, None)
            handled.add(stream_name)
        # Read again: a camera may have been removed during the deletions.
        pending = entry.data.get(CONF_DELETED_STREAMS, [])
        remaining = [stream_name for stream_name in pending if stream_name not in handled]
        if remaining != pending:
            data = {key: value for key, value in entry.data.items() if key != CONF_DELETED_STREAMS}
            if remaining:
                data[CONF_DELETED_STREAMS] = remaining
            self.hass.config_entries.async_update_entry(entry, data=data)

    def _follow_bridge(self) -> None:
        """Make the camera subentries those of the bridge (see the class)."""
        entry = self.config_entry
        manager = self.hass.config_entries
        registry = dr.async_get(self.hass)
        # Not added back: removed in Home Assistant since the last follow.
        record_removed_cameras(self.hass, entry)
        streams = dict(self.bridge_cameras)
        for subentry_id, subentry in list(entry.subentries.items()):
            camera = streams.pop(subentry.data[CONF_STREAM_NAME], None)
            if camera is None:
                manager.async_remove_subentry(entry, subentry_id)
                continue
            data = {**subentry.data, CONF_HOST: camera["host"], CONF_QUALITY: bridge_quality(camera)}
            if camera["host"] != subentry.data[CONF_HOST]:
                data.pop(CONF_SERIAL, None)  # learnt again: the camera there may be another one
            title, name = subentry.title, camera.get("name")
            renamed = name and name != camera_name(self.hass, entry, subentry_id, title)
            manager.async_update_subentry(entry, subentry, title=name if renamed else title, data=data)
            if renamed and (device := registry.async_get_device_by_identifier(
                    (DOMAIN, subentry_id), entry.entry_id)) and device.name_by_user:
                # Renamed in the bridge: the name shows in Home Assistant too.
                registry.async_update_device(device.id, name_by_user=None)
        deleted = entry.data.get(CONF_DELETED_STREAMS, [])
        for stream_name, camera in streams.items():
            if stream_name in deleted:
                continue
            manager.async_add_subentry(entry, ConfigSubentry(
                data={CONF_HOST: camera["host"], CONF_STREAM_NAME: stream_name,
                      CONF_QUALITY: bridge_quality(camera),
                      # Offered to Frigate as by the flow.
                      CONF_FRIGATE: True},
                subentry_type=SUBENTRY_CAMERA, title=camera.get("name") or stream_name,
                unique_id=stream_name))
        # Removed by the bridge or added from it: not a removal in Home Assistant.
        manager.async_update_entry(entry, data={**entry.data, CONF_FOLLOWED_STREAMS: _streams(entry)})

    async def async_send_name(self, subentry_id: str) -> None:
        """Give the bridge the camera's name in Home Assistant, renamed on its device
        page; a name the bridge already has is not sent back."""
        entry = self.config_entry
        if (subentry := entry.subentries.get(subentry_id)) is None:
            return
        name = bridge_settings(camera_name(self.hass, entry, subentry_id, subentry.title))["name"]
        stream_name = subentry.data[CONF_STREAM_NAME]
        camera = self.bridge_cameras.get(stream_name)
        if camera is None or camera.get("name") == name:
            return
        try:
            self.bridge_cameras[stream_name] = await async_update_camera(
                self.hass, self.address, camera["host"], stream_name, {"name": name})
        except BridgeError as exc:
            _LOGGER.warning("Unable to rename camera %s in the bridge: %s", subentry.title, exc)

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
            elif seen not in (None, known) or session.state == "unavailable":
                lost.add(subentry_id)
        return lost

    async def _async_follow(self, lost: set[str]) -> None:
        """Give each lost camera the address the LAN search finds it at, if free."""
        if not lost or time.monotonic() < self._next_search:
            return
        self._next_search = time.monotonic() + SEARCH_INTERVAL
        try:
            found = await async_discover_cameras(self.hass, self.address)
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
        # The bridge moves each session, its stream kept; an
        # address another moving camera still holds waits for it to leave.
        moved: dict[str, str] = {}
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
                else:
                    moved[subentry_id] = host
            if len(pending) == len(moves):
                break
            moves = pending
        # Cameras that swapped addresses: freed first, then added back at their new one.
        try:
            for subentry_id in moves:
                await async_delete_camera(self.hass, self.address, cameras[subentry_id].data[CONF_HOST])
            for subentry_id, host in moves.items():
                await self._async_move(subentry_id, host, True)
                moved[subentry_id] = host
        except BridgeError as exc:
            _LOGGER.error("Unable to swap the addresses of cameras %s: %s",
                          ", ".join(cameras[subentry_id].title for subentry_id in moves), exc)
            # Not followed until the bridge has them all back (see _async_send_cameras):
            # a camera it lost meanwhile is added again at its new address, not removed.
            moved.update(moves)
            self.hass.config_entries.async_update_entry(self.config_entry, data={
                key: value for key, value in self.config_entry.data.items()
                if key != CONF_BRIDGE_ID})
        # Only now: a new address reloads the entry, which cancels this update. Their
        # serial numbers stay: the entry reloads without learning them again.
        for subentry_id, host in moved.items():
            if (subentry := self.config_entry.subentries.get(subentry_id)) is not None:
                self.hass.config_entries.async_update_subentry(
                    self.config_entry, subentry, data={**subentry.data, CONF_HOST: host})

    async def _async_move(self, subentry_id: str, host: str, add: bool) -> None:
        subentry = self.config_entry.subentries[subentry_id]
        stream_name = subentry.data[CONF_STREAM_NAME]
        camera = self.bridge_cameras[stream_name]
        if add:
            camera = await async_add_camera(
                self.hass, self.address, host, stream_name, bridge_quality(camera),
                {"name": camera.get("name") or ""})
        else:
            camera = await async_update_camera(
                self.hass, self.address, subentry.data[CONF_HOST], stream_name, {"host": host})
        self.bridge_cameras[stream_name] = camera
        _LOGGER.warning("Camera %s found at a new address, %s; following it", subentry.title, host)

    def _cloud_grew(self, sessions: dict[str, SessionStatus]) -> bool:
        """Whether a camera's cloud now offers what its entities lack: an account
        added, owner access gained, a camera feature turned on. Less does not
        reload: the entities lacking data are unavailable, as during a bridge
        restart before its first cloud read."""
        offered = {subentry_id: frozenset((*session.cloud.settings, *session.cloud.commands))
                   for subentry_id, session in sessions.items() if session.cloud is not None}
        if self.data is None:
            self.cloud_offered = offered
            return False
        return any(subentry_id not in self.cloud_offered or not keys <= self.cloud_offered[subentry_id]
                   for subentry_id, keys in offered.items())

    def _check_identity(self, instance_id: str | None) -> None:
        """One entry per bridge: the entry takes the instance id of the bridge it
        reaches, unless another entry has it (its address now reaches that bridge)."""
        entry = self.config_entry
        if instance_id is None or entry.unique_id == instance_id:
            return
        if other := next((other for other in self.hass.config_entries.async_entries(DOMAIN)
                          if other.unique_id == instance_id), None):
            raise ConfigEntryError(translation_domain=DOMAIN, translation_key="bridge_in_other_entry",
                                   translation_placeholders={"title": other.title})
        self.hass.config_entries.async_update_entry(entry, unique_id=instance_id)

    def _bridge_link(self) -> str | None:
        """The bridge's web page for the user's browser: the address entered, or for
        the loopback, Home Assistant's local address with the bridge's port, as the
        loopback would open the user's own machine."""
        url = URL(self.address.url)
        if url.host not in LOOPBACK_HOSTS:
            return self.address.url
        try:
            # Any local address: the page is plain HTTP, whatever Home Assistant serves.
            host = URL(get_url(self.hass, allow_external=False, allow_ip=True)).host
        except NoURLAvailableError:
            return None
        return None if host in LOOPBACK_HOSTS else str(url.with_host(host))

    async def _async_update_data(self) -> dict[str, CameraData]:
        sessions: dict[str, SessionStatus] = {}
        errors: dict[str, str] = {}
        lost: set[str] = set()
        try:
            status = await async_get_status(self.hass, self.address)
        except BridgeError as exc:
            if exc.status == 401:
                # Home Assistant asks for the new token; meanwhile the bridge is
                # shown unavailable and a stream still served stays visible.
                self.config_entry.async_start_reauth(self.hass)
            errors = dict.fromkeys(self.cameras, str(exc))
            if self._bridge_error is None:
                _LOGGER.warning("Netvue bridge unavailable: %s", exc)
            self._bridge_error = str(exc)
        else:
            self._check_identity(status.instance_id)
            if self._bridge_error is not None:
                _LOGGER.info("Netvue bridge available again")
            self._bridge_error = None
            self.bridge_version = status.version
            self.accounts = status.accounts
            self._sync_account_issues(self._sync_account_devices())
            # Its streams' port: a change reloads the entry, which reads them there.
            if status.rtsp_port != self.address.rtsp_port:
                self.hass.config_entries.async_update_entry(self.config_entry, data={
                    **self.config_entry.data, CONF_RTSP_PORT: status.rtsp_port})
            # Written only when it changes; an unreachable bridge keeps the last one.
            dr.async_get(self.hass).async_update_device(
                self.bridge_device_id, sw_version=status.version,
                configuration_url=self._bridge_link())
            # Older than its list API, the bridge is only read: nothing is sent or removed.
            outdated = (status.revision or 0) < BRIDGE_REVISION or status.instance_id is None
            if outdated:
                ir.async_create_issue(
                    self.hass, DOMAIN, f"{ISSUE_BRIDGE_OUTDATED}_{self.config_entry.entry_id}",
                    config_entry_id=self.config_entry.entry_id, is_fixable=False,
                    severity=ir.IssueSeverity.WARNING, translation_key=ISSUE_BRIDGE_OUTDATED,
                    translation_placeholders={"bridge": self.config_entry.title})
            else:
                ir.async_delete_issue(
                    self.hass, DOMAIN, f"{ISSUE_BRIDGE_OUTDATED}_{self.config_entry.entry_id}")
                followed = status.instance_id == self.config_entry.data.get(CONF_BRIDGE_ID)
                if not followed:
                    await self._async_send_cameras(status)
                    # Followed from this very read once it has them all: a bridge
                    # just added gives its cameras at once, not at the next poll.
                    followed = status.instance_id == self.config_entry.data.get(CONF_BRIDGE_ID)
            self.bridge_cameras = {camera.get("stream_name"): camera
                                   for camera in status.cameras.values()}
            if not outdated:
                await self._async_delete_removed()
            if not outdated and followed:
                self._follow_bridge()
            for subentry_id, camera in self.cameras.items():
                current = self.bridge_cameras.get(camera.stream_name)
                try:
                    if current is None:
                        raise BridgeError("The bridge does not have the camera")
                    sessions[subentry_id] = parse_camera(current, current["host"], camera.stream_name)
                except BridgeError as exc:
                    errors[subentry_id] = str(exc)
            lost = self._lost_cameras(sessions)
            if self._cloud_grew(sessions):
                self.hass.config_entries.async_schedule_reload(self.config_entry.entry_id)
            # A reload already due would cancel the moves half-way: the next load makes them.
            if not outdated and entry_settings(self.config_entry) == self.settings:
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


    def cloud_keys(self, subentry_id: str, kind: str) -> list[str]:
        """The camera's writable settings of a kind (switch, number, select, text),
        as the first refresh read them: their entities are made once (see
        _cloud_grew). A read-only one would be an entity never available."""
        data = (self.data or {}).get(subentry_id)
        cloud = data.session.cloud if data and data.session else None
        return [key for key, setting in cloud.settings.items()
                if setting.get("kind") == kind and setting.get("writable") is True] if cloud else []

    @callback
    def async_remove_cloud_leftovers(self, domain: str, subentry_id: str, kept: Iterable[str]) -> None:
        """Forget the camera's entities of a platform but those of the `kept`
        keys, once the bridge says what Netvue offers the camera: it read its
        cloud, or has no Netvue account at all. Not before its first read after
        a restart, nor while Netvue does not answer: these entities come back,
        and keep their ids and names."""
        if subentry_id not in self.cloud_offered and self.accounts:
            return
        data = (self.data or {}).get(subentry_id)
        if data is None or data.session is None:
            return
        kept_ids = {f"{subentry_id}_{key}" for key in kept}
        registry = er.async_get(self.hass)
        for entity in er.async_entries_for_config_entry(registry, self.config_entry.entry_id):
            if (entity.domain == domain and entity.config_subentry_id == subentry_id
                    and entity.unique_id not in kept_ids):
                registry.async_remove(entity.entity_id)

    def _served(self, cloud: CameraCloud | None) -> bool:
        """Whether the account the camera goes through connects now."""
        account = self.account(cloud.account) if cloud else None
        return account is not None and account.state == "connected"

    def served_cloud(self, subentry_id: str) -> CameraCloud | None:
        """The camera's cloud data as last read, if the account it goes through
        connects now."""
        data = (self.data or {}).get(subentry_id)
        cloud = data.session.cloud if data and data.session else None
        return cloud if self._served(cloud) else None

    def cloud_setting(self, subentry_id: str, key: str) -> Mapping | None:
        """The camera's setting as last read, if the account it goes through may change
        it now."""
        cloud = self.served_cloud(subentry_id)
        setting = cloud.settings.get(key) if cloud else None
        return setting if setting is not None and setting.get("writable") is True else None

    async def async_set_cloud_setting(self, subentry_id: str, key: str, value) -> None:
        """Change a camera setting through the bridge's Netvue account, then read the
        bridge again."""
        camera = self.cameras.get(subentry_id)
        if camera is None or self.cloud_setting(subentry_id, key) is None:
            raise ServiceValidationError(
                translation_domain=DOMAIN, translation_key="setting_not_offered",
                translation_placeholders={"camera": camera.title if camera else subentry_id})
        try:
            await async_set_cloud_setting(self.hass, self.address, camera.host, key, value)
        except BridgeError as exc:
            if exc.status == 400 and str(exc).endswith(": category_needed"):
                raise ServiceValidationError(
                    translation_domain=DOMAIN, translation_key="category_needed") from exc
            raise HomeAssistantError(
                translation_domain=DOMAIN, translation_key="setting_failed",
                translation_placeholders={"error": str(exc)},
            ) from exc
        # Not async_request_refresh: its debounce would show a second change seconds late.
        await self.async_refresh()

    def cloud_command_offered(self, subentry_id: str, command: str) -> bool:
        """Whether the account the camera goes through may send it the command now."""
        cloud = self.served_cloud(subentry_id)
        return cloud is not None and command in cloud.commands

    async def async_run_cloud_command(self, subentry_id: str, command: str, body: dict | None = None):
        """Send a camera command through the bridge's Netvue account, then read the
        bridge again; its result."""
        camera = self.cameras.get(subentry_id)
        if camera is None or not self.cloud_command_offered(subentry_id, command):
            raise ServiceValidationError(
                translation_domain=DOMAIN, translation_key="command_not_offered",
                translation_placeholders={"camera": camera.title if camera else subentry_id})
        try:
            result = await async_run_cloud_command(self.hass, self.address, camera.host, command, body)
        except BridgeError as exc:
            raise HomeAssistantError(
                translation_domain=DOMAIN, translation_key="command_failed",
                translation_placeholders={"error": str(exc)},
            ) from exc
        await self.async_refresh()
        return result

    def stream_url(self, name: str) -> str:
        """Where Home Assistant reads a stream of this bridge."""
        return stream_url(self.address, name)


@callback
def async_remove_entity(hass: HomeAssistant, platform: str, unique_id: str) -> None:
    """Forget an entity the integration no longer provides: the registry would
    keep it, shown as no longer provided."""
    registry = er.async_get(hass)
    if entity_id := registry.async_get_entity_id(platform, DOMAIN, unique_id):
        registry.async_remove(entity_id)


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

    @property
    def cloud(self) -> CameraCloud | None:
        data = self.data
        return data.session.cloud if data and data.session else None


class NetvueCloudEntity(NetvueEntity):
    """A camera setting of the Netvue app, known by the bridge's key, changed
    through the bridge's Netvue account."""

    _attr_entity_category = EntityCategory.CONFIG

    def __init__(self, coordinator: NetvueCoordinator, subentry_id: str, key: str) -> None:
        super().__init__(coordinator, subentry_id, key)
        self.key = self._attr_translation_key = key
        # Switched in daily use, not set up once.
        if key in ("floodlight", "siren", "sleep"):
            self._attr_entity_category = None

    @property
    def setting(self) -> Mapping:
        """As last read, whether it can be changed or not: its value, bounds, options."""
        cloud = self.cloud
        return (cloud.settings.get(self.key) if cloud else None) or {}

    @property
    def available(self) -> bool:
        return super().available and self.coordinator.cloud_setting(self.subentry_id, self.key) is not None

    async def async_write(self, value) -> None:
        await self.coordinator.async_set_cloud_setting(self.subentry_id, self.key, value)
