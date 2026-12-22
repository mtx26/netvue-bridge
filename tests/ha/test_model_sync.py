"""The data model (docs/model/data.md) lists every key the integration and the
Home Assistant OS app store; this test fails when the code adds or drops one."""

import re
import unittest
from pathlib import Path

import yaml

from custom_components.netvue_bridge import const

ROOT = Path(__file__).resolve().parents[2]
# Fields that Home Assistant keeps itself for every entry and subentry.
HA_FIELDS = {"entry_id", "subentry_id", "unique_id", "title"}


def model_classes() -> dict[str, set[str]]:
    text = (ROOT / "docs/model/data.md").read_text()
    diagram = re.search(r"```mermaid\n[^\n]*\n(?:\s+direction \w+\n)?\s+%% sync: data\n(.*?)```", text, re.S)
    assert diagram, "no %% sync: data block in docs/model/data.md"
    return {name: set(re.findall(r"^\s*(\w+)", body, re.M))
            for name, body in re.findall(r"class (\w+) \{\n(.*?)\n\s*\}", diagram[1], re.S)}


class ModelSyncTest(unittest.TestCase):
    def test_config_entry_keys(self):
        classes = model_classes()
        model = (classes["BridgeEntry"] | classes["CameraSubentry"]) - HA_FIELDS
        # Each key the integration stores is a CONF_… constant of const.py.
        code = {value for name, value in vars(const).items() if name.startswith("CONF_") and isinstance(value, str)}
        self.assertEqual(model, code, "config entry keys in docs/model/data.md and const.py differ")

    def test_app_options(self):
        config = yaml.safe_load((ROOT / "deployment/home-assistant-app/netvue_bridge/config.yaml").read_text())
        self.assertEqual(model_classes()["AppOptions"], set(config["schema"]),
                         "AppOptions in docs/model/data.md and the app's schema differ")
