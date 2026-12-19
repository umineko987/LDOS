from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime, timezone
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import numpy as np
from PIL import Image


ROOT = Path(__file__).resolve().parents[1]
ATLAS_WORKER = ROOT / "dedup" / "atlas_worker.py"
AUDIT_WORKER = ROOT / "dedup" / "style_audit_worker.py"
sys.path.insert(0, str(ROOT / "dedup"))

import atlas_worker  # noqa: E402
import dedup_models  # noqa: E402
import style_audit_worker  # noqa: E402


PROFILE = SimpleNamespace(workers=2, deep_batch_size=4, model_decode_workers=1, torch_threads=2)


# ---- Pure-Python ONNX ModelProto builder for real offline ORT CPU tests ----

def _varint(val: int) -> bytes:
    out = bytearray()
    v = int(val)
    if v < 0:
        v &= (1 << 64) - 1
    while True:
        byte = v & 0x7F
        v >>= 7
        if v:
            out.append(byte | 0x80)
        else:
            out.append(byte)
            break
    return bytes(out)


def _tag(field: int, wire: int) -> bytes:
    return _varint((field << 3) | wire)


def _ld(field: int, data: bytes) -> bytes:
    return _tag(field, 2) + _varint(len(data)) + data


def _vi(field: int, val: int) -> bytes:
    return _tag(field, 0) + _varint(val)


def _tensor_proto(name: str, array: np.ndarray) -> bytes:
    arr = np.ascontiguousarray(array, dtype=np.float32)
    return b"".join([
        b"".join(_vi(1, dim) for dim in arr.shape),
        _vi(2, 1),  # FLOAT
        _ld(8, name.encode("utf-8")),
        _ld(9, arr.tobytes()),
    ])


def _value_info(name: str, dims: list[int | str]) -> bytes:
    shape_parts = []
    for dim in dims:
        dim_msg = _ld(2, dim.encode("utf-8")) if isinstance(dim, str) else _vi(1, dim)
        shape_parts.append(_ld(1, dim_msg))
    tensor_type = _vi(1, 1) + _ld(2, b"".join(shape_parts))
    return _ld(1, name.encode("utf-8")) + _ld(2, _ld(1, tensor_type))


def _node(op_type: str, inputs: list[str], outputs: list[str], name: str) -> bytes:
    parts = [_ld(1, x.encode("utf-8")) for x in inputs]
    parts += [_ld(2, y.encode("utf-8")) for y in outputs]
    parts += [_ld(3, name.encode("utf-8")), _ld(4, op_type.encode("utf-8"))]
    return b"".join(parts)


def build_synthetic_kaloscope_onnx(
    *,
    img_size: int = 16,
    embed_dim: int = 6,
    num_classes: int = 8,
    dual_output: bool = False,
    seed: int = 42,
) -> bytes:
    """Create a real, valid ONNX opset-13 model executable by onnxruntime CPUExecutionProvider."""
    rng = np.random.default_rng(seed)
    w_emb = rng.normal(scale=0.8, size=(3, embed_dim)).astype(np.float32)
    w_cls = rng.normal(scale=2.2, size=(embed_dim, num_classes)).astype(np.float32)
    nodes = [
        _node("GlobalAveragePool", ["input"], ["gap"], "gap_node"),
        _node("Flatten", ["gap"], ["flat"], "flat_node"),
        _node("MatMul", ["flat", "W_emb"], ["embedding"], "emb_node"),
        _node("MatMul", ["embedding", "W_cls"], ["output"], "cls_node"),
    ]
    inits = [_tensor_proto("W_emb", w_emb), _tensor_proto("W_cls", w_cls)]
    inputs = [_value_info("input", ["batch", 3, img_size, img_size])]
    if dual_output:
        outputs = [
            _value_info("embedding", ["batch", embed_dim]),
            _value_info("output", ["batch", num_classes]),
        ]
    else:
        outputs = [_value_info("output", ["batch", num_classes])]
    graph = b"".join([
        *(_ld(1, n) for n in nodes),
        _ld(2, b"synthetic_kaloscope"),
        *(_ld(5, init) for init in inits),
        *(_ld(11, inp) for inp in inputs),
        *(_ld(12, out) for out in outputs),
    ])
    opset = _ld(1, b"") + _vi(2, 13)
    return _vi(1, 7) + _ld(7, graph) + _ld(8, opset)


def write_kaloscope_fixture(
    model_dir: Path,
    *,
    dual_output: bool = False,
    with_mapping: bool = True,
    img_size: int = 16,
    num_classes: int = 8,
) -> tuple[Path, Path]:
    onnx_path, mapping_path = dedup_models.kaloscope_model_paths(model_dir)
    onnx_path.parent.mkdir(parents=True, exist_ok=True)
    onnx_path.write_bytes(
        build_synthetic_kaloscope_onnx(
            img_size=img_size,
            embed_dim=6,
            num_classes=num_classes,
            dual_output=dual_output,
        )
    )
    if with_mapping:
        rows = ["class_id,class_name"]
        names = ["'o'ne", "wlop", "ask_(zi画师)", "mika_pikazo", "cogecha", "kuvshinov_ilya", "hiten", "kantoku"]
        for idx in range(num_classes):
            rows.append(f"{idx},{names[idx % len(names)]}")
        mapping_path.write_text("\n".join(rows) + "\n", encoding="utf-8")
    return onnx_path, mapping_path


def utc_ts(year: int, month: int, day: int = 15) -> float:
    return datetime(year, month, day, tzinfo=timezone.utc).timestamp()


def write_png(path: Path, color: tuple[int, ...], size: tuple[int, int] = (32, 32), mode: str = "RGB") -> str:
    path.parent.mkdir(parents=True, exist_ok=True)
    Image.new(mode, size, color).save(path)
    return hashlib.sha256(path.read_bytes()).hexdigest()


class FakeCCIPModels:
    """Deterministic CCIP test runtime implementing the exact FilterModels feature_batch/distance_matrix API."""

    def __init__(self, feature_map: dict[tuple[int, int, int], np.ndarray], distance_fn) -> None:
        self.feature_map = feature_map
        self.distance_fn = distance_fn
        self.batch_sizes = []
        self.distance_calls = 0

    def feature_batch(self, images: list[Image.Image]) -> np.ndarray:
        self.batch_sizes.append(len(images))
        return np.asarray([self.feature_map[image.getpixel((0, 0))] for image in images], dtype=np.float32)

    def distance_matrix(self, features: list[np.ndarray]) -> np.ndarray:
        self.distance_calls += 1
        return np.asarray([[self.distance_fn(a, b) for b in features] for a in features], dtype=np.float64)


# ---- 1. Kaloscope Style Extractor Tests ----

class KaloscopeStyleExtractorTests(unittest.TestCase):
    def setUp(self) -> None:
        self._temp = tempfile.TemporaryDirectory()
        self.addCleanup(self._temp.cleanup)
        self.root = Path(self._temp.name)
        self.model_dir = self.root / "models"

    def test_preprocessing_matches_imagenet_and_composites_alpha_on_white(self) -> None:
        transparent = Image.new("RGBA", (60, 40), (255, 0, 0, 0))
        tensor = dedup_models.preprocess_kaloscope_image(transparent, target_size=32)
        self.assertEqual(tensor.shape, (3, 32, 32))
        self.assertEqual(tensor.dtype, np.float32)
        expected_white = (1.0 - np.asarray(dedup_models.KALOSCOPE_IMAGENET_MEAN, dtype=np.float32)) / np.asarray(
            dedup_models.KALOSCOPE_IMAGENET_STD, dtype=np.float32
        )
        np.testing.assert_allclose(tensor[:, 0, 0], expected_white, rtol=1e-5, atol=1e-5)

        red = Image.new("RGB", (50, 100), (255, 0, 0))
        red_tensor = dedup_models.preprocess_kaloscope_image(red, target_size=448)
        self.assertEqual(red_tensor.shape, (3, 448, 448))
        expected_red = (np.array([1.0, 0.0, 0.0], dtype=np.float32) - np.asarray(dedup_models.KALOSCOPE_IMAGENET_MEAN, dtype=np.float32)) / np.asarray(
            dedup_models.KALOSCOPE_IMAGENET_STD, dtype=np.float32
        )
        np.testing.assert_allclose(red_tensor[:, 224, 224], expected_red, rtol=1e-5, atol=1e-5)

    def test_real_ort_logits_only_checkpoint_embeddings_predictions_and_cache(self) -> None:
        write_kaloscope_fixture(self.model_dir, dual_output=False, with_mapping=True, img_size=16, num_classes=8)
        images = [
            (self.root / "img" / "a.png", (240, 20, 20)),
            (self.root / "img" / "b.png", (20, 240, 20)),
            (self.root / "img" / "c.png", (20, 20, 240)),
        ]
        infos = [{"path": str(path), "file_hash": write_png(path, color)} for path, color in images]

        extractor = dedup_models.KaloscopeStyleExtractor(self.model_dir, device="cpu", batch_size=2, decode_workers=1)
        try:
            self.assertEqual(extractor.output_mode, "logits")
            self.assertEqual(extractor.input_size, 16)
            self.assertEqual(extractor.class_mapping[0], "'o'ne")
            vectors, preds = extractor.encode_with_predictions(infos, top_k=3)
            self.assertEqual(vectors.shape, (3, 1536))
            self.assertEqual(vectors.dtype, np.float32)
            norms = np.linalg.norm(vectors, axis=1)
            np.testing.assert_allclose(norms, np.ones(3), atol=1e-5)
            # Distinct colors must map to distinct style vectors.
            self.assertLess(float(np.dot(vectors[0], vectors[1])), 0.999)
            for info in infos:
                top_list = preds[info["file_hash"]]
                self.assertEqual(len(top_list), 3)
                self.assertGreaterEqual(top_list[0]["score"], top_list[1]["score"])
                self.assertIn(top_list[0]["artist"], set(extractor.class_mapping.values()))
        finally:
            extractor.close()

        # Second extractor must hit SQLite cache for BOTH vectors and top_artists without calling session.run.
        second = dedup_models.KaloscopeStyleExtractor(self.model_dir, device="cpu", batch_size=2, decode_workers=1)
        try:
            second.session = mock.Mock(side_effect=AssertionError("should not infer on cache hit"))
            cached_vectors, cached_preds = second.encode_with_predictions(infos, top_k=3)
            np.testing.assert_allclose(cached_vectors, vectors, atol=1e-6)
            self.assertEqual(cached_preds, preds)
            # Distinct cache key must never collide with DINOv2 cache key.
            self.assertIsNone(second.cache.get(dedup_models.DINO_CACHE_KEY, infos[0]["file_hash"]))
            self.assertIsNotNone(second.cache.get(second.cache_key, infos[0]["file_hash"]))
        finally:
            second.close()

    def test_unpinned_dual_output_checkpoint_uses_centered_logits_and_predictions(self) -> None:
        write_kaloscope_fixture(self.model_dir, dual_output=True, with_mapping=True, img_size=16, num_classes=8)
        img_path = self.root / "img" / "dual.png"
        file_hash = write_png(img_path, (180, 90, 40))

        extractor = dedup_models.KaloscopeStyleExtractor(self.model_dir, device="cpu", batch_size=2, decode_workers=1)
        try:
            self.assertEqual(extractor.output_mode, "penultimate+logits")
            self.assertEqual(extractor.embedding_output_name, "embedding")
            self.assertEqual(extractor.logits_output_name, "output")
            vectors, preds = extractor.encode_with_predictions([{"path": str(img_path), "file_hash": file_hash}], top_k=2)
            self.assertEqual(vectors.shape, (1, 1536))
            self.assertIn("centered_rad1536_int8", extractor.cache_key)
            np.testing.assert_allclose(np.linalg.norm(vectors, axis=1), [1.0], atol=1e-5)
            self.assertEqual(len(preds[file_hash]), 2)
        finally:
            extractor.close()

    def test_projection_cache_is_bound_to_metadata_and_recovers_from_truncation(self) -> None:
        import kaloscope_projection as projection

        weights = np.random.default_rng(7).normal(size=(12, 5))
        bias = np.arange(12, dtype=np.float32)
        meta = {"model_sha256": "first", "repr_id": "a"}
        with mock.patch.object(projection, "DIM", 3):
            matrix, offset = projection._projection(self.root, meta, weights, bias)
            with mock.patch.object(projection, "_derive", side_effect=AssertionError("unexpected rebuild")):
                cached = projection._projection(self.root, meta, weights, bias)
                np.testing.assert_array_equal(cached[0], matrix)
            path = self.root / "kaloscope_2-0.svd1024.npz"
            meta["model_sha256"] = "second"
            rebuilt = projection._projection(self.root, meta, weights, -bias)
            np.testing.assert_allclose(rebuilt[1], -offset)
            path.write_bytes(b"truncated")
            restored = projection._projection(self.root, meta, weights, bias)
            np.testing.assert_allclose(restored[1], offset)
            path.unlink()
            sentinel = self.root / "sentinel"
            sentinel.write_bytes(b"untouched")
            path.symlink_to(sentinel)
            with self.assertRaises(OSError):
                projection._projection(self.root, meta, weights, bias)
            self.assertEqual(sentinel.read_bytes(), b"untouched")

    def test_quantized_cache_separates_representations_and_models(self) -> None:
        cache = dedup_models.EmbeddingCache(self.root / "embeddings.sqlite3")
        self.addCleanup(cache.close)
        sha = dedup_models.KALOSCOPE_ONNX_SHA256
        key = dedup_models.kaloscope_repr_id(sha)
        other = dedup_models.kaloscope_repr_id(sha, fallback=True)
        v = np.linspace(-1, 1, 1024, dtype=np.float32)
        v /= np.linalg.norm(v)
        cache.put_many("kaloscope_style_v1", [("file", v)])
        self.assertIsNone(cache.get(key, "file"))
        cache.put_many(key, [("file", v)])
        self.assertIsNone(cache.get(other, "file"))
        self.assertIsNone(cache.get(dedup_models.kaloscope_repr_id("other"), "file"))
        self.assertGreater(np.dot(v, cache.get(key, "file")), 0.999)
        length, = cache.connection.execute("SELECT length(vector) FROM embeddings WHERE model_key=?", (key,)).fetchone()
        self.assertEqual(length, 1028)
    def test_high_dim_39261_logits_projection_preserves_artist_style_geometry(self) -> None:
        rng = np.random.default_rng(7)
        num_classes = 39_261
        # Simulate two images of artist style A (strong logits on classes 10..14) and one of style B (classes 5000..5004).
        logits = rng.normal(loc=0.0, scale=0.4, size=(3, num_classes))
        logits[0, 10:15] += np.array([12.0, 9.0, 7.5, 6.0, 5.0])
        logits[1, 10:15] += np.array([11.5, 9.2, 7.1, 6.3, 4.8])
        logits[2, 5000:5005] += np.array([12.0, 9.0, 7.5, 6.0, 5.0])

        emb = dedup_models.kaloscope_logits_to_embedding(logits)
        self.assertEqual(emb.shape, (3, dedup_models.KALOSCOPE_PROJECTED_DIM))
        self.assertEqual(emb.dtype, np.float32)
        np.testing.assert_allclose(np.linalg.norm(emb, axis=1), np.ones(3), atol=1e-5)
        same_style_sim = float(np.dot(emb[0], emb[1]))
        diff_style_sim = float(np.dot(emb[0], emb[2]))
        # Unlike PPMI, the centered geometry includes the noisy tail of all 39,261 logits.
        exact = atlas_worker.normalize_rows(logits - logits.mean(axis=1, keepdims=True))
        np.testing.assert_allclose(emb @ emb.T, exact @ exact.T, atol=0.06)
        self.assertGreater(same_style_sim, diff_style_sim)
        self.assertLess(diff_style_sim, 0.20)
        # Deterministic across calls.
        np.testing.assert_array_equal(emb, dedup_models.kaloscope_logits_to_embedding(logits))

        # Non-finite logits must be rejected.
        bad = logits[:1].copy()
        bad[0, 0] = np.nan
        with self.assertRaises(RuntimeError):
            dedup_models.kaloscope_logits_to_embedding(bad)

    def test_missing_or_symlinked_kaloscope_model_rejected_without_downloading(self) -> None:
        with self.assertRaisesRegex(RuntimeError, "缺少 Kaloscope"):
            dedup_models.KaloscopeStyleExtractor(self.model_dir, device="cpu")

        onnx_path, _ = write_kaloscope_fixture(self.model_dir, dual_output=False)
        decoy = self.root / "outside.onnx"
        decoy.write_bytes(onnx_path.read_bytes())
        onnx_path.unlink()
        onnx_path.symlink_to(decoy)
        with self.assertRaisesRegex(RuntimeError, "符号链接"):
            dedup_models.KaloscopeStyleExtractor(self.model_dir, device="cpu")


# ---- 2. Dual-Lens Atlas Worker Tests ----

class DualLensAtlasTests(unittest.TestCase):
    def setUp(self) -> None:
        self._temp = tempfile.TemporaryDirectory()
        self.addCleanup(self._temp.cleanup)
        self.root = Path(self._temp.name)
        self.model_dir = self.root / "models"
        self.output_dir = self.root / "out"

    def test_parse_job_lens_metadata_and_digest_separation(self) -> None:
        base_payload = {
            "output_dir": str(self.output_dir),
            "items": [
                {"asset_id": "a1", "path": "/tmp/a1.png", "sha256": "a" * 64, "published_ts": 1700000000, "site": "pixiv"},
                {"asset_id": "a2", "path": "/tmp/a2.png", "sha256": "b" * 64, "published_ts": None, "site": None},
            ],
        }
        content_job = atlas_worker.parse_job(base_payload)
        style_job = atlas_worker.parse_job({**base_payload, "options": {"lens": "style"}})
        self.assertEqual(content_job["options"]["lens"], "content")
        self.assertEqual(style_job["options"]["lens"], "style")
        self.assertEqual(content_job["items"][0]["published_ts"], 1700000000.0)
        self.assertEqual(content_job["items"][0]["site"], "pixiv")
        self.assertNotEqual(atlas_worker.input_digest(content_job), atlas_worker.input_digest(style_job))

        # Changing published_ts changes digest.
        shifted = {
            **base_payload,
            "items": [
                {**base_payload["items"][0], "published_ts": 1710000000},
                base_payload["items"][1],
            ],
            "options": {"lens": "style"},
        }
        self.assertNotEqual(atlas_worker.input_digest(style_job), atlas_worker.input_digest(atlas_worker.parse_job(shifted)))

        for bad in (
            {**base_payload, "options": {"lens": "color"}},
            {**base_payload, "items": [{"asset_id": "a1", "path": "/tmp/a1.png", "published_ts": True}]},
            {**base_payload, "items": [{"asset_id": "a1", "path": "/tmp/a1.png", "published_ts": float("nan")}]},
            {**base_payload, "items": [{"asset_id": "a1", "path": "/tmp/a1.png", "site": 123}]},
        ):
            with self.assertRaises(atlas_worker.JobError):
                atlas_worker.parse_job(bad)

    def test_high_dim_pca_matches_covariance_eigendecomposition(self) -> None:
        rng = np.random.default_rng(19)
        matrix = atlas_worker.normalize_rows(rng.normal(size=(18, 256)))
        projected_svd = atlas_worker.pca(matrix, 10)
        # Reference explicit covariance PCA.
        centered = matrix - matrix.mean(axis=0)
        cov = centered.T @ centered / (len(matrix) - 1)
        vals, vecs = np.linalg.eigh(cov)
        comps = vecs[:, np.argsort(vals)[::-1][:10]].T
        pivots = np.abs(comps).argmax(axis=1)
        signs = np.sign(comps[np.arange(10), pivots])
        signs[signs == 0] = 1.0
        projected_ref = centered @ (comps * signs[:, None]).T
        np.testing.assert_allclose(projected_svd, projected_ref, rtol=1e-5, atol=1e-5)

    def test_style_lens_end_to_end_with_real_synthetic_onnx_centroid_and_top_artists(self) -> None:
        write_kaloscope_fixture(self.model_dir, dual_output=False, with_mapping=True, img_size=16, num_classes=8)
        # 7 warm-red on-style images + 1 blue off-style outlier.
        items = []
        for idx in range(7):
            p = self.root / "imgs" / f"core_{idx}.png"
            sha = write_png(p, (220 + idx * 4, 40, 40))
            items.append({"asset_id": f"core-{idx}", "path": str(p), "sha256": sha, "site": "pixiv"})
        outlier_p = self.root / "imgs" / "outlier.png"
        outlier_sha = write_png(outlier_p, (10, 20, 245))
        items.append({"asset_id": "off-style", "path": str(outlier_p), "sha256": outlier_sha, "site": "danbooru"})

        job = atlas_worker.parse_job({
            "output_dir": str(self.output_dir),
            "items": items,
            "options": {"lens": "style", "iterations": 120, "sprites": False},
        })
        atlas = atlas_worker.run_job(job, model_dir=self.model_dir, device="cpu", profile=PROFILE)

        self.assertEqual(atlas["schema_version"], 1)
        self.assertEqual(atlas["lens"], "style")
        self.assertEqual(atlas["params"]["lens"], "style")
        self.assertIsNone(atlas["era_drift"])  # < 10 dated items
        self.assertTrue(len(atlas["top_artists"]) >= 1)
        self.assertIn("mean_score", atlas["top_artists"][0])
        self.assertIn("top1_count", atlas["top_artists"][0])
        by_id = {entry["asset_id"]: entry for entry in atlas["items"]}
        self.assertIn("style_centroid_distance", by_id["off-style"])
        core_max_dist = max(by_id[f"core-{i}"]["style_centroid_distance"] for i in range(7))
        self.assertGreater(by_id["off-style"]["style_centroid_distance"], core_max_dist)

        # Cached second run must skip KaloscopeStyleExtractor entirely and preserve top_artists!
        with mock.patch.object(dedup_models, "KaloscopeStyleExtractor", side_effect=AssertionError("should use cache")):
            cached_atlas = atlas_worker.run_job(job, model_dir=self.model_dir, device="cpu", profile=PROFILE)
        self.assertEqual(cached_atlas["top_artists"], atlas["top_artists"])
        self.assertEqual(cached_atlas["input_digest"], atlas["input_digest"])

    def test_style_lens_era_drift_detects_sharp_inflection_and_stays_quiet_when_stationary(self) -> None:
        rng = np.random.default_rng(101)
        write_kaloscope_fixture(self.model_dir, dual_output=False, with_mapping=True, img_size=16, num_classes=8)
        dims = dedup_models.KALOSCOPE_PROJECTED_DIM
        era_a_center = atlas_worker.normalize_rows(rng.normal(size=(1, dims)))[0]
        era_b_center = rng.normal(size=(dims,))
        # Make Era B orthogonal to Era A for a clear style shift.
        era_b_center = era_b_center - np.dot(era_b_center, era_a_center) * era_a_center
        era_b_center = era_b_center / np.linalg.norm(era_b_center)

        # Build 20 dated items across 2021-H1 .. 2024-H2 (shift occurs at 2023-H1).
        schedule = [
            (2021, 3, era_a_center), (2021, 5, era_a_center), (2021, 6, era_a_center),
            (2021, 9, era_a_center), (2021, 11, era_a_center),
            (2022, 2, era_a_center), (2022, 4, era_a_center), (2022, 5, era_a_center),
            (2022, 8, era_a_center), (2022, 10, era_a_center),
            (2023, 2, era_b_center), (2023, 4, era_b_center), (2023, 5, era_b_center),
            (2023, 9, era_b_center), (2023, 11, era_b_center),
            (2024, 2, era_b_center), (2024, 5, era_b_center),
            (2024, 8, era_b_center), (2024, 10, era_b_center), (2024, 12, era_b_center),
        ]
        items = []
        cache_pairs = []
        for idx, (year, month, center) in enumerate(schedule):
            p = self.root / "era" / f"{idx:02d}.png"
            sha = write_png(p, ((idx * 11) % 255, 80, 120))
            vec = center + 0.32 * rng.normal(size=dims) / np.sqrt(dims)
            vec = (vec / np.linalg.norm(vec)).astype(np.float32)
            items.append({"asset_id": f"e-{idx:02d}", "path": str(p), "sha256": sha, "published_ts": utc_ts(year, month)})
            cache_pairs.append((sha, vec))

        cache = dedup_models.EmbeddingCache(dedup_models.model_root(self.model_dir) / "embeddings.sqlite3")
        try:
            cache.put_many(dedup_models.kaloscope_cache_key(self.model_dir), cache_pairs)
        finally:
            cache.close()

        job = atlas_worker.parse_job({
            "output_dir": str(self.output_dir),
            "items": items,
            "options": {"lens": "style", "iterations": 120, "sprites": False},
        })
        with mock.patch.object(dedup_models, "KaloscopeStyleExtractor", side_effect=AssertionError("cached")):
            atlas = atlas_worker.run_job(job, model_dir=self.model_dir, device="cpu", profile=PROFILE)

        era = atlas["era_drift"]
        self.assertIsNotNone(era)
        self.assertEqual(era["granularity"], "half_year")
        self.assertEqual(era["dated_items"], 20)
        self.assertEqual(era["coverage"], 1.0)
        self.assertEqual([b["bucket"] for b in era["buckets"]], [
            "2021-H1\u20132021-H2",
            "2022-H1\u20132022-H2",
            "2023-H1\u20132023-H2",
            "2024-H1\u20132024-H2",
        ])
        inflection_buckets = [pt["bucket"] for pt in era["inflection_points"]]
        self.assertEqual(inflection_buckets, ["2023-H1\u20132023-H2"])
        self.assertEqual(era["inflection_points"][0]["previous_bucket"], "2022-H1\u20132022-H2")
        self.assertGreater(era["inflection_points"][0]["drift"], 0.7)
        self.assertGreater(era["cumulative_drift"], 0.7)

        # Stationary quarterly dataset (<= 2.5 years span: 2024-Q1..2025-Q4) must pick quarter granularity and zero inflections.
        stationary_records = [
            {"asset_id": f"s-{i}", "published_ts": utc_ts(2024 + (i // 6), ((i % 6) * 2) + 1)}
            for i in range(12)
        ]
        stationary_vecs = atlas_worker.normalize_rows(
            np.repeat(era_a_center[None, :], 12, axis=0) + 0.16 * rng.normal(size=(12, dims)) / np.sqrt(dims)
        )
        stationary_drift = atlas_worker.compute_era_drift(stationary_records, stationary_vecs)
        self.assertIsNotNone(stationary_drift)
        self.assertEqual(stationary_drift["granularity"], "quarter")
        self.assertEqual(stationary_drift["inflection_points"], [])

        # A late single-image bucket is merged. Reuploads never enter the timeline.
        records = stationary_records + [
            {"asset_id": "tail", "published_ts": utc_ts(2026, 2)},
            {"asset_id": "unreliable", "published_ts": utc_ts(2010, 2), "published_confidence": "reupload"},
        ]
        merged = atlas_worker.compute_era_drift(records, np.vstack([stationary_vecs, era_a_center, era_b_center]))
        self.assertEqual(merged["dated_items"], 13)
        self.assertTrue(all(bucket["count"] >= 5 for bucket in merged["buckets"]))
        self.assertEqual([b["bucket"] for b in merged["buckets"]], ["2024-Q1\u20132024-Q3", "2024-Q4\u20132026-Q1"])
        self.assertTrue(all("start_bucket" not in b and "end_bucket" not in b for b in merged["buckets"]))
        self.assertIn("tail", merged["buckets"][-1]["asset_ids"])
        self.assertNotIn("unreliable", [aid for bucket in merged["buckets"] for aid in bucket["asset_ids"]])
        self.assertLess(stationary_drift["max_step_drift"], 0.05)

    def test_style_lens_missing_model_reports_model_unavailable(self) -> None:
        p = self.root / "imgs" / "one.png"
        sha = write_png(p, (100, 120, 140))
        job = atlas_worker.parse_job({
            "output_dir": str(self.output_dir),
            "items": [{"asset_id": "one", "path": str(p), "sha256": sha}],
            "options": {"lens": "style", "sprites": False},
        })
        with self.assertRaises(atlas_worker.WorkerError) as caught:
            atlas_worker.run_job(job, model_dir=self.model_dir, device="cpu", profile=PROFILE)
        self.assertEqual(caught.exception.code, "model_unavailable")

    def test_content_and_style_lenses_coexist_in_shared_cache_and_cli_style_lens(self) -> None:
        write_kaloscope_fixture(self.model_dir, dual_output=False, with_mapping=True, img_size=16, num_classes=8)
        items = []
        dino_pairs = []
        rng = np.random.default_rng(55)
        for idx in range(6):
            p = self.root / "both" / f"{idx}.png"
            sha = write_png(p, (20 + idx * 35, 220 - idx * 30, 80))
            items.append({"asset_id": f"b-{idx}", "path": str(p), "sha256": sha})
            vec = rng.normal(size=32).astype(np.float32)
            vec /= np.linalg.norm(vec)
            dino_pairs.append((sha, vec))

        cache = dedup_models.EmbeddingCache(dedup_models.model_root(self.model_dir) / "embeddings.sqlite3")
        try:
            cache.put_many(dedup_models.DINO_CACHE_KEY, dino_pairs)
        finally:
            cache.close()

        content_out = self.root / "out_content"
        style_out = self.root / "out_style"
        content_job = atlas_worker.parse_job({
            "output_dir": str(content_out),
            "items": items,
            "options": {"iterations": 100, "sprites": False},
        })
        with mock.patch.object(dedup_models, "DeepEmbeddingExtractor", side_effect=AssertionError("cached dino")):
            content_atlas = atlas_worker.run_job(content_job, model_dir=self.model_dir, device="cpu", profile=PROFILE)
        self.assertEqual(content_atlas["lens"], "content")
        self.assertNotIn("era_drift", content_atlas)
        self.assertNotIn("style_centroid_distance", content_atlas["items"][0])

        # Run style lens through real subprocess CLI using stdin JSON.
        cli_payload = {"items": items, "options": {"lens": "style", "iterations": 100, "sprites": False}}
        proc = subprocess.run(
            [
                sys.executable, "-B", str(ATLAS_WORKER),
                "--job", "-", "--output-dir", str(style_out),
                "--model-dir", str(self.model_dir), "--device", "cpu", "--workers", "2",
            ],
            input=json.dumps(cli_payload),
            capture_output=True, text=True, timeout=120, check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        events = [json.loads(line) for line in proc.stdout.splitlines()]
        self.assertEqual(events[0], {"type": "start", "items": 6})
        self.assertEqual(events[-1]["type"], "done")
        self.assertEqual(events[-1]["lens"], "style")
        style_atlas = json.loads((style_out / "atlas.json").read_text(encoding="utf-8"))
        self.assertEqual(style_atlas["lens"], "style")
        self.assertNotEqual(style_atlas["input_digest"], content_atlas["input_digest"])
        self.assertIn("style_centroid_distance", style_atlas["items"][0])
        self.assertTrue(len(style_atlas["top_artists"]) >= 1)


# ---- 3. Style & Character Visual Audit Worker Tests ----

class StyleAuditWorkerTests(unittest.TestCase):
    def setUp(self) -> None:
        self._temp = tempfile.TemporaryDirectory()
        self.addCleanup(self._temp.cleanup)
        self.root = Path(self._temp.name)
        self.model_dir = self.root / "models"
        self.output_dir = self.root / "out"

    def _make_dataset(self, specs: list[tuple[str, tuple[int, int, int], dict]]) -> tuple[list[dict], dict[tuple[int, int, int], np.ndarray]]:
        items = []
        feature_map = {}
        for idx, (asset_id, color, raw_extra) in enumerate(specs):
            extra = dict(raw_extra)
            size = (extra.pop("_w", 32), extra.pop("_h", 32))
            vec = extra.pop("_vec")
            p = self.root / "data" / f"{asset_id}.png"
            sha = write_png(p, color, size=size)
            items.append({"asset_id": asset_id, "path": str(p), "sha256": sha, **extra})
            feature_map[color] = vec
        return items, feature_map

    def test_ccip_metric_blocks_preserve_cross_block_order_and_singleton_tail(self) -> None:
        runtime = FakeCCIPModels({}, lambda a, b: abs(a - b))
        features = list(range(129))
        matrix = style_audit_worker.compute_pairwise_ccip_distances(runtime, features)
        np.testing.assert_array_equal(matrix, np.abs(np.subtract.outer(features, features)))
        self.assertEqual(runtime.distance_calls, 5)

    def test_ccip_provider_selection_and_interleaved_cache_hits(self) -> None:
        specs = [(str(i), (i, 1, 2), {"_vec": np.array([i * 0.1])}) for i in range(4)]
        items, fmap = self._make_dataset(specs)
        runtime = FakeCCIPModels(fmap, lambda a, b: float(np.linalg.norm(a - b)))
        cuda = ["CUDAExecutionProvider", "CPUExecutionProvider"]
        with mock.patch("onnxruntime.get_available_providers", return_value=cuda), \
             mock.patch("review_filter_models.FilterModels", return_value=runtime) as load:
            style_audit_worker.run_job(style_audit_worker.parse_job({
                "mode": "same_face_audit", "items": items[1::2],
            }), model_dir=self.model_dir)
            load.assert_called_once_with(self.model_dir, ["ccip"], providers=cuda)
        job = style_audit_worker.parse_job({"mode": "same_face_audit", "items": items})
        partial = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime)
        cached = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime)
        self.assertEqual(runtime.batch_sizes, [2, 2])
        fresh = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime, use_cache=False)
        self.assertEqual(partial["clusters"], fresh["clusters"])
        self.assertEqual(cached["clusters"], fresh["clusters"])
    def test_same_face_audit_concentration_risk_levels_and_medoid(self) -> None:
        # 8 images of OC_A (40%), 4 images of OC_B (20%), 8 unique characters -> high risk.
        specs = []
        # Place ocA-0 at exact origin surrounded by 7 points on a circle of radius 0.05 -> strict unique medoid.
        specs.append(("ocA-0", (10, 10, 10), {"_vec": np.array([0.0, 0.0])}))
        for i in range(1, 8):
            angle = 2.0 * np.pi * (i - 1) / 7.0
            specs.append((f"ocA-{i}", (10 + i, 10, 10), {"_vec": np.array([0.05 * np.cos(angle), 0.05 * np.sin(angle)])}))
        oc_b_points = [np.array([1.0 - 0.05, 0.0]), np.array([1.0, 0.0]), np.array([1.0 + 0.05, 0.0]), np.array([1.0, 0.05])]
        for i, vec in enumerate(oc_b_points):
            specs.append((f"ocB-{i}", (10, 100 + i, 10), {"_vec": vec}))
        for i in range(8):
            specs.append((f"uniq-{i}", (10, 10, 150 + i), {"_vec": np.array([3.0 + i, 0.0])}))

        items, fmap = self._make_dataset(specs)
        runtime = FakeCCIPModels(fmap, lambda a, b: float(np.linalg.norm(a - b)))
        job = style_audit_worker.parse_job({
            "mode": "same_face_audit",
            "output_dir": str(self.output_dir),
            "items": items,
        })
        result = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime, use_cache=False)

        self.assertEqual(result["mode"], "same_face_audit")
        self.assertEqual(runtime.batch_sizes, [8, 8, 4])
        self.assertEqual(runtime.distance_calls, 1)
        self.assertEqual(result["match_threshold"], 0.165)
        self.assertEqual(result["analyzed_items"], 20)
        self.assertEqual(result["concentration_risk"], "high")
        self.assertAlmostEqual(result["max_cluster_share"], 0.4, places=5)
        self.assertEqual(result["recurring_cluster_count"], 2)
        self.assertEqual(result["singleton_count"], 8)
        self.assertEqual(result["clusters"][0]["size"], 8)
        self.assertEqual(result["clusters"][0]["representative_asset_id"], "ocA-0")
        self.assertEqual(result["clusters"][1]["size"], 4)
        self.assertEqual(result["clusters"][1]["representative_asset_id"], "ocB-1")
        self.assertLess(result["clusters"][0]["mean_internal_distance"], style_audit_worker.DEFAULT_CCIP_MATCH_DISTANCE)
        self.assertTrue((self.output_dir / "style_audit.json").is_file())
        self.assertFalse(any(name.endswith(".tmp") for name in os.listdir(self.output_dir)))

        # Moderate risk (5/20 = 25%) and low risk (2/20 = 10%).
        mod_specs = specs[:5] + [(f"u-{i}", (20 + i, 200, 10), {"_vec": np.array([10.0 + i, 0.0])}) for i in range(15)]
        mod_items, mod_map = self._make_dataset(mod_specs)
        mod_res = style_audit_worker.run_job(
            style_audit_worker.parse_job({"mode": "same_face_audit", "items": mod_items}),
            model_dir=self.model_dir,
            models=FakeCCIPModels(mod_map, lambda a, b: float(np.linalg.norm(a - b))),
            use_cache=False,
        )
        self.assertEqual(mod_res["concentration_risk"], "moderate")
        self.assertAlmostEqual(mod_res["max_cluster_share"], 0.25, places=5)

        low_specs = specs[:2] + [(f"l-{i}", (50 + i, 50, 200), {"_vec": np.array([20.0 + i, 0.0])}) for i in range(18)]
        low_items, low_map = self._make_dataset(low_specs)
        low_res = style_audit_worker.run_job(
            style_audit_worker.parse_job({"mode": "same_face_audit", "items": low_items}),
            model_dir=self.model_dir,
            models=FakeCCIPModels(low_map, lambda a, b: float(np.linalg.norm(a - b))),
            use_cache=False,
        )
        self.assertEqual(low_res["concentration_risk"], "low")
        self.assertAlmostEqual(low_res["max_cluster_share"], 0.10, places=5)

    def test_same_face_audit_average_linkage_prevents_single_link_chaining(self) -> None:
        # Linear chain along x-axis: step 0.15 (< 0.178), so single-link would merge all 4,
        # while dist(0, 3) = 0.45 -> UPGMA must split into two clean clusters [0, 1] and [2, 3].
        records = [{"asset_id": f"c{i}"} for i in range(4)]
        xs = np.array([0.0, 0.15, 0.30, 0.45])
        dist = np.abs(xs[:, None] - xs[None, :])
        res = style_audit_worker.analyze_same_face_audit(records, dist, dict(style_audit_worker.DEFAULT_OPTIONS))
        self.assertEqual(res["recurring_cluster_count"], 2)
        self.assertEqual([c["asset_ids"] for c in res["clusters"]], [["c0", "c1"], ["c2", "c3"]])

    def test_stratified_sampling_caps_large_datasets_proportionally(self) -> None:
        items = [{"asset_id": f"a-{i}", "cluster_id": i % 4} for i in range(40)]
        sampled, flag = style_audit_worker.stratified_sample_items(items, max_sample=12, seed=7)
        self.assertTrue(flag)
        self.assertEqual(len(sampled), 12)
        counts = [sum(1 for it in sampled if it["cluster_id"] == c) for c in range(4)]
        self.assertEqual(counts, [3, 3, 3, 3])
        # Deterministic with same seed.
        sampled2, _ = style_audit_worker.stratified_sample_items(items, max_sample=12, seed=7)
        self.assertEqual([it["asset_id"] for it in sampled], [it["asset_id"] for it in sampled2])

    def test_recommend_ccip_anchors_multi_cluster_coverage_and_off_character_rejection(self) -> None:
        # 3 valid outfit clusters of the same character (pairwise distance within ~0.06..0.18)
        # + 1 tiny low-res image + 1 extreme 4koma strip + 1 high-res off-character stray (dist ~0.85!).
        specs = [
            # Outfit 0 (core): a0 is high-res solo front medoid; a1 is tiny low-res; a2 is tall 4koma strip.
            ("outfit0-best", (10, 10, 10), {"width": 1024, "height": 1280, "solo_score": 0.96, "front_score": 0.92, "cluster_id": 0, "_vec": np.array([0.00, 0.00])}),
            ("outfit0-tiny", (11, 10, 10), {"width": 200, "height": 200, "solo_score": 0.95, "front_score": 0.90, "cluster_id": 0, "_vec": np.array([0.01, 0.00])}),
            ("outfit0-4koma", (12, 10, 10), {"width": 600, "height": 2600, "solo_score": 0.90, "front_score": 0.85, "cluster_id": 0, "_vec": np.array([0.02, 0.00])}),
            ("outfit0-alt", (13, 10, 10), {"width": 900, "height": 1200, "solo_score": 0.85, "front_score": 0.75, "cluster_id": 0, "_vec": np.array([0.06, 0.02])}),
            # Outfit 1: b0 is best representative.
            ("outfit1-best", (20, 20, 20), {"width": 1024, "height": 1024, "solo_score": 0.94, "front_score": 0.88, "cluster_id": 1, "_vec": np.array([0.12, 0.04])}),
            ("outfit1-side", (21, 20, 20), {"width": 800, "height": 800, "solo_score": 0.70, "front_score": 0.30, "cluster_id": 1, "_vec": np.array([0.14, 0.06])}),
            # Outfit 2: c0 is best representative.
            ("outfit2-best", (30, 30, 30), {"width": 1200, "height": 1600, "solo_score": 0.93, "front_score": 0.90, "cluster_id": 2, "_vec": np.array([-0.10, 0.08])}),
            ("outfit2-back", (31, 30, 30), {"width": 900, "height": 1200, "solo_score": 0.60, "front_score": 0.10, "cluster_id": 2, "_vec": np.array([-0.13, 0.11])}),
            # High-res off-character stray with perfect solo/front metadata: MUST be rejected by inlier gate!
            ("stray-other-char", (250, 10, 250), {"width": 2048, "height": 2048, "solo_score": 1.0, "front_score": 1.0, "cluster_id": 99, "_vec": np.array([0.90, 0.00])}),
        ]
        items, fmap = self._make_dataset(specs)
        runtime = FakeCCIPModels(fmap, lambda a, b: float(np.linalg.norm(a - b)))
        job = style_audit_worker.parse_job({
            "mode": "recommend_ccip_anchors",
            "items": items,
            "options": {"top_k": 4},
        })
        result = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime, use_cache=False)

        picked = result["recommended_asset_ids"]
        self.assertEqual(len(picked), 4)
        self.assertIn("outfit0-best", picked)
        self.assertIn("outfit1-best", picked)
        self.assertIn("outfit2-best", picked)
        self.assertNotIn("stray-other-char", picked)
        self.assertNotIn("outfit0-tiny", picked)
        self.assertNotIn("outfit0-4koma", picked)
        self.assertEqual(result["recommendations"][0]["reason"], "core_medoid")
        self.assertTrue({0, 1, 2}.issubset(set(result["clusters_covered"])))

    def test_recommend_ccip_anchors_without_optional_metadata_infers_size_and_clusters(self) -> None:
        specs = [
            ("f0-big", (10, 10, 10), {"_w": 120, "_h": 120, "_vec": np.array([0.00, 0.00])}),
            ("f0-small", (11, 10, 10), {"_w": 24, "_h": 24, "_vec": np.array([0.02, 0.00])}),
            ("f1-big", (20, 20, 20), {"_w": 128, "_h": 128, "_vec": np.array([0.24, 0.00])}),
            ("f1-small", (21, 20, 20), {"_w": 24, "_h": 24, "_vec": np.array([0.26, 0.00])}),
            ("f2-big", (30, 30, 30), {"_w": 128, "_h": 128, "_vec": np.array([0.00, 0.24])}),
        ]
        items, fmap = self._make_dataset(specs)
        runtime = FakeCCIPModels(fmap, lambda a, b: float(np.linalg.norm(a - b)))
        job = style_audit_worker.parse_job({
            "mode": "recommend_ccip_anchors",
            "items": items,
            "options": {"top_k": 3},
        })
        result = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime, use_cache=False)
        self.assertEqual(len(result["recommended_asset_ids"]), 3)
        self.assertIn("f0-big", result["recommended_asset_ids"])
        self.assertIn("f1-big", result["recommended_asset_ids"])
        self.assertIn("f2-big", result["recommended_asset_ids"])
        by_id = {entry["asset_id"]: entry for entry in result["recommendations"]}
        self.assertEqual((by_id["f0-big"]["width"], by_id["f0-big"]["height"]), (120, 120))

    def test_safe_paths_rejects_symlinks_traversal_changed_hash_and_multiframe(self) -> None:
        source_root = self.root / "safe_root"
        source_root.mkdir()
        outside = self.root / "secret.png"
        write_png(outside, (99, 99, 99))

        good_path = source_root / "good.png"
        good_sha = write_png(good_path, (40, 80, 120), size=(64, 64))
        link_inside = source_root / "link.png"
        link_inside.symlink_to(outside)

        gif_path = source_root / "anim.gif"
        Image.new("RGB", (16, 16), (1, 2, 3)).save(
            gif_path, save_all=True, append_images=[Image.new("RGB", (16, 16), (4, 5, 6))]
        )

        corrupt_path = source_root / "corrupt.png"
        corrupt_path.write_bytes(b"not-a-png")

        runtime = FakeCCIPModels({(40, 80, 120): np.ones(4, dtype=np.float32)}, lambda a, b: 0.0)
        job = style_audit_worker.parse_job({
            "mode": "recommend_ccip_anchors",
            "source_root": str(source_root),
            "items": [
                {"asset_id": "good", "relative_path": "good.png", "sha256": good_sha},
                {"asset_id": "symlink", "relative_path": "link.png"},
                {"asset_id": "traversal", "relative_path": "../secret.png"},
                {"asset_id": "changed", "relative_path": "good.png", "sha256": "0" * 64},
                {"asset_id": "gif", "relative_path": "anim.gif"},
                {"asset_id": "corrupt", "relative_path": "corrupt.png"},
                {"asset_id": "missing", "relative_path": "nope.png"},
            ],
            "options": {"top_k": 3},
        })
        result = style_audit_worker.run_job(job, model_dir=self.model_dir, models=runtime, use_cache=False)
        self.assertEqual(result["recommended_asset_ids"], ["good"])
        self.assertEqual(result["recommendations"][0]["width"], 64)
        self.assertEqual(result["recommendations"][0]["height"], 64)
        skipped_by_id = {entry["asset_id"]: entry["reason"] for entry in result["skipped"]}
        self.assertEqual(skipped_by_id, {
            "symlink": "unsafe_path",
            "traversal": "unsafe_path",
            "changed": "changed",
            "gif": "multiframe",
            "corrupt": "unreadable",
            "missing": "missing",
        })

    def test_cli_help_invalid_job_and_missing_ccip_model_protocol(self) -> None:
        help_res = subprocess.run(
            [sys.executable, "-I", "-B", str(AUDIT_WORKER), "--help"],
            capture_output=True, text=True, timeout=60, check=False, cwd=tempfile.gettempdir(),
        )
        self.assertEqual(help_res.returncode, 0, help_res.stderr)
        self.assertIn("--job", help_res.stdout)

        bad_res = subprocess.run(
            [sys.executable, "-B", str(AUDIT_WORKER), "--job", "-"],
            input='{"mode": "unknown_mode", "items": []}',
            capture_output=True, text=True, timeout=60, check=False,
        )
        self.assertEqual(bad_res.returncode, 2)
        bad_event = json.loads(bad_res.stdout.splitlines()[-1])
        self.assertEqual(bad_event["type"], "error")
        self.assertEqual(bad_event["code"], "invalid_job")

        # Valid image with empty model-dir must fail cleanly with code 1 and model_unavailable.
        img = self.root / "cli_img.png"
        sha = write_png(img, (10, 20, 30))
        payload = {
            "mode": "same_face_audit",
            "items": [{"asset_id": "x1", "path": str(img), "sha256": sha}],
        }
        missing_model_res = subprocess.run(
            [sys.executable, "-B", str(AUDIT_WORKER), "--job", "-", "--model-dir", str(self.model_dir), "--no-cache"],
            input=json.dumps(payload),
            capture_output=True, text=True, timeout=60, check=False,
        )
        self.assertEqual(missing_model_res.returncode, 1)
        events = [json.loads(line) for line in missing_model_res.stdout.splitlines()]
        self.assertEqual(events[0], {"type": "start", "mode": "same_face_audit", "items": 1})
        self.assertEqual(events[-1]["type"], "error")
        self.assertEqual(events[-1]["code"], "model_unavailable")


if __name__ == "__main__":
    unittest.main()
