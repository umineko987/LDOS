# Linux development guide

[简体中文](development.md) · [Installation and first use](quick-start.en.md)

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

The build updates `backend/build/ldos-backend`, `desktop/dist` and `desktop/build/linux-amd64/ldos` with the embedded frontend. The sandbox runs the compiled binaries directly. For Go backend changes alone, run `npm run build:backend` in `desktop/`. After changing the OpenAPI contract, run `python3 scripts/export_openapi.py` and `npm --prefix desktop run api:gen` from the repository root before the full build. Running from source requires the project directory and configuration. Local tagging and other inference features also need Python.

The artwork lives in [`desktop/static/ldos.svg`](../desktop/static/ldos.svg). The two registration edges (`outer`, `inner`) and selected sample (`proof`) form the `mark`. The `wordmark` is separate. Keep these IDs and coordinate systems intact: the launch screen and sidebar reference the layers directly. After editing, run `npm run brand:generate` from `desktop/` with Playwright Chromium installed or `LDOS_CHROMIUM_PATH` set. Include the regenerated `src-mygo/icon.svg`, `src-mygo/icon.png` and `static/favicon.png` in the change, then run `npm run build`. Normal builds use the checked-in exports.

## Standalone release archive

Run from the root of a clean checkout. Packaging also requires `patchelf` and `zstd`. Headless smoke tests require Xvfb, xauth and D-Bus.

```sh
python3 scripts/desktop_release.py build
xvfb-run -a dbus-run-session -- python3 scripts/smoke-mygo-linux.py --bundle desktop/build/linux-amd64/*.tar.gz
```

Omit `xvfb-run -a dbus-run-session --` in a graphical session. Omitting `--bundle` tests the source runtime, not the archive. The archive test extracts the app, creates a dataset in an isolated profile, imports images, runs exact dedup without weights and repeats the run after moving the app. It checks configuration, dataset persistence and shutdown. On the target machine, also verify the window, model installation and inference, upgrades and export.

The [desktop release workflow](../.github/workflows/desktop-release.yml) targets Linux x86_64. Manual runs only upload tested candidates. After manual acceptance, set the repository Actions variable `LDOS_RELEASE_APPROVED_SHA` to the full commit SHA, then push a new `vX.Y.Z` tag for that commit. The version must match `mygo.json`, `package.json` and `package-lock.json` in `desktop/`. A tag run rebuilds and tests the archive and publishes only its own verified artifact, not the earlier manual candidate.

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

Test [Local inspection, text tools and the Darkroom](assistant.en.md) with an isolated library. Browser tests use mock endpoints. Golden tests run a real Go backend with local stand-ins for AI services. Neither suite requires a live AI account. See the [E2E instructions](../desktop/e2e/README.md#本机体检文字工具与修图暗房) for commands.

See the [Go backend README](../backend/README.md) for module boundaries.
