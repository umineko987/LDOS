# LDOS

**LoRA Dataset Operating Station** · A local workbench for LoRA image datasets

[简体中文](README.md) · [Linux releases](https://github.com/umineko987/LDOS/releases) · [Quick start](docs/quick-start.en.md) · [Inspection and text tools](docs/assistant.en.md) · [Darkroom](docs/assistant.en.md#darkroom) · [Development](docs/development.en.md)

A character LoRA might need one subject in many styles. A style LoRA might need the opposite. Point two LDOS datasets at the same folder, make different selections and edits in each, then export two training folders. The original images and captions can stay as they are.

![Tag Studio with tag frequencies on the left, a grid of selected images and bulk editing on the right](docs/screenshots/studio.webp)

## From images to a training folder

1. **Collect** from a local folder or your library. Search by artist or paste links to collect from Danbooru, Pixiv, X, E-Hentai/ExHentai and Pawchive. Follow links back to the original works or subscribe to updates.
2. **Clean and deduplicate.** Check monochrome images, drafts and mismatches against a reference character. Exact pixel matches need no model. SSCD finds recompressed copies. DINOv2 groups similar compositions for you to compare.
3. **Tag locally.** Adjust thresholds and preview changes before saving. Edit tags and natural language descriptions separately, with bulk edits and undo.
4. **Export** a flat or kohya folder after checking names, caption samples and conflicts. Already have captions? Skip tagging and go straight to export.

Imported 12 images and only 10 remain? Press <kbd>Ctrl+I</kbd> for [Local inspection](docs/assistant.en.md#local-inspection). Check exclusions by stage or open untagged and low-resolution images in Tag Studio. No model is required.

| [Online collection](docs/screenshots/collect-online.webp) | [Side-by-side comparison](docs/screenshots/compare.webp) |
| --- | --- |
| ![Find sources by artist, tag or link](docs/screenshots/collect-online.webp) | ![Two sizes of the same illustration](docs/screenshots/compare.webp) |

**The Atlas is optional.** In this example, 17 images share similar scenery and clothing. Compare the most distinct ones before deciding whether to reduce the group's share of the dataset.

![Guided review in the Atlas, comparing proposed keepers with possible exclusions](docs/screenshots/atlas-review.webp)

## Edit one dataset at a time

**Change the crop.** Keep the full composition in a style dataset and crop out a bystander in a character dataset. Select **Edit** in the dataset viewer or Tag Studio to open the [Darkroom](docs/assistant.en.md#darkroom). Crop locally or send a copy to a desktop editor without setting up a model. Optional AI retouching uses a separate image service. Check the destination and request limit before starting.

Crops take effect immediately. Review external and AI edits before accepting them. Restore an earlier version or the original from **Version history**. Export uses the active dataset version by default.

**Refine captions.** With a text service, run an [AI tag audit](docs/assistant.en.md#ai-tag-audit) to decide which traits belong to the trigger and which to keep under prompt control. To remove repeated openings like `This image shows`, [try rewriting three descriptions](docs/assistant.en.md#rewrite-descriptions), then review individual changes before applying them. Both tools send text only.

## What changes on disk?

You can restore images **excluded** from a dataset. Removing a source from a dataset only unlinks it. **Export** creates a separate copy. Reviewing that copy edits the export folder.

**Editing in the library or writing back to disk** changes the `.txt` or `.caption` files beside the originals. Moving items to the library trash moves real files. Emptying it is permanent. [File safety](docs/quick-start.en.md#file-safety)

## Installation

The desktop app targets Linux x86_64 with GTK 3 and WebKitGTK 4.1. The standalone build includes a CPU inference runtime. Model weights are optional downloads. Look for `ldos-VERSION-linux-amd64.tar.gz` on [Releases](https://github.com/umineko987/LDOS/releases). If no archive is listed, use a [tested candidate](docs/quick-start.en.md#install-and-update) or [run from source](docs/development.en.md).

## License and acknowledgments

LDOS code is licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) for attribution and third-party notices. The illustrations in the screenshots belong to their respective artists and are not covered by the code license.

Some site adapters draw on [gallery-dl](https://codeberg.org/mikf/gallery-dl) extractors. Thanks to Mike Fährmann and all contributors.
