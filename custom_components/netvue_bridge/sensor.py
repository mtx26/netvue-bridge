"""Camera state, outage cause and stream measures reported by the local Go bridge."""

from homeassistant.components.sensor import SensorDeviceClass, SensorEntity, SensorStateClass
from homeassistant.const import EntityCategory, Platform, SIGNAL_STRENGTH_DECIBELS_MILLIWATT, UnitOfDataRate
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .bridge_api import CameraHealth, CloudAccount
from .const import CAUSES, STATES
from .coordinator import NetvueConfigEntry, NetvueCoordinator
from .entity import NetvueEntity, async_remove_entity

PARALLEL_UPDATES = 0


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        # The Session sensor, dropped in 1.14.0 for the camera's one state.
        async_remove_entity(hass, Platform.SENSOR, f"{subentry_id}_session")
        offered = subentry_id in coordinator.cloud_offered
        coordinator.async_remove_cloud_leftovers(Platform.SENSOR, subentry_id, (
            "diagnostic", "cause", "frame_rate", "bitrate", "resolution",
            *(("wifi_signal", "cloud_settings") if offered else ())))
        async_add_entities([
            NetvueDiagnosticSensor(coordinator, subentry_id, "diagnostic"),
            NetvueCauseSensor(coordinator, subentry_id, "cause"),
            NetvueFrameRateSensor(coordinator, subentry_id, "frame_rate"),
            NetvueBitrateSensor(coordinator, subentry_id, "bitrate"),
            NetvueResolutionSensor(coordinator, subentry_id, "resolution"),
        ], config_subentry_id=subentry_id)
        if offered:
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


class _StateSensor(NetvueEntity, SensorEntity):
    _attr_device_class = SensorDeviceClass.ENUM

    @property
    def available(self) -> bool:
        # Without the bridge, or the bridge without the camera, no state to give.
        return super().available and self.data is not None and self.data.state is not None


class NetvueDiagnosticSensor(_StateSensor):
    """The camera's state (CameraData.state); its unique id keeps the name of
    the diagnostic sensor it was."""

    _attr_translation_key = "diagnostic"
    _attr_options = list(STATES)

    @property
    def native_value(self) -> str | None:
        return self.data.state if self.data is not None else None

    @property
    def extra_state_attributes(self) -> dict[str, object]:
        data = self.data
        if data is None or data.session is None:
            return {}
        session = data.session
        attributes: dict[str, object] = {}
        if session.error:
            attributes["details"] = session.error
        if (health := session.health) is not None:
            # Not the last frame time or the downtime: changing at every poll,
            # they would write the state every 30 s.
            attributes.update({
                "reconnection_count": health.reconnection_count,
                "last_error": health.last_error,
            })
        if session.connection_port is not None:
            attributes["connection_port"] = session.connection_port
        if (metadata := session.metadata) is not None:
            if metadata.wifi_ssid is not None:
                attributes["wifi_ssid"] = metadata.wifi_ssid
            if metadata.capabilities:
                attributes["capabilities"] = metadata.capabilities
        return attributes


NO_CAUSE = "none"


class NetvueCauseSensor(_StateSensor):
    """The camera's outage: why it has no video (CameraData.cause), none without one."""

    _attr_translation_key = "cause"
    _attr_options = [NO_CAUSE, *CAUSES]

    @property
    def native_value(self) -> str | None:
        return (self.data.cause or NO_CAUSE) if self.data is not None else None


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
    _attr_entity_registry_enabled_default = False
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
        # While the bridge does not answer, nobody knows what Netvue says of the account.
        return super().available and self.coordinator.bridge_connected and self.netvue_account is not None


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
