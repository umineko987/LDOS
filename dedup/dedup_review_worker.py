from __future__ import annotations

import argparse
from contextlib import ExitStack
import hashlib
import importlib.util
import json
import math
import os
import sys
import time
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path
from typing import Any

from dedup_resources import build_resource_profile, configure_process_resources


WORKSPACE_DIR = Path(__file__).resolve().parent
DEFAULT_CORE_SCRIPT = WORKSPACE_DIR / "dedup_core.py"
DEFAULT_MODEL_DIR = WORKSPACE_DIR / ".models"
IMAGE_EXTENSIONS = {".png", ".jpg", ".jpeg", ".bmp", ".webp", ".tif", ".tiff", ".gif"}


class UnionFind:
    def __init__(self, values: list[str]) -> None:
        self.parent = {value: value for value in values}

    def find(self, value: str) -> str:
        parent = self.parent[value]
        if parent != value:
            self.parent[value] = self.find(parent)
        return self.parent[value]

    def union(self, first: str, second: str) -> None:
        first_root = self.find(first)
        second_root = self.find(second)
        if first_root != second_root:
            self.parent[second_root] = first_root


def normalized_path(value: str | os.PathLike[str]) -> str:
    return os.path.normcase(os.path.abspath(os.fspath(value)))


def find_review_images(root: Path) -> list[str]:
    images: list[str] = []
    for current_root, directories, files in os.walk(root):
        # 与核心脚本 find_images 一致：跳过 duplicates/keep 产物目录，避免已淘汰图重新入组
        directories[:] = [
            name for name in directories
            if name.lower() not in {"duplicates", "keep", ".ldos", "trash", "trashed"}
            and not name.lower().startswith(".ldos-")
            and not os.path.islink(os.path.join(current_root, name))
        ]
        for name in files:
            path = os.path.join(current_root, name)
            if Path(name).suffix.lower() in IMAGE_EXTENSIONS and not os.path.islink(path):
                images.append(path)
    return sorted(images, key=normalized_path)


def stable_id(*parts: str) -> str:
    digest = hashlib.sha256()
    for part in parts:
        digest.update(part.encode("utf-8", "surrogatepass"))
        digest.update(b"\0")
    return digest.hexdigest()[:32]


def json_value(value: Any) -> Any:
    if value is None or isinstance(value, (str, bool, int)):
        return value
    if isinstance(value, float):
        return value if math.isfinite(value) else None
    if isinstance(value, dict):
        return {str(key): json_value(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [json_value(item) for item in value]
    item = getattr(value, "item", None)
    if callable(item):
        return json_value(item())
    return str(value)


def load_core(script_path: Path):
    if not script_path.is_file():
        raise FileNotFoundError(f"去重核心脚本不存在: {script_path}")
    spec = importlib.util.spec_from_file_location("dedup_review_core", script_path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"加载去重核心脚本失败: {script_path}")
    sys.path.insert(0, str(script_path.parent))
    try:
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        # 核心在分析阶段才惰性 import dedup_models，趁核心目录还在 sys.path 先预导入缓存；
        # 依赖缺失时不在此报错，留给核心惰性导入处的友好提示
        try:
            import dedup_models  # noqa: F401
        except ImportError:
            pass
        return module
    finally:
        try:
            sys.path.remove(str(script_path.parent))
        except ValueError:
            pass


def relative_image_path(root: Path, path: str) -> str:
    resolved = Path(path).resolve()
    if resolved == root or not resolved.is_relative_to(root):
        raise ValueError(f"图片路径超出批次目录: {resolved}")
    return resolved.relative_to(root).as_posix()


def public_image_info(info: dict[str, Any], root: Path, inputs: dict[str, dict[str, Any]] | None = None) -> dict[str, Any]:
    selected = inputs[normalized_path(info["path"])] if inputs is not None else None
    relative_path = selected["relative_path"] if selected else relative_image_path(root, info["path"])
    fields = (
        "file_hash",
        "pixel_hash",
        "w",
        "h",
        "ext",
        "format",
        "size",
        "frames",
        "has_transparency",
        "icc_profile_hash",
        "bit_depth",
        "lossless",
        "sharpness",
        "blockiness",
        "noise_sigma",
        "jpeg_quality",
        "jpeg_quality_error",
        "jpeg_quant_mean",
    )
    metadata = {field: json_value(info.get(field)) for field in fields}
    if info.get("classifications"):
        metadata["classifications"] = info["classifications"]
    return {
        "id": selected["asset_id"] if selected else stable_id(relative_path, str(info.get("file_hash") or "")),
        "relative_path": relative_path,
        "readable": True,
        "metadata": metadata,
    }


def unreadable_image_info(path: str, root: Path, core: Any, inputs: dict[str, dict[str, Any]] | None = None) -> dict[str, Any]:
    selected = inputs[normalized_path(path)] if inputs is not None else None
    relative_path = selected["relative_path"] if selected else relative_image_path(root, path)
    try:
        size = Path(path).stat().st_size
    except OSError:
        size = 0
    try:
        file_hash = core.file_sha256(path)
    except OSError:
        file_hash = ""
    return {
        "id": selected["asset_id"] if selected else stable_id(relative_path, file_hash),
        "relative_path": relative_path,
        "readable": False,
        "metadata": {
            "file_hash": file_hash,
            "size": size,
            "format": Path(path).suffix.lstrip(".").upper(),
            "read_error": "图片解码或特征提取失败",
        },
    }


def build_manifest(
    root: Path,
    image_paths: list[str],
    image_infos: list[dict[str, Any]],
    auto_groups: list[dict[str, Any]],
    review_groups: list[list[dict[str, Any]]],
    core: Any,
    *, inputs: dict[str, dict[str, Any]] | None = None,
    filtered_items: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    root = root.resolve()
    all_info_by_path = {normalized_path(info["path"]): info for info in image_infos}
    automatic_groups: list[dict[str, Any]] = []
    automatic_rejected_paths: set[str] = set()

    for group in auto_groups:
        kind = str(group.get("kind") or "")
        if kind not in {"exact", "compression"}:
            raise ValueError(f"未知的自动去重组类型: {kind}")
        winner_key = normalized_path(group["winner"]["path"])
        winner_info = all_info_by_path.get(winner_key)
        if winner_info is None:
            raise ValueError("自动去重组的保留图不在扫描结果中")
        rejected_items = []
        for member in group.get("members", []):
            key = normalized_path(member["path"])
            if key == winner_key:
                continue
            info = all_info_by_path.get(key)
            if info is None:
                raise ValueError("自动去重组包含扫描结果之外的图片")
            if key in automatic_rejected_paths:
                raise ValueError("图片重复出现在多个自动去重组中")
            automatic_rejected_paths.add(key)
            item = public_image_info(info, root, inputs)
            item["recommended"] = False
            item["review_metrics"] = None
            rejected_items.append(item)
        if not rejected_items:
            continue
        winner = public_image_info(winner_info, root, inputs)
        winner["recommended"] = True
        winner["review_metrics"] = None
        label = "L0-完全相同" if kind == "exact" else "L1-压缩同源"
        group_id = stable_id(
            "automatic",
            kind,
            winner["id"],
            *(item["id"] for item in sorted(rejected_items, key=lambda item: item["id"])),
        )
        automatic_groups.append(
            {
                "id": group_id,
                "kind": kind,
                "match_levels": [label],
                "reason": str(group.get("reason") or ""),
                "winner": winner,
                "rejected_items": rejected_items,
            }
        )

    filtered = []
    filtered_paths: set[str] = set()
    for exclusion in filtered_items or []:
        key = normalized_path(exclusion["image"]["path"])
        if key not in all_info_by_path or key in automatic_rejected_paths or key in filtered_paths:
            raise ValueError("自动过滤图片不在幸存选区或重复处理")
        if exclusion.get("reason") not in {"filter_character"}:
            raise ValueError("自动过滤原因无效")
        filtered_paths.add(key)
        item = public_image_info(all_info_by_path[key], root, inputs)
        filtered.append({**item, "recommended": False, "review_metrics": None, "reason": exclusion["reason"]})

    info_by_path = {
        key: info
        for key, info in all_info_by_path.items()
        if key not in automatic_rejected_paths and key not in filtered_paths
    }
    union_find = UnionFind(list(info_by_path))
    relations: list[tuple[list[str], set[str]]] = []
    metrics_by_path: dict[str, dict[str, Any]] = {}

    def connect(paths: list[str], labels: set[str]) -> None:
        keys = [normalized_path(path) for path in paths if normalized_path(path) in info_by_path]
        if len(keys) < 2:
            return
        first = keys[0]
        for key in keys[1:]:
            union_find.union(first, key)
        relations.append((keys, labels))

    for group in review_groups:
        labels = {
            str(metrics.get("candidate_level"))
            for member in group
            if (metrics := member.get("review_metrics")) and metrics.get("candidate_level")
        }
        connect([member["path"] for member in group], labels or {"L1/L2-人工候选"})
        for member in group:
            metrics = member.get("review_metrics")
            if metrics:
                metrics_by_path[normalized_path(member["path"])] = json_value(metrics)

    components: dict[str, list[str]] = defaultdict(list)
    for key in info_by_path:
        components[union_find.find(key)].append(key)

    relation_labels: dict[str, set[str]] = defaultdict(set)
    for keys, labels in relations:
        relation_labels[union_find.find(keys[0])].update(labels)

    groups: list[dict[str, Any]] = []
    for component_root, keys in components.items():
        infos = [info_by_path[key] for key in keys]
        winner, reason = core.choose_quality_winner(infos)
        winner_key = normalized_path(winner["path"])
        items = []
        for key in keys:
            item = public_image_info(info_by_path[key], root, inputs)
            item["recommended"] = key == winner_key
            item["review_metrics"] = metrics_by_path.get(key)
            items.append(item)
        items.sort(key=lambda item: (not item["recommended"], item["relative_path"].casefold()))
        group_id = stable_id(*(item["id"] for item in sorted(items, key=lambda item: item["id"])))
        groups.append(
            {
                "id": group_id,
                "kind": "duplicate" if len(items) > 1 else "single",
                "match_levels": sorted(relation_labels.get(component_root, set())),
                "reason": reason,
                "items": items,
            }
        )

    valid_paths = set(all_info_by_path)
    for path in image_paths:
        if normalized_path(path) in valid_paths:
            continue
        item = unreadable_image_info(path, root, core, inputs)
        groups.append(
            {
                "id": stable_id("unreadable", item["id"]),
                "kind": "unreadable",
                "match_levels": [],
                "reason": "图片读取失败",
                "items": [{**item, "recommended": False, "review_metrics": None}],
            }
        )

    kind_order = {"duplicate": 0, "unreadable": 1, "single": 2}
    groups.sort(
        key=lambda group: (
            kind_order.get(group["kind"], 9),
            group["items"][0]["relative_path"].casefold(),
        )
    )
    for ordinal, group in enumerate(groups, 1):
        group["ordinal"] = ordinal
        for item_ordinal, item in enumerate(group["items"], 1):
            item["ordinal"] = item_ordinal

    automatic_groups.sort(
        key=lambda group: (
            group["kind"],
            group["winner"]["relative_path"].casefold(),
        )
    )
    for ordinal, group in enumerate(automatic_groups, 1):
        group["ordinal"] = ordinal
        group["winner"]["ordinal"] = 1
        group["rejected_items"].sort(
            key=lambda item: item["relative_path"].casefold()
        )
        for item_ordinal, item in enumerate(group["rejected_items"], 1):
            item["ordinal"] = item_ordinal

    filtered.sort(key=lambda item: item["relative_path"].casefold())
    for ordinal, item in enumerate(filtered, 1):
        item["ordinal"] = ordinal

    return {
        "schema_version": 2,
        "root": str(root),
        "generated_at": time.time(),
        "counts": {
            "images": len(image_paths),
            "review_images": sum(len(group["items"]) for group in groups),
            "groups": len(groups),
            "duplicate_groups": sum(group["kind"] == "duplicate" for group in groups),
            "single_groups": sum(group["kind"] == "single" for group in groups),
            "unreadable_images": sum(group["kind"] == "unreadable" for group in groups),
            "automatic_groups": len(automatic_groups),
            "filtered_images": len(filtered),
            "automatic_rejected_images": len(filtered) + sum(
                len(group["rejected_items"]) for group in automatic_groups
            ),
        },
        "auto_groups": automatic_groups,
        "filtered_items": filtered,
        "groups": groups,
    }


def write_manifest(path: Path, manifest: dict[str, Any]) -> None:
    path = path.absolute()
    for candidate in (*reversed(path.parents), path):
        if candidate.is_symlink():
            raise ValueError("审核清单路径不能包含符号链接")
    parent_existed = path.parent.exists()
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    # 只收紧由 worker 新建的专用目录；已有外部父目录保持用户权限策略。
    if not parent_existed:
        path.parent.chmod(0o700)
    temporary = path.with_name(f".{path.name}.{os.getpid()}.tmp")
    if temporary.is_symlink():
        raise ValueError("审核清单临时路径不能是符号链接")
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | int(getattr(os, "O_NOFOLLOW", 0))
    created = False
    try:
        descriptor = os.open(temporary, flags, 0o600)
        created = True
        with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
            json.dump(
                manifest,
                handle,
                ensure_ascii=False,
                separators=(",", ":"),
                allow_nan=False,
            )
        if any(candidate.is_symlink() for candidate in (*reversed(path.parents), path)):
            raise ValueError("审核清单路径不能包含符号链接")
        os.replace(temporary, path)
        created = False
        path.chmod(0o600)
    finally:
        if created:
            temporary.unlink(missing_ok=True)

def analyze_with_filters(core: Any, image_infos: list[dict[str, Any]], core_args: Any,
                         config: dict[str, Any] | None, references: list[Any]) -> tuple[list, list, list]:
    if config is None:
        automatic, candidates = core.analyze_images(image_infos, core_args) if image_infos else ([], [])
        return automatic, candidates, []
    import review_filters
    options = config["options"]
    try:
        if options["filter_character"] and not references:
            raise review_filters.FilterConfigurationError("filter_reference_required", "角色过滤必须指定有效参考图")
        filter_models = review_filters.require_filter_capabilities(options, getattr(core_args, "model_dir", None))
        import copy
        basic_args = copy.copy(core_args)
        # An unavailable SSCD must never relax the strict automatic compression gate.
        basic_args.no_auto_compression = basic_args.no_auto_compression or basic_args.no_sscd
        explicit_exact = options.get("exact_dedup")
        explicit_compression = options.get("compression_dedup")
        if explicit_compression is True and basic_args.no_sscd:
            raise review_filters.FilterConfigurationError(
                "sscd_required",
                "启用压缩同源自动去重需要 SSCD 模型，当前 SSCD 已禁用或不可用",
            )
        if explicit_exact is None and explicit_compression is None:
            exact_dedup = bool(options.get("basic_dedup", False))
            compression_dedup = bool(options.get("basic_dedup", False)) and not basic_args.no_sscd
        else:
            exact_dedup = bool(options.get("basic_dedup", False)) if explicit_exact is None else bool(explicit_exact)
            compression_dedup = bool(options.get("basic_dedup", False)) if explicit_compression is None else bool(explicit_compression)
        if not any(options[key] for key in ("filter_monochrome", "filter_sketch", "filter_character")):
            automatic, candidates = core.analyze_images(
                image_infos,
                basic_args,
                basic_dedup=bool(exact_dedup or compression_dedup),
                exact_dedup=exact_dedup,
                compression_dedup=compression_dedup,
                similarity_groups=options["similarity_groups"],
            ) if image_infos else ([], [])
            return automatic, candidates, []
        automatic = []
        if (exact_dedup or compression_dedup) and image_infos:
            automatic, _ = core.analyze_images(
                image_infos,
                basic_args,
                basic_dedup=bool(exact_dedup or compression_dedup),
                exact_dedup=exact_dedup,
                compression_dedup=compression_dedup,
                similarity_groups=False,
                release_arrays=False,
            )
        rejected = {normalized_path(member["path"]) for group in automatic for member in group["members"]
                    if normalized_path(member["path"]) != normalized_path(group["winner"]["path"])}
        survivors = [info for info in image_infos if normalized_path(info["path"]) not in rejected]
        filtered = review_filters.filter_images(
            survivors, options, references if options["filter_character"] else [],
            models=filter_models, open_image=getattr(getattr(core, "Image", None), "open", None),
        )
        filtered_paths = {normalized_path(item["image"]["path"]) for item in filtered}
        survivors = [info for info in survivors if normalized_path(info["path"]) not in filtered_paths]
        candidates = []
        if options["similarity_groups"] and survivors:
            _, candidates = core.analyze_images(
                survivors,
                core_args,
                basic_dedup=False,
                exact_dedup=False,
                compression_dedup=False,
            )
        return automatic, candidates, filtered
    finally:
        # Includes rejected/filtered inputs and paths that never reach phase two.
        core.release_image_arrays(image_infos)



def main() -> int:
    os.umask(0o077)
    started_at = time.perf_counter()
    parser = argparse.ArgumentParser(description="为聚合爬图批次生成 L0-L2 全图片审核清单")
    parser.add_argument("root", type=Path, nargs="?", help="旧批次图片根目录")
    parser.add_argument("--input", type=Path, help="图库审核已选实际文件 JSON（不扫描公共父目录）")
    parser.add_argument("--output", type=Path, required=True, help="审核清单 JSON 输出路径")
    parser.add_argument("--core-script", type=Path, default=DEFAULT_CORE_SCRIPT)
    parser.add_argument("--model-dir", type=Path, default=DEFAULT_MODEL_DIR)
    parser.add_argument("--device", choices=("auto", "cpu", "cuda"), default="auto")
    parser.add_argument("--workers", type=int, default=0, help="0=按设备与 CPU 数量选择")
    parser.add_argument("--torch-threads", type=int, default=0, help="0=按设备选择")
    parser.add_argument("--torch-interop-threads", type=int, default=0, help="0=按设备选择")
    parser.add_argument("--deep-batch-size", type=int, default=0, help="0=按设备选择")
    parser.add_argument("--neighbor-block-size", type=int, default=0, help="0=按设备选择")
    parser.add_argument("--no-sscd", action="store_true")
    parser.add_argument("--no-dino", action="store_true")
    args = parser.parse_args()

    with ExitStack() as stack:
        return run_analysis(args, started_at, stack)


def run_analysis(args: Any, started_at: float, stack: ExitStack) -> int:
    selection = json.loads(args.input.read_text(encoding="utf-8")) if args.input else None
    inputs = None
    reference_handles = []
    original_paths = {}
    if selection is not None:
        inputs = {}
        roots = {}
        held_images = {}
        for is_reference, image in ([(False, item) for item in selection["images"]]
                                    + [(True, item) for item in selection.get("references", [])]):
            path = Path(image["root_path"]) / image["relative_path"]
            # Backend owns selection. Still reject links/traversal before opening any model input.
            relative = Path(image["relative_path"])
            if relative.is_absolute() or ".." in relative.parts:
                raise ValueError("图库图片路径无效")
            cursor = Path(image["root_path"])
            for part in ("", *relative.parts):
                cursor = cursor / part
                if cursor.is_symlink() or (hasattr(cursor, "is_junction") and cursor.is_junction()):
                    raise ValueError("图库图片路径包含链接")
            if not path.is_file():
                raise ValueError("图库图片不存在")
            from review_safe_paths import SafeSourceRoot, held_file_disk_version
            safe = roots.get(image["source_id"])
            if safe is None:
                safe = roots[image["source_id"]] = stack.enter_context(SafeSourceRoot(image["root_path"]))
            if list(safe.root_identity()) != image["root_identity"]:
                raise ValueError("图库审核图片已变化")
            handle = stack.enter_context(safe.open_binary(image["relative_path"]))
            if held_file_disk_version(handle) != image["disk_version"]:
                raise ValueError("图库审核图片已变化")
            if is_reference:
                reference_handles.append(handle)
                continue
            original_path = path
            version = image.get("version")
            if version is not None:
                # Keep the logical source path for grouping and manual decisions.
                # Open the approved pixels from the separate, held private root.
                digest = version["sha256"]
                if len(digest) != 64 or any(ch not in "0123456789abcdef" for ch in digest):
                    raise ValueError("私有图片哈希无效")
                key = ("private", version["root"])
                private = roots.get(key)
                if private is None:
                    private = roots[key] = stack.enter_context(SafeSourceRoot(version["root"]))
                if list(private.root_identity()) != version["identity"]:
                    raise ValueError("私有图片目录已变化")
                handle = stack.enter_context(private.open_binary(digest + ".png"))
                if held_file_disk_version(handle) != version["disk_version"]:
                    raise ValueError("私有图片已变化")
                path = Path(version["root"]) / (digest + ".png")
                original_path = original_path.with_suffix(".png")
            # Linux models open a held inode, not a mutable directory path.
            if os.name == "posix" and Path("/proc/self/fd").is_dir():
                path = Path(f"/proc/self/fd/{handle.fileno()}")
            key = normalized_path(path)
            held_images[key] = handle
            original_paths[key] = original_path
            if key in inputs:
                raise ValueError("图库审核图片路径重复")
            inputs[key] = {"asset_id": image["asset_id"], "relative_path": image["source_id"] + "/" + image["relative_path"]}
        if not inputs:
            raise ValueError("图库审核图片为空")
        root = Path(selection["images"][0]["root_path"])
    elif args.root:
        root = args.root.resolve()
    else:
        raise ValueError("必须指定 root 或 --input")
    if not root.is_dir():
        raise ValueError(f"批次图片目录不存在: {root}")
    resource_values = {
        "--workers": (args.workers, 64),
        "--torch-threads": (args.torch_threads, 128),
        "--torch-interop-threads": (args.torch_interop_threads, 16),
        "--deep-batch-size": (args.deep_batch_size, 128),
        "--neighbor-block-size": (args.neighbor_block_size, 8192),
    }
    for name, (value, maximum) in resource_values.items():
        if not 0 <= value <= maximum:
            raise ValueError(f"{name} 必须是 0（自动）或 1..{maximum}")

    profile = build_resource_profile(
        args.device,
        workers=args.workers,
        torch_threads=args.torch_threads,
        torch_interop_threads=args.torch_interop_threads,
        deep_batch_size=args.deep_batch_size,
        neighbor_block_size=args.neighbor_block_size,
    )
    actual_resources = configure_process_resources(profile)
    print(
        "去重资源参数："
        f"device={args.device}, workers={profile.workers}, "
        f"batch={profile.deep_batch_size}, torch={actual_resources.get('torch_threads') or '原有默认'}, "
        f"interop={actual_resources.get('torch_interop_threads') or '原有默认'}, "
        f"neighbor_block={profile.neighbor_block_size}",
        flush=True,
    )

    core = load_core(args.core_script.resolve())
    if inputs is not None and not (os.name == "posix" and Path("/proc/self/fd").is_dir()):
        # Without /proc (including Windows), feed held bytes to the same core/model readers.
        # No copied input directory and no later reopening of mutable source paths.
        import builtins
        import io
        import threading
        reader_lock = threading.Lock()
        original_image_open = core.Image.open
        def selected_open(path, *args, **kwargs):
            handle = held_images.get(normalized_path(path))
            if handle is None:
                return builtins.open(path, *args, **kwargs)
            with reader_lock:
                handle.seek(0)
                return io.BytesIO(handle.read())
        def selected_image_open(path, *args, **kwargs):
            if isinstance(path, (str, os.PathLike)) and normalized_path(path) in held_images:
                path = selected_open(path)
            return original_image_open(path, *args, **kwargs)
        core.open = selected_open
        core.Image.open = selected_image_open
        stack.callback(setattr, core.Image, "open", original_image_open)
    core_arguments = [
        str(root),
        "--no-gui",
        "--dry-run",
        "--model-dir",
        str(args.model_dir.resolve()),
        "--device",
        args.device,
        "--workers",
        str(profile.workers),
        "--torch-threads",
        str(profile.torch_threads or 0),
        "--torch-interop-threads",
        str(profile.torch_interop_threads or 0),
        "--deep-batch-size",
        str(profile.deep_batch_size),
        "--neighbor-block-size",
        str(profile.neighbor_block_size),
    ]
    if args.no_sscd:
        core_arguments.append("--no-sscd")
    if args.no_dino:
        core_arguments.append("--no-dino")
    core_parser = core.build_argument_parser()
    core_args = core_parser.parse_args(core_arguments)
    core_args.model_decode_workers = profile.model_decode_workers
    core.validate_args(core_parser, core_args)

    scan_started = time.perf_counter()
    image_paths = sorted(inputs) if inputs is not None else find_review_images(root)
    scan_elapsed = time.perf_counter() - scan_started
    preprocess_started = time.perf_counter()
    image_infos: list[dict[str, Any]] = []
    with ThreadPoolExecutor(max_workers=profile.workers) as executor:
        futures = {executor.submit(core.get_image_info, path): path for path in image_paths}
        for future in as_completed(futures):
            result = future.result()
            if result is not None:
                if inputs is not None:
                    original_path = original_paths[normalized_path(futures[future])]
                    result["ext"] = original_path.suffix.lower()
                    result["logical_path"] = normalized_path(original_path)
                image_infos.append(result)

    image_infos.sort(key=lambda info: normalized_path(info.get("logical_path", info["path"])))
    preprocess_elapsed = time.perf_counter() - preprocess_started
    analysis_started = time.perf_counter()
    references = []
    if selection is not None and (selection.get("filter_config") or {}).get("options", {}).get("filter_character"):
        from PIL import Image
        for handle in reference_handles:
            handle.seek(0)
            with Image.open(handle) as reference:
                if getattr(reference, "n_frames", 1) != 1:
                    from review_filters import FilterConfigurationError
                    raise FilterConfigurationError("filter_reference_invalid", "角色参考图必须是可解码的静态图片")
                from review_filter_models import rgb_image
                references.append(rgb_image(reference))
    auto_groups, review_groups, filtered = analyze_with_filters(
        core, image_infos, core_args, selection.get("filter_config") if selection is not None else None, references,
    )
    analysis_elapsed = time.perf_counter() - analysis_started
    manifest_started = time.perf_counter()
    manifest = build_manifest(root, image_paths, image_infos, auto_groups, review_groups, core, inputs=inputs, filtered_items=filtered)
    if selection is not None:
        manifest.pop("root")
        manifest["schema_version"] = 3
        manifest["review_id"] = selection["review_id"]
        manifest["filter_config"] = selection.get("filter_config")
    manifest_elapsed = time.perf_counter() - manifest_started
    actual_device = args.device
    if not args.no_sscd or not args.no_dino:
        from dedup_models import resolve_device

        actual_device = resolve_device(args.device)
    try:
        import torch

        actual_resources["torch_threads"] = int(torch.get_num_threads())
        actual_resources["torch_interop_threads"] = int(torch.get_num_interop_threads())
    except ImportError:
        pass
    timings = {
        "scan": round(scan_elapsed, 6),
        "preprocess": round(preprocess_elapsed, 6),
        "analysis": round(analysis_elapsed, 6),
        "manifest_build": round(manifest_elapsed, 6),
        "total_before_write": round(time.perf_counter() - started_at, 6),
    }
    manifest["analysis"] = {
        "device": actual_device,
        "configured_device": args.device,
        "models": {
            "sscd": not args.no_sscd,
            "dinov2": not args.no_dino,
        },
        "resources": actual_resources,
        "timings_seconds": timings,
    }
    write_manifest(args.output.absolute(), manifest)
    print(
        "审核清单完成: "
        f"{manifest['counts']['images']} 张图片, "
        f"严格自动淘汰 {manifest['counts']['automatic_rejected_images']} 张, "
        f"{manifest['counts']['duplicate_groups']} 个人工重复组; "
        f"分析 {timings['analysis']:.3f}s，总计 {timings['total_before_write']:.3f}s"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
