from __future__ import annotations

import csv
import hashlib
import itertools
import json
import math
import os
import sqlite3
import stat
import urllib.request
import warnings
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

import numpy as np
from PIL import Image, ImageOps
from tqdm import tqdm


SSCD_URL = (
    "https://dl.fbaipublicfiles.com/sscd-copy-detection/"
    "sscd_disc_mixup.torchscript.pt"
)
SSCD_FILENAME = "sscd_disc_mixup.torchscript.pt"
SSCD_SHA256 = "9f26bd4c848cc19b73d2ae92eea6e04886f61a7b764ceb7a13aeee62e6a6db56"
DINO_SHA256 = "b938bf1bc15cd2ec0feacfe3a1bb553fe8ea9ca46a7e1d8d00217f29aef60cd9"
DINO_REPOSITORY = "facebookresearch/dinov2:7764ea0f912e53c92e82eb78a2a1631e92725fc8"
DINO_REPOSITORY_CACHE = (
    "facebookresearch_dinov2_7764ea0f912e53c92e82eb78a2a1631e92725fc8"
)
DINO_MODEL_NAME = "dinov2_vits14"
SSCD_CACHE_KEY = "sscd_disc_mixup_320_v1"
DINO_CACHE_KEY = "dinov2_vits14_full224_v1"

# Pinned Kaloscope v2.0 ONNX checkpoint metadata (verified from DraconicDragon/Kaloscope-onnx).
# Architecture: LSNet-XL (`lsnet_xl_artist_448`, ~183M params, Apache-2.0, non-gated, 39,261 artists).
# Export signature: input "input" [N, 3, 448, 448] RGB ImageNet-normalized float32,
# single output "output" [N, 39261] raw artist classification logits (crop_pct=0.9, bicubic).
KALOSCOPE_REPO = "DraconicDragon/Kaloscope-onnx"
KALOSCOPE_REVISION = "9943edc1c2baaa6b496e1e71be8f161cb7be8252"
KALOSCOPE_SUBDIR = "kaloscope"
KALOSCOPE_ONNX_FILENAME = "kaloscope_2-0.onnx"
KALOSCOPE_ONNX_SIZE = 733_886_867
KALOSCOPE_ONNX_SHA256 = "b50ab39b8986a2da9c4070226fb7f1009a34896ddf3c316156a84c64b0433219"
KALOSCOPE_ONNX_URL = (
    f"https://huggingface.co/{KALOSCOPE_REPO}/resolve/"
    f"{KALOSCOPE_REVISION}/v2.0/kaloscope_2-0.onnx"
)
KALOSCOPE_MAPPING_FILENAME = "class_mapping.csv"
KALOSCOPE_MAPPING_SIZE = 750_182
KALOSCOPE_MAPPING_SHA256 = "45aa78dacd9751de1c7a7293237845072c093dc915b72f1d4b5597ea2ff92cd4"
KALOSCOPE_MAPPING_URL = (
    f"https://huggingface.co/{KALOSCOPE_REPO}/resolve/"
    f"{KALOSCOPE_REVISION}/v2.0/class_mapping.csv"
)
KALOSCOPE_INPUT_SIZE = 448
KALOSCOPE_CROP_PCT = 0.9
KALOSCOPE_IMAGENET_MEAN = (0.485, 0.456, 0.406)
KALOSCOPE_IMAGENET_STD = (0.229, 0.224, 0.225)
KALOSCOPE_CACHE_KEY = "kaloscope_style_v1"
KALOSCOPE_LOGIT_TEMPERATURE = 1.0
KALOSCOPE_MAX_RAW_DIM = 1024
KALOSCOPE_PROJECTED_DIM = 512
KALOSCOPE_PROJECTION_SEED = 20251126


def _reject_managed_symlink(path: Path) -> None:
    path = Path(os.path.abspath(os.fspath(path)))
    for candidate in (*reversed(path.parents), path):
        if candidate.is_symlink():
            raise RuntimeError(f"模型缓存路径不能包含符号链接: {candidate}")


def _private_directory(path: Path) -> Path:
    _reject_managed_symlink(path)
    path.mkdir(mode=0o700, parents=True, exist_ok=True)
    _reject_managed_symlink(path)
    path.chmod(0o700)
    return path


def _secure_cache_files(path: Path) -> None:
    for candidate in (path, Path(f"{path}-wal"), Path(f"{path}-shm")):
        _reject_managed_symlink(candidate)
        if candidate.exists():
            candidate.chmod(0o600)


def resolve_device(requested: str) -> str:
    import torch

    if requested == "auto":
        return "cuda" if torch.cuda.is_available() else "cpu"
    if requested == "cuda" and not torch.cuda.is_available():
        raise RuntimeError("指定了 CUDA，但当前 PyTorch 未检测到可用 GPU")
    return requested


def model_root(path: str | os.PathLike[str]) -> Path:
    root = Path(os.path.abspath(os.fspath(Path(path).expanduser())))
    _private_directory(root)
    torch_home = root / "torch"
    _private_directory(torch_home)
    os.environ["TORCH_HOME"] = str(torch_home)
    return root


def sha256_file(path: Path, chunk_size: int = 1024 * 1024) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as file_obj:
        for chunk in iter(lambda: file_obj.read(chunk_size), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_file(path: Path, expected_sha256: str) -> None:
    actual = sha256_file(path)
    if actual != expected_sha256:
        raise RuntimeError(
            f"模型文件校验失败: {path}\n期望 SHA256: {expected_sha256}\n实际 SHA256: {actual}"
        )


def verify_or_remove(path: Path, expected_sha256: str) -> None:
    try:
        verify_file(path, expected_sha256)
    except RuntimeError:
        # 删掉坏文件让下次运行重新下载，否则每次都在同处校验失败（与 SSCD 自愈路径对齐）
        path.unlink(missing_ok=True)
        raise


def download_file(url: str, destination: Path, expected_sha256: str | None = None) -> Path:
    _reject_managed_symlink(destination)
    if destination.is_file() and destination.stat().st_size > 0:
        try:
            if expected_sha256:
                verify_file(destination, expected_sha256)
            destination.chmod(0o600)
            return destination
        except RuntimeError:
            destination.unlink(missing_ok=True)

    _private_directory(destination.parent)
    part_path = destination.with_suffix(destination.suffix + ".part")
    _reject_managed_symlink(part_path)
    part_path.unlink(missing_ok=True)
    request = urllib.request.Request(url, headers={"User-Agent": "image-dedup/1.0"})
    part_created = False
    try:
        with urllib.request.urlopen(request, timeout=120) as response:
            total = int(response.headers.get("Content-Length", 0))
            flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | int(getattr(os, "O_NOFOLLOW", 0))
            descriptor = os.open(part_path, flags, 0o600)
            part_created = True
            with os.fdopen(descriptor, "wb") as file_obj, tqdm(
                total=total or None,
                unit="B",
                unit_scale=True,
                desc=f"下载 {destination.name}",
            ) as progress:
                while True:
                    chunk = response.read(1024 * 1024)
                    if not chunk:
                        break
                    file_obj.write(chunk)
                    progress.update(len(chunk))
        if expected_sha256:
            # 发布前在 .part 上校验，杜绝"已发布但未校验"的中间态
            verify_file(part_path, expected_sha256)
        _reject_managed_symlink(destination)
        os.replace(part_path, destination)
        part_created = False
        destination.chmod(0o600)
    except Exception:
        if part_created:
            part_path.unlink(missing_ok=True)
        raise
    return destination


class EmbeddingCache:
    def __init__(self, database_path: Path):
        _private_directory(database_path.parent)
        _secure_cache_files(database_path)
        self.database_path = database_path
        self.connection = sqlite3.connect(database_path)
        # 多个去重进程可能同时读写同一缓存库：WAL + busy_timeout 避免 database is locked
        self.connection.execute("PRAGMA journal_mode=WAL")
        self.connection.execute("PRAGMA busy_timeout=30000")
        self.connection.execute(
            """
            CREATE TABLE IF NOT EXISTS embeddings (
                model_key TEXT NOT NULL,
                file_hash TEXT NOT NULL,
                dimension INTEGER NOT NULL,
                vector BLOB NOT NULL,
                PRIMARY KEY (model_key, file_hash)
            )
            """
        )
        self.connection.execute(
            """
            CREATE TABLE IF NOT EXISTS embedding_metadata (
                model_key TEXT NOT NULL,
                file_hash TEXT NOT NULL,
                metadata_json TEXT NOT NULL,
                PRIMARY KEY (model_key, file_hash)
            )
            """
        )
        _secure_cache_files(database_path)

    def get(self, model_key: str, file_hash: str) -> np.ndarray | None:
        row = self.connection.execute(
            "SELECT dimension, vector FROM embeddings WHERE model_key = ? AND file_hash = ?",
            (model_key, file_hash),
        ).fetchone()
        if row is None:
            return None
        dimension, vector = row
        result = np.frombuffer(vector, dtype=np.float32).copy()
        if result.size != dimension:
            return None
        return result

    def put_many(self, model_key: str, items: list[tuple[str, np.ndarray]]) -> None:
        rows = []
        for file_hash, vector in items:
            normalized = np.asarray(vector, dtype=np.float32).reshape(-1)
            rows.append((model_key, file_hash, normalized.size, normalized.tobytes()))
        self.connection.executemany(
            "INSERT OR REPLACE INTO embeddings(model_key, file_hash, dimension, vector) "
            "VALUES (?, ?, ?, ?)",
            rows,
        )
        self.connection.commit()

    def get_meta(self, model_key: str, file_hash: str) -> Any | None:
        row = self.connection.execute(
            "SELECT metadata_json FROM embedding_metadata WHERE model_key = ? AND file_hash = ?",
            (model_key, file_hash),
        ).fetchone()
        if row is None:
            return None
        try:
            return json.loads(row[0])
        except (TypeError, ValueError):
            return None

    def put_many_meta(self, model_key: str, items: list[tuple[str, Any]]) -> None:
        if not items:
            return
        rows = [
            (
                model_key,
                file_hash,
                json.dumps(payload, ensure_ascii=False, separators=(",", ":"), allow_nan=False),
            )
            for file_hash, payload in items
        ]
        self.connection.executemany(
            "INSERT OR REPLACE INTO embedding_metadata(model_key, file_hash, metadata_json) "
            "VALUES (?, ?, ?)",
            rows,
        )
        self.connection.commit()

    def close(self) -> None:
        self.connection.close()
        _secure_cache_files(self.database_path)


def _normalized_transform(size: int):
    from torchvision import transforms

    return transforms.Compose([
        transforms.Resize((size, size), antialias=True),
        transforms.ToTensor(),
        transforms.Normalize(
            mean=[0.485, 0.456, 0.406],
            std=[0.229, 0.224, 0.225],
        ),
    ])


def _open_rgb(path: str) -> Image.Image:
    with Image.open(path) as image:
        return ImageOps.exif_transpose(image).convert("RGB").copy()


class DeepEmbeddingExtractor:
    def __init__(
        self,
        root: str | os.PathLike[str],
        device: str = "auto",
        batch_size: int = 16,
        use_sscd: bool = True,
        use_dino: bool = True,
        decode_workers: int = 4,
    ):
        import torch

        self.torch = torch
        self.root = model_root(root)
        self.device = resolve_device(device)
        self.batch_size = max(1, batch_size)
        self.decode_workers = max(1, int(decode_workers))
        self.cache = EmbeddingCache(self.root / "embeddings.sqlite3")
        self.models = {}
        self.transforms = {}

        if use_sscd:
            weight_path = download_file(SSCD_URL, self.root / SSCD_FILENAME, SSCD_SHA256)
            with warnings.catch_warnings():
                warnings.filterwarnings("ignore", message="`torch.jit.load` is deprecated.*")
                model = torch.jit.load(str(weight_path), map_location=self.device)
            self.models["sscd"] = model.eval().to(self.device)
            self.transforms["sscd"] = _normalized_transform(320)

        if use_dino:
            dino_checkpoint = self.root / "torch" / "hub" / "checkpoints" / "dinov2_vits14_pretrain.pth"
            local_repository = self.root / "torch" / "hub" / DINO_REPOSITORY_CACHE
            _reject_managed_symlink(dino_checkpoint)
            _reject_managed_symlink(local_repository)
            if dino_checkpoint.is_file():
                verify_or_remove(dino_checkpoint, DINO_SHA256)
            with warnings.catch_warnings():
                warnings.filterwarnings("ignore", message="xFormers is not available.*")
                if (local_repository / "hubconf.py").is_file():
                    model = torch.hub.load(
                        str(local_repository),
                        DINO_MODEL_NAME,
                        source="local",
                        pretrained=True,
                        verbose=False,
                    )
                else:
                    model = torch.hub.load(
                        DINO_REPOSITORY,
                        DINO_MODEL_NAME,
                        pretrained=True,
                        trust_repo=True,
                        skip_validation=True,
                        verbose=False,
                    )
            if dino_checkpoint.is_file():
                verify_or_remove(dino_checkpoint, DINO_SHA256)
                dino_checkpoint.chmod(0o600)
            if local_repository.is_dir() and not local_repository.is_symlink():
                local_repository.chmod(0o700)
            self.models["dino"] = model.eval().to(self.device)
            self.transforms["dino"] = _normalized_transform(224)

    @property
    def model_names(self) -> tuple[str, ...]:
        return tuple(self.models)

    def _cache_key(self, model_name: str) -> str:
        return SSCD_CACHE_KEY if model_name == "sscd" else DINO_CACHE_KEY

    def encode_infos(self, infos: list[dict], model_name: str) -> np.ndarray:
        return self.encode_all(infos, [model_name])[model_name]

    def encode_all(
        self,
        infos: list[dict],
        model_names: list[str] | None = None,
    ) -> dict[str, np.ndarray]:
        if model_names is None:
            model_names = list(self.models)
        else:
            model_names = list(dict.fromkeys(model_names))
        for model_name in model_names:
            if model_name not in self.models:
                raise KeyError(f"模型未加载: {model_name}")

        results: dict[str, list[np.ndarray | None]] = {
            name: [None] * len(infos) for name in model_names
        }
        # 同一张图可能只缺其中一个模型的缓存：按 infos 原顺序记录每张图还缺哪些模型
        union_missing: list[tuple[int, dict, list[str]]] = []
        for index, info in enumerate(infos):
            needed = []
            for name in model_names:
                cached = self.cache.get(self._cache_key(name), info["file_hash"])
                if cached is None:
                    needed.append(name)
                else:
                    results[name][index] = cached
            if needed:
                union_missing.append((index, info, needed))

        batch_items: dict[str, list] = {name: [] for name in model_names}
        pending_cache: dict[str, list] = {name: [] for name in model_names}

        def flush_batch(name: str) -> None:
            items = batch_items[name]
            if not items:
                return
            batch_items[name] = []
            tensors = [tensor for _index, _file_hash, tensor in items]
            batch = self.torch.stack(tensors).to(self.device, non_blocking=True)
            with self.torch.inference_mode():
                output = self.models[name](batch)
                if isinstance(output, dict):
                    output = output["x_norm_clstoken"]
                output = self.torch.nn.functional.normalize(output.float(), dim=1)
            vectors = output.cpu().numpy().astype(np.float32, copy=False)
            for (index, file_hash, _tensor), vector in zip(items, vectors):
                results[name][index] = vector.copy()
                pending_cache[name].append((file_hash, vector))
            del batch, output
            # 增量落盘：整个 pass 攒到最后一次性提交，中途崩溃会全丢且大事务易锁库
            if len(pending_cache[name]) >= 256:
                self.cache.put_many(self._cache_key(name), pending_cache[name])
                pending_cache[name] = []

        def decode_entry(entry: tuple[int, dict, list[str]]) -> dict:
            _index, info, needed = entry
            image = _open_rgb(info["path"])
            return {name: self.transforms[name](image) for name in needed}

        # 单线程 PIL 解码是瓶颈：线程池预取解码，一次解码喂所有缺该图的模型；
        # 主线程严格按提交顺序消费，各模型攒批顺序 = 其 missing 序列原顺序，
        # 分批切法与逐模型独立跑完全一致；在途任务不超过 batch_size*3，防止解码结果无界堆积
        window = self.batch_size * 3
        pool = ThreadPoolExecutor(max_workers=self.decode_workers)
        try:
            entry_iter = iter(union_missing)
            inflight = deque(
                (entry, pool.submit(decode_entry, entry))
                for entry in itertools.islice(entry_iter, window)
            )
            with tqdm(
                total=len(union_missing),
                desc="深度特征",
                unit="img",
                disable=not union_missing,
            ) as progress:
                while inflight:
                    (index, info, needed), future = inflight.popleft()
                    tensors_by_model = future.result()
                    for name in needed:
                        batch_items[name].append(
                            (index, info["file_hash"], tensors_by_model[name])
                        )
                        if len(batch_items[name]) >= self.batch_size:
                            flush_batch(name)
                    progress.update(1)
                    next_entry = next(entry_iter, None)
                    if next_entry is not None:
                        inflight.append((next_entry, pool.submit(decode_entry, next_entry)))
        finally:
            # 解码线程异常经 future.result() 在主线程抛出；这里兜底取消未启动任务并回收线程
            pool.shutdown(wait=True, cancel_futures=True)

        for name in model_names:
            flush_batch(name)
            if pending_cache[name]:
                self.cache.put_many(self._cache_key(name), pending_cache[name])

        return {
            name: np.stack(results[name]).astype(np.float32, copy=False)
            for name in model_names
        }

    def close(self) -> None:
        self.models.clear()
        self.cache.close()
        if self.device == "cuda":
            self.torch.cuda.empty_cache()


def cosine_topk_pairs(
    embeddings: np.ndarray,
    top_k: int,
    min_similarity: float,
    device: str = "cpu",
    block_size: int = 512,
    mutual: bool = True,
) -> dict[tuple[int, int], float]:
    import torch

    vectors = np.asarray(embeddings, dtype=np.float32)
    count = vectors.shape[0]
    if count < 2 or top_k < 1:
        return {}

    target_device = resolve_device(device)
    tensor = None
    try:
        tensor = torch.from_numpy(vectors).to(target_device)
        tensor = torch.nn.functional.normalize(tensor, dim=1)
        if target_device == "cuda":
            free_memory, _total_memory = torch.cuda.mem_get_info()
            safe_rows = max(1, int((free_memory * 0.25) / max(count * 4, 1)))
            block_size = min(block_size, safe_rows)
        neighbor_maps: list[dict[int, float]] = [dict() for _ in range(count)]
        effective_k = min(top_k + 1, count)

        for start in tqdm(range(0, count, block_size), desc="向量近邻", unit="block"):
            stop = min(count, start + block_size)
            similarities = tensor[start:stop] @ tensor.T
            values, indices = torch.topk(similarities, k=effective_k, dim=1)
            values = values.cpu().numpy()
            indices = indices.cpu().numpy()
            for offset, (row_values, row_indices) in enumerate(zip(values, indices)):
                source = start + offset
                for similarity, target in zip(row_values, row_indices):
                    target = int(target)
                    similarity = float(similarity)
                    if target != source and similarity >= min_similarity:
                        neighbor_maps[source][target] = similarity
            del similarities, values, indices
    except torch.OutOfMemoryError:
        if target_device != "cuda":
            raise
        if tensor is not None:
            del tensor
        torch.cuda.empty_cache()
        print("[警告] GPU 向量检索显存不足，自动切换到 CPU 分块检索。")
        return cosine_topk_pairs(
            embeddings,
            top_k,
            min_similarity,
            device="cpu",
            block_size=min(block_size, 256),
            mutual=mutual,
        )

    pairs = {}
    for source, neighbors in enumerate(neighbor_maps):
        for target, similarity in neighbors.items():
            if mutual and source not in neighbor_maps[target]:
                continue
            key = tuple(sorted((source, target)))
            pairs[key] = max(pairs.get(key, -1.0), similarity)
    return pairs


def prepare_models(root: str | os.PathLike[str], device: str = "cpu") -> dict[str, str]:
    extractor = DeepEmbeddingExtractor(root, device=device, batch_size=1)
    paths = {
        "sscd": str(extractor.root / SSCD_FILENAME),
        "dino_torch_home": os.environ["TORCH_HOME"],
    }
    extractor.close()
    return paths


# ---- Kaloscope ONNX Style Embedding Extractor ----

_PROJECTION_CACHE: dict[tuple[int, int, int, int], tuple[np.ndarray, np.ndarray]] = {}
_EMBEDDING_OUTPUT_HINTS = ("embed", "feat", "penultimate", "hidden", "pool", "repr")
_LOGITS_OUTPUT_HINTS = ("logit", "prob", "score", "artist", "class")


def kaloscope_model_paths(root: str | os.PathLike[str]) -> tuple[Path, Path]:
    base = Path(os.path.abspath(os.fspath(Path(root).expanduser()))) / KALOSCOPE_SUBDIR
    return base / KALOSCOPE_ONNX_FILENAME, base / KALOSCOPE_MAPPING_FILENAME


def resolve_onnx_providers(device: str = "auto") -> list[str]:
    import onnxruntime as ort

    available = list(ort.get_available_providers())
    if device == "cpu":
        return ["CPUExecutionProvider"]
    if device == "cuda":
        if "CUDAExecutionProvider" not in available:
            raise RuntimeError("指定了 CUDA，但当前 ONNX Runtime 未检测到可用 CUDAExecutionProvider")
        return ["CUDAExecutionProvider", "CPUExecutionProvider"]
    if "CUDAExecutionProvider" in available:
        return ["CUDAExecutionProvider", "CPUExecutionProvider"]
    return ["CPUExecutionProvider"]


def _open_rgb_white_alpha(path: str) -> Image.Image:
    flags = os.O_RDONLY | int(getattr(os, "O_NOFOLLOW", 0))
    descriptor = os.open(path, flags)
    try:
        info = os.fstat(descriptor)
        if not stat.S_ISREG(info.st_mode):
            raise OSError(f"图片不是普通文件: {path}")
        handle = os.fdopen(descriptor, "rb")
    except Exception:
        os.close(descriptor)
        raise
    with handle, Image.open(handle) as opened:
        image = ImageOps.exif_transpose(opened)
        if image.mode in ("RGBA", "LA") or (
            image.mode == "P" and "transparency" in image.info
        ):
            rgba = image.convert("RGBA")
            canvas = Image.new("RGBA", rgba.size, (255, 255, 255, 255))
            return Image.alpha_composite(canvas, rgba).convert("RGB")
        return image.convert("RGB").copy()


def preprocess_kaloscope_image(
    image: Image.Image,
    *,
    target_size: int = KALOSCOPE_INPUT_SIZE,
    crop_pct: float = KALOSCOPE_CROP_PCT,
) -> np.ndarray:
    """Kaloscope v2.0 (lsnet_xl_artist_448) ImageNet preprocessing.

    Follows timm `resolve_data_config` for `lsnet_artist._cfg_artist`:
    EXIF transpose, white-background alpha composite to RGB, bicubic resize so short side
    equals `floor(target_size / crop_pct)` (497 for 448), center crop to `target_size`,
    scale to [0, 1], normalize with ImageNet mean/std, and transpose to CHW float32.
    """
    transposed = ImageOps.exif_transpose(image)
    if transposed.mode in ("RGBA", "LA") or (
        transposed.mode == "P" and "transparency" in transposed.info
    ):
        rgba = transposed.convert("RGBA")
        canvas = Image.new("RGBA", rgba.size, (255, 255, 255, 255))
        rgb = Image.alpha_composite(canvas, rgba).convert("RGB")
    else:
        rgb = transposed.convert("RGB")
    width, height = rgb.size
    if width <= 0 or height <= 0:
        raise ValueError("图片尺寸无效")
    scale_side = max(target_size, int(math.floor(target_size / crop_pct)))
    scale = scale_side / min(width, height)
    resized_w = max(target_size, int(round(width * scale)))
    resized_h = max(target_size, int(round(height * scale)))
    rgb = rgb.resize((resized_w, resized_h), Image.Resampling.BICUBIC)
    left = (resized_w - target_size) // 2
    top = (resized_h - target_size) // 2
    cropped = rgb.crop((left, top, left + target_size, top + target_size))
    array = np.asarray(cropped, dtype=np.float32) / 255.0
    mean = np.asarray(KALOSCOPE_IMAGENET_MEAN, dtype=np.float32)
    std = np.asarray(KALOSCOPE_IMAGENET_STD, dtype=np.float32)
    normalized = (array - mean) / std
    return np.ascontiguousarray(normalized.transpose(2, 0, 1), dtype=np.float32)


def load_kaloscope_class_mapping(path: Path) -> dict[int, str]:
    _reject_managed_symlink(path)
    mapping: dict[int, str] = {}
    flags = os.O_RDONLY | int(getattr(os, "O_NOFOLLOW", 0))
    descriptor = os.open(path, flags)
    try:
        info = os.fstat(descriptor)
        if not stat.S_ISREG(info.st_mode):
            raise RuntimeError(f"Kaloscope 类别映射文件不是普通文件: {path.name}")
        handle = os.fdopen(descriptor, "r", encoding="utf-8-sig", newline="")
    except Exception:
        os.close(descriptor)
        raise
    with handle:
        reader = csv.DictReader(handle)
        if not reader.fieldnames or "class_id" not in reader.fieldnames or "class_name" not in reader.fieldnames:
            raise RuntimeError(f"Kaloscope 类别映射文件缺少 class_id/class_name 字段: {path.name}")
        for row in reader:
            raw_id = (row.get("class_id") or "").strip()
            raw_name = (row.get("class_name") or "").strip()
            if not raw_id or not raw_name:
                continue
            mapping[int(raw_id)] = raw_name
    return mapping


def _l2_normalize_rows(matrix: np.ndarray) -> np.ndarray:
    arr = np.asarray(matrix, dtype=np.float32)
    if arr.ndim == 1:
        arr = arr[None, :]
    norms = np.linalg.norm(arr, axis=1, keepdims=True)
    norms = np.where(norms > 1e-12, norms, 1.0)
    return (arr / norms).astype(np.float32, copy=False)


def _stable_log_softmax(values: np.ndarray, axis: int = -1) -> np.ndarray:
    arr = np.asarray(values, dtype=np.float64)
    shifted = arr - np.max(arr, axis=axis, keepdims=True)
    log_sum_exp = np.log(np.sum(np.exp(shifted), axis=axis, keepdims=True))
    return shifted - log_sum_exp


def _sparse_rademacher_params(
    in_dim: int,
    out_dim: int,
    seed: int = KALOSCOPE_PROJECTION_SEED,
    sparsity: int = 4,
) -> tuple[np.ndarray, np.ndarray]:
    key = (in_dim, out_dim, seed, sparsity)
    cached = _PROJECTION_CACHE.get(key)
    if cached is not None:
        return cached
    rng = np.random.default_rng(seed)
    buckets = rng.integers(0, out_dim, size=(sparsity, in_dim), dtype=np.int32)
    signs = rng.choice(np.array([-1.0, 1.0], dtype=np.float64), size=(sparsity, in_dim))
    signs /= math.sqrt(float(sparsity))
    _PROJECTION_CACHE[key] = (buckets, signs)
    return buckets, signs


def _sparse_rademacher_project(
    matrix: np.ndarray,
    out_dim: int,
    *,
    seed: int = KALOSCOPE_PROJECTION_SEED,
    sparsity: int = 4,
) -> np.ndarray:
    arr = np.asarray(matrix, dtype=np.float64)
    in_dim = arr.shape[1]
    buckets, signs = _sparse_rademacher_params(in_dim, out_dim, seed=seed, sparsity=sparsity)
    projected = np.zeros((arr.shape[0], out_dim), dtype=np.float64)
    for row_index in range(arr.shape[0]):
        row = arr[row_index]
        for round_idx in range(sparsity):
            projected[row_index] += np.bincount(
                buckets[round_idx],
                weights=row * signs[round_idx],
                minlength=out_dim,
            )
    return projected


def kaloscope_logits_to_embedding(
    logits: np.ndarray,
    *,
    temperature: float = KALOSCOPE_LOGIT_TEMPERATURE,
    max_raw_dim: int = KALOSCOPE_MAX_RAW_DIM,
    projected_dim: int = KALOSCOPE_PROJECTED_DIM,
) -> np.ndarray:
    """Convert raw Kaloscope artist logits to L2-normalized style embeddings.

    Computes temperature-scaled `log_softmax(logits / T)` and transforms it via
    Positive Pointwise Mutual Information over the uniform artist prior:
    `ppmi_c = max(log_softmax(logits / T)_c + log(C), 0.0)`.
    This removes the constant negative offset and 39,200+ below-chance tail classes
    that would otherwise dominate cosine similarity across 39,261 Danbooru artists,
    while preserving rich continuous multi-artist neighborhood geometry (including for
    unlisted or blended-style artists). Rows with flat logits fall back to centered
    log-softmax. When class count exceeds `max_raw_dim`, applies a deterministic
    fixed-seed sparse Rademacher projection to `projected_dim` (512) before L2-normalizing
    so embeddings remain compact in `embeddings.sqlite3` and fast for CPU PCA/t-SNE.
    """
    arr = np.asarray(logits, dtype=np.float64)
    if arr.ndim == 1:
        arr = arr[None, :]
    if arr.ndim != 2 or arr.shape[1] == 0 or not np.isfinite(arr).all():
        raise RuntimeError("Kaloscope 风格模型 logits 输出无效")
    temp = max(float(temperature), 1e-3)
    log_probs = _stable_log_softmax(arr / temp, axis=1)
    num_classes = arr.shape[1]
    ppmi = np.maximum(log_probs + math.log(float(num_classes)), 0.0)
    row_norms = np.linalg.norm(ppmi, axis=1)
    if np.any(row_norms <= 1e-12):
        centered = log_probs - log_probs.mean(axis=1, keepdims=True)
        ppmi = np.where((row_norms <= 1e-12)[:, None], centered, ppmi)
    if ppmi.shape[1] > max_raw_dim:
        ppmi = _sparse_rademacher_project(ppmi, projected_dim)
    return _l2_normalize_rows(ppmi)


def kaloscope_top_artists(
    logits: np.ndarray,
    class_mapping: dict[int, str],
    *,
    top_k: int = 5,
) -> list[list[dict[str, Any]]]:
    if not class_mapping or top_k <= 0:
        return [[] for _ in range(len(logits))]
    arr = np.asarray(logits, dtype=np.float64)
    if arr.ndim == 1:
        arr = arr[None, :]
    probs = np.exp(_stable_log_softmax(arr, axis=1))
    num_classes = probs.shape[1]
    k = min(int(top_k), num_classes)
    results: list[list[dict[str, Any]]] = []
    for row in probs:
        if k < num_classes:
            candidates = np.argpartition(row, -k)[-k:]
            ordered = candidates[np.argsort(-row[candidates], kind="stable")]
        else:
            ordered = np.argsort(-row, kind="stable")[:k]
        entries = []
        for idx in ordered:
            artist = class_mapping.get(int(idx))
            if artist:
                entries.append({"artist": artist, "score": round(float(row[int(idx)]), 6)})
        results.append(entries)
    return results


def _positive_int(value: Any) -> int | None:
    if isinstance(value, int) and not isinstance(value, bool) and value > 0:
        return int(value)
    return None


class KaloscopeStyleExtractor:
    """ONNX Runtime style embedding & artist-affinity extractor for Kaloscope checkpoints.

    Supports both:
    - Single-output logits checkpoints (verified for `DraconicDragon/Kaloscope-onnx` v2.0
      `v2.0/kaloscope_2-0.onnx`, LSNet-XL 448x448, 39,261 artist classes): builds compact
      L2-normalized temperature-scaled artist-space embeddings plus top-K artist predictions.
    - Dual-output or penultimate-embedding checkpoints exposing a feature tensor alongside
      (or instead of) logits: uses the L2-normalized penultimate embedding directly while
      still extracting top-K artist predictions when logits + `class_mapping.csv` are present.
    """

    cache_key = KALOSCOPE_CACHE_KEY

    def __init__(
        self,
        root: str | os.PathLike[str],
        *,
        device: str = "auto",
        batch_size: int = 8,
        decode_workers: int = 4,
        model_path: str | os.PathLike[str] | None = None,
        mapping_path: str | os.PathLike[str] | None = None,
        verify_sha256: bool = False,
        intra_op_threads: int | None = None,
        top_k: int = 5,
        temperature: float = KALOSCOPE_LOGIT_TEMPERATURE,
    ) -> None:
        import onnxruntime as ort

        self.root = model_root(root)
        default_model, default_mapping = kaloscope_model_paths(self.root)
        self.model_path = Path(os.path.abspath(os.fspath(model_path))) if model_path is not None else default_model
        self.mapping_path = Path(os.path.abspath(os.fspath(mapping_path))) if mapping_path is not None else default_mapping
        _reject_managed_symlink(self.model_path)
        _reject_managed_symlink(self.mapping_path)
        try:
            model_stat = self.model_path.lstat()
        except OSError as error:
            raise RuntimeError("缺少 Kaloscope 风格模型，请先安装 kaloscope-style 模型") from error
        if not stat.S_ISREG(model_stat.st_mode) or model_stat.st_size <= 0:
            raise RuntimeError("缺少 Kaloscope 风格模型，请先安装 kaloscope-style 模型")
        if verify_sha256:
            verify_file(self.model_path, KALOSCOPE_ONNX_SHA256)
            if self.mapping_path.is_file():
                verify_file(self.mapping_path, KALOSCOPE_MAPPING_SHA256)

        self.class_mapping: dict[int, str] = (
            load_kaloscope_class_mapping(self.mapping_path) if self.mapping_path.is_file() else {}
        )
        self.device = device
        self.batch_size = max(1, int(batch_size))
        self.decode_workers = max(1, int(decode_workers))
        self.top_k = max(1, int(top_k))
        self.temperature = float(temperature)

        settings = ort.SessionOptions()
        threads = intra_op_threads if intra_op_threads and intra_op_threads > 0 else min(4, os.cpu_count() or 1)
        settings.intra_op_num_threads = max(1, int(threads))
        settings.inter_op_num_threads = 1
        settings.log_severity_level = 3
        providers = resolve_onnx_providers(device)
        self.session: Any = ort.InferenceSession(
            str(self.model_path),
            sess_options=settings,
            providers=providers,
        )
        self.providers = list(self.session.get_providers()) if hasattr(self.session, "get_providers") else providers
        self._inspect_io()
        self.cache = EmbeddingCache(self.root / "embeddings.sqlite3")

    def _inspect_io(self) -> None:
        inputs = self.session.get_inputs()
        outputs = self.session.get_outputs()
        if not inputs or not outputs:
            raise RuntimeError("Kaloscope ONNX 模型缺少输入或输出节点")

        primary_input = inputs[0]
        self.input_name = primary_input.name
        shape = list(getattr(primary_input, "shape", ()) or ())
        inferred_size = KALOSCOPE_INPUT_SIZE
        if len(shape) == 4:
            height = _positive_int(shape[2])
            width = _positive_int(shape[3])
            if height is not None and width is not None and height == width:
                inferred_size = height
        self.input_size = inferred_size

        self.embedding_output_name: str | None = None
        self.logits_output_name: str | None = None

        if len(outputs) == 1:
            name = outputs[0].name
            lowered = name.lower()
            if any(hint in lowered for hint in _EMBEDDING_OUTPUT_HINTS) and not any(
                hint in lowered for hint in _LOGITS_OUTPUT_HINTS
            ):
                self.embedding_output_name = name
            else:
                self.logits_output_name = name
        else:
            for output in outputs:
                lowered = output.name.lower()
                if self.embedding_output_name is None and any(hint in lowered for hint in _EMBEDDING_OUTPUT_HINTS):
                    self.embedding_output_name = output.name
                elif self.logits_output_name is None and any(hint in lowered for hint in _LOGITS_OUTPUT_HINTS):
                    self.logits_output_name = output.name
            if self.embedding_output_name is None or self.logits_output_name is None:
                # Fallback by trailing dimension: smaller dim is penultimate feature, larger is class logits.
                dims = []
                for output in outputs:
                    out_shape = list(getattr(output, "shape", ()) or ())
                    trailing = _positive_int(out_shape[-1]) if out_shape else None
                    dims.append((output.name, trailing))
                mapped_count = len(self.class_mapping)
                if self.logits_output_name is None and mapped_count > 0:
                    for name, dim in dims:
                        if dim == mapped_count and name != self.embedding_output_name:
                            self.logits_output_name = name
                            break
                remaining = [(name, dim) for name, dim in dims if name not in (self.embedding_output_name, self.logits_output_name)]
                if self.embedding_output_name is None and self.logits_output_name is None:
                    sortable = sorted(remaining, key=lambda pair: (pair[1] is None, pair[1] or 0))
                    self.embedding_output_name = sortable[0][0]
                    self.logits_output_name = sortable[-1][0]
                elif self.embedding_output_name is None and remaining:
                    self.embedding_output_name = remaining[0][0]
                elif self.logits_output_name is None and remaining:
                    self.logits_output_name = remaining[0][0]

        if self.embedding_output_name and self.logits_output_name:
            self.output_mode = "penultimate+logits"
        elif self.embedding_output_name:
            self.output_mode = "penultimate"
        else:
            self.output_mode = "logits"

        self._output_names: list[str] = []
        if self.embedding_output_name:
            self._output_names.append(self.embedding_output_name)
        if self.logits_output_name and self.logits_output_name not in self._output_names:
            self._output_names.append(self.logits_output_name)

    @property
    def architecture_summary(self) -> dict[str, Any]:
        return {
            "repo": KALOSCOPE_REPO,
            "revision": KALOSCOPE_REVISION,
            "input_name": self.input_name,
            "input_size": self.input_size,
            "output_mode": self.output_mode,
            "embedding_output": self.embedding_output_name,
            "logits_output": self.logits_output_name,
            "class_count": len(self.class_mapping),
            "cache_key": self.cache_key,
        }

    def _run_batch(self, batch: np.ndarray, *, top_k: int) -> tuple[np.ndarray, list[list[dict[str, Any]]]]:
        if self.session is None:
            raise RuntimeError("KaloscopeStyleExtractor 已关闭")
        raw_outputs = self.session.run(self._output_names, {self.input_name: batch})
        by_name = dict(zip(self._output_names, raw_outputs))
        batch_size = int(batch.shape[0])

        logits = by_name.get(self.logits_output_name) if self.logits_output_name else None
        if self.embedding_output_name is not None:
            raw_emb = np.asarray(by_name[self.embedding_output_name], dtype=np.float32)
            if raw_emb.ndim != 2 or raw_emb.shape[0] != batch_size or raw_emb.shape[1] == 0 or not np.isfinite(raw_emb).all():
                raise RuntimeError("Kaloscope 风格特征输出无效")
            vectors = _l2_normalize_rows(raw_emb)
        else:
            if logits is None:
                raise RuntimeError("Kaloscope 模型未返回有效输出")
            raw_logits = np.asarray(logits, dtype=np.float64)
            if raw_logits.ndim != 2 or raw_logits.shape[0] != batch_size:
                raise RuntimeError("Kaloscope logits 输出形状无效")
            vectors = kaloscope_logits_to_embedding(raw_logits, temperature=self.temperature)

        predictions: list[list[dict[str, Any]]]
        if logits is not None and self.class_mapping:
            raw_logits = np.asarray(logits, dtype=np.float64)
            if raw_logits.ndim == 2 and raw_logits.shape[0] == batch_size and np.isfinite(raw_logits).all():
                predictions = kaloscope_top_artists(raw_logits, self.class_mapping, top_k=top_k)
            else:
                predictions = [[] for _ in range(batch_size)]
        else:
            predictions = [[] for _ in range(batch_size)]
        return vectors, predictions

    def predict_artists(self, image: Image.Image, top_k: int | None = None) -> list[dict[str, Any]]:
        if not self.logits_output_name or not self.class_mapping:
            return []
        tensor = preprocess_kaloscope_image(image, target_size=self.input_size)[None]
        _vectors, predictions = self._run_batch(tensor, top_k=self.top_k if top_k is None else top_k)
        return predictions[0]

    def encode_infos(self, infos: list[dict]) -> np.ndarray:
        vectors, _predictions = self.encode_with_predictions(infos)
        return vectors

    def encode_with_predictions(
        self,
        infos: list[dict],
        *,
        top_k: int | None = None,
    ) -> tuple[np.ndarray, dict[str, list[dict[str, Any]]]]:
        if not infos:
            return np.zeros((0, 0), dtype=np.float32), {}
        effective_top_k = self.top_k if top_k is None else max(1, int(top_k))
        results: list[np.ndarray | None] = [None] * len(infos)
        predictions_by_hash: dict[str, list[dict[str, Any]]] = {}
        missing: list[tuple[int, dict]] = []

        for index, info in enumerate(infos):
            file_hash = info["file_hash"]
            cached = self.cache.get(self.cache_key, file_hash)
            if cached is not None:
                results[index] = cached
                if file_hash not in predictions_by_hash:
                    meta = self.cache.get_meta(self.cache_key, file_hash)
                    if isinstance(meta, dict) and isinstance(meta.get("top_artists"), list):
                        predictions_by_hash[file_hash] = meta["top_artists"][:effective_top_k]
            else:
                missing.append((index, info))

        batch_items: list[tuple[int, str, np.ndarray]] = []
        pending_vectors: list[tuple[str, np.ndarray]] = []
        pending_meta: list[tuple[str, Any]] = []

        def flush_batch() -> None:
            if not batch_items:
                return
            items = list(batch_items)
            batch_items.clear()
            batch = np.stack([tensor for _index, _file_hash, tensor in items], axis=0).astype(np.float32, copy=False)
            vectors, preds = self._run_batch(batch, top_k=effective_top_k)
            for (index, file_hash, _tensor), vector, top_artists in zip(items, vectors, preds):
                results[index] = vector.copy()
                pending_vectors.append((file_hash, vector))
                if top_artists:
                    predictions_by_hash[file_hash] = top_artists
                    pending_meta.append((file_hash, {"top_artists": top_artists}))
            if len(pending_vectors) >= 256:
                self.cache.put_many(self.cache_key, pending_vectors)
                pending_vectors.clear()
                if pending_meta:
                    self.cache.put_many_meta(self.cache_key, pending_meta)
                    pending_meta.clear()

        def decode_entry(entry: tuple[int, dict]) -> np.ndarray:
            _index, info = entry
            image = _open_rgb_white_alpha(info["path"])
            return preprocess_kaloscope_image(image, target_size=self.input_size)

        window = self.batch_size * 3
        pool = ThreadPoolExecutor(max_workers=self.decode_workers)
        try:
            entry_iter = iter(missing)
            inflight = deque(
                (entry, pool.submit(decode_entry, entry))
                for entry in itertools.islice(entry_iter, window)
            )
            with tqdm(
                total=len(missing),
                desc="画风特征",
                unit="img",
                disable=not missing,
            ) as progress:
                while inflight:
                    (index, info), future = inflight.popleft()
                    tensor = future.result()
                    batch_items.append((index, info["file_hash"], tensor))
                    if len(batch_items) >= self.batch_size:
                        flush_batch()
                    progress.update(1)
                    next_entry = next(entry_iter, None)
                    if next_entry is not None:
                        inflight.append((next_entry, pool.submit(decode_entry, next_entry)))
        finally:
            pool.shutdown(wait=True, cancel_futures=True)

        flush_batch()
        if pending_vectors:
            self.cache.put_many(self.cache_key, pending_vectors)
        if pending_meta:
            self.cache.put_many_meta(self.cache_key, pending_meta)

        stacked = np.stack([vector for vector in results if vector is not None]).astype(np.float32, copy=False)
        return stacked, predictions_by_hash

    def close(self) -> None:
        self.session = None
        self.cache.close()
