"""运行真实去重 worker，仅以像素规则替代清洗模型和 DINOv2 推理。"""

from __future__ import annotations

import runpy
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parents[4]
WORKER = REPO / "dedup" / "dedup_review_worker.py"
sys.path.insert(0, str(WORKER.parent))

import dedup_models  # noqa: E402
import review_filters  # noqa: E402


class PixelFilters:
    def completeness(self, image) -> str:
        pixels = list(image.convert("RGB").getdata())
        white = sum(1 for r, g, b in pixels if min(r, g, b) > 235)
        return "rough" if white > 0.8 * len(pixels) else "polished"

    def is_monochrome(self, image) -> bool:
        return all(max(rgb) - min(rgb) <= 8 for rgb in image.convert("RGB").getdata())


_original = review_filters.require_filter_capabilities


def require_filter_capabilities(options, model_dir=None):
    if options["filter_character"]:
        raise review_filters.FilterConfigurationError("review_filter_unavailable", "黄金路径不支持角色过滤")
    if model_dir is not None and (options["filter_monochrome"] or options["filter_sketch"]):
        return PixelFilters()
    return _original(options, model_dir)


class PixelEmbeddings:
    def __init__(self, *args, use_dino, use_sscd, **kwargs):
        assert use_dino and not use_sscd

    def encode_all(self, infos):
        import numpy as np

        # 按主色提供可重复的向量；真实去重仍需通过边缘、尺寸和结构门控。
        colors = [np.argmax(info["color_small"].mean(axis=(0, 1))) for info in infos]
        return {"dino": np.eye(3, dtype=np.float32)[colors]}

    def close(self):
        pass


dedup_models.DeepEmbeddingExtractor = PixelEmbeddings
review_filters.require_filter_capabilities = require_filter_capabilities
sys.argv[0] = str(WORKER)
runpy.run_path(str(WORKER), run_name="__main__")
