<script lang="ts">
  import AdaptiveThumbnail from "#lib/components/adaptive-thumbnail.svelte";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import { Viewer } from "#lib/components/viewer/index.ts";
  import { m } from "#lib/paraglide/messages.js";

  import ExportFilename from "./export-filename.svelte";

  let { datasetId, items, originalImages }: {
    datasetId: string;
    items: readonly {
      asset_id: string;
      name: string;
      relative_path?: string;
      output_relative_path?: string;
      width?: number;
      height?: number;
    }[];
    originalImages: boolean;
  } = $props();

  const image = useDatasetMedia(() => datasetId);
  const samples = $derived(items.slice(0, 5).map((item) => ({
    id: item.asset_id,
    name: item.output_relative_path || item.relative_path || item.name,
    width: originalImages ? undefined : item.width,
    height: originalImages ? undefined : item.height,
    thumb: image(item.asset_id, 256, originalImages),
    src: image(item.asset_id, undefined, originalImages),
  })));
  let open = $state(false);
  let index = $state(0);
</script>

<figure class="min-w-0 space-y-2" data-testid="export-samples">
  <figcaption class="flex flex-wrap justify-between gap-1 text-xs text-fg2">
    <span>{items[0]?.output_relative_path ? m.export_sample_outputs() : m.export_sample_inputs()}</span>
    <span>{originalImages ? m.export_source_original() : m.ai_effective()}</span>
  </figcaption>
  <div class="flex gap-2">
    {#each samples as sample, i (sample.id)}
      <button
        type="button"
        class="group min-w-0 max-w-48 flex-1 text-left"
        title={sample.name}
        aria-label={sample.name}
        onclick={() => { index = i; open = true; }}
      >
        <AdaptiveThumbnail
          class="aspect-[4/5] max-h-44 w-full bg-bg1 transition-colors group-hover:bg-bg3"
          src={sample.thumb}
          imageWidth={sample.width}
          imageHeight={sample.height}
          alt=""
        />
        <span class="mt-1 flex font-mono text-2xs text-fg2 group-hover:text-fg">
          <ExportFilename path={sample.name} showTitle={false} />
        </span>
      </button>
    {/each}
  </div>
</figure>

<Viewer {datasetId} items={samples} bind:index bind:open />
