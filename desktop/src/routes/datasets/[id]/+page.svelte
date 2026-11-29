<script lang="ts">
  import { goto } from "$app/navigation";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import { landingStage } from "#lib/domain/funnel.ts";
  import { readDatasetStage } from "#lib/prefs/dataset-stage.ts";

  // /datasets/{id} 本身没有内容：优先回到上次访问的阶段，否则按漏斗进度落到下一段。
  const dataset = useDataset();

  $effect(() => {
    const id = dataset.id;
    if (!id) return;
    const remembered = readDatasetStage(id);
    if (remembered) {
      void goto(`#/datasets/${encodeURIComponent(id)}/${remembered}`, { replaceState: true });
      return;
    }
    if (dataset.loading) return;
    const target = landingStage({
      remembered: null,
      funnel: dataset.detail?.funnel,
      memberCount: dataset.detail?.member_count,
    });
    void goto(`#/datasets/${encodeURIComponent(id)}/${target}`, { replaceState: true });
  });
</script>
