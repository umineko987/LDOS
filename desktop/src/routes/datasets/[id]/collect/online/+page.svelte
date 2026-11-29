<script lang="ts">
  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import OnlineWorkbench from "#lib/components/collect/online-workbench.svelte";
  import { useDataset } from "#lib/components/dataset/context.ts";

  const dataset = useDataset();
  const id = $derived(dataset.id);

  function backToCollect() {
    void goto(resolve("/datasets/[id]/collect", { id }));
  }

  function viewCrawl(batchId: string) {
    void goto(`#/jobs/crawls/${encodeURIComponent(batchId)}`);
  }
</script>

<OnlineWorkbench datasetId={id} onback={backToCollect} onjobs={viewCrawl} />
