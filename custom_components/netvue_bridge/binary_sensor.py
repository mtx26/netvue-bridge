"""Problems of a camera: its stream, or the stream Frigate detects on, is
unavailable; and whether the bridge answers."""

from homeassistant.components.binary_sensor import BinarySensorDeviceClass, BinarySensorEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.const import EntityCategory
from homeassistant.core import HomeAssistant
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .const import QUALITY_SD
from .coordinator import NetvueCoordinator, NetvueEntity

PARALLEL_UPDATES = 0


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    async_add_entities([NetvueBridgeConnectivitySensor(coordinator)])
    for subentry_id in coordinator.cameras:
        async_add_entities([
            NetvueCameraUnavailableSensor(coordinator, subentry_id, "unavailable"),
            NetvueDetectionUnavailableSensor(coordinator, subentry_id, "detection"),
        ], config_subentry_id=subentry_id)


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


class NetvueCameraUnavailableSensor(NetvueEntity, BinarySensorEntity):
    """A problem entity suitable for Home Assistant alert automations: the
    camera is unavailable (CameraData.unavailable)."""

    _attr_translation_key = "camera_unavailable"
    _attr_device_class = BinarySensorDeviceClass.PROBLEM

    @property
    def is_on(self) -> bool | None:
        return self.data.unavailable if self.data is not None else None


class NetvueDetectionUnavailableSensor(NetvueEntity, BinarySensorEntity):
    """The stream Frigate detects on is down: the SD sub-stream, which the main
    stream may outlive, unless Frigate's configuration says the main stream."""

    _attr_translation_key = "detection_unavailable"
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
        if (self.subentry_id in self.coordinator.frigate_detects_main
                # One SD session serves the main stream and the sub-stream.
                or (session is not None and session.quality == QUALITY_SD)):
            return data.unavailable
        if session is None or session.sub_stream is None:
            return None
        # While the camera reconnects, its sub-stream does too.
        return data.state != "reconnecting" and session.sub_stream == "unavailable"
