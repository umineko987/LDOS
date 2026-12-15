import importlib.util
import json
from pathlib import Path
import stat
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "dev-sandbox.py"

spec = importlib.util.spec_from_file_location("dev_sandbox", SCRIPT)
assert spec is not None and spec.loader is not None
dev_sandbox = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dev_sandbox)


class DevSandboxTests(unittest.TestCase):
    def test_prepare_seed_and_reset_runtime_preserves_persistent_state(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ldos-sandbox-test-") as tmp:
            sandbox = Path(tmp) / "sandbox"
            cfg_path = dev_sandbox.prepare_sandbox(
                sandbox,
                port=19876,
                enable_models=False,
                do_seed=True,
                repo_root=ROOT,
            )
            self.assertEqual(stat.S_IMODE(cfg_path.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE((sandbox / "runtime").stat().st_mode), 0o700)
            self.assertEqual(stat.S_IMODE((sandbox / "settings").stat().st_mode), 0o700)

            cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
            self.assertEqual(cfg["runtime_dir"], str(sandbox / "runtime"))
            self.assertEqual(cfg["settings_dir"], str(sandbox / "settings"))
            self.assertNotEqual(cfg["runtime_dir"], cfg["settings_dir"])
            self.assertEqual(cfg["default_output_root"], str(sandbox / "downloads"))
            self.assertFalse(Path(cfg["default_output_root"]).is_relative_to(sandbox / "runtime"))
            self.assertEqual(cfg["server"]["port"], 19876)
            self.assertEqual(cfg["server"]["cors_origins"], [
                "mygo://localhost", "http://mygo.localhost", "http://localhost:1420",
            ])
            self.assertFalse(cfg["gallery"]["migrate_default_auth"])
            self.assertEqual(cfg["dedup"]["model_dir"], str(ROOT / ".models"))
            self.assertEqual(cfg["tagger"]["cache_path"], str(sandbox / "runtime" / "tags.sqlite3"))

            # Verify synthetic seed fixture contents.
            seed = sandbox / "seed-library"
            self.assertEqual(
                (seed / "exact_dup_a.png").read_bytes(),
                (seed / "exact_dup_b.png").read_bytes(),
            )
            self.assertTrue((seed / "ambiguous_sidecar.png").read_bytes().startswith(b"\x89PNG"))
            self.assertTrue((seed / "ambiguous_sidecar.jpg").read_bytes().startswith(b"\xff\xd8\xff"))
            self.assertTrue((seed / "ambiguous_sidecar.txt").is_file())
            self.assertTrue((seed / "subdir" / "nested_01.png").is_file())

            # Simulate disposable runtime artifacts vs persistent sandbox assets.
            (sandbox / "runtime" / "backend.sqlite3").write_bytes(b"ephemeral-db")
            (sandbox / "settings" / "download-settings.json").write_text('{"proxy_mode":"none"}', encoding="utf-8")
            (sandbox / "downloads" / "kept.png").write_bytes(b"kept-image")
            (sandbox / "credentials" / "managed" / "note.txt").write_text("cred", encoding="utf-8")

            dev_sandbox.prepare_sandbox(
                sandbox,
                port=19876,
                enable_models=False,
                do_reset_runtime=True,
                repo_root=ROOT,
            )
            self.assertFalse((sandbox / "runtime" / "backend.sqlite3").exists())
            self.assertTrue((sandbox / "settings" / "download-settings.json").is_file())
            self.assertTrue((sandbox / "downloads" / "kept.png").is_file())
            self.assertTrue((sandbox / "credentials" / "managed" / "note.txt").is_file())
            self.assertTrue((seed / "char_01.png").is_file())

            # Full reset removes everything and recreates a fresh sandbox.
            dev_sandbox.prepare_sandbox(
                sandbox,
                port=19876,
                enable_models=False,
                do_reset_all=True,
                repo_root=ROOT,
            )
            self.assertFalse((sandbox / "settings" / "download-settings.json").exists())
            self.assertFalse((sandbox / "downloads" / "kept.png").exists())
            self.assertTrue((sandbox / dev_sandbox.MARKER_NAME).is_file())
            self.assertTrue((sandbox / "config.json").is_file())

    def test_guardrails_block_protected_and_unmarked_paths(self) -> None:
        for bad in (
            ROOT,
            ROOT / "gallery-dl-backend",
            ROOT / "gallery-dl-backend" / "runtime",
            ROOT / "gallery-dl-backend" / "runtime" / "nested",
            ROOT / "gallery-dl-backend" / "credentials",
            ROOT / ".models",
        ):
            with self.assertRaises(dev_sandbox.SandboxError):
                dev_sandbox.validate_sandbox_dir(bad, ROOT)

        with tempfile.TemporaryDirectory(prefix="ldos-unmarked-") as tmp:
            unmarked = Path(tmp) / "not-a-sandbox"
            unmarked.mkdir()
            (unmarked / "important.txt").write_text("keep", encoding="utf-8")
            with self.assertRaises(dev_sandbox.SandboxError):
                dev_sandbox.reset_all(unmarked, ROOT)
            with self.assertRaises(dev_sandbox.SandboxError):
                dev_sandbox.reset_runtime(unmarked, ROOT)
            self.assertTrue((unmarked / "important.txt").is_file())


if __name__ == "__main__":
    unittest.main()
