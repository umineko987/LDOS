"""Execute the installer's configuration step without installing dependencies."""
from __future__ import annotations

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class SetupConfigurationTests(unittest.TestCase):
    def run_config_step(self, backend: Path) -> subprocess.CompletedProcess[str]:
        # Execute the shipped shell block itself. Copying its defaults into a
        # fixture would miss the disabled-proxy regression this guards against.
        script = (ROOT / "scripts/setup-linux.sh").read_text(encoding="utf-8")
        start = script.index('config_path="$backend_dir/config.json"')
        end = script.index('if [[ $skip_models -eq 0 ]]; then', start)
        env = dict(os.environ, backend_dir=str(backend), dedup_python=sys.executable, device="cpu")
        return subprocess.run(
            ["bash", "-s"], input="set -euo pipefail\nstage_failed() { exit 1; }\n" + script[start:end],
            text=True, capture_output=True, env=env, timeout=10, check=False,
        )

    @unittest.skipUnless((3, 11) <= sys.version_info < (3, 15), "custom Python profile")
    def test_existing_nonisolated_venv_is_not_modified(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            scripts = root / "scripts"
            scripts.mkdir()
            installer = scripts / "setup-linux.sh"
            shutil.copy(ROOT / "scripts/setup-linux.sh", installer)
            # Only the presence of Go should be checked before the venv guard.
            (scripts / "go").symlink_to("/bin/false")
            venv = root / ".venv"
            subprocess.run([sys.executable, "-m", "venv", "--without-pip",
                            "--system-site-packages", str(venv)], check=True)
            config = venv / "pyvenv.cfg"
            original = config.read_bytes()
            result = subprocess.run([installer, "--python", sys.executable],
                                    env={**os.environ, "PATH": f"{scripts}:{os.environ['PATH']}"},
                                    capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("未覆盖", result.stderr)
            self.assertEqual(config.read_bytes(), original)
            self.assertFalse((root / "gallery-dl-backend/.venv").exists())

    @unittest.skipUnless((3, 11) <= sys.version_info < (3, 15), "custom Python profile")
    def test_setup_creates_only_the_model_environment(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            scripts = root / "scripts"
            scripts.mkdir()
            backend = root / "gallery-dl-backend"
            backend.mkdir()
            (root / "backend").mkdir()
            installer = scripts / "setup-linux.sh"
            shutil.copy(ROOT / "scripts/setup-linux.sh", installer)
            shutil.copyfile(ROOT / "gallery-dl-backend/config.example.json", backend / "config.example.json")
            (scripts / "go").symlink_to("/bin/true")
            credential = backend / "credentials" / "managed" / "user.cookies"
            credential.parent.mkdir(parents=True)
            credential.write_text("fixture:secret", encoding="utf-8")
            credential.chmod(0o644)
            result = subprocess.run(
                [installer, "--python", sys.executable, "--skip-mihomo", "--skip-dedup-deps"],
                env={**os.environ, "PATH": f"{scripts}:{os.environ['PATH']}"},
                capture_output=True, text=True, timeout=30,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertFalse((backend / ".venv").exists())
            settings = json.loads((backend / "config.json").read_text(encoding="utf-8"))
            model_python = backend / settings["dedup"]["python_executable"]
            self.assertEqual(model_python, backend / "../.venv/bin/python")
            subprocess.run([model_python, "-I", "-c", "import sys; assert sys.prefix != sys.base_prefix"], check=True)
            self.assertEqual(credential.read_text(encoding="utf-8"), "fixture:secret")
            self.assertEqual(credential.stat().st_mode & 0o777, 0o600)
            self.assertEqual(credential.parent.stat().st_mode & 0o777, 0o700)
            self.assertNotIn("fixture:secret", result.stdout + result.stderr)

    def test_fresh_install_allows_manual_proxy_start_without_auto_start(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backend = Path(tmp)
            shutil.copyfile(ROOT / "gallery-dl-backend/config.example.json", backend / "config.example.json")
            result = self.run_config_step(backend)
            self.assertEqual(result.returncode, 0, result.stderr)
            path = backend / "config.json"
            settings = json.loads(path.read_text(encoding="utf-8"))
            self.assertIs(settings["proxy"]["enabled"], True)
            self.assertIs(settings["proxy"]["auto_start"], False)
            self.assertIs(settings["dedup"]["enabled"], True)
            self.assertEqual(settings["dedup"]["python_executable"], os.path.relpath(sys.executable, backend))
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_reinstall_preserves_existing_user_proxy_and_credentials(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backend = Path(tmp)
            path = backend / "config.json"
            original = '{"proxy":{"enabled":false,"auto_start":true,"subscription_urls":["https://fixture.invalid/private-sub"]},"auth":{"authorization_proxy":"http://fixture:secret@127.0.0.1:7890"}}\n'
            path.write_text(original, encoding="utf-8")
            path.chmod(0o644)
            result = self.run_config_step(backend)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(path.read_text(encoding="utf-8"), original)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertNotIn("private-sub", result.stdout + result.stderr)
            self.assertNotIn("fixture:secret", result.stdout + result.stderr)

    def test_mihomo_reuses_existing_binary_in_directory_with_spaces(self) -> None:
        with tempfile.TemporaryDirectory(prefix="mihomo install ") as tmp:
            install_dir = Path(tmp)
            lock = json.loads((ROOT / "desktop/release/runtime-lock.json").read_text(encoding="utf-8"))
            version = "v" + lock["mihomo"]["version"]
            binary = install_dir / "proxy-core"
            installer = ROOT / "gallery-dl-backend/scripts/install_mihomo.sh"
            for reported, expected in ((version, 0), ("v0.0.0", 1)):
                with self.subTest(reported=reported):
                    binary.write_text(f'#!/bin/sh\n[ "$1" = -v ] || exit 2\nprintf "%s\\n" "Mihomo {reported}"\n', encoding="utf-8")
                    binary.chmod(0o700)
                    result = subprocess.run([installer, "--install-dir", install_dir], capture_output=True, text=True, timeout=10)
                    self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
                    self.assertIn("already installed" if expected == 0 else "--force", result.stdout + result.stderr)

    def test_config_symlink_does_not_modify_target(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backend = Path(tmp)
            target = backend / "target.json"
            target.write_text("fixture", encoding="utf-8")
            target.chmod(0o644)
            (backend / "config.json").symlink_to(target)
            result = self.run_config_step(backend)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(target.read_text(encoding="utf-8"), "fixture")
            self.assertEqual(target.stat().st_mode & 0o777, 0o644)


if __name__ == "__main__":
    unittest.main()
