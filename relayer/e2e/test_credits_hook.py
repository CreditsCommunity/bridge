#!/usr/bin/env python3
"""Tests of credits_hook.py's end of a network."""
import os
import pathlib
import subprocess
import tempfile
import time
import unittest

import credits_hook


class EndNetwork(unittest.TestCase):
    def process(self, directory):
        p = subprocess.Popen(["sleep", "30"], env=dict(os.environ, E2E_LIVE_DIR=directory))
        self.addCleanup(p.kill)
        # Popen returns while exec may still be laying out the new environment
        environ = pathlib.Path(f"/proc/{p.pid}/environ")
        for _ in range(1000):
            if f"E2E_LIVE_DIR={directory}".encode() in environ.read_bytes():
                break
            time.sleep(0.005)
        return p

    def test_live_network_ends_its_run(self):
        with tempfile.TemporaryDirectory() as d:
            run = self.process(d)
            (pathlib.Path(d) / "run.pid").write_text(f"{run.pid}\n")
            credits_hook.end_network({"E2E_LIVE_DIR": d}, 0)
            self.assertEqual(run.wait(timeout=10), -15)

    def test_a_stale_pid_is_not_signalled(self):
        with tempfile.TemporaryDirectory() as d:
            other = self.process(d + "-other")
            (pathlib.Path(d) / "run.pid").write_text(f"{other.pid}\n")
            credits_hook.end_network({"E2E_LIVE_DIR": d}, 1)
            with self.assertRaises(subprocess.TimeoutExpired):
                other.wait(timeout=1)

    def test_the_relayers_default(self):
        argv, env = credits_hook.command("/tmp/w", 5, {"RELAYER_E2E_BIN": "/b/relayer-e2e", "E2E_NET_SUITE": "network-live",
                                                       "E2E_RELAYERS": "3"})
        self.assertEqual(argv[argv.index("-suite") + 1], "network-live")
        self.assertEqual(argv[argv.index("-relayers") + 1], "3")


if __name__ == "__main__":
    unittest.main()
