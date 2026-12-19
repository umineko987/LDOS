"""Tests for scripts/build-knowledge-pack.py (offline Domain Knowledge Pack compiler)."""

from __future__ import annotations

import gzip
import hashlib
import http.server
import importlib.util
import json
import os
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import threading
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "build-knowledge-pack.py"

spec = importlib.util.spec_from_file_location("build_knowledge_pack", SCRIPT)
assert spec is not None and spec.loader is not None
compiler = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compiler)

EXPECTED_SLOTS = {
    "identity_permanent",
    "identity_mutable",
    "ambiguous_accessory",
    "scene_composition",
    "expression_pose",
    "environment_lighting",
    "style_medium",
    "quality_noise_meta",
}


class KnowledgePackCompilerTests(unittest.TestCase):
    def test_release_manifest_binds_deterministic_compressed_bytes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "knowledge.sqlite3"
            manifest = out.with_name("manifest.json")
            args = [sys.executable, str(SCRIPT), "--seed-minimal", "--manifest", "--sha256",
                    "--pack-version", "2026.01.01", "--built-at", "2026-01-01T00:00:00Z",
                    "--output", str(out), "--json"]
            summary = json.loads(subprocess.check_output(args))
            data = Path(summary["gzip_output"]).read_bytes()
            self.assertEqual(gzip.decompress(data), out.read_bytes())
            self.assertEqual(data[4:8], bytes(4))
            expected = {
                "version": "2026.01.01", "schema_version": 1, "published_at": "2026-01-01T00:00:00Z",
                "url": "knowledge.sqlite3.gz", "sha256": hashlib.sha256(data).hexdigest(),
                "compressed_bytes": len(data), "uncompressed_bytes": out.stat().st_size,
                "entity_count": summary["counts"]["artists"] + summary["counts"]["characters"],
                "tag_count": summary["counts"]["tags"], "min_ldos_version": "0.1.5",
            }
            self.assertEqual(json.loads(manifest.read_text()), expected)
            subprocess.check_output(args)
            self.assertEqual(Path(summary["gzip_output"]).read_bytes(), data)
            manifest.unlink()
            manifest.symlink_to(out)
            self.assertNotEqual(subprocess.run(args, capture_output=True).returncode, 0)
            self.assertEqual(out.read_bytes(), gzip.decompress(data))
    def test_seed_minimal_schema_slots_fts_and_determinism(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ldos-kp-seed-") as tmp:
            out_a = Path(tmp) / "pack_a.sqlite3"
            out_b = Path(tmp) / "pack_b.sqlite3"

            for out in (out_a, out_b):
                proc = subprocess.run(
                    [
                        sys.executable,
                        str(SCRIPT),
                        "--seed-minimal",
                        "--output",
                        str(out),
                        "--built-at",
                        "2026-01-01T00:00:00Z",
                        "--json",
                    ],
                    cwd=ROOT,
                    capture_output=True,
                    text=True,
                    check=True,
                )
                summary = json.loads(proc.stdout)
                self.assertEqual(summary["schema_version"], 1)
                self.assertGreaterEqual(summary["counts"]["tags"], 300)

            conn_a = sqlite3.connect(f"file:{out_a}?mode=ro", uri=True)
            conn_b = sqlite3.connect(f"file:{out_b}?mode=ro", uri=True)
            try:
                meta_a = conn_a.execute(
                    "SELECT schema_version, pack_version, built_at, sources_json, sha256_manifest FROM pack_meta"
                ).fetchone()
                meta_b = conn_b.execute(
                    "SELECT schema_version, pack_version, built_at, sources_json, sha256_manifest FROM pack_meta"
                ).fetchone()
                self.assertIsNotNone(meta_a)
                self.assertEqual(meta_a, meta_b)
                self.assertEqual(meta_a[0], 1)
                self.assertEqual(meta_a[1], "seed-1.0.0")
                self.assertEqual(meta_a[2], "2026-01-01T00:00:00Z")
                manifest = json.loads(meta_a[4])
                self.assertIn("tables", manifest)
                for table in ("tags", "tag_aliases", "tag_implications", "tag_near_synonyms", "characters", "artists"):
                    self.assertEqual(len(manifest["tables"][table]), 64)

                # Verify all 8 slots are populated and no unknown slots exist.
                slots = {
                    row[0]: row[1]
                    for row in conn_a.execute("SELECT lora_slot, COUNT(*) FROM tags GROUP BY lora_slot").fetchall()
                }
                self.assertEqual(set(slots.keys()), EXPECTED_SLOTS)
                for slot, count in slots.items():
                    self.assertGreater(count, 10, f"slot {slot} should have rich coverage")

                # Verify strong-Booru critical slots.
                for tag, expected_slot in (
                    ("1girl", "scene_composition"),
                    ("solo", "scene_composition"),
                    ("looking_at_viewer", "scene_composition"),
                    ("upper_body", "scene_composition"),
                    ("full_body", "scene_composition"),
                    ("simple_background", "environment_lighting"),
                    ("white_background", "environment_lighting"),
                    ("long_hair", "identity_permanent"),
                    ("blue_eyes", "identity_permanent"),
                    ("school_uniform", "identity_mutable"),
                    ("glasses", "ambiguous_accessory"),
                    ("smile", "expression_pose"),
                    ("painterly", "style_medium"),
                    ("masterpiece", "quality_noise_meta"),
                ):
                    row = conn_a.execute(
                        "SELECT lora_slot, image_action_hint FROM tags WHERE canonical_tag = ?",
                        (tag,),
                    ).fetchone()
                    self.assertIsNotNone(row, tag)
                    self.assertEqual(row[0], expected_slot, tag)

                # Verify anti-pattern tags carry image_action_hint='exclude_image'.
                for anti in (
                    "chibi",
                    "4koma",
                    "comic",
                    "sketch",
                    "monochrome",
                    "greyscale",
                    "pixel_art",
                    "unfinished",
                    "gender_swap",
                ):
                    row = conn_a.execute(
                        "SELECT image_action_hint FROM tags WHERE canonical_tag = ?",
                        (anti,),
                    ).fetchone()
                    self.assertIsNotNone(row, anti)
                    self.assertEqual(row[0], "exclude_image", anti)

                # Verify aliases, implications, near_synonyms.
                self.assertEqual(
                    conn_a.execute("SELECT canonical_tag FROM tag_aliases WHERE alias = '1_girl'").fetchone()[0],
                    "1girl",
                )
                self.assertEqual(
                    conn_a.execute("SELECT canonical_tag FROM tag_aliases WHERE alias = 'grayscale'").fetchone()[0],
                    "greyscale",
                )
                imp = conn_a.execute(
                    "SELECT consequent FROM tag_implications WHERE antecedent = 'white_background'"
                ).fetchall()
                self.assertIn(("simple_background",), imp)

                syn = conn_a.execute(
                    "SELECT tag_a, tag_b FROM tag_near_synonyms WHERE tag_a = 'monochrome' OR tag_b = 'monochrome'"
                ).fetchall()
                self.assertIn(("greyscale", "monochrome"), syn)

                # Verify characters + base_character variants + prior tiers.
                miku_variants = [
                    r[0]
                    for r in conn_a.execute(
                        "SELECT canonical_tag FROM characters WHERE base_character = 'hatsune_miku' ORDER BY canonical_tag"
                    ).fetchall()
                ]
                self.assertIn("hatsune_miku", miku_variants)
                self.assertIn("hatsune_miku_(append)", miku_variants)
                self.assertIn("racing_miku", miku_variants)

                tiers = {
                    r[0] for r in conn_a.execute("SELECT DISTINCT base_prior_tier FROM characters").fetchall()
                }
                self.assertIn("strong", tiers)
                self.assertEqual(compiler.compute_base_prior_tier("character", 49), "sparse")
                self.assertEqual(compiler.compute_base_prior_tier("character", 50), "moderate")
                self.assertEqual(compiler.compute_base_prior_tier("character", 500), "strong")
                self.assertEqual(compiler.compute_base_prior_tier("artist", 35, 5), "moderate")
                self.assertEqual(compiler.compute_base_prior_tier("artist", 35, 265), "strong")
                fake = {"indie_vtuber_sample", "moderate_painter_example", "sparse_indie_artist", "banned_artist_example"}
                self.assertTrue(fake.isdisjoint(r[0] for r in conn_a.execute("SELECT canonical_tag FROM entity_fts")))
                csr = conn_a.execute(
                    "SELECT danbooru_count, e621_count, base_prior_tier FROM artists WHERE canonical_tag = 'cutesexyrobutts'"
                ).fetchone()
                self.assertEqual(csr[2], "strong")
                self.assertGreater(csr[1], 0)

                # Verify multilingual CN/JP/EN FTS5 search.
                for query, expected_tag in (
                    ("初音未来*", "hatsune_miku"),
                    ("フリーレン*", "frieren"),
                    ("芙莉莲*", "frieren"),
                    ("mika*", "mika_pikazo"),
                    ("望月*", "mochizuki_kei"),
                ):
                    hits = [
                        r[0]
                        for r in conn_a.execute(
                            "SELECT canonical_tag FROM entity_fts WHERE entity_fts MATCH ?",
                            (query,),
                        ).fetchall()
                    ]
                    self.assertIn(expected_tag, hits, f"FTS5 query {query!r} missed {expected_tag}")
            finally:
                conn_a.close()
                conn_b.close()

    def test_source_dir_merges_all_upstream_formats(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ldos-kp-src-") as tmp:
            src = Path(tmp) / "sources"
            (src / "storyaura").mkdir(parents=True)
            (src / "noobwiki").mkdir(parents=True)
            (src / "site_tags" / "danbooru.donmai.us").mkdir(parents=True)

            # 1. StoryAura general CSV (17 L1/L2 Chinese categories)
            (src / "storyaura" / "danbooru_dataset_general_260820.csv").write_text(
                "tag,category,other_names,copyright,level,parent_tag,post_count,category_l1,category_l2,wiki_url\n"
                "silver_hair,general,\"银发, 銀髪\",,2,hair,512000,身体,头发,https://danbooru.donmai.us/wiki_pages/silver_hair\n"
                "pleated_skirt,general,百褶裙,,2,skirt,710000,服装,裙装,\n"
                "chibi,general,\"Q版, ちび\",,1,,480000,风格,画风,\n"
                "looking_at_viewer,general,看镜头,,1,,2900000,构图,视线,\n"
                "white_background,general,纯白背景,,2,simple_background,1500000,背景,纯色背景,\n"
                "silver_earrings,general,银耳环,,2,earrings,12000,配饰,耳饰,\n",
                encoding="utf-8",
            )
            # 2. StoryAura character_appearance_corrected.csv (spaces in name + base_character)
            (src / "storyaura" / "danbooru_character_appearance_corrected.csv").write_text(
                "name,series,looks,outfit,alias,base_character\n"
                "hoshino (blue archive),blue archive,\"pink hair, heterochromia, halo\",\"school uniform, necktie\",\"小鸟游星野, 小鳥遊ホシノ\",hoshino (blue archive)\n"
                "hoshino (swimsuit) (blue archive),blue archive,\"pink hair, halo\",\"swimsuit, bikini\",\"泳装星野, 水着ホシノ\",hoshino (blue archive)\n",
                encoding="utf-8",
            )
            # 3. StoryAura near_synonym CSV
            (src / "storyaura" / "tag-near-synonym-relations4.csv").write_text(
                "tag,near_synonyms\n"
                "silver_hair,\"white_hair, grey_hair\"\n",
                encoding="utf-8",
            )
            # 4. Laxhar/noob-wiki character & artist & e621
            (src / "noobwiki" / "danbooru_character.csv").write_text(
                "character,copyright,trigger,core_tags,count,solo_count,url\n"
                "hoshino_(blue_archive),blue_archive,hoshino_(blue_archive),\"pink_hair, halo, heterochromia\",18500,12100,https://danbooru.donmai.us/wiki_pages/hoshino_(blue_archive)\n"
                "hoshino_(swimsuit)_(blue_archive),blue_archive,hoshino_(swimsuit)_(blue_archive),\"pink_hair, swimsuit\",5400,4000,https://danbooru.donmai.us/wiki_pages/hoshino_(swimsuit)_(blue_archive)\n",
                encoding="utf-8",
            )
            (src / "noobwiki" / "danbooru_artist.csv").write_text(
                "artist,trigger,count,url,other_names,is_banned\n"
                "wlop,artist:wlop,990,https://danbooru.donmai.us/wiki_pages/wlop,\"WLOP, 王凌\",false\n"
                "blocked_creator,artist:blocked_creator,12,,禁止画师,true\n",
                encoding="utf-8",
            )
            (src / "noobwiki" / "e621_artist.csv").write_text(
                "artist,count\n"
                "wlop,45\n",
                encoding="utf-8",
            )
            # 5. deepghs/site_tags aliases, implications, tags, and Danbooru<->Pixiv cross-site JSON
            (src / "site_tags" / "danbooru.donmai.us" / "tag_aliases.csv").write_text(
                "antecedent_name,consequent_name,status\n"
                "white_bg,white_background,active\n"
                "stale_alias,silver_hair,deleted\n",
                encoding="utf-8",
            )
            (src / "site_tags" / "danbooru.donmai.us" / "tag_implications.csv").write_text(
                "antecedent_name,consequent_name,status\n"
                "white_background,simple_background,active\n"
                "rejected_imp,simple_background,retired\n",
                encoding="utf-8",
            )
            (src / "site_tags" / "pixiv_cross.json").write_text(
                json.dumps(
                    [
                        {"danbooru_tag": "hoshino_(blue_archive)", "kind": "character", "pixiv_tags": ["小鳥遊ホシノ", "ブルアカ"]},
                        {"danbooru_tag": "wlop", "kind": "artist", "pixiv_tags": ["wlop", "鬼刀"]},
                    ],
                    ensure_ascii=False,
                ),
                encoding="utf-8",
            )

            out = Path(tmp) / "compiled.sqlite3"
            builder = compiler.PackBuilder()
            builder.load_source_dir(src)
            summary = builder.compile_sqlite(out, pack_version="test-src-1", built_at="2026-02-01T00:00:00Z")

            self.assertEqual(summary["pack_version"], "test-src-1")
            self.assertGreaterEqual(len(summary["sha256_manifest"]["inputs"]), 8)

            conn = sqlite3.connect(f"file:{out}?mode=ro", uri=True)
            try:
                # L1/L2 -> 8-slot mapping check
                slot_map = dict(conn.execute("SELECT canonical_tag, lora_slot FROM tags").fetchall())
                self.assertEqual(slot_map["silver_hair"], "identity_permanent")
                self.assertEqual(slot_map["pleated_skirt"], "identity_mutable")
                self.assertEqual(slot_map["silver_earrings"], "ambiguous_accessory")
                self.assertEqual(slot_map["looking_at_viewer"], "scene_composition")
                self.assertEqual(slot_map["white_background"], "environment_lighting")
                self.assertEqual(slot_map["chibi"], "style_medium")

                chibi_hint = conn.execute("SELECT image_action_hint FROM tags WHERE canonical_tag='chibi'").fetchone()[0]
                self.assertEqual(chibi_hint, "exclude_image")

                # Active vs deleted alias / implication filtering
                aliases = dict(conn.execute("SELECT alias, canonical_tag FROM tag_aliases").fetchall())
                self.assertEqual(aliases, {"white_bg": "white_background"})
                imps = conn.execute("SELECT antecedent, consequent FROM tag_implications").fetchall()
                self.assertEqual(imps, [("white_background", "simple_background")])

                # Merged character (StoryAura looks/outfit/alias + noob-wiki counts/core_tags + Pixiv tags)
                char_row = conn.execute(
                    """
                    SELECT base_character, copyright, looks_json, outfit_json, core_tags_json,
                           other_names_json, danbooru_count, solo_count, base_prior_tier, pixiv_tags_json
                    FROM characters WHERE canonical_tag = 'hoshino_(blue_archive)'
                    """
                ).fetchone()
                self.assertIsNotNone(char_row)
                self.assertEqual(char_row[0], "hoshino_(blue_archive)")
                self.assertEqual(char_row[1], "blue_archive")
                self.assertIn("pink_hair", json.loads(char_row[2]))
                self.assertIn("school_uniform", json.loads(char_row[3]))
                self.assertIn("halo", json.loads(char_row[4]))
                self.assertIn("小鸟游星野", json.loads(char_row[5]))
                self.assertEqual(char_row[6], 18500)
                self.assertEqual(char_row[7], 12100)
                self.assertEqual(char_row[8], "strong")
                self.assertIn("小鳥遊ホシノ", json.loads(char_row[9]))

                # Variant shares base_character
                var_base = conn.execute(
                    "SELECT base_character FROM characters WHERE canonical_tag = 'hoshino_(swimsuit)_(blue_archive)'"
                ).fetchone()[0]
                self.assertEqual(var_base, "hoshino_(blue_archive)")

                # Artist merged with e621_count and Pixiv tags
                wlop = conn.execute(
                    "SELECT danbooru_count, e621_count, base_prior_tier, is_banned, pixiv_tags_json FROM artists WHERE canonical_tag = 'wlop'"
                ).fetchone()
                self.assertEqual(wlop[:4], (990, 45, "strong", 0))
                self.assertIn("鬼刀", json.loads(wlop[4]))

                blocked = conn.execute(
                    "SELECT is_banned, base_prior_tier FROM artists WHERE canonical_tag = 'blocked_creator'"
                ).fetchone()
                self.assertEqual(blocked, (1, "sparse"))
            finally:
                conn.close()

    def test_fetch_hf_respects_endpoint_token_and_redacts_errors(self) -> None:
        received_auth: list[str] = []
        tree_payload = [
            {"type": "file", "path": "danbooru_dataset_general_260820.csv"},
            {"type": "file", "path": "danbooru_character_appearance_corrected.csv"},
        ]
        files = {
            "/datasets/StoryAura/Danbooru-Dataset-csv/resolve/main/danbooru_dataset_general_260820.csv": (
                "tag,category,other_names,post_count,category_l1,category_l2\n"
                "blue_eyes,general,蓝瞳,1500000,身体,眼睛\n"
            ),
            "/datasets/StoryAura/Danbooru-Dataset-csv/resolve/main/danbooru_character_appearance_corrected.csv": (
                "name,series,looks,outfit,alias,base_character\n"
                "frieren,sousou_no_frieren,\"white_hair, pointy_ears\",\"white_dress\",\"芙莉莲, フリーレン\",frieren\n"
            ),
        }

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, format: str, *args: object) -> None:
                return

            def do_GET(self) -> None:
                received_auth.append(self.headers.get("Authorization", ""))
                if self.path.startswith("/api/datasets/StoryAura/Danbooru-Dataset-csv/tree/main"):
                    body = json.dumps(tree_payload).encode("utf-8")
                    self.send_response(200)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                    return
                if self.path in files:
                    body = files[self.path].encode("utf-8")
                    self.send_response(200)
                    self.send_header("Content-Type", "text/csv")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                    return
                self.send_response(404)
                self.end_headers()

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            endpoint = f"http://127.0.0.1:{server.server_port}"
            with tempfile.TemporaryDirectory(prefix="ldos-kp-hf-") as tmp:
                cache = Path(tmp) / "cache"
                out = Path(tmp) / "hf.sqlite3"
                compiler.fetch_hf_sources(
                    cache,
                    hf_endpoint=endpoint,
                    hf_token="hf_super_secret_token_value",
                    datasets=[compiler.HF_UPSTREAM_DATASETS[0]],
                )
                self.assertTrue(any(h == "Bearer hf_super_secret_token_value" for h in received_auth))
                builder = compiler.PackBuilder()
                builder.load_source_dir(cache)
                summary = builder.compile_sqlite(out, pack_version="hf-test", built_at="2026-03-01T00:00:00Z")
                self.assertEqual(summary["counts"]["characters"], 1)
                self.assertGreaterEqual(summary["counts"]["tags"], 2)
        finally:
            server.shutdown()
            server.server_close()

        # Verify token redaction helper
        redacted = compiler._redact_error(
            "failed https://user:pass@proxy.local with hf_secret_123",
            "hf_secret_123",
        )
        self.assertNotIn("hf_secret_123", redacted)
        self.assertNotIn("user:pass", redacted)

    def test_fetch_hf_blocks_remote_path_traversal(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ldos-kp-trav-") as tmp:
            cache = Path(tmp) / "cache"
            repo_root = cache / "StoryAura__Danbooru-Dataset-csv"
            for bad_path in (
                "danbooru_dataset_general/../../escaped.csv",
                "../escaped.csv",
                "/etc/passwd",
                "foo\\bar.csv",
                "danbooru_dataset_general\x00.csv",
            ):
                self.assertFalse(compiler._is_safe_rel_path(bad_path), bad_path)
                with self.assertRaises(ValueError):
                    compiler._safe_hf_dest(repo_root, bad_path)

            # Malicious tree API returns a traversal path alongside a safe path;
            # only the safe path may be fetched and nothing escapes cache_dir.
            tree_payload = [
                {"type": "file", "path": "danbooru_dataset_general_zz/../../../escaped.csv"},
                {"type": "file", "path": "danbooru_dataset_general_260820.csv"},
            ]

            class Handler(http.server.BaseHTTPRequestHandler):
                def log_message(self, format: str, *args: object) -> None:
                    return

                def do_GET(self) -> None:
                    if self.path.startswith("/api/datasets/StoryAura/Danbooru-Dataset-csv/tree/main"):
                        body = json.dumps(tree_payload).encode("utf-8")
                        self.send_response(200)
                        self.send_header("Content-Type", "application/json")
                        self.end_headers()
                        self.wfile.write(body)
                        return
                    if self.path == "/datasets/StoryAura/Danbooru-Dataset-csv/resolve/main/danbooru_dataset_general_260820.csv":
                        body = b"tag,category,post_count\n1girl,general,5000000\n"
                        self.send_response(200)
                        self.end_headers()
                        self.wfile.write(body)
                        return
                    self.send_response(404)
                    self.end_headers()

            server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                compiler.fetch_hf_sources(
                    cache,
                    hf_endpoint=f"http://127.0.0.1:{server.server_port}",
                    datasets=[compiler.HF_UPSTREAM_DATASETS[0]],
                )
            finally:
                server.shutdown()
                server.server_close()

            self.assertFalse((Path(tmp) / "escaped.csv").exists())
            self.assertTrue((repo_root / "danbooru_dataset_general_260820.csv").is_file())

    def test_refuses_symlink_output(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ldos-kp-sym-") as tmp:
            target = Path(tmp) / "real.sqlite3"
            target.write_bytes(b"original")
            link = Path(tmp) / "link.sqlite3"
            link.symlink_to(target)
            builder = compiler.PackBuilder()
            builder.load_seed_minimal()
            with self.assertRaises(ValueError):
                builder.compile_sqlite(link, pack_version="v1", built_at="2026-01-01T00:00:00Z")
            self.assertEqual(target.read_bytes(), b"original")

    def test_compiled_seed_pack_opens_cleanly_from_go(self) -> None:
        go_bin = shutil.which("go")
        if not go_bin:
            self.skipTest("go toolchain not found in PATH")
        proc = subprocess.run(
            [go_bin, "test", "-run", "TestPythonBuiltPackImportHotReloadAndRemove", "./internal/knowledge/..."],
            cwd=ROOT / "backend",
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(
            proc.returncode,
            0,
            f"Go cross-language pack verification failed:\n{proc.stdout}\n{proc.stderr}",
        )

    def test_config_stdin_and_proxy_redaction(self) -> None:
        secret_token = "hf_secret_unit_token_abc"
        secret_proxy = "http://user:pass123@127.0.0.1:8888"
        redacted = compiler._redact_error(
            f"failed via {secret_proxy} with bearer {secret_token} and socks5h://u:p@127.0.0.1:1080",
            secret_token,
            secret_proxy,
        )
        self.assertNotIn(secret_token, redacted)
        self.assertNotIn(secret_proxy, redacted)
        self.assertNotIn("pass123", redacted)
        self.assertNotIn("u:p@", redacted)

        with tempfile.TemporaryDirectory(prefix="ldos-kp-stdin-") as tmp:
            out_path = Path(tmp) / "stdin.sqlite3"
            proc = subprocess.run(
                [sys.executable, str(ROOT / "scripts" / "build-knowledge-pack.py"), "--output", str(out_path), "--seed-minimal", "--config-stdin", "--json"],
                input=json.dumps({"hf_endpoint": "https://hf.example", "proxy_url": secret_proxy, "hf_token": secret_token}),
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertTrue(out_path.is_file())


if __name__ == "__main__":
    unittest.main()
