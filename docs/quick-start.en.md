# Export your first training set with LDOS

[简体中文](quick-start.md) · [Back to the README](../README_EN.md)

Start with a few local images. **You can create a dataset, select images, find exact duplicates and export without downloading any models.** If you already have matching caption files, you can export them too.

In a dataset, press **Ctrl+I** for [Image checks](assistant.en.md#image-checks) to review counts and exclusions by stage. Open the untagged images, then choose **Restore previous view** to recover your filters and selection. To find a control such as “threshold” or “blacklist”, press **Ctrl+K** and type its name.

## Install and update

Use a **Linux x86_64 desktop** with GTK 3 and WebKitGTK 4.1. On Ubuntu 24.04, install missing runtime libraries with:

```sh
sudo apt install libgtk-3-0t64 libwebkit2gtk-4.1-0
```

Download `ldos-VERSION-linux-amd64.tar.gz` from [Releases](https://github.com/umineko987/LDOS/releases), not GitHub's automatic Source code archive. If no standalone release is listed, sign in to GitHub, open a successful manual [desktop build](https://github.com/umineko987/LDOS/actions/workflows/desktop-release.yml) on a trusted branch and look under Artifacts for an unexpired candidate. Candidates are for testing. If neither is available, [run from source](development.en.md).

Put just the archive in an empty folder and open a terminal there:

```sh
mkdir LDOS
tar -xzf ldos-*-linux-amd64.tar.gz -C LDOS
./LDOS/ldos
```

CPU inference needs no separate Go, Node.js, Python or GPU driver installation. Keep `backend/` and the other files next to `ldos`. To update, quit the app and unpack the new archive into a **new directory**. The default locations are `~/.config/dev.ldos.desktop/` for settings and `~/.local/share/dev.ldos.desktop/` for the database, downloads and models. XDG overrides apply. Back up both locations and your external library before upgrading. Check your data before removing the old program folder.

## 1. Choose images

If you have no datasets on first launch, the **Tutorial** opens automatically. Practice deduplication, adjust the tag threshold and preview an export with two built-in images. You don't need a model, and the exercise leaves your files untouched. Select **Skip tutorial** to start with your own images. You can reopen **Tutorial** at the top right of **Datasets**.

Select **New dataset**, give it a name and choose Character, Style or Concept. For example, a style dataset might use `ume_style` as its trigger word. Select **Create**.

- **Choose folder** references images in place. Keep the source folder where it is.
- **Add from library** reuses indexed images without importing them again.
- **Online Collect** accepts artist names or links. Check the source and selection before starting downloads. Some sites require sign-in. Only collect material you have permission to use.

You can view preview-only Pawchive posts, but you can’t collect them, including from the subscription inbox. If a site returns an empty response or a web page instead of an image, LDOS follows the task’s retry settings and keeps that response out of the dataset.

To see the output first, choose **Go to export** at the top right and [skip to step 4](#4-preview-and-export). This opens the export page without writing files.

## 2. Clean and deduplicate

**Clean** flags possible monochrome images, sketches and other candidates. To check for the wrong character, choose reference images. Select only the checks you want, install missing models when prompted and review suggestions before confirming. Continue if there is nothing to review.

On **Dedup**, check the **Checking** summary before starting:

- **Exact dedup** keeps one copy of images with identical pixels. No model needed.
- **Compression auto-dedup** uses SSCD to choose between recompressed or converted copies. Restore exclusions from either automatic check under **Automatic**.
- **Visual similarity groups** uses DINOv2 to find similar poses and compositions. You can keep more than one image.

When reviewing groups in Clean or Dedup, images marked for exclusion stay at full brightness. Look for **Keep** or **Exclude** below each image. Press its number key to switch, or **Space** to inspect the original. Check the counts on the button at the bottom, then press **Enter** to confirm just this group. Press **Z** to undo.

![Side-by-side review of two sizes of an image](screenshots/compare.webp)

Weights download on demand. If a download fails, check network access, proxy settings and model license requirements before retrying in Settings. Offline, use installed models or skip checks requiring downloads.

**Want to crop out a distraction?** Choose **Edit** in the dataset viewer or Tag Studio to open the [Darkroom](assistant.en.md#darkroom). Drag the crop box, check its dimensions and select **Apply to this dataset**. On desktop, you can also edit a temporary copy in an external editor and compare it before accepting. Both options work without AI. Use **Version history** to restore the original.

## 3. Save dataset captions

In **Tag**, choose a suitable model. WD ViT v3 is a starting point for illustrations. **Start tagging** generates suggestions. **Scored does not mean saved.**

Adjust thresholds, check tag frequencies and estimated changes, then select **Preview write**. Use **Merge** to preserve manual tags. Review the differences and choose **Confirm write**. This updates only the current dataset. If scores, images or captions change, LDOS won’t write from the old preview. Review the updated preview or select **Preview again** when prompted, then confirm.

You can edit tags in **Tag Studio** or write descriptions in **Natural language** without a model.

- **One by one**: Choose a thumbnail below the main image, then check and edit that image’s tags on the right.
- **Grid**: To change just a few images, select them and choose **Edit selected images**. With nothing selected, **Edit all results** covers every image matching your filters. [Organize](assistant.en.md#ai-tag-audit) in the frequency pane uses tag matches instead of your selection.

To restore images excluded during tagging, click the drop in the Tag count, review **Manually excluded** images and choose **Restore**.

For the optional [text tools](assistant.en.md#text-tools), set up **Text AI** in **Settings → AI services**. **AI tag audit · full dataset** ignores studio filters. Open **Natural language → AI rewrite** to revise existing descriptions. Both tools send text only. Review suggestions before applying them. Undo a batch in **Batch history**.

**Atlas** is optional. Use it to investigate style outliers, overrepresented compositions or rare combinations. Choose **Collect more** to edit the keywords and choose a site. Wait for library indexing before checking new images and missing tags. Choose **Back to search draft** to restore your previous search.

## 4. Preview and export

Choose a writable parent folder outside your source library. **Flat** creates a folder named after the dataset. **kohya** uses the repeat count and trigger word, for example `10_ume_style`.

By default, export uses the active image versions in this dataset. To export the full compositions without undoing your crops, select **Always use originals**.

Cropping, accepting an edit or undoing it can bring back images automatically excluded by Clean or Dedup. Manual decisions stay intact. If the plan lists returning images, review their paths and stages, then check **Include the listed images in this export** to proceed. Review again if the list or options change.

**Separate files** writes tags to `.txt` and descriptions to `.caption`. An image without a description needs no description file. Choose **Images only** to omit captions.

The **Planned destination** and sample images on the right give you a first look. Select **Preview plan** to check the destination, image and caption counts, samples and conflicts. If the destination already exists, select **Change folder name** or choose another parent folder, then **Refresh preview**. When the plan looks right, select **Start export**.

When the job on the right finishes, open the output folder and spot-check a few pairs. For example, look for `sample-01.txt` next to a tagged `sample-01.jpg`.

![Completed job with controls to copy the path, review the copy and open the folder. Local paths are redacted.](screenshots/export.webp)

After you select **Review exported copy**, caption edits go directly to the output folder, not back to the dataset. If the button is missing, check the job for library registration or scan warnings and inspect the files in your file manager before exporting again.

## File safety

- **Excluding** images is reversible. **Removing from a dataset** only unlinks them. **Deleting a dataset** removes its selections, private annotations and run history, but leaves the library and exports intact.
- **Writing back to disk** changes the library. You don’t need it to export. Check the folders, file extensions, and the number of files to create or overwrite. LDOS lists files separately if their contents or paths changed, or if their original version is unknown. It skips them by default. Compare both versions and check only the files you want to write. If the preview expires, review and select them again. Dataset undo cannot reverse writes to disk.
- Check the destination before a batch edit. **Private dataset captions** affect only this dataset. Undo them in its history. **Source files on disk** and **Exported copy** change caption files in the folder shown. Undo those edits in the corresponding source’s history. Other datasets reading those files may see the changes.
- **Move files to trash** moves images and associated captions on disk. Restore batches to their original locations, or permanently delete them. Emptying the trash cannot be undone. If the contents change before confirmation, the dialog closes. Review the refreshed batches and original locations before trying again.
- Removing a library source keeps files by default. If a trash batch spans multiple sources, choose **Review in Trash**. Check all sources in each batch and restore or permanently delete it before removing the source. Opting to delete a whole download folder also deletes unindexed files inside it.
