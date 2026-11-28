"""Exercise the packaged Go lifecycle without downloading a release runtime."""
from __future__ import annotations

import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import desktop_release as release


class NativeReleaseRuntimeTests(unittest.TestCase):
    @unittest.skipUnless(
        (ROOT / "backend/build/ldos-backend").is_file(),
        "build the native backend before running packaged lifecycle integration",
    )
    def test_native_service_initializes_private_state_before_doctor(self) -> None:
        # Model commands and artifact checks are faked; the Go service, HTTP,
        # doctor and parent pipe are real.
        with tempfile.TemporaryDirectory(prefix="ldos-native-release-test-") as temporary:
            root = Path(temporary)
            binary = root / "bin/ldos-backend"
            binary.parent.mkdir()
            binary.symlink_to(ROOT / "backend/build/ldos-backend")
            app = root / "app"
            python = root / "runtime/python/bin/python3.13"
            python.parent.mkdir(parents=True)
            python.symlink_to(sys.executable)
            mihomo = app / "bin/mihomo"
            mihomo.parent.mkdir(parents=True)
            mihomo.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
            mihomo.chmod(0o700)
            manifest = {
                "target": "linux-x86_64",
                "runtime": {"python": "runtime/python/bin/python3.13"},
                "bundled_resources": {"mihomo": {"binary": "app/bin/mihomo", "version": "fixture"}},
                "files": {"sha256": "artifact-validation-is-tested-separately"},
            }
            original_run = release.run
            doctors: list[Path] = []

            def run_fixture(command, *, cwd, env=None, capture=False):
                if Path(command[0]) == binary:
                    self.assertIn("--doctor", command)
                    config = Path(command[command.index("--config") + 1])
                    self.assertEqual(config.stat().st_mode & 0o777, 0o600)
                    settings = json.loads(config.read_text(encoding="utf-8"))
                    self.assertEqual(settings["gallery"], {"migrate_default_auth": False})
                    data = Path(env["LDOS_DESKTOP_DATA_ROOT"])
                    self.assertTrue((data / "runtime/backend.sqlite3").is_file())
                    self.assertEqual((data / "runtime").stat().st_mode & 0o777, 0o700)
                    doctors.append(config)
                    return original_run(command, cwd=cwd, env=env, capture=capture)
                if "-c" in command:
                    return json.dumps({"python": "fixture", "torch": "fixture+cpu", "torchvision": "fixture", "cuda": False})
                if Path(command[0]) == mihomo:
                    return "Mihomo fixture"
                self.assertEqual(Path(command[0]), python)
                self.assertIn(Path(command[-2]).relative_to(app).as_posix(),
                              {"dedup_review_worker.py", "atlas_worker.py", "tagger/cli.py"})
                self.assertEqual(command[-1], "--help")
                return "fixture model command"

            with (
                mock.patch.object(release, "verify_tree", return_value=manifest),
                mock.patch.object(release, "verify_release_identity"),
                mock.patch.object(release, "run", side_effect=run_fixture),
            ):
                result = release.verify_runtime(root)
            self.assertEqual(len(doctors), 1)
            self.assertEqual(result["readyz_status"], 200)


if __name__ == "__main__":
    unittest.main()
