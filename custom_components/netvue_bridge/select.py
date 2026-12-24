"""Camera settings of the Netvue app chosen from a list, through the bridge's
Netvue account; their options are translated."""

from homeassistant.components.select import SelectEntity
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback

from .coordinator import NetvueConfigEntry
from .entity import NetvueCloudEntity

# The bridge writes one camera setting at a time.
PARALLEL_UPDATES = 1


async def async_setup_entry(
    hass: HomeAssistant, entry: NetvueConfigEntry, async_add_entities: AddConfigEntryEntitiesCallback
) -> None:
    coordinator = entry.runtime_data
    for subentry_id in coordinator.cameras:
        keys = coordinator.cloud_keys(subentry_id, "select")
        coordinator.async_remove_cloud_leftovers(Platform.SELECT, subentry_id, keys)
        async_add_entities([NetvueSettingSelect(coordinator, subentry_id, key) for key in keys],
                           config_subentry_id=subentry_id)


class NetvueSettingSelect(NetvueCloudEntity, SelectEntity):
    @property
    def options(self) -> list[str]:
        options = self.setting.get("options")
        return [option for option in options if isinstance(option, str)] \
            if isinstance(options, list) else []

    @property
    def current_option(self) -> str | None:
        value = self.setting.get("value")
        return value if value in self.options else None

    async def async_select_option(self, option: str) -> None:
        await self.async_write(option)
