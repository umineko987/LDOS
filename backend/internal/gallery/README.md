# Native gallery runner

`gallery.NewNative(settings)` runs downloads in Go for Danbooru, Pixiv,
Twitter/X, E-Hentai/ExHentai, and Pawchive. No other sites are supported.

- `Resolve` and `ResolveBatch` classify URLs locally without network, cache, or
  output directory access. Valid URLs on unsupported hosts or routes produce
  `Supported: false`. Batch results preserve request order.
- `Run` uses the selected proxy and caller-supplied URL validator. It respects
  caller cancellation, the task deadline, and the media idle timeout. A task
  timeout sets `TimedOut`; caller cancellation returns its context error.
- `OnArtifact` reports published native images, not their metadata sidecars.
  `OnLine` is diagnostic only. Callbacks run synchronously and must return
  promptly. `Cancel` and `StopAll` cancel and drain active downloads; stop
  submitting work before calling `StopAll`.
- `CacheFile` is required. Native download and discovery use its directory for
  the shared Danbooru rate limit. `OutputRoots` restricts allowed output paths;
  `MaxLogLineChars` defaults to 4000 and `ForbiddenArgs` can override the
  managed-option denylist.
