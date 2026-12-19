"""Unit tests for dedup/style_audit_worker.py (CCIP pre-clean anchor guard)."""

from __future__ import annotations

import importlib.util
import unittest
from pathlib import Path

import numpy as np

ROOT = Path(__file__).resolve().parents[2]
WORKER_PATH = ROOT / "dedup" / "style_audit_worker.py"

_spec = importlib.util.spec_from_file_location("style_audit_worker", WORKER_PATH)
assert _spec is not None and _spec.loader is not None
worker = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(worker)


class StyleAuditWorkerAnchorGuardTests(unittest.TestCase):
    def test_unavailable_caption_signals_are_removed_from_the_denominator(self) -> None:
        record = {"asset_id": "a", "width": 768, "height": 1024}
        for hints, expected in [({}, 1.0), ({"solo_score": 0.0}, 0.65 / 0.85),
                                ({"front_score": 0.0}, 0.65 / 0.80),
                                ({"solo_score": 1.0, "front_score": 0.0}, 0.85)]:
            with self.subTest(hints=hints):
                result = worker.analyze_recommend_ccip_anchors(
                    [{**record, **hints}], np.zeros((1, 1)), worker.DEFAULT_OPTIONS,
                )["recommendations"][0]
                self.assertAlmostEqual(result["score"], expected, places=5)
                for key in ("solo", "front"):
                    self.assertEqual(result["components"].get(key), hints.get(f"{key}_score"))

    def test_same_face_cutoff_does_not_merge_borderline_distinct_characters(self) -> None:
        records = [{"asset_id": "a"}, {"asset_id": "b"}]
        distances = np.array([[0, 0.1765], [0.1765, 0]])
        result = worker.analyze_same_face_audit(records, distances, worker.DEFAULT_OPTIONS)
        self.assertEqual(result["clusters"], [])
        self.assertEqual(result["concentration_risk"], "low")
        override = {**worker.DEFAULT_OPTIONS, "match_threshold": 0.18}
        self.assertEqual(worker.analyze_same_face_audit(records, distances, override)["recurring_cluster_count"], 1)
    def test_resolution_quality_and_strip_gate_penalize_extreme_comic_aspect_ratios(self) -> None:
        portrait = worker._resolution_quality(768, 1024)
        moderate_wide = worker._resolution_quality(768, 1840)  # aspect ~2.40 (<= 2.5)
        comic_strip = worker._resolution_quality(800, 2800)  # aspect 3.5 (> 2.5)
        tall_4koma = worker._resolution_quality(800, 3600)  # aspect 4.5 (> 2.5)

        self.assertEqual(portrait, 1.0)
        self.assertGreater(moderate_wide, comic_strip)
        self.assertGreater(comic_strip, tall_4koma)
        self.assertGreater(tall_4koma, 0.0)
        self.assertEqual(worker._aspect_strip_gate(768, 1024), 1.0)
        self.assertEqual(worker._aspect_strip_gate(768, 1920), 1.0)  # exact 2.5 boundary
        self.assertLess(worker._aspect_strip_gate(800, 2800), 0.70)
        self.assertLess(worker._aspect_strip_gate(800, 3600), 0.50)

    def test_recommend_ccip_anchors_preclean_4koma_does_not_outrank_clean_portraits(self) -> None:
        # Pre-clean input: an uncut 4koma strip sits at the exact CCIP medoid (distance 0.0)
        # with high resolution, while clean single-panel character portraits sit slightly further
        # from the medoid with modest resolution. The aspect ratio guard (> 2.5) must ensure the
        # clean portraits outrank the 4koma strip.
        records = [
            {"asset_id": "strip-4koma", "width": 800, "height": 3200, "cluster_id": 0},
            {"asset_id": "strip-wide", "width": 2800, "height": 900, "cluster_id": 0},
            {"asset_id": "portrait-a", "width": 768, "height": 1024, "cluster_id": 0},
            {"asset_id": "portrait-b", "width": 640, "height": 960, "cluster_id": 0},
            {"asset_id": "portrait-c", "width": 700, "height": 900, "cluster_id": 0},
        ]
        coords = np.array(
            [
                [0.00, 0.00],  # strip-4koma at exact center
                [0.01, 0.00],  # strip-wide near center
                [0.08, 0.02],  # portrait-a slightly further
                [0.09, -0.02],  # portrait-b slightly further
                [0.10, 0.03],  # portrait-c slightly further
            ],
            dtype=np.float64,
        )
        diff = coords[:, None, :] - coords[None, :, :]
        dist_matrix = np.linalg.norm(diff, axis=-1)

        result = worker.analyze_recommend_ccip_anchors(
            records,
            dist_matrix,
            {**worker.DEFAULT_OPTIONS, "top_k": 3},
        )

        picked = result["recommended_asset_ids"]
        self.assertEqual(len(picked), 3)
        self.assertEqual(set(picked), {"portrait-a", "portrait-b", "portrait-c"})
        self.assertNotIn("strip-4koma", picked)
        self.assertNotIn("strip-wide", picked)
        for rec in result["recommendations"]:
            self.assertEqual(rec["components"]["aspect_gate"], 1.0)


if __name__ == "__main__":
    unittest.main()
