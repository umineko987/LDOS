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
      page.url.hash,
    ),
  );

  // Gap links include an entity kind. Subscription URLs deliberately use the normal workbench.
  const directed = $derived(!!backfill.q && backfill.kind !== null);
  function backToCollect() {
    void goto(directed ? resolve("/datasets/[id]/collect/online", {id}) : resolve("/datasets/[id]/collect", { id }));
  }

  function viewCrawl(batchId: string) {
    void goto(`#/jobs/crawls/${encodeURIComponent(batchId)}`);
  }
</script>

{#key JSON.stringify([id,backfill])}
  <OnlineWorkbench
    datasetId={id}
    datasetKind={dataset.kind}
    {directed}
    initialQuery={backfill.q || undefined}
    initialEntityKind={backfill.kind ?? undefined}
    initialSite={backfill.site ?? undefined}
    onback={backToCollect}
    onjobs={viewCrawl}
  />
{/key}
