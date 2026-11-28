#!/usr/bin/env bash
set -euo pipefail
umask 077

script_dir="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
root_dir="$(CDPATH= cd -- "$script_dir/.." && pwd)"
backend_dir="$root_dir/gallery-dl-backend"
backend_venv="$backend_dir/.venv"
dedup_venv="$root_dir/.venv"
model_dir="$root_dir/.models"
device="cpu"
python_cmd=""
proxy_mode="environment"
proxy_url=""
skip_models=1
tagger_torch=0
skip_mihomo=0
skip_submodule=0
executor_deps=auto
skip_dedup_deps=0

usage() {
    cat <<'EOF'
用法：./scripts/setup-linux.sh [选项]

  --device cpu|cuda       去重设备，Linux 无 GPU 部署使用 cpu（默认）
  --python PATH           显式使用自选 Python 3.11–3.14（默认下载发行锁中的解释器）
  --proxy URL             本次 git/pip/Mihomo/模型下载使用的 HTTP(S) 代理
  --no-proxy              明确关闭本次安装的全部代理环境变量
  --with-models           下载或校验 SSCD/DINOv2 权重
  --skip-models           不下载权重（默认）
  --tagger-torch          安装 CPU 版 Canary/PixAI 附加依赖
  --skip-mihomo           跳过 Mihomo 安装
  --with-executor-deps    安装可选 gallery-dl 执行器依赖（仅用于旧版手动目标兼容）
                          默认仅在已有 gallery-dl 源码时安装，不下载源码
  --skip-submodule        与 --with-executor-deps 一起使用时，仅使用已有 gallery-dl 源码
  --skip-executor-deps    不安装可选执行器依赖（venv 仍会检查/创建）
  --skip-dedup-deps       跳过去重依赖安装（venv 仍会检查/创建）
  -h, --help              显示帮助
EOF
}

fail_missing() {
    local name="$1"
    printf '错误：缺少系统依赖：%s\n' "$name" >&2
    printf 'Debian/Ubuntu：sudo apt install python3 python3-venv git curl ca-certificates gzip coreutils\n' >&2
    printf 'Arch Linux：sudo pacman -S python git curl ca-certificates gzip coreutils\n' >&2
    printf '另需 Go 1.27.3，并将 go 放入 PATH。\n' >&2
    printf '安装器不会自动运行 sudo。\n' >&2
    exit 1
}

proxy_description() {
    case "$proxy_mode" in
        explicit) printf '显式 --proxy（地址已隐藏）' ;;
        disabled) printf '已明确关闭' ;;
        environment)
            if [[ -n "${HTTPS_PROXY:-${https_proxy:-${HTTP_PROXY:-${http_proxy:-}}}}" ]]; then
                printf '继承环境变量（地址已隐藏）'
            else
                printf '环境未设置，直连'
            fi
            ;;
    esac
}

stage_failed() {
    local stage="$1"
    printf '\n错误：%s 阶段失败。\n' "$stage" >&2
    printf '安装下载代理：%s\n' "$(proxy_description)" >&2
    printf '模型缓存目录：%s\n' "$model_dir" >&2
    printf '修复网络或代理后，从仓库根目录重试同一条 setup-linux.sh 命令；已完成步骤会复用。\n' >&2
    exit 1
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --device)
            [[ $# -ge 2 ]] || { usage >&2; exit 2; }
            device="$2"
            shift 2
            ;;
        --python)
            [[ $# -ge 2 ]] || { usage >&2; exit 2; }
            python_cmd="$2"
            shift 2
            ;;
        --proxy)
            [[ $# -ge 2 && -n "$2" ]] || { usage >&2; exit 2; }
            proxy_mode="explicit"
            proxy_url="$2"
            shift 2
            ;;
        --no-proxy)
            proxy_mode="disabled"
            shift
            ;;
        --with-models) skip_models=0; shift ;;
        --skip-models) skip_models=1; shift ;;
        --tagger-torch) tagger_torch=1; shift ;;
        --skip-mihomo) skip_mihomo=1; shift ;;
        --skip-submodule) skip_submodule=1; shift ;;
        --with-executor-deps) executor_deps=required; shift ;;
        --skip-executor-deps|--skip-backend-deps) executor_deps=skip; shift ;;
        --skip-dedup-deps) skip_dedup_deps=1; shift ;;
        -h|--help) usage; exit 0 ;;
        *) printf '错误：未知选项：%s\n' "$1" >&2; usage >&2; exit 2 ;;
    esac
done

[[ "$device" == "cpu" || "$device" == "cuda" ]] || {
    printf '错误：--device 只能是 cpu 或 cuda。\n' >&2
    exit 2
}
[[ "$(uname -s)" == "Linux" ]] || {
    printf '错误：setup-linux.sh 仅支持 Linux。\n' >&2
    exit 1
}

case "$(uname -m)" in
    x86_64|amd64) ;;
    *)
        printf '错误：P1 已验证支持 Linux x86_64；当前架构 %s 尚未验证，停止安装。\n' "$(uname -m)" >&2
        exit 1
        ;;
esac

for command_name in go gzip chmod mkdir cp find; do
    command -v "$command_name" >/dev/null 2>&1 || fail_missing "$command_name"
done
if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
    fail_missing "curl 或 wget"
fi
if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
    fail_missing "sha256sum 或 shasum"
fi

case "$proxy_mode" in
    explicit)
        export HTTP_PROXY="$proxy_url" HTTPS_PROXY="$proxy_url"
        export http_proxy="$proxy_url" https_proxy="$proxy_url"
        export NO_PROXY="${NO_PROXY:-127.0.0.1,localhost}"
        export no_proxy="${no_proxy:-$NO_PROXY}"
        ;;
    disabled)
        unset HTTP_PROXY HTTPS_PROXY http_proxy https_proxy ALL_PROXY all_proxy
        export NO_PROXY="*" no_proxy="*"
        ;;
esac

if [[ $tagger_torch -eq 1 && "$device" != cpu ]]; then
    printf '错误：--tagger-torch 仅提供 CPU 锁。\n' >&2
    exit 1
fi
if [[ -z "$python_cmd" ]]; then
    command -v python3 >/dev/null || fail_missing python3
    python_cmd="$(python3 "$script_dir/managed-python.py")" || stage_failed "受管 Python"
fi
command -v "$python_cmd" >/dev/null || fail_missing "$python_cmd"
python_version="$("$python_cmd" -c 'import platform; print(platform.python_version())')"
"$python_cmd" -c 'import sys; sys.exit(not ((3, 11) <= sys.version_info < (3, 15)))' || {
    printf '错误：自选解释器须为 Python 3.11–3.14，当前为 %s。\n' "$python_version" >&2
    exit 1
}
base_python="$("$python_cmd" -I -c 'import sys; print(sys._base_executable)')"
for venv_path in "$backend_venv" "$dedup_venv"; do
    [[ -e "$venv_path" || -L "$venv_path" ]] || continue
    if [[ -L "$venv_path" || ! -f "$venv_path/pyvenv.cfg" ]] ||
       ! grep -iqx 'include-system-site-packages = false' "$venv_path/pyvenv.cfg" ||
       ! "$venv_path/bin/python" -I -c 'import os, sys; sys.exit(sys.prefix == sys.base_prefix or not os.path.samefile(sys._base_executable, sys.argv[1]))' "$base_python"; then
        printf '错误：现有环境 %s 与所选解释器不匹配或未隔离；请先移走该环境再重试。未覆盖。\n' "$venv_path" >&2
        exit 1
    fi
done
printf 'LDOS Linux 安装：device=%s，Python=%s，下载代理=%s\n' \
    "$device" "$python_version" "$(proxy_description)"

gallery_source="$root_dir/gallery-dl-codeberg/gallery_dl/__init__.py"
if [[ "$executor_deps" == required ]]; then
    if [[ $skip_submodule -eq 0 ]]; then
        command -v git >/dev/null 2>&1 || fail_missing git
        git -C "$root_dir" submodule update --init --recursive -- gallery-dl-codeberg || stage_failed "可选 gallery-dl submodule 初始化"
    fi
    if [[ ! -f "$gallery_source" ]]; then
        printf '错误：--with-executor-deps 需要完整的 gallery-dl 源码；请补全源码或移除 --skip-submodule 后重试。\n' >&2
        exit 1
    fi
elif [[ "$executor_deps" == auto && ! -f "$gallery_source" ]]; then
    printf '未找到 gallery-dl 源码；如需手动目标兼容，请使用 --with-executor-deps。\n'
    executor_deps=skip
fi

printf '构建 Go 业务后端（推荐 Go 1.27.3）。\n'
mkdir -p "$root_dir/backend/build"
(cd "$root_dir/backend" && CGO_ENABLED=0 go build -trimpath -o build/ldos-backend ./cmd/ldos-backend) || stage_failed "Go 后端构建"

for venv_path in "$backend_venv" "$dedup_venv"; do
    if [[ ! -x "$venv_path/bin/python" ]]; then
        printf '创建虚拟环境：%s\n' "$venv_path"
        "$python_cmd" -m venv "$venv_path" || stage_failed "venv 创建"
    else
        printf '复用虚拟环境：%s\n' "$venv_path"
    fi
done

backend_python="$backend_venv/bin/python"
dedup_python="$dedup_venv/bin/python"

if [[ "$executor_deps" != skip ]]; then
    "$backend_python" -m pip install --disable-pip-version-check --no-input \
        --require-hashes --only-binary=:all: \
        -r "$root_dir/desktop/release/requirements-executors.txt" || stage_failed "gallery-dl 执行器锁定依赖安装"
else
    printf '跳过可选 gallery-dl 执行器依赖安装。\n'
fi

if [[ $skip_dedup_deps -eq 0 ]]; then
    # Linux 服务器只保留 headless OpenCV，防止 GUI 与 headless wheel 同时提供 cv2。
    "$dedup_python" -m pip uninstall -y opencv-python opencv-contrib-python opencv-contrib-python-headless >/dev/null 2>&1 || true

    if [[ "$device" == "cpu" ]]; then
        cpu_clean="$("$dedup_python" - <<'PY'
import importlib.metadata as metadata
try:
    import torch
    import torchvision
    versions_ok = torch.__version__ == "2.11.0+cpu" and torchvision.__version__ == "0.26.0+cpu"
except Exception:
    versions_ok = False
names = {dist.metadata["Name"].lower() for dist in metadata.distributions() if dist.metadata.get("Name")}
forbidden = any(
    name.startswith("nvidia-")
    or name in {"triton", "pytorch-triton", "cuda-bindings", "cuda-pathfinder", "cuda-toolkit"}
    for name in names
)
print("1" if versions_ok and not forbidden else "0")
PY
)"
        if [[ "$cpu_clean" != "1" ]]; then
            mapfile -t cuda_packages < <("$dedup_python" - <<'PY'
import importlib.metadata as metadata
names = sorted({dist.metadata["Name"] for dist in metadata.distributions() if dist.metadata.get("Name")})
for name in names:
    if name.lower().startswith("nvidia-") or name.lower() in {
        "torch", "torchvision", "triton", "pytorch-triton",
        "cuda-bindings", "cuda-pathfinder", "cuda-toolkit",
    }:
        print(name)
PY
)
            if [[ ${#cuda_packages[@]} -gt 0 ]]; then
                "$dedup_python" -m pip uninstall -y "${cuda_packages[@]}" || stage_failed "CUDA 依赖清理"
            fi
        fi
        cpu_lock="$root_dir/requirements-dedup-cpu.txt"
        [[ $tagger_torch -eq 0 ]] || cpu_lock="$root_dir/requirements-tagger-cpu.txt"
        "$dedup_python" -m pip install --disable-pip-version-check --no-input \
            --require-hashes --only-binary=:all: \
            -r "$cpu_lock" || stage_failed "CPU 锁定依赖安装"
    else
        "$dedup_python" -m pip install --disable-pip-version-check --no-input \
            --require-hashes --only-binary=:all: \
            -r "$root_dir/requirements-dedup-cuda.txt" || stage_failed "CUDA 锁定依赖安装"
    fi
else
    printf '跳过去重依赖安装。\n'
fi

if [[ "$device" == "cpu" && $skip_dedup_deps -eq 0 ]]; then
    "$dedup_python" - <<'PY' || stage_failed "CPU 环境校验"
import importlib.metadata as metadata
import torch
import torchvision
names = sorted({dist.metadata["Name"].lower() for dist in metadata.distributions() if dist.metadata.get("Name")})
forbidden = [
    name for name in names
    if name.startswith("nvidia-")
    or name in {"triton", "pytorch-triton", "cuda-bindings", "cuda-pathfinder", "cuda-toolkit"}
]
if torch.__version__ != "2.11.0+cpu":
    raise SystemExit(f"需要 torch 2.11.0+cpu，实际为 {torch.__version__}")
if torchvision.__version__ != "0.26.0+cpu":
    raise SystemExit(f"需要 torchvision 0.26.0+cpu，实际为 {torchvision.__version__}")
if torch.cuda.is_available():
    raise SystemExit("CPU 安装中 torch.cuda.is_available() 意外为 true")
if forbidden:
    raise SystemExit("CPU 安装残留 CUDA/NVIDIA/Triton 包：" + ", ".join(forbidden))
if "opencv-python-headless" not in names:
    raise SystemExit("CPU 安装缺少 opencv-python-headless")
if any(name in names for name in {"opencv-python", "opencv-contrib-python", "opencv-contrib-python-headless"}):
    raise SystemExit("CPU 安装混入非目标 OpenCV wheel")
print(f"CPU PyTorch 校验通过：torch={torch.__version__}, torchvision={torchvision.__version__}, cuda=false")
PY
fi

ensure_private_dir() {
    local path="$1"
    [[ ! -L "$path" ]] || {
        printf '错误：应用管理目录不能是符号链接：%s\n' "$path" >&2
        exit 1
    }
    mkdir -p -- "$path"
    [[ ! -L "$path" ]] || {
        printf '错误：应用管理目录创建后变成符号链接：%s\n' "$path" >&2
        exit 1
    }
    chmod 0700 -- "$path"
}
for managed_dir in \
    "$backend_dir/runtime" \
    "$backend_dir/runtime/downloads" \
    "$backend_dir/runtime/logs" \
    "$backend_dir/runtime/proxy" \
    "$backend_dir/credentials" \
    "$backend_dir/credentials/managed" \
    "$model_dir"; do
    ensure_private_dir "$managed_dir"
done

repair_private_tree() {
    local path="$1"
    [[ -d "$path" ]] || return 0
    # -P 不跟随链接；Chromium Profile 可包含合法 Singleton* 链接，既不报错也不 chmod 目标。
    find -P "$path" -type d -exec chmod 0700 {} +
    find -P "$path" -type f -exec chmod 0600 {} +
}
# 只修复项目明确管理的元数据、凭据与模型缓存；runtime/downloads 及用户外部输出不递归 chmod。
repair_private_tree "$backend_dir/runtime/logs"
repair_private_tree "$backend_dir/runtime/proxy"
repair_private_tree "$backend_dir/runtime/reviews"
repair_private_tree "$backend_dir/credentials"
repair_private_tree "$model_dir"
for sensitive_file in \
    "$backend_dir/runtime/backend.sqlite3" \
    "$backend_dir/runtime/backend.sqlite3-wal" \
    "$backend_dir/runtime/backend.sqlite3-shm" \
    "$model_dir/embeddings.sqlite3" \
    "$model_dir/embeddings.sqlite3-wal" \
    "$model_dir/embeddings.sqlite3-shm" \
    "$model_dir/sscd_disc_mixup.torchscript.pt" \
    "$model_dir/torch/hub/checkpoints/dinov2_vits14_pretrain.pth"; do
    [[ ! -L "$sensitive_file" ]] || {
        printf '错误：应用管理敏感文件不能是符号链接：%s\n' "$sensitive_file" >&2
        exit 1
    }
    [[ ! -f "$sensitive_file" ]] || chmod 0600 -- "$sensitive_file"
done

if [[ $skip_mihomo -eq 0 ]]; then
    mihomo_args=()
    [[ "$proxy_mode" == "explicit" ]] && mihomo_args+=(--proxy "$proxy_url")
    [[ "$proxy_mode" == "disabled" ]] && mihomo_args+=(--no-proxy)
    "$backend_dir/scripts/install_mihomo.sh" "${mihomo_args[@]}" || stage_failed "Mihomo 下载/校验"
else
    printf '跳过 Mihomo 安装。\n'
fi

config_path="$backend_dir/config.json"
[[ ! -L "$config_path" ]] || {
    printf '错误：配置文件不能是符号链接：%s\n' "$config_path" >&2
    exit 1
}
if [[ ! -e "$config_path" ]]; then
    "$backend_python" - "$backend_dir/config.example.json" "$config_path" "$backend_python" "$dedup_python" "$device" <<'PY' || stage_failed "配置生成"
import json
import os
import sys
from pathlib import Path

example, destination, backend_python, dedup_python, device = sys.argv[1:]
data = json.loads(Path(example).read_text(encoding="utf-8"))
data["gallery"]["python_executable"] = os.path.abspath(backend_python)
# 安装下载代理与项目抓取代理池不同；允许配置节点源后手动启动，默认不自动启动。
data["proxy"]["enabled"] = True
data["proxy"]["auto_start"] = False
data["proxy"]["transport_core_binary"] = "bin/proxy-core"
data["dedup"]["enabled"] = True
data["dedup"]["python_executable"] = os.path.relpath(
    os.path.abspath(dedup_python),
    start=Path(destination).parent,
)
data["dedup"]["model_dir"] = "../.models"
data["dedup"]["device"] = device
path = Path(destination)
flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
fd = os.open(path, flags, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as handle:
    json.dump(data, handle, ensure_ascii=False, indent=2)
    handle.write("\n")
PY
    printf '已创建配置：%s（项目抓取代理池默认手动启动，未写入安装代理）\n' "$config_path"
else
    printf '保留已有配置，不覆盖：%s\n' "$config_path"
fi
chmod 0600 "$config_path"

if [[ $skip_models -eq 0 ]]; then
    export TORCH_HOME="$model_dir/torch"
    "$dedup_python" "$root_dir/dedup/dedup_core.py" --prepare-models \
        --model-dir "$model_dir" --device "$device" || stage_failed "SSCD/DINOv2 模型下载与校验"
else
    printf '未请求模型下载；可在应用中安装或重跑时添加 --with-models。\n'
fi

printf '\n安装步骤完成。运行快速诊断：\n  ./scripts/doctor.sh\n启动服务：\n  ./scripts/run.sh\n'
