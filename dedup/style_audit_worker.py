"""角色与画风视觉审计 worker（复用现有 CCIP 模型，零新增模型依赖）。

支持两种模式：
1. ``same_face_audit``（Style LoRA 反向 CCIP 同脸/OC 污染审计）：
   对数据集图片提取 CCIP 特征（超 1500 张时确定性分层抽样），通过官方学习度量
   ``FilterModels.distance_matrix`` 计算两两距离，在保守同角色阈值下执行平均链层次聚类，
   输出高频重复角色簇、最大簇占比与集中度风险（low / moderate / high）。
2. ``recommend_ccip_anchors``（Character LoRA 自动 CCIP 参考锚点推荐）：
   结合 CCIP 中心度（medoid）、分辨率/纵横比、可选 ``solo_score`` / ``front_score`` 及
   多簇覆盖（``cluster_id``），返回 3–5 张干净、高分辨率且覆盖多形态/多服装的代表锚点。

用法：
  python dedup/style_audit_worker.py --job JOB.json [--output-dir DIR] [--model-dir DIR]
  python dedup/style_audit_worker.py --job - < JOB.json

stdout 仅输出 JSON 行（与 atlas_worker.py 协议对齐）：
  {"type": "start", "mode": "...", "items": N}
  {"type": "stage", "stage": "read" | "embed" | "distance" | "cluster" | "rank" | "write"}
  {"type": "progress", "stage": "...", "done": d, "total": t}
  {"type": "done", "mode": "...", "output": "<path>" | null, "result": {...}, "items": n, "skipped": m, "seconds": s}
  {"type": "error", "code": "invalid_job" | "model_unavailable" | "output_unwritable" | "internal", "message": "..."}

退出码：0 成功；2 任务无效；1 其他失败。
"""

from __future__ import annotations

import argparse
import hashlib
import io
import json
import math
import os
import sys
import time
import traceback
from collections import defaultdict, deque
from pathlib import Path
from typing import Any, Callable


SCHEMA_VERSION = 1
WORKSPACE_DIR = Path(__file__).resolve().parent
DEFAULT_MODEL_DIR = WORKSPACE_DIR / ".models"
MAX_ITEMS = 200_000
VALID_MODES = ("same_face_audit", "recommend_ccip_anchors")

# Keep --help independent of runtime imports, even under python -I.
DEFAULT_CCIP_MATCH_DISTANCE = 0.165
CCIP_BATCH_SIZE = 8
DEFAULT_CCIP_REJECT_DISTANCE = 0.35
CCIP_FEATURE_CACHE_KEY = "ccip_caformer24_v1"

DEFAULT_OPTIONS: dict[str, Any] = {
    "max_sample": 1500,
    "match_threshold": DEFAULT_CCIP_MATCH_DISTANCE,
    "min_cluster_size": 2,
    "moderate_risk_share": 0.20,
    "high_risk_share": 0.30,
    "top_k": 5,
    "seed": 0,
}


class JobError(ValueError):
    """任务内容无效（退出码 2）。"""


class WorkerError(RuntimeError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code


class Reporter:
    """JSON 行事件输出；stream=None 时静默（进程内调用/测试）。"""

    def __init__(self, stream: Any = None) -> None:
        self.stream = stream
        self._last: dict[str, int] = {}

    def emit(self, payload: dict[str, Any]) -> None:
        if self.stream is None:
            return
        self.stream.write(json.dumps(payload, ensure_ascii=False, allow_nan=False) + "\n")
        self.stream.flush()

    def progress(self, stage: str, done: int, total: int) -> None:
        step = max(1, total // 20)
        if done < total and done - self._last.get(stage, -step) < step:
            return
        self._last[stage] = done
        self.emit({"type": "progress", "stage": stage, "done": done, "total": total})

    def stage(self, name: str) -> None:
        self.emit({"type": "stage", "stage": name})


# ---- 任务解析 ----

def _absolute_path(value: Any, field: str) -> str:
    if not isinstance(value, str) or not value or "\0" in value or not os.path.isabs(value):
        raise JobError(f"{field} 必须是绝对路径")
    return value


def _number_option(options: dict[str, Any], key: str, kind: type, low: float, high: float) -> Any:
    value = options[key]
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise JobError(f"options.{key} 必须是数字")
    if kind is int and isinstance(value, float) and not value.is_integer():
        raise JobError(f"options.{key} 必须是整数")
    converted = kind(value)
    if (isinstance(converted, float) and not math.isfinite(converted)) or not (low <= converted <= high):
        raise JobError(f"options.{key} 必须在 {low}..{high} 之间")
    return converted


def _optional_unit_score(raw: dict[str, Any], key: str, asset_id: str) -> float | None:
    value = raw.get(key)
    if value is None:
        return None
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise JobError(f"{key} 必须是 0..1 之间的数字: {asset_id}")
    score = float(value)
    if not math.isfinite(score) or not (0.0 <= score <= 1.0):
        raise JobError(f"{key} 必须在 0..1 之间: {asset_id}")
    return score


def _optional_positive_int(raw: dict[str, Any], key: str, asset_id: str) -> int | None:
    value = raw.get(key)
    if value is None:
        return None
    if isinstance(value, bool) or not isinstance(value, int) or value <= 0:
        raise JobError(f"{key} 必须是正整数: {asset_id}")
    return int(value)


def parse_job(payload: Any, *, output_dir: str | os.PathLike[str] | None = None) -> dict[str, Any]:
    if not isinstance(payload, dict):
        raise JobError("任务必须是 JSON 对象")
    if payload.get("schema_version", SCHEMA_VERSION) != SCHEMA_VERSION:
        raise JobError(f"不支持的任务版本: {payload.get('schema_version')}")
    mode = payload.get("mode")
    if not isinstance(mode, str) or mode not in VALID_MODES:
        raise JobError(f"mode 必须是 {' 或 '.join(VALID_MODES)}")

    raw_source_root = payload.get("source_root")
    source_root = None if raw_source_root is None else _absolute_path(raw_source_root, "source_root")

    raw_items = payload.get("items")
    if not isinstance(raw_items, list) or len(raw_items) > MAX_ITEMS:
        raise JobError(f"items 必须是不超过 {MAX_ITEMS} 项的数组")

    items: list[dict[str, Any]] = []
    seen: set[str] = set()
    for raw in raw_items:
        if not isinstance(raw, dict):
            raise JobError("items 的每一项必须是对象")
        asset_id = raw.get("asset_id")
        if not isinstance(asset_id, str) or not 1 <= len(asset_id) <= 128:
            raise JobError("asset_id 必须是 1..128 个字符的字符串")
        if asset_id in seen:
            raise JobError(f"asset_id 重复: {asset_id}")
        seen.add(asset_id)

        item_source_root = raw.get("source_root")
        if item_source_root is not None:
            item_source_root = _absolute_path(item_source_root, "item.source_root")
        effective_root = item_source_root or source_root

        relative_path = raw.get("relative_path")
        abs_path = raw.get("path")
        if relative_path is not None:
            if not isinstance(relative_path, str) or not relative_path or "\0" in relative_path:
                raise JobError(f"relative_path 无效: {asset_id}")
            if effective_root is None:
                raise JobError(f"使用 relative_path 时必须提供 source_root: {asset_id}")
        elif abs_path is not None:
            abs_path = _absolute_path(abs_path, "path")
        else:
            raise JobError(f"item 必须提供 path 或 relative_path: {asset_id}")

        sha256 = raw.get("sha256")
        if sha256 is not None:
            if not isinstance(sha256, str) or len(sha256) != 64:
                raise JobError(f"sha256 无效: {asset_id}")
            sha256 = sha256.lower()
            if any(char not in "0123456789abcdef" for char in sha256):
                raise JobError(f"sha256 无效: {asset_id}")

        cluster_id = raw.get("cluster_id")
        if cluster_id is not None:
            if isinstance(cluster_id, bool) or not isinstance(cluster_id, (int, str)):
                raise JobError(f"cluster_id 必须是整数或字符串: {asset_id}")
            if isinstance(cluster_id, str):
                cluster_id = cluster_id.strip()
                if not cluster_id or len(cluster_id) > 64:
                    raise JobError(f"cluster_id 字符串无效: {asset_id}")

        site = raw.get("site")
        if site is not None:
            if not isinstance(site, str) or "\0" in site or len(site) > 64:
                raise JobError(f"site 无效: {asset_id}")
            site = site.strip() or None

        published_ts = raw.get("published_ts")
        if published_ts is not None:
            if isinstance(published_ts, bool) or not isinstance(published_ts, (int, float)) or not math.isfinite(float(published_ts)):
                raise JobError(f"published_ts 无效: {asset_id}")
            published_ts = float(published_ts)

        items.append({
            "asset_id": asset_id,
            "path": abs_path,
            "source_root": effective_root,
            "relative_path": relative_path,
            "sha256": sha256,
            "width": _optional_positive_int(raw, "width", asset_id),
            "height": _optional_positive_int(raw, "height", asset_id),
            "solo_score": _optional_unit_score(raw, "solo_score", asset_id),
            "front_score": _optional_unit_score(raw, "front_score", asset_id),
            "cluster_id": cluster_id,
            "site": site,
            "published_ts": published_ts,
        })

    raw_options = payload.get("options") or {}
    if not isinstance(raw_options, dict):
        raise JobError("options 必须是对象")
    unknown = set(raw_options) - set(DEFAULT_OPTIONS)
    if unknown:
        raise JobError(f"未知的选项: {', '.join(sorted(unknown))}")
    options = {**DEFAULT_OPTIONS, **raw_options}
    options["max_sample"] = _number_option(options, "max_sample", int, 2, 5000)
    options["match_threshold"] = _number_option(options, "match_threshold", float, 0.001, 1.0)
    options["min_cluster_size"] = _number_option(options, "min_cluster_size", int, 2, 100)
    options["moderate_risk_share"] = _number_option(options, "moderate_risk_share", float, 0.01, 1.0)
    options["high_risk_share"] = _number_option(options, "high_risk_share", float, 0.01, 1.0)
    if options["high_risk_share"] < options["moderate_risk_share"]:
        raise JobError("options.high_risk_share 不能小于 options.moderate_risk_share")
    options["top_k"] = _number_option(options, "top_k", int, 1, 20)
    options["seed"] = _number_option(options, "seed", int, 0, 2**31 - 1)

    raw_out = os.fspath(output_dir) if output_dir is not None else payload.get("output_dir")
    resolved_output = None if raw_out is None else _absolute_path(raw_out, "output_dir")

    return {
        "mode": mode,
        "source_root": source_root,
        "output_dir": resolved_output,
        "items": items,
        "options": options,
    }


# ---- 安全文件读写（复用 review_safe_paths.py O_NOFOLLOW） ----

def _ensure_dedup_syspath() -> None:
    workspace = str(WORKSPACE_DIR)
    if workspace not in sys.path:
        sys.path.insert(0, workspace)


def _reject_symlinks(path: Path) -> None:
    for candidate in (*reversed(path.parents), path):
        if candidate.is_symlink():
            raise WorkerError("output_unwritable", f"输出路径不能包含符号链接: {candidate}")


def _atomic_write(path: Path, write: Callable[[Any], None]) -> None:
    _reject_symlinks(path)
    parent = path.parent
    try:
        existed = parent.exists()
        parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        if not existed:
            parent.chmod(0o700)
        temporary = path.with_name(f".{path.name}.{os.getpid()}.tmp")
        flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | int(getattr(os, "O_NOFOLLOW", 0))
        descriptor = os.open(temporary, flags, 0o600)
        try:
            with os.fdopen(descriptor, "wb") as handle:
                write(handle)
            _reject_symlinks(path)
            os.replace(temporary, path)
        except Exception:
            temporary.unlink(missing_ok=True)
            raise
    except OSError as error:
        raise WorkerError("output_unwritable", f"写入失败: {path.name}: {error}") from error


def _has_symlink_ancestor(path: Path) -> bool:
    for candidate in (*reversed(path.parents), path):
        if candidate.is_symlink():
            return True
    return False


def _read_safe_bytes(item: dict[str, Any], root_cache: dict[str, Any]) -> tuple[bytes | None, str | None]:
    """Read raw file bytes strictly via review_safe_paths.SafeSourceRoot (O_NOFOLLOW)."""

    _ensure_dedup_syspath()
    from review_safe_paths import SafeSourceRoot, UnsafeSourcePathError

    if item.get("relative_path") is not None and item.get("source_root") is not None:
        root_key = item["source_root"]
        safe_root = root_cache.get(root_key)
        if safe_root is None:
            try:
                safe_root = SafeSourceRoot(root_key)
                safe_root.open()
            except UnsafeSourcePathError:
                return None, "unsafe_path"
            root_cache[root_key] = safe_root
        try:
            with safe_root.open_binary(item["relative_path"]) as handle:
                return handle.read(), None
        except UnsafeSourcePathError as error:
            if error.reason in ("file_missing", "parent_missing"):
                return None, "missing"
            return None, "unsafe_path"
        except OSError:
            return None, "missing"

    abs_path = Path(item["path"])
    if _has_symlink_ancestor(abs_path):
        return None, "unsafe_path"
    parent_key = str(abs_path.parent)
    safe_root = root_cache.get(parent_key)
    if safe_root is None:
        try:
            safe_root = SafeSourceRoot(abs_path.parent)
            safe_root.open()
        except UnsafeSourcePathError:
            return None, "missing" if not abs_path.parent.exists() else "unsafe_path"
        root_cache[parent_key] = safe_root
    try:
        with safe_root.open_binary(abs_path.name) as handle:
            return handle.read(), None
    except UnsafeSourcePathError as error:
        if error.reason == "file_missing":
            return None, "missing"
        return None, "unsafe_path"
    except OSError:
        return None, "missing"


# ---- 抽样与距离计算 ----

def stratified_sample_items(
    items: list[dict[str, Any]],
    max_sample: int,
    seed: int = 0,
) -> tuple[list[dict[str, Any]], bool]:
    """Deterministically cap items to `max_sample`, stratified by cluster_id or site when present."""

    import numpy as np

    total = len(items)
    if total <= max_sample:
        return list(items), False

    groups: dict[tuple[str, str], list[int]] = defaultdict(list)
    for index, item in enumerate(items):
        if item.get("cluster_id") is not None:
            key = ("cluster", str(item["cluster_id"]))
        elif item.get("site"):
            key = ("site", str(item["site"]))
        else:
            key = ("all", "")
        groups[key].append(index)

    ordered_keys = sorted(groups)
    rng = np.random.default_rng(seed)

    # Largest-remainder proportional allocation with floor >= 1 when feasible.
    quotas: dict[tuple[str, str], int] = {}
    remainders: list[tuple[float, tuple[str, str]]] = []
    allocated = 0
    for key in ordered_keys:
        exact = max_sample * len(groups[key]) / total
        base = int(math.floor(exact))
        if len(ordered_keys) <= max_sample and base == 0:
            base = 1
        base = min(base, len(groups[key]))
        quotas[key] = base
        allocated += base
        remainders.append((exact - math.floor(exact), key))

    if allocated > max_sample:
        # Trim largest strata first if minimum-1 guarantee caused slight overshoot.
        for key in sorted(ordered_keys, key=lambda k: (-quotas[k], k)):
            while allocated > max_sample and quotas[key] > 1:
                quotas[key] -= 1
                allocated -= 1
    elif allocated < max_sample:
        for _rem, key in sorted(remainders, key=lambda pair: (-pair[0], pair[1])):
            if allocated >= max_sample:
                break
            if quotas[key] < len(groups[key]):
                quotas[key] += 1
                allocated += 1

    chosen_indices: list[int] = []
    for key in ordered_keys:
        members = groups[key]
        quota = quotas[key]
        if quota >= len(members):
            chosen_indices.extend(members)
        elif quota > 0:
            picks = rng.choice(len(members), size=quota, replace=False)
            chosen_indices.extend(members[int(p)] for p in picks)

    chosen_indices.sort()
    return [items[idx] for idx in chosen_indices], True


def compute_pairwise_ccip_distances(
    models: Any,
    features: list[Any],
    reporter: Reporter | None = None,
) -> Any:
    """Evaluate upper-triangle blocks with the official learned metric."""

    import numpy as np

    count = len(features)
    matrix = np.zeros((count, count), dtype=np.float64)
    if count <= 1:
        return matrix
    # The metric returns all pairs, so reuse each result instead of taking one row.
    # Limit the intermediate feature differences to at most 128 x 128 x 768.
    block = 64
    for i in range(0, count, block):
        left = features[i:i + block]
        end = i + len(left)
        for j in range(i, count, block):
            right = features[j:j + block]
            if i == j:
                if len(left) > 1:
                    upper = np.triu(models.distance_matrix(left), k=1)
                    matrix[i:end, i:end] = upper + upper.T
            else:
                cross = models.distance_matrix(left + right)[:len(left), len(left):]
                matrix[i:end, j:j + len(right)] = cross
                matrix[j:j + len(right), i:end] = cross.T
        if reporter is not None:
            reporter.progress("distance", end, count)
    return matrix


# ---- Mode 1: Reverse-CCIP 同脸/OC 集中度审计 ----

def _connected_components(matrix: Any, threshold: float) -> list[list[int]]:
    count = len(matrix)
    visited = [False] * count
    components: list[list[int]] = []
    for start in range(count):
        if visited[start]:
            continue
        visited[start] = True
        queue = deque([start])
        members = [start]
        while queue:
            node = queue.popleft()
            row = matrix[node]
            for neighbor in range(count):
                if not visited[neighbor] and neighbor != node and float(row[neighbor]) <= threshold:
                    visited[neighbor] = True
                    queue.append(neighbor)
                    members.append(neighbor)
        members.sort()
        components.append(members)
    return components


def _agglomerative_average_linkage(
    members: list[int],
    matrix: Any,
    threshold: float,
) -> list[list[int]]:
    """Average-linkage (UPGMA) clustering within a connected component to prevent chaining."""

    if len(members) <= 2:
        return [list(members)]

    clusters: dict[int, list[int]] = {idx: [member] for idx, member in enumerate(members)}
    # Pairwise average distances keyed by (min_id, max_id).
    pair_dist: dict[tuple[int, int], float] = {}
    for a in range(len(members)):
        for b in range(a + 1, len(members)):
            pair_dist[(a, b)] = float(matrix[members[a], members[b]])

    while len(clusters) > 1 and pair_dist:
        best_pair: tuple[int, int] | None = None
        best_value = float("inf")
        for pair, dist in pair_dist.items():
            if dist < best_value - 1e-12 or (
                abs(dist - best_value) <= 1e-12 and (best_pair is None or pair < best_pair)
            ):
                best_value = dist
                best_pair = pair
        if best_pair is None or best_value > threshold:
            break
        left_id, right_id = best_pair
        left_members = clusters[left_id]
        right_members = clusters.pop(right_id)
        left_size = len(left_members)
        right_size = len(right_members)
        merged_size = left_size + right_size
        clusters[left_id] = sorted(left_members + right_members)

        pair_dist.pop((left_id, right_id), None)
        for other_id in list(clusters):
            if other_id == left_id:
                continue
            key_left = (min(left_id, other_id), max(left_id, other_id))
            key_right = (min(right_id, other_id), max(right_id, other_id))
            d_left = pair_dist.pop(key_left)
            d_right = pair_dist.pop(key_right)
            pair_dist[key_left] = (left_size * d_left + right_size * d_right) / merged_size

    return [sorted(group) for group in clusters.values()]


def analyze_same_face_audit(
    records: list[dict[str, Any]],
    distance_matrix: Any,
    options: dict[str, Any],
) -> dict[str, Any]:
    """Cluster same-character/OC faces under conservative CCIP threshold and score risk."""

    count = len(records)
    threshold = float(options["match_threshold"])
    min_cluster_size = int(options["min_cluster_size"])
    moderate_share = float(options["moderate_risk_share"])
    high_share = float(options["high_risk_share"])

    raw_groups: list[list[int]] = []
    if count >= 2:
        for component in _connected_components(distance_matrix, threshold):
            if len(component) < min_cluster_size:
                continue
            for group in _agglomerative_average_linkage(component, distance_matrix, threshold):
                if len(group) >= min_cluster_size:
                    raw_groups.append(group)

    cluster_entries: list[dict[str, Any]] = []
    clustered_count = 0
    for members in raw_groups:
        clustered_count += len(members)
        sub = distance_matrix[members][:, members]
        size = len(members)
        pair_sum = float(sub.sum()) / 2.0
        pair_count = size * (size - 1) / 2.0
        mean_internal = pair_sum / pair_count if pair_count > 0 else 0.0
        # Medoid: member with smallest mean CCIP distance to other cluster members.
        row_means = sub.sum(axis=1) / max(size - 1, 1)
        medoid_pos = min(range(size), key=lambda pos: (round(float(row_means[pos]), 12), pos))
        rep_index = members[medoid_pos]
        cluster_entries.append({
            "members": members,
            "asset_ids": [records[idx]["asset_id"] for idx in members],
            "size": size,
            "share": round(size / count, 5) if count else 0.0,
            "mean_internal_distance": round(mean_internal, 5),
            "representative_asset_id": records[rep_index]["asset_id"],
        })

    cluster_entries.sort(key=lambda entry: (-entry["size"], entry["mean_internal_distance"], entry["members"][0]))
    clusters = [
        {
            "cluster_id": cluster_id,
            "asset_ids": entry["asset_ids"],
            "size": entry["size"],
            "share": entry["share"],
            "mean_internal_distance": entry["mean_internal_distance"],
            "representative_asset_id": entry["representative_asset_id"],
        }
        for cluster_id, entry in enumerate(cluster_entries)
    ]

    max_cluster_share = clusters[0]["share"] if clusters else 0.0
    if max_cluster_share >= high_share:
        risk = "high"
    elif max_cluster_share >= moderate_share:
        risk = "moderate"
    else:
        risk = "low"

    return {
        "mode": "same_face_audit",
        "analyzed_items": count,
        "match_threshold": round(threshold, 6),
        "clusters": clusters,
        "recurring_cluster_count": len(clusters),
        "singleton_count": max(0, count - clustered_count),
        "max_cluster_share": round(float(max_cluster_share), 5),
        "concentration_risk": risk,
    }


# ---- Mode 2: Character LoRA 自动 CCIP 锚点推荐 ----

def _resolution_quality(width: int, height: int) -> float:
    short_side = min(width, height)
    long_side = max(width, height)
    if short_side <= 0:
        return 0.0
    size_factor = min(1.0, short_side / 768.0)
    aspect_ratio = long_side / short_side
    if aspect_ratio <= 2.2:
        aspect_factor = 1.0
    elif aspect_ratio <= 2.5:
        aspect_factor = 2.2 / aspect_ratio
    else:
        # Softly attenuate extreme comic/4koma strip aspect ratios (> 2.5) so
        # uncut pre-clean strips do not outrank clean single-panel portraits.
        aspect_factor = max(0.05, (2.2 / aspect_ratio) * (2.5 / aspect_ratio) ** 2)
    return size_factor * aspect_factor


def _aspect_strip_gate(width: int, height: int) -> float:
    short_side = min(width, height)
    long_side = max(width, height)
    if short_side <= 0:
        return 1.0
    aspect_ratio = long_side / short_side
    if aspect_ratio <= 2.5:
        return 1.0
    return max(0.35, (2.5 / aspect_ratio) ** 1.5)


def analyze_recommend_ccip_anchors(
    records: list[dict[str, Any]],
    distance_matrix: Any,
    options: dict[str, Any],
) -> dict[str, Any]:
    """Recommend 3-5 clean, high-resolution, medoid + multi-cluster CCIP reference anchors."""

    import numpy as np

    count = len(records)
    top_k = min(int(options["top_k"]), count)
    if count == 0:
        return {
            "mode": "recommend_ccip_anchors",
            "analyzed_items": 0,
            "recommended_asset_ids": [],
            "recommendations": [],
            "clusters_covered": [],
            "total_clusters": 0,
        }

    # Resolve cluster assignments (use explicit cluster_id if supplied; otherwise derive visual sub-clusters).
    has_explicit_clusters = any(record.get("cluster_id") is not None for record in records)
    cluster_keys: list[Any] = [None] * count
    if has_explicit_clusters:
        for index, record in enumerate(records):
            cluster_keys[index] = record.get("cluster_id")
    elif count >= 4:
        visual_threshold = min(float(options["match_threshold"]) * 1.25, 0.25)
        next_cid = 0
        for component in _connected_components(distance_matrix, visual_threshold):
            for group in _agglomerative_average_linkage(component, distance_matrix, visual_threshold):
                for member in group:
                    cluster_keys[member] = next_cid
                next_cid += 1
    else:
        cluster_keys = [0] * count

    cluster_members: dict[Any, list[int]] = defaultdict(list)
    for index, cid in enumerate(cluster_keys):
        if cid is not None:
            cluster_members[cid].append(index)

    # Compute per-item global & within-cluster medoid distances + composite anchor score.
    global_med_dists = np.zeros(count, dtype=np.float64)
    local_med_dists = np.zeros(count, dtype=np.float64)
    scores = np.zeros(count, dtype=np.float64)
    components_list: list[dict[str, float]] = []

    for index, record in enumerate(records):
        if count > 1:
            others = np.delete(distance_matrix[index], index)
            global_med = float(np.median(others))
        else:
            global_med = 0.0
        global_med_dists[index] = global_med

        cid = cluster_keys[index]
        peers = [peer for peer in cluster_members.get(cid, []) if peer != index]
        if peers:
            local_med = float(np.median(distance_matrix[index, peers]))
        else:
            local_med = global_med
        local_med_dists[index] = local_med

        local_centrality = math.exp(-local_med / DEFAULT_CCIP_REJECT_DISTANCE)
        global_centrality = math.exp(-global_med / DEFAULT_CCIP_REJECT_DISTANCE)
        medoid_score = 0.65 * local_centrality + 0.35 * global_centrality
        res_score = _resolution_quality(int(record["width"]), int(record["height"]))
        aspect_gate = _aspect_strip_gate(int(record["width"]), int(record["height"]))
        # Normalize per image: clean usually runs before tagging, and partial
        # captions may supply just one of the two optional signals.
        weighted = 0.40 * medoid_score + 0.25 * res_score
        weight = 0.65
        hints = {}
        for key, contribution in (("solo", 0.20), ("front", 0.15)):
            hint = record.get(f"{key}_score")
            if hint is not None:
                weighted += contribution * hint
                weight += contribution
                hints[key] = round(hint, 5)
        base_score = weighted / weight
        # Gate down severe off-character outliers so a high-res stray cannot become an anchor.
        if global_med <= DEFAULT_CCIP_REJECT_DISTANCE:
            inlier_gate = 1.0
        else:
            inlier_gate = max(0.15, math.exp(-(global_med - DEFAULT_CCIP_REJECT_DISTANCE) / 0.15))
        final_score = base_score * inlier_gate * aspect_gate
        scores[index] = final_score
        components_list.append({
            "medoid": round(medoid_score, 5),
            "resolution": round(res_score, 5),
            **hints,
            "inlier_gate": round(inlier_gate, 5),
            "aspect_gate": round(aspect_gate, 5),
        })

    selected: list[tuple[int, str]] = []
    selected_set: set[int] = set()
    covered_clusters: set[Any] = set()

    # Phase 1: Best overall core medoid anchor.
    core_idx = max(range(count), key=lambda idx: (scores[idx], -global_med_dists[idx], -idx))
    selected.append((core_idx, "core_medoid"))
    selected_set.add(core_idx)
    if cluster_keys[core_idx] is not None:
        covered_clusters.add(cluster_keys[core_idx])

    # Phase 2: Multi-cluster coverage (largest uncovered clusters first, preferring in-character forms).
    ordered_clusters = sorted(
        cluster_members.keys(),
        key=lambda cid: (
            -len(cluster_members[cid]),
            -max(scores[idx] for idx in cluster_members[cid]),
            str(cid),
        ),
    )
    for cid in ordered_clusters:
        if len(selected) >= top_k:
            break
        if cid in covered_clusters:
            continue
        candidates = [idx for idx in cluster_members[cid] if idx not in selected_set]
        if not candidates:
            continue
        # Prefer candidates that are not off-character noise when in-character candidates exist.
        inliers = [idx for idx in candidates if global_med_dists[idx] <= DEFAULT_CCIP_REJECT_DISTANCE * 1.15]
        pool = inliers if inliers else candidates
        # Skip single-item extreme outlier clusters if there are still in-character candidates elsewhere.
        best_idx = max(pool, key=lambda idx: (scores[idx], -local_med_dists[idx], -idx))
        if len(cluster_members[cid]) == 1 and global_med_dists[best_idx] > DEFAULT_CCIP_REJECT_DISTANCE * 1.15:
            has_other_inlier = any(
                idx not in selected_set and global_med_dists[idx] <= DEFAULT_CCIP_REJECT_DISTANCE
                for idx in range(count)
            )
            if has_other_inlier:
                continue
        selected.append((best_idx, "cluster_coverage"))
        selected_set.add(best_idx)
        covered_clusters.add(cid)

    # Phase 3: Diversity-regularized fill (MMR) up to top_k.
    while len(selected) < top_k:
        remaining = [idx for idx in range(count) if idx not in selected_set]
        if not remaining:
            break
        selected_indices = [idx for idx, _reason in selected]

        def mmr_value(idx: int) -> tuple[float, float, int]:
            min_dist = float(distance_matrix[idx, selected_indices].min())
            diversity_bonus = 0.15 * min(1.0, min_dist / DEFAULT_CCIP_REJECT_DISTANCE)
            # Soft penalty on exact/near duplicates.
            dup_penalty = -0.25 if min_dist < 0.015 else 0.0
            return (scores[idx] + diversity_bonus + dup_penalty, scores[idx], -idx)

        pick = max(remaining, key=mmr_value)
        selected.append((pick, "diverse_high_quality"))
        selected_set.add(pick)
        if cluster_keys[pick] is not None:
            covered_clusters.add(cluster_keys[pick])

    recommendations = []
    for rank, (idx, reason) in enumerate(selected, 1):
        record = records[idx]
        recommendations.append({
            "asset_id": record["asset_id"],
            "rank": rank,
            "score": round(float(scores[idx]), 5),
            "reason": reason,
            "cluster_id": record.get("cluster_id") if has_explicit_clusters else cluster_keys[idx],
            "width": int(record["width"]),
            "height": int(record["height"]),
            "local_median_distance": round(float(local_med_dists[idx]), 5),
            "global_median_distance": round(float(global_med_dists[idx]), 5),
            "components": components_list[idx],
        })

    sorted_covered = sorted(covered_clusters, key=lambda val: (str(type(val).__name__), str(val)))
    return {
        "mode": "recommend_ccip_anchors",
        "analyzed_items": count,
        "recommended_asset_ids": [entry["asset_id"] for entry in recommendations],
        "recommendations": recommendations,
        "clusters_covered": sorted_covered,
        "total_clusters": len(cluster_members),
    }


# ---- 主任务执行 ----

def run_job(
    job: dict[str, Any],
    *,
    model_dir: str | os.PathLike[str] = DEFAULT_MODEL_DIR,
    models: Any = None,
    use_cache: bool = True,
    reporter: Reporter | None = None,
) -> dict[str, Any]:
    started = time.perf_counter()
    reporter = reporter or Reporter()
    _ensure_dedup_syspath()

    from PIL import Image
    import dedup_models
    import review_filter_models

    mode = job["mode"]
    options = job["options"]
    raw_items = job["items"]
    reporter.emit({"type": "start", "mode": mode, "items": len(raw_items)})

    sampled_items, was_sampled = stratified_sample_items(
        raw_items,
        max_sample=options["max_sample"],
        seed=options["seed"],
    )

    def ensure_models() -> Any:
        nonlocal models
        if models is None:
            try:
                providers = dedup_models.resolve_onnx_providers()
                models = review_filter_models.FilterModels(Path(model_dir), ["ccip"], providers=providers)
            except ImportError as error:
                raise WorkerError("model_unavailable", "去重 Python 缺少 ONNX 运行依赖，请更新去重环境") from error
            except Exception as error:
                raise WorkerError("model_unavailable", "CCIP 模型缺失、校验或推理失败，请先准备 CCIP 模型") from error
        return models

    cache = None
    if use_cache:
        try:
            root = dedup_models.model_root(model_dir)
            cache = dedup_models.EmbeddingCache(root / "embeddings.sqlite3")
        except Exception:
            cache = None

    records: list[dict[str, Any]] = []
    features: list[Any] = []
    skipped: list[dict[str, str]] = []
    pending_indices: list[int] = []
    pending_images: list[Any] = []
    root_cache: dict[str, Any] = {}

    def embed_pending() -> None:
        if not pending_images:
            return
        runtime = ensure_models()
        try:
            batch = runtime.feature_batch(pending_images)
        except Exception as error:
            raise WorkerError("model_unavailable", "CCIP 批量特征提取失败") from error
        for index, feature in zip(pending_indices, batch, strict=True):
            features[index] = feature
        if cache is not None:
            cache.put_many(CCIP_FEATURE_CACHE_KEY, [(records[i]["sha256"], features[i]) for i in pending_indices])
        pending_indices.clear()
        pending_images.clear()

    reporter.stage("read")
    try:
        for done, item in enumerate(sampled_items, 1):
            raw_bytes, read_err = _read_safe_bytes(item, root_cache)
            if read_err is not None or raw_bytes is None:
                skipped.append({"asset_id": item["asset_id"], "reason": read_err or "missing"})
                reporter.progress("read", done, len(sampled_items))
                continue

            actual_sha = hashlib.sha256(raw_bytes).hexdigest()
            if item["sha256"] is not None and item["sha256"] != actual_sha:
                skipped.append({"asset_id": item["asset_id"], "reason": "changed"})
                reporter.progress("read", done, len(sampled_items))
                continue

            try:
                with Image.open(io.BytesIO(raw_bytes)) as opened:
                    if getattr(opened, "n_frames", 1) != 1:
                        skipped.append({"asset_id": item["asset_id"], "reason": "multiframe"})
                        reporter.progress("read", done, len(sampled_items))
                        continue
                    rgb = review_filter_models.rgb_image(opened)
                    actual_w, actual_h = rgb.size
            except (OSError, ValueError, Image.DecompressionBombError):
                skipped.append({"asset_id": item["asset_id"], "reason": "unreadable"})
                reporter.progress("read", done, len(sampled_items))
                continue

            feature = cache.get(CCIP_FEATURE_CACHE_KEY, actual_sha) if cache is not None else None

            records.append({
                "asset_id": item["asset_id"],
                "sha256": actual_sha,
                "width": item["width"] or actual_w,
                "height": item["height"] or actual_h,
                "solo_score": item["solo_score"],
                "front_score": item["front_score"],
                "cluster_id": item["cluster_id"],
                "site": item["site"],
                "published_ts": item["published_ts"],
            })
            features.append(feature)
            if feature is None:
                # Never hold a batch of full-resolution originals in memory.
                pending_indices.append(len(features) - 1)
                pending_images.append(rgb.resize((384, 384), Image.Resampling.BILINEAR))
                if len(pending_images) == CCIP_BATCH_SIZE:
                    embed_pending()
            reporter.progress("read", done, len(sampled_items))

        embed_pending()
    finally:
        for safe_root in root_cache.values():
            safe_root.close()
        if cache is not None:
            cache.close()

    reporter.stage("distance")
    distance_matrix = compute_pairwise_ccip_distances(
        ensure_models() if len(features) > 1 else None,
        features,
        reporter=reporter,
    )

    if mode == "same_face_audit":
        reporter.stage("cluster")
        result = analyze_same_face_audit(records, distance_matrix, options)
    else:
        reporter.stage("rank")
        result = analyze_recommend_ccip_anchors(records, distance_matrix, options)

    result["schema_version"] = SCHEMA_VERSION
    result["total_input_items"] = len(raw_items)
    result["sampled"] = was_sampled
    result["sampled_items"] = len(sampled_items)
    result["skipped"] = skipped
    result["seconds"] = round(time.perf_counter() - started, 3)

    output_path_str: str | None = None
    if job["output_dir"] is not None:
        reporter.stage("write")
        target = Path(os.path.abspath(job["output_dir"])) / "style_audit.json"
        payload = json.dumps(result, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode("utf-8")
        _atomic_write(target, lambda handle: handle.write(payload))
        output_path_str = str(target)

    reporter.emit({
        "type": "done",
        "mode": mode,
        "output": output_path_str,
        "result": result,
        "items": len(records),
        "skipped": len(skipped),
        "seconds": result["seconds"],
    })
    return result


# ---- CLI ----

def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="CCIP 画风同脸审计与角色参考锚点推荐 worker")
    parser.add_argument("--job", required=True, help="任务 JSON 路径；- 表示从 stdin 读取")
    parser.add_argument("--output-dir", type=Path, help="覆盖或指定输出目录（可选）")
    parser.add_argument("--model-dir", type=Path, default=DEFAULT_MODEL_DIR)
    parser.add_argument("--no-cache", action="store_true", help="禁用 embeddings.sqlite3 CCIP 特征缓存")
    return parser


def main(argv: list[str] | None = None) -> int:
    os.umask(0o077)
    args = build_parser().parse_args(argv)
    reporter = Reporter(sys.stdout)
    try:
        try:
            text = sys.stdin.read() if args.job == "-" else Path(args.job).read_text(encoding="utf-8")
            payload = json.loads(text)
        except (OSError, UnicodeDecodeError, json.JSONDecodeError) as error:
            raise JobError(f"无法读取任务: {error}") from error
        job = parse_job(payload, output_dir=args.output_dir)
        run_job(
            job,
            model_dir=args.model_dir,
            use_cache=not args.no_cache,
            reporter=reporter,
        )
    except JobError as error:
        reporter.emit({"type": "error", "code": "invalid_job", "message": str(error)})
        return 2
    except WorkerError as error:
        reporter.emit({"type": "error", "code": error.code, "message": str(error)})
        return 1
    except Exception as error:  # noqa: BLE001
        traceback.print_exc(file=sys.stderr)
        reporter.emit({"type": "error", "code": "internal", "message": f"{type(error).__name__}: {error}"})
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
