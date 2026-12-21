"""Check the settings of the Portainer stack and of the Compose example."""

import unittest
from pathlib import Path

import yaml


ROOT = Path(__file__).resolve().parents[1]


def load_stack() -> dict:
    return yaml.safe_load((ROOT / "deployment/go-stack.yaml").read_text())


class PortainerConfigTest(unittest.TestCase):
    def test_stack_runs_the_bridge_only(self):
        self.assertEqual(set(load_stack()["services"]), {"netvue-bridge"})

    def test_bridge_keeps_container_security_settings(self):
        bridge = load_stack()["services"]["netvue-bridge"]
        self.assertEqual(bridge["user"], "10001:10001")
        self.assertTrue(bridge["read_only"])
        self.assertEqual(bridge["cap_drop"], ["ALL"])
        self.assertNotIn("ports", bridge)
        # Only the saved camera list (hosts and stream names, no secret).
        self.assertEqual(bridge["volumes"], ["netvue-bridge-data:/data"])
        self.assertEqual(bridge["environment"]["NETVUE_CAMERAS_FILE"], "/data/cameras.json")
        self.assertEqual(bridge["deploy"]["restart_policy"]["condition"], "any")
        self.assertNotIn("max_attempts", bridge["deploy"]["restart_policy"])
        self.assertEqual(bridge["networks"], ["host"])
        self.assertEqual(bridge["command"][0], "serve")

    def test_bridge_runs_on_the_home_assistant_node(self):
        # Home Assistant reads the bridge on 127.0.0.1: both must share the node.
        placement = load_stack()["services"]["netvue-bridge"]["deploy"]["placement"]
        self.assertEqual(placement["constraints"],
                         ["node.hostname == ${NETVUE_NODE:?set the node shared with Home Assistant}"])

    def test_compose_example_runs_the_bridge_alone_like_the_stack(self):
        compose = yaml.safe_load((ROOT / "deployment/compose.yaml").read_text())
        bridge, stack_bridge = compose["services"]["netvue-bridge"], load_stack()["services"]["netvue-bridge"]
        self.assertEqual(set(compose["services"]), {"netvue-bridge"})
        for key in ("image", "user", "read_only", "cap_drop", "environment", "volumes", "logging"):
            self.assertEqual(bridge[key], stack_bridge[key], key)
        self.assertEqual(bridge["network_mode"], "host")
        self.assertNotIn("ports", bridge)
        self.assertEqual(bridge["command"], stack_bridge["command"])
        # The API and RTSP stay on the loopback unless the environment opens them.
        self.assertEqual(bridge["environment"]["NETVUE_LISTEN"], "${NETVUE_LISTEN:-127.0.0.1:8765}")
        self.assertEqual(bridge["environment"]["NETVUE_RTSP_LISTEN"], "${NETVUE_RTSP_LISTEN:-127.0.0.1:8554}")


if __name__ == "__main__":
    unittest.main()
