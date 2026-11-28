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
        env = dict(os.environ, backend_dir=str(backend), backend_python=sys.executable,
                   dedup_python=sys.executable, device="cpu")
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
            result = subprocess.run([installer, "--python", sys.executable, "--skip-submodule"],
                                    env={**os.environ, "PATH": f"{scripts}:{os.environ['PATH']}"},
                                    capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("未覆盖", result.stderr)
            self.assertEqual(config.read_bytes(), original)
            self.assertFalse((root / "gallery-dl-backend/.venv").exists())

    @unittest.skipUnless((3, 11) <= sys.version_info < (3, 15), "custom Python profile")
    def test_legacy_executor_setup_is_optional(self) -> None:
        for mode, flags, has_source, expect_git, expect_pip, success in (
            ("default without source", [], False, False, False, True),
            ("skip submodule without source", ["--skip-submodule"], False, False, False, True),
            ("explicit without source", ["--with-executor-deps", "--skip-submodule"], False, False, False, False),
            ("explicit fetch", ["--with-executor-deps"], False, True, True, True),
            ("default with source", [], True, False, True, True),
            ("skip deps with source", ["--skip-executor-deps"], True, False, False, True),
        ):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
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
                git = scripts / "git"
                git.write_text(
                    '#!/usr/bin/env bash\nset -eu\n: > "$GIT_LOG"\n'
                    'mkdir -p "$2/gallery-dl-codeberg/gallery_dl"\n'
                    ': > "$2/gallery-dl-codeberg/gallery_dl/__init__.py"\n',
                    encoding="utf-8",
                )
                git.chmod(0o700)
                (scripts / "pip.py").write_text(
                    'import os, sys\nfrom pathlib import Path\n'
                    'Path(os.environ["PIP_LOG"]).write_text(sys.argv[-1], encoding="utf-8")\n',
                    encoding="utf-8",
                )
                if has_source:
                    gallery = root / "gallery-dl-codeberg/gallery_dl"
                    gallery.mkdir(parents=True)
                    (gallery / "__init__.py").touch()

                git_log, pip_log = root / "git.log", root / "pip.log"
                result = subprocess.run(
                    [installer, "--python", sys.executable, "--skip-mihomo", "--skip-dedup-deps", *flags],
                    env={**os.environ, "PATH": f"{scripts}:{os.environ['PATH']}", "PYTHONPATH": str(scripts),
                         "GIT_LOG": str(git_log), "PIP_LOG": str(pip_log)},
                    capture_output=True, text=True, timeout=30,
                )
                self.assertEqual(result.returncode, 0 if success else 1, result.stderr)
                self.assertEqual(git_log.exists(), expect_git)
                self.assertEqual(pip_log.exists(), expect_pip)
                if expect_pip:
                    self.assertEqual(pip_log.read_text(encoding="utf-8"),
                                     str(root / "desktop/release/requirements-executors.txt"))
                if success:
                    self.assertTrue((backend / "config.json").is_file())
                    # The service smoke still uses this interpreter for its stdlib probes.
                    self.assertTrue(os.access(backend / ".venv/bin/python", os.X_OK))
                else:
                    self.assertIn("--with-executor-deps 需要完整的 gallery-dl 源码", result.stderr)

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
            self.assertEqual(settings["gallery"]["python_executable"], os.path.abspath(sys.executable))
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_reinstall_preserves_existing_user_proxy_and_credentials(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backend = Path(tmp)
            path = backend / "config.json"
            original = '{"proxy":{"enabled":false,"auto_start":true,"subscription_urls":["https://fixture.invalid/private-sub"]},"auth":{"authorization_proxy":"http://fixture:secret@127.0.0.1:7890"}}\n'
            path.write_text(original, encoding="utf-8")
            result = self.run_config_step(backend)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(path.read_text(encoding="utf-8"), original)
            self.assertNotIn("private-sub", result.stdout + result.stderr)
            self.assertNotIn("fixture:secret", result.stdout + result.stderr)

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
