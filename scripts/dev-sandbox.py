#!/usr/bin/env python3
"""Isolated LDOS development sandbox with separated persistent settings and disposable runtime.

Never touches gallery-dl-backend/config.json, gallery-dl-backend/runtime/,
gallery-dl-backend/credentials/ (unless --share-credentials is explicitly passed),
or any external user gallery directory.
"""

from __future__ import annotations

import argparse
import base64
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import zlib

ROOT = Path(__file__).resolve().parents[1]
BACKEND_DIR = ROOT / "gallery-dl-backend"
DEFAULT_SANDBOX = BACKEND_DIR / ".dev-sandbox"
MARKER_NAME = ".ldos-dev-sandbox"
DEFAULT_PORT = 18787

# Genuine 32x32 baseline RGB JPEG for zero-dependency seed fixture generation.
_SEED_JPEG_B64 = (
    "/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAUDBAQEAwUEBAQFBQUGBwwIBwcHBw8LCwkMEQ8S"
    "EhEPERETFhwXExQaFRERGCEYGh0dHx8fExciJCIeJBweHx7/2wBDAQUFBQcGBw4ICA4eFBEU"
    "Hh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh4eHh7/wAAR"
    "CAAgACADASIAAhEBAxEB/8QAHwAAAQUBAQEBAQEAAAAAAAAAAAECAwQFBgcICQoL/8QAtRAA"
    "AgEDAwIEAwUFBAQAAAF9AQIDAAQRBRIhMUEGE1FhByJxFDKBkaEII0KxwRVS0fAkM2JyggkK"
    "FhcYGRolJicoKSo0NTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqDhIWG"
    "h4iJipKTlJWWl5iZmqKjpKWmp6ipqrKztLW2t7i5usLDxMXGx8jJytLT1NXW19jZ2uHi4+Tl"
    "5ufo6erx8vP09fb3+Pn6/8QAHwEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoL/8QAtREA"
    "AgECBAQDBAcFBAQAAQJ3AAECAxEEBSExBhJBUQdhcRMiMoEIFEKRobHBCSMzUvAVYnLRChYk"
    "NOEl8RcYGRomJygpKjU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6goOE"
    "hYaHiImKkpOUlZaXmJmaoqOkpaanqKmqsrO0tba3uLm6wsPExcbHyMnK0tPU1dbX2Nna4uPk"
    "5ebn6Onq8vP09fb3+Pn6/9oADAMBAAIRAxEAPwC9RRRX6EfIhRRRQAUUUUAFFFFAH//Z"
)


class SandboxError(RuntimeError):
    """Raised when a requested sandbox operation violates safety boundaries."""


def _protected_paths(repo_root: Path = ROOT) -> tuple[Path, ...]:
    backend = repo_root / "gallery-dl-backend"
    home = Path.home().resolve()
    return (
        Path("/"),
        home,
        home / "Pictures",
        repo_root.resolve(),
        backend.resolve(),
        (backend / "runtime").resolve(),
        (backend / "credentials").resolve(),
        (backend / "config.json").resolve(),
        (repo_root / ".models").resolve(),
        (repo_root / "subscriptions").resolve(),
    )


def validate_sandbox_dir(sandbox_dir: Path, repo_root: Path = ROOT) -> Path:
    resolved = sandbox_dir.expanduser().resolve()
    for protected in _protected_paths(repo_root):
        if resolved == protected:
            raise SandboxError(f"Refusing to use protected path as sandbox: {resolved}")
        if protected in (
            (repo_root / "gallery-dl-backend" / "runtime").resolve(),
            (repo_root / "gallery-dl-backend" / "credentials").resolve(),
            (repo_root / ".models").resolve(),
            (repo_root / "subscriptions").resolve(),
        ) and resolved.is_relative_to(protected):
            raise SandboxError(f"Refusing to place sandbox inside protected path: {resolved}")
        if protected == Path("/") or protected == Path.home().resolve():
            continue
        if protected.is_relative_to(resolved):
            raise SandboxError(f"Refusing sandbox path that encloses protected path {protected}: {resolved}")
    return resolved


def _ensure_private_dir(path: Path) -> None:
    path.mkdir(parents=True, exist_ok=True)
    os.chmod(path, 0o700)


def _write_private_file(path: Path, text: str) -> None:
    tmp = path.with_name(f".{path.name}.tmp.{os.getpid()}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(text)
        os.chmod(tmp, 0o600)
        os.replace(tmp, path)
    finally:
        if tmp.exists():
            tmp.unlink(missing_ok=True)


def _png_bytes(width: int, height: int, rgb: tuple[int, int, int], accent: tuple[int, int, int]) -> bytes:
    """Create a valid RGB PNG using only Python stdlib."""
    rows = bytearray()
    for y in range(height):
        rows.append(0)  # filter type None
        for x in range(width):
            color = accent if (x // 8 + y // 8) % 2 == 0 and (x < width // 2) else rgb
            rows.extend(color)

    def chunk(tag: bytes, payload: bytes) -> bytes:
        crc = zlib.crc32(tag + payload) & 0xFFFFFFFF
        return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"IDAT", zlib.compress(bytes(rows), level=6))
        + chunk(b"IEND", b"")
    )


def seed_library(sandbox_dir: Path) -> Path:
    """Generate a tiny deterministic synthetic gallery for manual & smoke testing."""
    seed_dir = sandbox_dir / "seed-library"
    seed_dir.mkdir(parents=True, exist_ok=True)
    subdir = seed_dir / "subdir"
    subdir.mkdir(parents=True, exist_ok=True)

    samples = {
        "char_01.png": _png_bytes(64, 64, (40, 80, 140), (220, 180, 90)),
        "char_02.png": _png_bytes(64, 64, (50, 130, 95), (215, 225, 130)),
        "char_03.png": _png_bytes(64, 64, (135, 65, 95), (235, 190, 160)),
        "exact_dup_a.png": _png_bytes(64, 64, (90, 90, 175), (240, 210, 120)),
        "exact_dup_b.png": _png_bytes(64, 64, (90, 90, 175), (240, 210, 120)),
        "ambiguous_sidecar.png": _png_bytes(64, 64, (150, 110, 55), (80, 55, 40)),
        "ambiguous_sidecar.jpg": base64.b64decode(_SEED_JPEG_B64),
        "subdir/nested_01.png": _png_bytes(64, 64, (75, 120, 155), (245, 235, 195)),
    }
    captions = {
        "char_01.txt": "1girl, solo, blue_eyes, school_uniform, highres\n",
        "char_02.txt": "1girl, solo, blue_eyes, smile, outdoors\n",
        "char_03.txt": "1girl, solo, red_ribbon, portrait\n",
        "ambiguous_sidecar.txt": "shared_sidecar_test, ambiguous_stem\n",
        "subdir/nested_01.txt": "1girl, solo, nested_folder, indoor\n",
    }
    for rel, raw in samples.items():
        (seed_dir / rel).write_bytes(raw)
    for rel, text in captions.items():
        (seed_dir / rel).write_text(text, encoding="utf-8")
    return seed_dir


def build_sandbox_config(
    sandbox_dir: Path,
    *,
    port: int = DEFAULT_PORT,
    device: str = "cpu",
    enable_models: bool = True,
    share_credentials: bool = False,
    repo_root: Path = ROOT,
) -> dict:
    backend_root = repo_root / "gallery-dl-backend"
    template = json.loads((backend_root / "config.example.json").read_text(encoding="utf-8"))

    runtime_dir = sandbox_dir / "runtime"
    settings_dir = sandbox_dir / "settings"
    downloads_dir = sandbox_dir / "downloads"
    seed_dir = sandbox_dir / "seed-library"
    credentials_dir = (backend_root / "credentials") if share_credentials else (sandbox_dir / "credentials")

    venv_python = repo_root / ".venv" / "bin" / "python"
    python_exec = str(venv_python) if venv_python.exists() else sys.executable
    proxy_core = backend_root / "bin" / "proxy-core"
    models_available = enable_models and venv_python.exists()

    template.update(
        {
            "project_dir": str(backend_root),
            "workspace_dir": str(repo_root),
            "runtime_dir": str(runtime_dir),
            "settings_dir": str(settings_dir),
            "database_path": str(runtime_dir / "backend.sqlite3"),
            "default_output_root": str(downloads_dir),
            "allowed_output_roots": [str(downloads_dir), str(seed_dir)],
            "allowed_config_roots": [str(credentials_dir)],
            "allowed_cookie_roots": [str(credentials_dir)],
        }
    )
    template["server"].update(
        {
            "host": "127.0.0.1",
            "port": port,
            "cors_origins": [
                "mygo://localhost",
                "http://mygo.localhost",
                "tauri://localhost",
                "http://tauri.localhost",
                "http://localhost:1420",
            ],
        }
    )
    template["gallery"].update(
        {
            "cache_file": str(credentials_dir / "managed" / "gallery-dl-cache.sqlite3"),
            "migrate_default_auth": False,
        }
    )
    template["proxy"].update(
        {
            "enabled": True,
            "auto_start": False,
            "allowed_node_roots": [str(repo_root / "subscriptions")],
            "transport_core_enabled": proxy_core.is_file(),
        }
    )
    if proxy_core.is_file():
        template["proxy"]["transport_core_binary"] = str(proxy_core)
    else:
        template["proxy"].pop("transport_core_binary", None)

    template["dedup"].update(
        {
            "enabled": models_available,
            "python_executable": python_exec,
            "worker_script": str(repo_root / "dedup" / "dedup_review_worker.py"),
            "core_script": str(repo_root / "dedup" / "dedup_core.py"),
            "atlas_script": str(repo_root / "dedup" / "atlas_worker.py"),
            "model_dir": str(repo_root / ".models"),
            "device": device,
        }
    )
    template["tagger"] = {
        "enabled": models_available,
        "python_executable": python_exec,
        "cli_script": str(repo_root / "tagger" / "cli.py"),
        "model_dir": str(repo_root / "tagger" / ".models"),
        "cache_path": str(runtime_dir / "tags.sqlite3"),
        "shutdown_grace_seconds": 10,
    }
    return template


def reset_runtime(sandbox_dir: Path, repo_root: Path = ROOT) -> Path:
    """Wipe only disposable runtime state while keeping settings, downloads, credentials, and seed fixtures."""
    resolved = validate_sandbox_dir(sandbox_dir, repo_root)
    marker = resolved / MARKER_NAME
    if resolved.exists() and any(resolved.iterdir()) and not marker.is_file():
        raise SandboxError(f"Refusing to reset runtime in unmarked directory: {resolved}")
    runtime_dir = resolved / "runtime"
    if runtime_dir.exists():
        shutil.rmtree(runtime_dir)
    _ensure_private_dir(runtime_dir)
    return runtime_dir


def reset_all(sandbox_dir: Path, repo_root: Path = ROOT) -> None:
    """Wipe the entire marked sandbox directory safely."""
    resolved = validate_sandbox_dir(sandbox_dir, repo_root)
    if not resolved.exists():
        return
    marker = resolved / MARKER_NAME
    if any(resolved.iterdir()) and not marker.is_file():
        raise SandboxError(f"Refusing to wipe unmarked non-empty directory: {resolved}")
    shutil.rmtree(resolved)


def prepare_sandbox(
    sandbox_dir: Path,
    *,
    port: int = DEFAULT_PORT,
    device: str = "cpu",
    enable_models: bool = True,
    share_credentials: bool = False,
    do_reset_runtime: bool = False,
    do_reset_all: bool = False,
    do_seed: bool = False,
    repo_root: Path = ROOT,
) -> Path:
    resolved = validate_sandbox_dir(sandbox_dir, repo_root)
    if do_reset_all:
        reset_all(resolved, repo_root)
    elif do_reset_runtime:
        reset_runtime(resolved, repo_root)

    _ensure_private_dir(resolved)
    marker = resolved / MARKER_NAME
    if not marker.exists():
        _write_private_file(marker, "LDOS development sandbox — safe to reset\n")

    for sub in ("runtime", "settings", "downloads", "xdg"):
        _ensure_private_dir(resolved / sub)
    if not share_credentials:
        _ensure_private_dir(resolved / "credentials")
        _ensure_private_dir(resolved / "credentials" / "managed")
    if do_seed:
        seed_library(resolved)
    else:
        (resolved / "seed-library").mkdir(parents=True, exist_ok=True)

    config_data = build_sandbox_config(
        resolved,
        port=port,
        device=device,
        enable_models=enable_models,
        share_credentials=share_credentials,
        repo_root=repo_root,
    )
    config_path = resolved / "config.json"
    _write_private_file(config_path, json.dumps(config_data, ensure_ascii=False, indent=2) + "\n")
    return config_path


def _isolated_desktop_env(sandbox_dir: Path, config_path: Path, port: int) -> dict[str, str]:
    xdg = sandbox_dir / "xdg"
    env = os.environ.copy()
    for key in list(env):
        if key.startswith(("GDL_BACKEND_", "LDOS_DESKTOP_")) or key in {
            "PYTHON",
            "PYTHONHOME",
            "PYTHONPATH",
            "MYGO_DEV_URL",
        }:
            del env[key]
    for sub, var in (
        ("config", "XDG_CONFIG_HOME"),
        ("data", "XDG_DATA_HOME"),
        ("cache", "XDG_CACHE_HOME"),
        ("state", "XDG_STATE_HOME"),
    ):
        target = xdg / sub
        _ensure_private_dir(target)
        env[var] = str(target)
    env["GDL_BACKEND_CONFIG"] = str(config_path)
    env["GDL_BACKEND_HOST"] = "127.0.0.1"
    env["GDL_BACKEND_PORT"] = str(port)
    env["LDOS_DESKTOP_SOURCE"] = "1"
    return env


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Launch or manage an isolated LDOS development sandbox without touching your real runtime or gallery."
    )
    parser.add_argument(
        "command",
        nargs="?",
        default="init",
        choices=("init", "backend", "desktop", "doctor", "reset"),
        help="Action to perform (default: init)",
    )
    parser.add_argument(
        "--sandbox-dir",
        type=Path,
        default=DEFAULT_SANDBOX,
        help=f"Sandbox directory (default: {DEFAULT_SANDBOX})",
    )
    parser.add_argument("--port", type=int, default=DEFAULT_PORT, help=f"Loopback port (default: {DEFAULT_PORT})")
    parser.add_argument("--device", choices=("cpu", "auto", "cuda"), default="cpu", help="Dedup device (default: cpu)")
    parser.add_argument("--no-models", action="store_true", help="Disable dedup/tagger models for instant startup")
    parser.add_argument(
        "--share-credentials",
        action="store_true",
        help="Reuse gallery-dl-backend/credentials instead of sandbox-local credentials",
    )
    parser.add_argument(
        "--reset-runtime",
        action="store_true",
        help="Wipe only <sandbox>/runtime (DB, caches, atlas, reviews) while keeping settings, downloads, and seed fixtures",
    )
    parser.add_argument(
        "--reset-all",
        action="store_true",
        help="Wipe the entire sandbox directory and re-initialize from scratch",
    )
    parser.add_argument("--seed", action="store_true", help="Populate <sandbox>/seed-library with synthetic test images")
    parser.add_argument("--json", action="store_true", help="Pass --json to doctor")
    return parser


def main(argv: list[str] | None = None) -> int:
    args = _build_parser().parse_args(argv)
    if args.port < 1 or args.port > 65535:
        print("Error: --port must be between 1 and 65535", file=sys.stderr)
        return 2

    do_reset_runtime = args.reset_runtime or (args.command == "reset" and not args.reset_all)
    do_reset_all = args.reset_all

    try:
        config_path = prepare_sandbox(
            args.sandbox_dir,
            port=args.port,
            device=args.device,
            enable_models=not args.no_models,
            share_credentials=args.share_credentials,
            do_reset_runtime=do_reset_runtime,
            do_reset_all=do_reset_all,
            do_seed=args.seed,
        )
    except SandboxError as exc:
        print(f"Sandbox safety check failed: {exc}", file=sys.stderr)
        return 2

    sandbox_dir = config_path.parent
    if args.command in ("init", "reset"):
        print(f"Sandbox ready: {sandbox_dir}")
        print(f"  config:       {config_path}")
        print(f"  runtime_dir:  {sandbox_dir / 'runtime'}  (disposable)")
        print(f"  settings_dir: {sandbox_dir / 'settings'}  (preserved by --reset-runtime)")
        print(f"  downloads:    {sandbox_dir / 'downloads'}")
        print(f"  seed_library: {sandbox_dir / 'seed-library'}")
        print(f"  endpoint:     http://127.0.0.1:{args.port}")
        print()
        print("Next:")
        print(f"  ./scripts/dev-sandbox.py backend --port {args.port}")
        print(f"  ./scripts/dev-sandbox.py desktop --port {args.port}")
        print(f"  ./scripts/dev-sandbox.py doctor  --port {args.port}")
        return 0

    backend_bin = ROOT / "backend" / "build" / "ldos-backend"
    if args.command == "doctor":
        if not backend_bin.is_file():
            print(f"Missing native backend binary: {backend_bin}. Build with: cd desktop && npm run build:backend", file=sys.stderr)
            return 1
        cmd = [str(backend_bin), "--config", str(config_path), "--doctor"]
        if args.json:
            cmd.append("--json")
        return subprocess.call(cmd, cwd=BACKEND_DIR)

    if args.command == "backend":
        if not backend_bin.is_file():
            print(f"Missing native backend binary: {backend_bin}. Build with: cd desktop && npm run build:backend", file=sys.stderr)
            return 1
        os.chdir(BACKEND_DIR)
        os.execv(str(backend_bin), [str(backend_bin), "--config", str(config_path)])

    if args.command == "desktop":
        desktop_bin = ROOT / "desktop" / "build" / "linux-amd64" / "ldos"
        if not backend_bin.is_file():
            print(f"Missing native backend binary: {backend_bin}. Build with: cd desktop && npm run build:backend", file=sys.stderr)
            return 1
        if not desktop_bin.is_file():
            print(f"Missing desktop binary: {desktop_bin}. Build with: cd desktop && npm run build", file=sys.stderr)
            return 1
        env = _isolated_desktop_env(sandbox_dir, config_path, args.port)
        os.chdir(ROOT / "desktop")
        os.execve(str(desktop_bin), [str(desktop_bin)], env)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
