---
name: ha-integration-knowledge
description: Home Assistant's own guidance for building, testing and reviewing an integration, adapted to custom_components/netvue_bridge. Use before changing or reviewing the Home Assistant integration (config flows and subentries, entities, devices, repairs, diagnostics, actions, translations).
---

<!--
Adapted from Home Assistant's skill of the same name:
https://github.com/home-assistant/core/tree/013830023ad1274351c3455e5f29d561c27d3802/.claude/skills/ha-integration-knowledge
Licensed under the Apache License 2.0 (LICENSE.md in this folder).
Changes: paths for this custom integration, the quality scale without a
declared tier, the thin-client rule for the bridge, this repository's test
harness, and the lines that apply only to Home Assistant core removed.
-->

## File Locations
- **Integration code**: `custom_components/netvue_bridge/`
- **Integration tests**: `tests/ha/` (a real Home Assistant core with a fake bridge, `tests/ha/harness.py`); how to run them: the "Home Assistant tests" section of `docs/testing.md`, or `/verify`

## General guidelines

- When looking for examples, prefer Home Assistant core integrations with the platinum or gold quality scale level first.
- Polling intervals are NOT user-configurable. Never add scan_interval, update_interval, or polling frequency options to config flows or config entries.
- Do NOT allow users to set config entry names in config flows. Names are automatically generated or can be customized later in UI.
- For entity actions and entity services, avoid requesting redundant defensive checks for fields already enforced by Home Assistant validation schemas and entity filters; only request extra guards when values bypass validation or are transformed unsafely.
- When validation guarantees a key is present, prefer direct dictionary indexing (`data["key"]`) over `.get("key")` so invalid assumptions fail fast.
- The integration is a thin client of the bridge. The Netvue protocol, camera sessions and the Netvue cloud belong in the bridge (Go), reached through its API (`bridge_api.py`); in core, this is the rule that such logic lives in a separate library.
- The integration does not implement fixes or workarounds for limitations of the bridge. Instead, the bridge is fixed.
- Do not add entities for data that Home Assistant intentionally only exposes through an action, for example weather forecasts (`weather.get_forecasts`).
- In config flows, map known failures to the matching standard error (for example `invalid_auth`, `cannot_connect`) without logging them. If unexpected exceptions are caught, log them with `_LOGGER.exception()` and map them to `unknown`. Do not mix translated and untranslated text in an error shown to the user.
- Options flows read their config entry from the inherited `config_entry` property. `async_get_options_flow(config_entry)` receives the entry, but returns the handler without passing it on, as in the [options flow docs](https://developers.home-assistant.io/docs/config_entries_options_flow_handler/). Do not suggest assigning `self.config_entry` (the setter was removed in 2025.12) or using `OptionsFlowWithConfigEntry`. To type `runtime_data`, declare `config_entry: <Domain>ConfigEntry` on the options flow class.

The following platforms have extra guidelines:
- **Diagnostics**: [`platform-diagnostics.md`](platform-diagnostics.md) for diagnostic data collection
- **Repairs**: [`platform-repairs.md`](platform-repairs.md) for user-actionable repair issues

## Entity platforms

- Ensure `async_added_to_hass()` and `async_will_remove_from_hass()` have symmetrical behavior. For example, if a subscription is created in `async_added_to_hass()`, it should be unsubscribed in `async_will_remove_from_hass()`. Also, if something is torn down in `async_will_remove_from_hass()`, it should be set up in `async_added_to_hass()`.
- Use `_attr_*` attributes instead of properties for values that never change. Define them as class attributes only when the value is shared by all instances.
- When overriding `available`, combine it with the parent's value (`return super().available and ...`).
- Entity base class (e.g. `SensorEntity`, `TrackerEntity`) provide a stable API for child classes to inherit from. Do not suggest redeclaring or duplicating attributes, properties, or methods the base class already provides, and do not add guards against the parent's behavior changing — rely on the base class instead.

## Actions

- Action names and action fields are defined in `<Prefix>Service` and `<Prefix>ServiceArgument` `StrEnum`s, using the integration's usual class prefix (for example `TadoService`, `AITaskServiceArgument`). Integrations define them in `services.py`, or in `const.py` when other modules need them; entity platforms define them in `const.py` and export them.
- The members cover the registered actions and their fields as listed in `services.yaml`. Do not add members for actions that are not registered, such as stale `services.yaml` entries or description templates for legacy per-platform actions.
- Use the members for action registration, schema keys and `call.data` lookups instead of raw strings or other string constants (whatever their prefix, for example `SERVICE_*`, `ATTR_*` or `CONF_*`). Shared selector fields such as `config_entry_id`, `device_id` and `entity_id` keep using the `homeassistant.const` constants.
- Only request these enums, as a blocking change, when a change adds an integration's first actions (a new `services.yaml`). Do not flag or suggest them for an integration that already has actions.

## Integration Quality Scale

- When implementing or reviewing the integration, always consider the quality scale rules, since they promote best practices: https://developers.home-assistant.io/docs/core/integration-quality-scale/rules (one rule's text: `https://raw.githubusercontent.com/home-assistant/developers.home-assistant/refs/heads/master/docs/core/integration-quality-scale/rules/{rule_name}.md`).
- This custom integration declares no tier (no `quality_scale` in `manifest.json`, no `quality_scale.yaml`), and hassfest does not run on it. Use the rules as a checklist: for each change, check the rules that cover the area it touches (for example `unique-config-entry` for the config flow, `devices` and `stale-devices` for the device registry, `reauthentication-flow` and `repair-issues` for errors the user can fix), and say in the pull request which rules it follows or leaves for later.

## Testing Requirements

- Test through Home Assistant: the harness runs a real core with real flows and registries against a fake bridge. Do not interact with or mock the integration's internal details.
- Define shared fakes in `tests/ha/harness.py` so every test can reuse them.
- Load substantial or reused mock API data from JSON fixture files (`tests/ha/fixtures/`) instead of building it inline with `json.dumps()`.
- When a `Platform` member or an `ATTR_*` constant exists for a value, use it instead of a string literal.
- Patch objects where they are used, not where they are defined.
