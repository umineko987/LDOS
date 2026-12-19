# Linux development guide

[简体中文](development.md)

## Quick Start

Linux x86_64 only. The host provides GTK 3 / WebKitGTK 4.1; source builds use Go 1.27.3 and Node.js 26.3.1 (bundled npm 11.16.0). Provide system `python3` (3.11.4 or newer) for bootstrap; no preinstalled inference Python or Torch is needed.

On Debian/Ubuntu, install the desktop dependencies:

```sh
sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev
```

Clone the repository and prepare the Go backend and CPU model environment:

```sh
git clone --branch dev https://github.com/umineko987/LDOS.git
cd LDOS
./scripts/setup-linux.sh --device cpu
```

Setup uses the [release lock](../desktop/release/runtime-lock.json) to download and verify CPython 3.13.15 under `.local/runtimes/` and creates `.venv` for the models. CPU is the default; `--device cuda` selects the CUDA 12.8 lock (compatible NVIDIA driver required). `--tagger-torch` adds CPU Canary/PixAI dependencies. Weights are on demand; pass `--with-models` to prefetch SSCD/DINOv2. Advanced users can pass `--python PATH` (3.11–3.14).

The Linux x86_64 Mihomo version also comes from the release lock.

Install frontend dependencies and open the development window:

```sh
cd desktop
npm ci
npm run generate
npm run dev
```

`dev` builds the Go backend, generates mygo bindings, and starts Vite and the desktop window. Close the window and stop the development process in your terminal when finished. To run only the backend, use `./scripts/run.sh` from the repository root; `./scripts/doctor.sh --json` checks the runtime environment.

## Isolated Development Sandbox

To keep development experiments separate from your personal library and database, use `scripts/dev-sandbox.py` to run an isolated profile under `gallery-dl-backend/.dev-sandbox/` on port `18787`. It sets the optional `settings_dir` field to keep download settings, HF tokens, and managed proxy sources outside the disposable `runtime_dir`, while reusing repository `.models` and `.venv`:

```sh
./scripts/dev-sandbox.py init --seed          # initialize sandbox and generate synthetic test images
./scripts/dev-sandbox.py backend              # run sandbox backend on 127.0.0.1:18787
./scripts/dev-sandbox.py desktop              # launch desktop host with isolated XDG directories
./scripts/dev-sandbox.py reset                # wipe only runtime (DB/caches), keeping settings/downloads/seed
./scripts/dev-sandbox.py reset --reset-all    # wipe and recreate the entire sandbox
```

Built-in path guardrails prevent touching `gallery-dl-backend/runtime/`, `gallery-dl-backend/config.json`, or external gallery folders.

## Build and Run

From `desktop/`:

```sh
npm run build
npm run desktop:start
```

The outputs are `backend/build/ldos-backend` and `desktop/build/linux-amd64/ldos`. Running from source requires the project directory and configuration; model features also need the Python environment.

The artwork lives in [`desktop/static/ldos.svg`](../desktop/static/ldos.svg). The two registration edges (`outer`, `inner`) and selected sample (`proof`) form the `mark`. The `wordmark` is separate. Keep these IDs and coordinate systems intact: the launch screen and sidebar reference the layers directly. After editing, run `npm run brand:generate` from `desktop/` with Playwright Chromium installed or `LDOS_CHROMIUM_PATH` set. Include the regenerated `src-mygo/icon.svg`, `src-mygo/icon.png` and `static/favicon.png` in the change, then run `npm run build`. Normal builds use the checked-in exports.

Use `python3 scripts/desktop_release.py build` to assemble a standalone archive from a clean checkout. Standalone mygo packages and AppImage distribution have not completed release validation. CI, desktop builds and release targets support Linux x86_64 only.

## Tests

Run from the repository root:

```sh
(cd backend && go test -race -timeout 5m ./... && go vet ./...)
(cd desktop && npm test && npm run check)
.venv/bin/python -m pip install --require-hashes --only-binary=:all: -r requirements-test.txt
.venv/bin/python scripts/run-python-coverage.py dedup
.venv/bin/python -m unittest discover -s dedup/tests -v
python3 scripts/export_openapi.py --check
```

The Go backend still uses `gallery-dl-backend/` for local configuration and data. Maintain Python dependency groups in the root `pyproject.toml` and check the locks with `./scripts/lock-dependencies.sh --check`. The `dedup` coverage command runs all tests under `tests/`, including the OpenAPI snapshot checks. It measures coverage for `dedup/dedup_*.py`. Live site permissions and model quality require separate validation.

See the [Go backend README](../backend/README.md) for runtime boundaries and the [E2E README](../desktop/e2e/README.md) for browser tests.
