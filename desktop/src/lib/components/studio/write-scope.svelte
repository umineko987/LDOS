<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import type { Extension, WriteTarget } from "./write-target.ts";

  let { target, extension }: { target: WriteTarget; extension: Extension } = $props();
</script>

<div class="min-w-0 space-y-1 border-y border-line py-3" data-testid="studio-write-scope" data-kind={target.kind}>
  <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-sm">
    <span class="font-semibold">
      {target.kind === "dataset" ? m.studio_target_dataset() : target.kind === "copy" ? m.studio_target_copy() : m.studio_target_source()}
    </span>
    <bdi class="min-w-0 wrap-anywhere text-fg2">{target.name}</bdi>
  </div>
  {#if target.kind !== "dataset"}
    <p class="max-h-24 overflow-y-auto font-mono text-xs leading-5 wrap-anywhere whitespace-pre-wrap" dir="ltr">{target.path}</p>
  {/if}
  <p class="text-xs leading-5 text-fg2">
    {target.kind === "dataset" ? m.studio_target_dataset_undo({ extension })
      : target.kind === "copy" ? m.studio_target_copy_undo({ extension }) : m.studio_target_source_undo({ extension })}
  </p>
</div>
