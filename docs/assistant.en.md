# Image checks, text tools and the Darkroom

[简体中文](assistant.md) · [Quick start](quick-start.en.md) · [Back to the README](../README_EN.md)

[Check image counts](#image-checks) · [Set up services](#set-up-services) · [Audit tags](#ai-tag-audit) · [Rewrite descriptions](#rewrite-descriptions) · [Edit images](#darkroom)

## Image checks

Open a dataset and select **Image checks** in the header or press **Ctrl+I**. Checks use existing local image data and processing records. No model is required. For system or service issues, go to **Settings → Diagnostics**.

Imported 12 images and only 10 remain? Click the drop in a stage’s count to see exclusions for that stage. **Automatically excluded** and **Manually excluded** images are listed separately. Even after leaving Tag Studio, you can find images you excluded during tagging, check thumbnails and paths, and select **Restore** for individual images. Recheck stages marked out of date.

- Open untagged images, images with scores but no saved tags, images with a short side below 768 pixels, or outliers from an existing Atlas. Check how many images had readable dimensions and tags. Large groups show how many you can open at once.
- Choose **Restore previous view** to recover your filters, selection and browsing position in Tag Studio.

Choose **Collect more** in Atlas to edit the keywords and choose a site. A finished download may not have joined the dataset yet. Wait for library indexing, then check how many images have joined since submission and how many still need tags. An unverified count does not mean zero. Choose **Back to search draft** to return to your earlier search.

### Find a feature and use shortcuts

- **Ctrl+K** opens **Find a feature**. It lists actions for the current page. Type to search pages and settings too. In a dataset, search for “threshold”, “blacklist” or “write back” to jump to the control. Writing to disk still requires reviewing the preview and any file conflicts, then confirming the write.
- Press **Ctrl+J** or click the progress under **Jobs** to see running jobs and recent failures. Open **Jobs** for job history, crawl batches and downloads.
- Press **?** to see the current tool’s shortcuts and when they apply. Expand **General** for global shortcuts.

The sidebar defaults to icons in Collect, Clean, Dedup, Tag, Atlas and library review. Press **Ctrl+B** to expand or collapse it. Your choice stays in effect as you move between these pages. When you leave them, for example to open Online Collect or Export, the sidebar returns to your usual setting.

## Set up services

**Settings** opens to **Preferences**. Select **AI services** and choose a default for each task. Skip setup if you only need to crop images or use a desktop editor.

- **Text AI** handles tag audits and caption rewrites. Select **Continue with ChatGPT**, sign in through the browser and choose an available model. You can also add OpenAI, OpenRouter or a compatible API, or connect to Ollama or LM Studio running on your computer. Supply the address and key when requested. Enter a model ID or refresh the list and choose a model. A key is optional for loopback addresses.
- **Image refinement AI** generates candidates in the Darkroom. Choose a service and model that support image editing, such as OpenAI Images, Gemini or a compatible image API. ChatGPT sign-in alone cannot generate edits. A model with vision can help locate areas and inspect the results.

**Writing and tag preferences** apply across text services. Save up to 16 entries of 320 characters each, for example “Use concise English, up to 70 words per caption.” Both tools let you edit these preferences or clear **Include saved preferences** for one task. Task instructions take priority. Keep keys, cookies and passwords out of preferences, captions and instructions.

Before starting, check the service, model, data and request limit. Entering a unit price enables estimates. The provider determines the actual charge.

During batch rewrites and edits, an explicit refusal skips only that item. Account, quota, network or service failures and uncertain results stop further requests. LDOS won’t switch providers automatically. Stopping cannot recall a request already sent. If the outcome is unclear, check the provider’s records and charges before retrying.

New official OpenAI keys and ChatGPT credentials use the Linux keyring when available. Otherwise they last until the backend exits. Other services use restricted local files or existing environment variables. Re-enter the key when changing the service address.

## Text tools

Both tools work inside a dataset and **send text only**. Without a text model, you can still inspect tag frequencies, organize tags and edit descriptions manually.

### AI tag audit

In **One by one**, **Organize** on the right edits only the current image. To work by tag frequency, select **Tag frequency** in the toolbar to open the frequency pane.

**Organize** in the frequency pane uses the current search or image check results, not the grid selection. Replacement, merging, removal and exclusion apply only to images matching the exact tag shown. Missing-tag suggestions also stay within those results. If two images have `sketch` but you opened only one from Image checks, excluding it affects only that image. Press **Z** to undo.

1. In the frequency pane of **Tag Studio**, select **AI tag audit · full dataset**. The audit ignores filters and selection. Check the training goal and add any instructions, for example “Bind the fox ears and hairpin to the trigger. Keep clothing tags.”
2. Check the scope and select **Analyze tags**. One request includes tag counts, the training goal, instructions and enabled preferences. Counts cover images remaining for export. The frequency list excludes the trigger and includes up to 400 of the most frequent tags, subject to a 32 KiB limit.
3. Review the reasons, image counts and differences from local rules or the blacklist. You might bind a character’s appearance to the trigger and keep clothing and framing under prompt control. For possible noise or omissions, choose **View N images**. Counts alone cannot tell you which image is missing a tag.

Analysis leaves your data unchanged. After inspecting images or changing the selection, reopen the tool to see your suggestions. To refresh them, choose **Adjust analysis → Analyze again**. Select tags individually or by group, then choose an action.

- **Add to export blacklist** filters this dataset’s exports without changing saved tags. The blacklist holds up to 500 tags.
- **Remember choices** saves bind and keep rules for future use without editing tags. Check the target shown beside the button. **Global** rules also apply to other datasets.
- **Preview private tag removal** shows the count and sample changes across all matching images in this dataset. Removing `海，岸` leaves the separate tags `海` and `岸` intact.

Use **Batch history** in the studio to undo batch changes to the blacklist or private tags.

### Rewrite descriptions

1. Open **Natural language → AI rewrite**. Choose the current image, filtered results or all existing descriptions. Only nonempty captions qualify, including those inherited from disk.
2. Choose **Separate trigger traits**, **Remove boilerplate**, **Remove leakage terms** or **Custom instruction**. You can edit a preset, for example “Remove the opening ‘This image shows’ and keep the framing and background details.”
3. Check the count and model. Each request sends one caption with the training goal, instructions and enabled preferences. For leakage removal, only terms matched in that caption accompany it. With more than three captions, choose **Try 3 first** and inspect the results before continuing.
4. **Stop rewriting** keeps completed results available for review. Continue the remaining items or retry failures separately. Review highlighted differences, edit proposed text and uncheck changes you want to skip.
5. Choose **Apply N to dataset** to save. LDOS skips and reports captions that changed during review. To undo the batch, open **Natural language → Batch history** and find the rewrite.

## Darkroom

Choose **Edit** in the dataset viewer or during single-image review. In Tag Studio, select one or more images and use the selection toolbar or the right-click menu. The left pane can show this batch, all images, edited images or candidates awaiting review. **Each dataset has its own image versions.** Crop a portrait for a character dataset and keep the full composition in a style dataset.

### Crop

Choose **Free** or lock a ratio such as 1:1, 3:4 or 16:9. Drag a corner to resize or drag inside the box to move it. Arrow keys move the box one pixel, or ten with Shift. Check the dimensions and select **Apply to this dataset**. The crop takes effect immediately. It preserves the selected pixels without resampling or uploading the image. A short side below 768 pixels triggers a warning.

### External editor

In the desktop app, select **Open in external editor**. Use the system default or choose an application to remember. LDOS opens a temporary PNG copy of the active version. Save to **that same PNG file**, then return to the Darkroom. If the latest save has not appeared, choose **Reload**. Compare the images and accept the edit to make it active.

**Reject** discards only that version. The session stays open, so you can save to the same copy again. Accepting the edit, choosing **Remove copy** or closing the Darkroom deletes the temporary file. Check that the latest save has loaded before leaving. Pending candidates remain available for review.

### AI retouch

1. Select up to 100 images per batch. Choose an **Image service** and describe the goal. Mark a region with the rectangle or brush. Use the eraser, invert the mask or adjust inward feathering as needed. **Redraw this entire image** can change the subject and composition and requires individual review.
2. Check **Location and review** separately. The image service can also inspect edits if it supports vision. LDOS only uses a different service if you select it. **Local pixel checks only** still sends images and instructions to the image service, but sends no inspection requests. Mark local edits manually. Generation runs for one round.
3. With an observer, leave the mask empty for automatic watermark location. Set a limit of one to three rounds per image, default two. **The observer receives instructions and before/after views. Automatic location also sends a full-image preview.** Check recipients, request limits and estimates. One image with automatic location and two rounds can use five requests: one to locate, two to edit and two to inspect.
4. Select **Edit checked images**. When needed, the Darkroom crops a region with extra context and blends the edit back locally. If inspection finds remaining marks, another round can run within the limit. **Stop** cancels further requests and keeps completed candidates for review.

### Compare, accept and restore

Use **Side by side**, **Slider** or **Difference**. Hold **Space** to see the version before this edit. Accept, skip or reject individual candidates. You can accept ordinary candidates in a batch, one per image. Review and acknowledge warnings about seams, remaining marks or subject changes individually. A local edit cannot be accepted if pixels outside its mask changed or could not be verified.

An **Edited** badge identifies images using a private version. In **Version history**, undo the last change, choose **Restore original**, or open an earlier accepted version and choose **Restore version**. Export uses active versions by default. Choose **Always use originals** to export the source images instead.

Cropping, accepting an edit or undoing it makes related analyses stale. Images automatically excluded by Clean or Dedup may return, even if you edited a different image. Manual decisions, tags and descriptions stay intact. [Review returning images before export](quick-start.en.md#4-preview-and-export).

These edits affect only the current dataset. Changing the `.txt` or `.caption` files beside the originals requires a separate [write to disk](quick-start.en.md#file-safety). Dataset undo cannot reverse that write.
