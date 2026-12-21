"""Regression tests for the isolated Home Assistant E2E harness."""

import asyncio
import subprocess
import sys
import unittest

from ha_go_e2e_synthetic import stop_process


class ChildCleanupTests(unittest.IsolatedAsyncioTestCase):
    async def test_unexpected_child_exit_fails_validation(self):
        process = subprocess.Popen([sys.executable, "-c", "raise SystemExit(7)"])
        process.wait(timeout=10)
        with self.assertRaisesRegex(RuntimeError, "exited unexpectedly: 7"):
            await stop_process(process, "bridge")

    async def test_running_child_is_stopped(self):
        with subprocess.Popen(
            [sys.executable, "-u", "-c", "print('ready'); input()"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
        ) as process:
            assert process.stdout is not None
            ready = await asyncio.wait_for(asyncio.to_thread(process.stdout.readline), 10)
            self.assertEqual(ready.strip(), b"ready")
            await stop_process(process, "bridge")
            self.assertIsNotNone(process.poll())
