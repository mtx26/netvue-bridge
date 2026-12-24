"""Numeric camera settings of the Netvue app, through the bridge's Netvue account."""

from homeassistant.components.number import NumberDeviceClass, NumberEntity
from homeassistant.const import Platform, UnitOfTime
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .coordinator import NetvueConfigEntry, NetvueCoordinator
from .entity import NetvueCloudEntity

# The bridge writes one camera setting at a time.
PARALLEL_UPDATES = 1


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        keys = coordinator.cloud_keys(subentry_id, "number")
        coordinator.async_remove_cloud_leftovers(Platform.NUMBER, subentry_id, keys)
        async_add_entities([NetvueSettingNumber(coordinator, subentry_id, key) for key in keys],
                           config_subentry_id=subentry_id)


class NetvueSettingNumber(NetvueCloudEntity, NumberEntity):
    """Whole numbers within the bounds the bridge gives."""

    _attr_native_step = 1

    def __init__(self, coordinator: NetvueCoordinator, subentry_id: str, key: str) -> None:
        super().__init__(coordinator, subentry_id, key)
        # The others are levels from 0 to 100, as in the Netvue app.
        if key == "chime_duration":
            self._attr_device_class = NumberDeviceClass.DURATION
            self._attr_native_unit_of_measurement = UnitOfTime.SECONDS

    def _whole(self, field: str, default: int | None) -> int | None:
        value = self.setting.get(field)
        return value if type(value) is int else default

    @property
    def native_min_value(self) -> float:
        return self._whole("min", 0)

    @property
    def native_max_value(self) -> float:
        return self._whole("max", 100)

    @property
    def native_value(self) -> int | None:
        return self._whole("value", None)

    async def async_set_native_value(self, value: float) -> None:
        await self.async_write(round(value))
