"""Session status reported by the local Go bridge."""

from homeassistant.components.sensor import SensorDeviceClass, SensorEntity, SensorStateClass
from homeassistant.config_entries import ConfigEntry
from homeassistant.const import EntityCategory, SIGNAL_STRENGTH_DECIBELS_MILLIWATT, UnitOfDataRate
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .bridge_api import CameraHealth, CloudAccount
from .coordinator import CameraData, NetvueCoordinator, NetvueEntity

PARALLEL_UPDATES = 0
# Bridge diagnostic of an A=11 answer to the LIVE request, often the camera's
# session limit (SESSIONS_LIMIT_EXCESS); the bridge retries it.
_CAMERA_REFUSED = "camera reported an error"


_DIAGNOSTIC_OPTIONS = [
    "healthy",
    "degraded",
    "reconnecting",
    "connection_unavailable",
    "camera_refused",
    "recovered",
    "stream_unavailable",
    "bridge_unavailable",
    "authentication_failed",
    "connection_failed",
    "publication_failed",
    "protocol_error",
    "video_interrupted",
    "session_stopping",
    "session_stopped",
    "asleep",
    "session_failed",
    "session_unknown",
]


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        async_add_entities([
            NetvueSessionSensor(coordinator, subentry_id, "session"),
            NetvueDiagnosticSensor(coordinator, subentry_id, "diagnostic"),
            NetvueFrameRateSensor(coordinator, subentry_id, "frame_rate"),
            NetvueBitrateSensor(coordinator, subentry_id, "bitrate"),
            NetvueResolutionSensor(coordinator, subentry_id, "resolution"),
        ], config_subentry_id=subentry_id)
        if subentry_id in coordinator.cloud_offered:
            async_add_entities([NetvueWifiSignalSensor(coordinator, subentry_id, "wifi_signal"),
                                NetvueCloudSettingsSensor(coordinator, subentry_id, "cloud_settings")],
                               config_subentry_id=subentry_id)
    # An account added on the bridge gets its sensors at the next read, without a
    # reload; the coordinator removes the device of one gone, and its sensors with it.
    added: set[str] = set()

    @callback
    def add_accounts() -> None:
        added.intersection_update(account.email.lower() for account in coordinator.accounts)
        new = [account for account in coordinator.accounts if account.email.lower() not in added]
        added.update(account.email.lower() for account in new)
        async_add_entities([sensor for account in new for sensor in (
            NetvueAccountConnectionSensor(coordinator, account.email),
            NetvueAccountCamerasSensor(coordinator, account.email))])

    add_accounts()
    entry.async_on_unload(coordinator.async_add_listener(add_accounts))


class NetvueSessionSensor(NetvueEntity, SensorEntity):
    # Disabled by default (#30): the Diagnostic sensor shows these states too.
    _attr_translation_key = "session"
    _attr_device_class = SensorDeviceClass.ENUM
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_entity_registry_enabled_default = False
    _attr_options = ["supervising", "stopping", "stopped", "failed", "asleep"]

    @property
    def available(self) -> bool:
        return super().available and self.data is not None and self.data.session is not None

    @property
    def native_value(self) -> str | None:
        data = self.data
        return data.session.state if data and data.session else None

    @property
    def extra_state_attributes(self) -> dict[str, str]:
        data = self.data
        if data and data.session and data.session.error:
            return {"error": data.session.error}
        return {}


class NetvueDiagnosticSensor(NetvueEntity, SensorEntity):
    """Translate bridge/session status into a concise, actionable diagnosis."""

    _attr_translation_key = "diagnostic"
    _attr_device_class = SensorDeviceClass.ENUM
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_options = _DIAGNOSTIC_OPTIONS

    @property
    def available(self) -> bool:
        return super().available and self.data is not None

    @property
    def native_value(self) -> str | None:
        data = self.data
        return _diagnostic_state(data) if data is not None else None

    @property
    def extra_state_attributes(self) -> dict[str, object]:
        data = self.data
        if data is None:
            return {}
        attributes: dict[str, object] = {}
        if data.session:
            if (health := data.session.health) is not None:
                # Not the last frame time or the downtime: changing at every poll,
                # they would write the state every 30 s.
                attributes.update({
                    "connection_state": health.state,
                    "reconnection_count": health.reconnection_count,
                    "last_error": health.last_error,
                })
            if data.session.connection_port is not None:
                attributes["connection_port"] = data.session.connection_port
            if (metadata := data.session.metadata) is not None:
                if metadata.wifi_ssid is not None:
                    attributes["wifi_ssid"] = metadata.wifi_ssid
                if metadata.capabilities:
                    attributes["capabilities"] = metadata.capabilities
        if data.manager_error:
            attributes["details"] = data.manager_error
        elif data.session and data.session.error:
            attributes["details"] = data.session.error
        return attributes


class _VideoSensor(NetvueEntity, SensorEntity):
    """Main stream measurement from the bridge health; unavailable without it."""

    @property
    def _health(self) -> CameraHealth | None:
        data = self.data
        return data.session.health if data and data.session else None

    @property
    def available(self) -> bool:
        return super().available and self._health is not None


class NetvueFrameRateSensor(_VideoSensor):
    _attr_translation_key = "frame_rate"
    _attr_native_unit_of_measurement = "fps"
    _attr_state_class = SensorStateClass.MEASUREMENT
    _attr_suggested_display_precision = 1

    @property
    def native_value(self) -> float | None:
        return self._health.frame_rate if self._health else None


class NetvueBitrateSensor(_VideoSensor):
    # Secondary diagnostics, disabled by default (#30); the frame rate stays on.
    _attr_translation_key = "bitrate"
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_entity_registry_enabled_default = False
    _attr_device_class = SensorDeviceClass.DATA_RATE
    _attr_native_unit_of_measurement = UnitOfDataRate.KILOBITS_PER_SECOND
    _attr_state_class = SensorStateClass.MEASUREMENT
    _attr_suggested_display_precision = 0

    @property
    def available(self) -> bool:
        return super().available and self._health.bitrate_kbps is not None

    @property
    def native_value(self) -> float | None:
        return self._health.bitrate_kbps if self._health else None


class NetvueResolutionSensor(_VideoSensor):
    _attr_translation_key = "resolution"
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_entity_registry_enabled_default = False

    @property
    def available(self) -> bool:
        return super().available and self._health.width > 0

    @property
    def native_value(self) -> str | None:
        health = self._health
        return f"{health.width}×{health.height}" if health else None


class NetvueWifiSignalSensor(NetvueEntity, SensorEntity):
    """The camera's Wi-Fi signal, as the Netvue cloud last read it."""

    _attr_translation_key = "wifi_signal"
    _attr_device_class = SensorDeviceClass.SIGNAL_STRENGTH
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_native_unit_of_measurement = SIGNAL_STRENGTH_DECIBELS_MILLIWATT
    _attr_state_class = SensorStateClass.MEASUREMENT

    @property
    def available(self) -> bool:
        return super().available and self.cloud is not None and self.cloud.wifi_signal_dbm is not None

    @property
    def native_value(self) -> int | None:
        return self.cloud.wifi_signal_dbm if self.cloud else None


class NetvueCloudSettingsSensor(NetvueEntity, SensorEntity):
    """The bridge's Netvue account's access to the camera (an owner changes more
    settings) and the settings changed by an action, as attributes: detection
    zones and schedules."""

    _attr_translation_key = "cloud_settings"
    _attr_device_class = SensorDeviceClass.ENUM
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_options = ["owner", "shared"]

    @property
    def available(self) -> bool:
        return super().available and self.cloud is not None

    @property
    def native_value(self) -> str | None:
        return self.cloud.access if self.cloud else None

    @property
    def extra_state_attributes(self) -> dict[str, object]:
        cloud = self.cloud
        return {key: setting.get("value") for key, setting in cloud.settings.items()
                if setting.get("kind") == "value"} if cloud else {}



class NetvueAccountSensor(CoordinatorEntity[NetvueCoordinator], SensorEntity):
    """A sensor of one of the bridge's Netvue accounts, on the account's device."""

    _attr_has_entity_name = True

    def __init__(self, coordinator: NetvueCoordinator, email: str, key: str) -> None:
        super().__init__(coordinator)
        self.email = email
        identifier = coordinator.account_identifier(email)
        self._attr_unique_id = f"{identifier[1]}_{key}"
        self._attr_device_info = DeviceInfo(identifiers={identifier})

    @property
    def netvue_account(self) -> CloudAccount | None:
        return self.coordinator.account(self.email)

    @property
    def available(self) -> bool:
        return super().available and self.netvue_account is not None


class NetvueAccountConnectionSensor(NetvueAccountSensor):
    """Whether Netvue accepts the account, with the bridge's error when not."""

    _attr_translation_key = "account_connection"
    _attr_device_class = SensorDeviceClass.ENUM
    _attr_entity_category = EntityCategory.DIAGNOSTIC
    _attr_options = ["connected", "authentication_failed", "unreachable"]

    def __init__(self, coordinator: NetvueCoordinator, email: str) -> None:
        super().__init__(coordinator, email, "connection")

    @property
    def native_value(self) -> str | None:
        account = self.netvue_account
        return account.state if account and account.state in self._attr_options else None

    @property
    def extra_state_attributes(self) -> dict[str, str]:
        account = self.netvue_account
        return {"error": account.error} if account and account.error else {}


class NetvueAccountCamerasSensor(NetvueAccountSensor):
    """The cameras that go through the account, those it owns and those shared with it."""

    _attr_translation_key = "account_cameras"

    def __init__(self, coordinator: NetvueCoordinator, email: str) -> None:
        super().__init__(coordinator, email, "cameras")

    @property
    def native_value(self) -> str | None:
        cameras = self.coordinator.account_cameras(self.email)
        titles = ", ".join(sorted(cameras["owner"] + cameras["shared"]))
        # A state holds 255 characters at most.
        return (titles if len(titles) <= 255 else titles[:254] + "…") or None

    @property
    def extra_state_attributes(self) -> dict[str, list[str]]:
        cameras = self.coordinator.account_cameras(self.email)
        return {"owned": sorted(cameras["owner"]), "shared": sorted(cameras["shared"])}

def _diagnostic_state(data: CameraData) -> str:
    if data.manager_error:
        return "bridge_unavailable"
    session = data.session
    if session is None:
        return "session_unknown"
    if session.state == "stopping":
        return "session_stopping"
    if session.state == "stopped":
        return "session_stopped"
    if session.state == "asleep":
        return "asleep"
    if session.state == "failed":
        error = (session.error or "").casefold()
        if "authentication rejected" in error:
            return "authentication_failed"
        if "connection error" in error:
            return "connection_failed"
        if "publication failed" in error or "video publication" in error:
            return "publication_failed"
        if ("invalid" in error and ("protocol" in error or "h.264" in error
                                   or "netvue" in error)
                or "unsupported netvue" in error):
            return "protocol_error"
        if "not ready" in error or "interrupted" in error:
            return "video_interrupted"
        if _CAMERA_REFUSED in error:
            return "camera_refused"
        return "session_failed"
    if session.health is not None:
        state = session.health.state
        # The last error is kept after a recovery.
        if (state in ("reconnecting", "unavailable")
                and _CAMERA_REFUSED in (session.health.last_error or "").casefold()):
            return "camera_refused"
        if state in ("degraded", "reconnecting", "recovered"):
            return state
        if state == "unavailable":
            return "connection_unavailable"
    if not data.rtsp_available:
        return "stream_unavailable"
    return "healthy"

