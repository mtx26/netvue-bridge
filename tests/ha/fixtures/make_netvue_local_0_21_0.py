"""Registries of a Netvue Local 0.21.0 install (netvue_local_0_21_0.json), made
by the real 0.21.0 code against the test harness's fake bridge, without network.
That code sends TURN to the bridge: use the harness of v0.23.0, which answers it
(git archive v0.23.0 tests/ha/harness.py).

Usage, from the repository root, in the Home Assistant test image:
    mkdir -p /tmp/old && git archive v0.21.0 custom_components/netvue_local | tar -x -C /tmp/old
    PYTHONPATH=/tmp/old:.:tests/ha python tests/ha/fixtures/make_netvue_local_0_21_0.py \\
        tests/ha/fixtures/netvue_local_0_21_0.json
"""

import asyncio
import json
import os
import sys
import tempfile
from unittest.mock import AsyncMock, patch

from homeassistant import bootstrap, config_entries, core, loader
from homeassistant.auth import auth_manager_from_config
from homeassistant.helpers import device_registry as dr, entity_registry as er

import harness
from custom_components.netvue_local import bridge_api as old_api

OLD = "netvue_local"


async def main(out: str) -> None:
    bridge = harness.FakeBridge()
    await bridge.start()
    bridge.turn_response = {"ice_servers": [{"urls": ["turns:turn.example.invalid:443"],
                                             "username": "u", "credential": "c"}],
                            "expires_in": 1800}
    tmp = tempfile.mkdtemp(prefix="fixture021-")
    patches = [
        patch.object(old_api, "API_URL", bridge.url + "/api/v1"),
        patch(f"custom_components.{OLD}.coordinator.async_probe_stream",
              AsyncMock(return_value=True)),
        patch("homeassistant.components.http.HomeAssistantHTTP.async_bind", new_callable=AsyncMock),
        patch("homeassistant.components.http.HomeAssistantHTTP.start", new_callable=AsyncMock),
        patch("homeassistant.components.http.async_get_source_ip",
              new=AsyncMock(return_value="127.0.0.1")),
        patch("homeassistant.helpers.aiohttp_client._async_make_resolver",
              side_effect=lambda _hass: harness._Resolver()),
    ]
    for item in patches:
        item.start()
    hass = core.HomeAssistant(tmp)
    loader.async_setup(hass)
    hass.config.skip_pip = True
    hass.config.components.add("homeassistant")
    hass.config_entries = config_entries.ConfigEntries(hass, {"homeassistant": {}})
    await bootstrap.async_load_base_functionality(hass)
    hass.auth = await auth_manager_from_config(hass, [], [])
    hass.set_state(core.CoreState.running)

    # The user's steps: bridge entry with TURN, two cameras (one in SD), alerts.
    flow = hass.config_entries.flow
    result = await flow.async_init(OLD, context={"source": "user"})
    result = await flow.async_configure(result["flow_id"], {
        "turn_key_id": "synthetic-key", "turn_api_token": "synthetic-secret"})
    assert result["type"] == "create_entry", result
    entry = result["result"]
    await hass.async_block_till_done()
    for name, host, quality in (("Garage", "192.168.10.2", "hd"), ("Jardin", "192.168.10.3", "sd")):
        manager = hass.config_entries.subentries
        result = await manager.async_init((entry.entry_id, "camera"), context={"source": "user"})
        result = await manager.async_configure(
            result["flow_id"], {"name": name, "host": host, "quality": quality})
        assert result["type"] == "create_entry", result
        await hass.async_block_till_done()
    garage, jardin = (next(s for s in entry.subentries.values() if s.title == title)
                      for title in ("Garage", "Jardin"))
    hass.config_entries.async_update_entry(entry, options={
        "alert_phones": ["mobile_app_phone"], "alert_cameras": [garage.subentry_id],
        "alert_objects": ["person"], "alert_start": "22:00:00", "alert_end": "06:00:00",
        "alert_away": True, "alert_delay": 5, "alert_ai_wait": 10})
    await hass.async_block_till_done()
    # User customisations the migration must keep: a device and an entity
    # renamed, an entity disabled.
    devices, entities = dr.async_get(hass), er.async_get(hass)
    device = devices.async_get_device_by_identifier((OLD, jardin.subentry_id), entry.entry_id)
    devices.async_update_device(device.id, name_by_user="Jardin du fond")
    items = er.async_entries_for_config_entry(entities, entry.entry_id)
    frame_rate = next(i for i in items if i.unique_id == f"{garage.subentry_id}_frame_rate")
    entities.async_update_entity(frame_rate.entity_id, name="Garage images/s")
    restart = next(i for i in items if i.unique_id == f"{jardin.subentry_id}_restart")
    entities.async_update_entity(restart.entity_id, disabled_by=er.RegistryEntryDisabler.USER)
    await hass.async_block_till_done()
    await hass.async_stop(force=True)
    for item in patches:
        item.stop()
    await bridge.stop()

    stored = {}
    for key in ("core.config_entries", "core.device_registry", "core.entity_registry"):
        with open(os.path.join(tmp, ".storage", key)) as file:
            stored[key] = json.load(file)
    with open(out, "w") as file:
        json.dump(stored, file, indent=1, sort_keys=True)


if __name__ == "__main__":
    asyncio.run(main(sys.argv[1]))
