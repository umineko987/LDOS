# Linux 开发指南

[English](development.en.md) · [安装与首次使用](quick-start.md)

## 快速开始

当前支持 Linux x86_64。宿主提供 GTK 3 / WebKitGTK 4.1；源码构建使用 Go 1.27.3 和 Node.js 26.3.1（自带 npm 11.16.0）。准备系统 `python3`（3.11.4 或更新）用于引导安装，无需预装推理用的 Python 或 Torch。

Debian/Ubuntu 安装桌面依赖：

```sh
sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev
```

获取源码并准备 Go 后端和 CPU 模型环境：

```sh
git clone --branch dev https://github.com/umineko987/LDOS.git
cd LDOS
./scripts/setup-linux.sh --device cpu
```

安装器复用[发行锁](../desktop/release/runtime-lock.json)，下载并校验 CPython 3.13.15 到 `.local/runtimes/`，为模型创建隔离环境 `.venv`。默认安装 CPU 锁；`--device cuda` 选择 CUDA 12.8 锁（需兼容的 NVIDIA 驱动），`--tagger-torch` 可选装 CPU 版 Canary/PixAI 依赖。模型权重按需安装，`--with-models` 可预取 SSCD/DINOv2。高级用户可用 `--python PATH` 指定 3.11–3.14。

Linux x86_64 的 Mihomo 版本也取自发行锁。

在 `desktop/` 安装前端依赖并启动开发窗口：

```sh
cd desktop
npm ci
npm run generate
npm run dev
```

`dev` 会构建 Go 后端、生成 mygo 绑定并启动 Vite 与桌面窗口。结束开发时退出窗口并停止终端中的开发进程。需要单独运行无窗口后端时，在仓库根目录执行 `./scripts/run.sh`；`./scripts/doctor.sh --json` 可检查运行环境。

## 隔离开发沙箱

为避免日常自用图库和数据库与开发测试混用，可以使用 `scripts/dev-sandbox.py` 在独立目录（默认 `gallery-dl-backend/.dev-sandbox/`）和独立端口（默认 `18787`）启动开发沙箱。沙箱通过可选配置项 `settings_dir` 将下载设置、HF 令牌和托管代理源与可随时重建的 `runtime_dir` 拆分，并复用仓库内的 `.models` 与 `.venv`：

```sh
./scripts/dev-sandbox.py init --seed          # 初始化沙箱并生成合成测试图库
./scripts/dev-sandbox.py backend              # 启动沙箱后端（127.0.0.1:18787）
./scripts/dev-sandbox.py desktop              # 启动隔离 XDG 数据的桌面窗口
./scripts/dev-sandbox.py reset                # 仅清空 runtime（DB/缓存），保留 settings/downloads/seed
./scripts/dev-sandbox.py reset --reset-all    # 清空整个沙箱目录并重建
```

沙箱脚本禁止写入或清理 `gallery-dl-backend/runtime/`、`gallery-dl-backend/config.json` 与外部图库目录。

## 构建与运行

在 `desktop/` 执行：

```sh
npm run build
npm run desktop:start
```

构建会更新 `backend/build/ldos-backend`、`desktop/dist` 和内嵌前端的 `desktop/build/linux-amd64/ldos`。沙箱直接运行编译好的文件。只改 Go 后端时可在 `desktop/` 运行 `npm run build:backend`。修改 OpenAPI 契约后，先在仓库根目录执行 `python3 scripts/export_openapi.py` 和 `npm --prefix desktop run api:gen`，再完整构建。源码模式仍需项目目录和配置，本机打标等功能另需 Python 环境。

品牌母版是 [`desktop/static/ldos.svg`](../desktop/static/ldos.svg)。`mark` 由两道 L 形套准边（`outer`、`inner`）和选中的金色样片（`proof`）组成，`wordmark` 是独立字标。启动画面和侧栏按这些 ID 引用图层，编辑时请保留 ID 和坐标系。改图后在 `desktop/` 执行 `npm run brand:generate`（需要 Playwright Chromium，也可设置 `LDOS_CHROMIUM_PATH`），同步提交生成的 `src-mygo/icon.svg`、`src-mygo/icon.png` 和 `static/favicon.png`，再执行 `npm run build`。普通构建不需要重新导图。

## 独立发行包

在干净工作区的仓库根目录执行。除源码构建工具外还需 `patchelf` 和 `zstd`，无头验收另需 Xvfb、xauth、D-Bus。

```sh
python3 scripts/desktop_release.py build
xvfb-run -a dbus-run-session -- python3 scripts/smoke-mygo-linux.py --bundle desktop/build/linux-amd64/*.tar.gz
```

已有图形会话可省去 `xvfb-run -a dbus-run-session --`。不带 `--bundle` 测的是源码路径，不能代替发行包验收。归档测试使用临时用户目录，解压后建集、导入、执行无权重精确去重，移动程序目录再运行，核对配置、数据和退出清理。另在目标机器上验证实际窗口、模型安装与推理、升级及导出。

[桌面发行工作流](../.github/workflows/desktop-release.yml)只面向 Linux x86_64。手动运行只上传已通过自动检查的候选包。人工验收后，把仓库 Actions 变量 `LDOS_RELEASE_APPROVED_SHA` 设为该提交的完整 SHA，再为同一提交推送新标签 `vX.Y.Z`。版本需与 `desktop/` 下的 `mygo.json`、`package.json` 和 `package-lock.json` 一致。标签运行会重新构建和验证，只发布本次运行通过检查的归档，不直接复用手动候选包。

## 测试

在仓库根目录运行：

```sh
(cd backend && go test -race -timeout 5m ./... && go vet ./...)
(cd desktop && npm test && npm run check)
.venv/bin/python -m pip install --require-hashes --only-binary=:all: -r requirements-test.txt
.venv/bin/python scripts/run-python-coverage.py dedup
.venv/bin/python -m unittest discover -s dedup/tests -v
python3 scripts/export_openapi.py --check
```

`gallery-dl-backend/` 仍是 Go 后端的配置和数据目录。Python 依赖组在仓库根目录的 `pyproject.toml` 中维护，使用 `./scripts/lock-dependencies.sh --check` 校验锁文件。`dedup` 覆盖率命令运行 `tests/` 下的全部测试，包括 OpenAPI 快照检查，覆盖率只统计 `dedup/dedup_*.py`。真实站点授权及模型效果需单独验证。

[本机体检、文字工具与修图暗房](assistant.md)可用隔离图库测试。常规浏览器测试使用模拟接口，黄金路径使用真实 Go 后端和本机服务替身，两组都无需真实 AI 账号。具体命令见 [E2E 回归说明](../desktop/e2e/README.md#本机体检文字工具与修图暗房)。

后端模块与运行边界见 [Go 后端 README](../backend/README.md)。
