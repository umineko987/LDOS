<script lang="ts">
  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { page } from "$app/state";
  import { parseCollectBackfillParams } from "#lib/api/queries/collect.ts";
  import OnlineWorkbench from "#lib/components/collect/online-workbench.svelte";
  import { useDataset } from "#lib/components/dataset/context.ts";

  const dataset = useDataset();
  const id = $derived(dataset.id);

  const backfill = $derived(
    parseCollectBackfillParams(
      page.url.search,
      typeof window !== "undefined" ? window.location.hash : "",
    ),
  );

  function backToCollect() {
    void goto(resolve("/datasets/[id]/collect", { id }));
  }

  function viewCrawl(batchId: string) {
    void goto(`#/jobs/crawls/${encodeURIComponent(batchId)}`);
  }
</script>

<OnlineWorkbench
  datasetId={id}
  datasetKind={dataset.kind}
  initialQuery={backfill.q || undefined}
  initialEntityKind={backfill.kind ?? undefined}
  initialSite={backfill.site ?? undefined}
  onback={backToCollect}
  onjobs={viewCrawl}
/>
