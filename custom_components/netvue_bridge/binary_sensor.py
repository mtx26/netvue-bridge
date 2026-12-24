"""Problems of a camera, one per stream it has: the main stream, HD or SD, and
the SD sub-stream of an HD camera; and whether the bridge answers."""

from homeassistant.components.binary_sensor import BinarySensorDeviceClass, BinarySensorEntity
from homeassistant.const import EntityCategory, Platform
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .const import QUALITY_HD
from .coordinator import NetvueConfigEntry, NetvueCoordinator
from .entity import NetvueEntity, async_remove_entity

PARALLEL_UPDATES = 0

# Kept from the sensor's former name: its unique id, and so its entity id, stay.
SUB_STREAM_KEY = "detection"


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    async_add_entities([NetvueBridgeConnectivitySensor(coordinator)])
    for subentry_id, camera in coordinator.cameras.items():
        async_add_entities([NetvueStreamUnavailableSensor(coordinator, subentry_id, "unavailable")],
                           config_subentry_id=subentry_id)
        if camera.quality != QUALITY_HD:
            # One SD session serves both streams: the sensor above says it all.
            async_remove_entity(hass, Platform.BINARY_SENSOR, f"{subentry_id}_{SUB_STREAM_KEY}")
    # A sub-stream gets its sensor when the bridge first reports it: the bridge
    # may run without it, and a camera of the Netvue relay has none.
    added: set[str] = set()

    @callback
    def add_sub_streams() -> None:
        for subentry_id, data in (coordinator.data or {}).items():
            camera = coordinator.cameras.get(subentry_id)
            if subentry_id in added or camera is None or camera.quality != QUALITY_HD or data.session is None:
                continue
            if data.session.sub_stream is not None:
                added.add(subentry_id)
                async_add_entities([NetvueSubStreamUnavailableSensor(coordinator, subentry_id, SUB_STREAM_KEY)],
                                   config_subentry_id=subentry_id)
            elif data.session.state in ("live", "degraded"):
                # A running session without a sub-stream never gets one: the
                # sensor an earlier version created for it goes. Not judged on
                # a camera never started, which keeps its entity id.
                async_remove_entity(hass, Platform.BINARY_SENSOR, f"{subentry_id}_{SUB_STREAM_KEY}")

    add_sub_streams()
    entry.async_on_unload(coordinator.async_add_listener(add_sub_streams))


class NetvueBridgeConnectivitySensor(CoordinatorEntity[NetvueCoordinator], BinarySensorEntity):
    """On while the last read of the bridge API succeeded; named after its device class."""

    _attr_has_entity_name = True
    _attr_device_class = BinarySensorDeviceClass.CONNECTIVITY
    _attr_entity_category = EntityCategory.DIAGNOSTIC

    def __init__(self, coordinator: NetvueCoordinator) -> None:
        super().__init__(coordinator)
        self._attr_unique_id = f"{coordinator.config_entry.entry_id}_bridge_connectivity"
        self._attr_device_info = DeviceInfo(identifiers={coordinator.bridge_identifier})

    @property
    def is_on(self) -> bool:
        return self.coordinator.bridge_connected


class NetvueStreamUnavailableSensor(NetvueEntity, BinarySensorEntity):
    """A problem entity suitable for Home Assistant alert automations: the
    camera's main stream, named after its quality, is unavailable
    (CameraData.unavailable)."""

    _attr_device_class = BinarySensorDeviceClass.PROBLEM

    def __init__(self, coordinator: NetvueCoordinator, subentry_id: str, key: str) -> None:
        super().__init__(coordinator, subentry_id, key)
        self._attr_translation_key = f"{self.camera.quality}_unavailable"

    @property
    def is_on(self) -> bool | None:
        return self.data.unavailable if self.data is not None else None


class NetvueSubStreamUnavailableSensor(NetvueEntity, BinarySensorEntity):
    """The SD sub-stream of an HD camera, which Frigate detects on, is down; the
    main stream may outlive it."""

    _attr_translation_key = "sd_unavailable"
    _attr_device_class = BinarySensorDeviceClass.PROBLEM

    @property
    def is_on(self) -> bool | None:
        data = self.data
        if data is None:
            return None
        if data.resting:
            return False
        # No session while the bridge itself is unreachable.
        session = data.session
        if session is None or session.sub_stream is None:
            return None
        # While the camera reconnects, its sub-stream does too.
        return data.state != "reconnecting" and session.sub_stream == "unavailable"
