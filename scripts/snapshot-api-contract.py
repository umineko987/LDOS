#!/usr/bin/env python3
"""Print the legacy Python API migration reference as JSON on stdout.

This is not the current Go API contract. It constructs reference routes only,
opens no application database, starts no tasks, and does not write a snapshot.
Use scripts/export_openapi.py to export the current Go API for clients.
"""
from __future__ import annotations

import importlib
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "gallery-dl-backend"))


def main() -> None:
    from fastapi import FastAPI

    app = FastAPI(title="LDOS API", version="0.1.0", description="Native Go business service; isolated gallery-dl and inference executors.")
    modules = (
        "diagnostics", "auth", "tasks", "discovery", "crawls", "review",
        "setup", "tagger", "policies", "gallery", "datasets", "atlas",
        "settings", "models", "captions", "dataset_stages", "dataset_exports",
        "proxy", "scheduler", "jobs",
    )
    for name in modules:
        module = importlib.import_module(f"gdl_backend.api_routes.{name}")
        factory = getattr(module, f"create_{name}_router")
        router = factory(None) if name == "diagnostics" else factory()
        app.include_router(router)
    print(json.dumps(app.openapi(), ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
