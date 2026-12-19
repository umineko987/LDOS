> **Under development**

# LDOS

**LoRA Dataset Operating Station**

[简体中文](README.md)

LDOS is a local workbench for LoRA image datasets. Collect images from supported sites or your library, then clean, deduplicate, tag and export them on your machine.

## Features

- **Search and collection**: look up an artist or paste a link to preview and collect images from Danbooru, Pixiv, X, E-Hentai/ExHentai and Pawchive.
- **Dataset preparation**: screen images, find near-duplicates with perceptual hashes, SSCD or DINO, tag with local models, and export images with TXT captions.
- **Library and review**: follow links to original works, edit captions and restore trashed images. Review exported copies without changing the source dataset.
- **Dataset atlas**: explore clusters and outliers, then lasso images to tag or remove them from the dataset.
- **Jobs and settings**: track collection and processing jobs, and manage site credentials, proxies and local models.

## Availability

The desktop app supports Linux x86_64. Follow the [development guide](docs/development.en.md) to run it from source.

## Acknowledgments

Some LDOS site adapters draw on [gallery-dl](https://codeberg.org/mikf/gallery-dl) extractors. Thank you to Mike Fährmann and all gallery-dl contributors for their years of work researching these sites and maintaining the extractors.

## License

LDOS is licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) for attribution and third-party notices.
