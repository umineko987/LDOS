<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import { useApi } from "#lib/api/context.ts";
  import { media, type Step } from "./model.ts";
  import { stageLabel, statusLabel } from "./labels.ts";
  const api = useApi();
  let { step, dataset, preview=false }: { step: Step; dataset?: string; preview?:boolean } = $props();
  type Row = Record<string,unknown>;
  const result = $derived((preview ? step.preview : step.output) ?? {});
  const records = (value: unknown): Row[] => Array.isArray(value) ? value.filter(v => v && typeof v === "object").slice(0, 40) : [];
  const rows = $derived(records(result.items ?? result.stages ?? result.funnel ?? result.samples ?? result.sample));
  function summary(obj: Row) {
    const count = (key:unknown, label:(v:{count:number}) => string) => typeof key === "number" ? label({count:key}) : "";
    return [
      typeof obj.name === "string" && obj.name, typeof obj.model === "string" && obj.model,
      typeof obj.status === "string" && statusLabel(obj.status),
      count(obj.member_count, m.ai_result_members),count(obj.total ?? obj.count,m.ai_result_total),
      count(obj.input_count ?? obj.input, m.ai_result_input), count(obj.checked, m.ai_result_checked),
      count(obj.kept_count, m.ai_result_kept), count(obj.excluded_count ?? obj.excluded, m.ai_result_excluded),
      count(obj.image_count, m.ai_result_images), count(obj.caption_count, m.ai_result_captions),
      count(obj.new, m.ai_result_new), count(obj.written, m.ai_result_written), count(obj.skipped, m.ai_result_skipped),
      count(obj.failed, m.ai_result_failed), count(obj.conflicts, m.ai_result_conflicts),
      count(obj.output_count ?? obj.output, m.ai_result_output),count(obj.changed,m.ai_result_changed),
      typeof obj.width === "number" && typeof obj.height === "number" && obj.width + " × " + obj.height,
      Array.isArray(obj.versions) && m.ai_result_versions({count:obj.versions.length}),
      obj.stale === true && m.ai_result_stale(),obj.truncated === true && m.ai_result_truncated(),
    ].filter(Boolean).join(" · ");
  }
  const tags = $derived(result.tags && typeof result.tags === "object" && !Array.isArray(result.tags) ? Object.entries(result.tags).sort((a,b) => Number(b[1])-Number(a[1])).slice(0,30) : []);
</script>

{#if preview || step.output}
  <div class="ml-5 space-y-1.5 text-xs text-fg2">
    {#if summary(result)}<p class="break-words">{summary(result)}</p>{/if}
    {#if result.stats && typeof result.stats==="object"}<p class="break-words">{summary(result.stats as Row)}</p>{/if}
    {#if typeof result.output_path === "string"}<p class="font-mono text-2xs break-all">{result.output_path}</p>{/if}
    {#if result.create_target}<p class="text-warn">{m.ai_export_create()}</p>{/if}
    {#if result.target_exists}<p class="text-warn">{m.ai_export_exists()}</p>{/if}
    {#if rows.length}
      <div class="max-h-48 overflow-auto">
        {#each rows as item}
          <div class="flex items-center gap-2 border-b border-line py-1.5">
            {#if dataset && ["members_filter","tags_preview","tags_apply","tag_merge"].includes(step.tool) && typeof item.asset_id === "string"}
              <img crossorigin="anonymous" src={media(api, dataset, item.asset_id, true, String(item.image_version_id || ""))} alt="" class="size-10 rounded-sm object-contain" loading="lazy" />
            {/if}
            {#if Array.isArray(item.added) && Array.isArray(item.removed)}
              <span class="min-w-0 break-words">
                {#if item.added.length}<span class="block text-ok">+ {item.added.join(", ")}</span>{/if}
                {#if item.removed.length}<span class="block text-warn">− {item.removed.join(", ")}</span>{/if}
              </span>
            {:else}<span class="min-w-0 break-all">{item.stage ? stageLabel(String(item.stage)) + " · " : ""}{summary(item) || String(item.title ?? item.asset_id ?? item.id ?? "—")}</span>{/if}
          </div>
        {/each}
      </div>
    {/if}
    {#if tags.length}<p class="leading-relaxed break-words">{tags.map(([tag,n]) => tag + " ×" + n).join(" · ")}</p>{/if}
    <details class="ai-disclosure">
      <summary>{preview ? m.ai_preview() : m.ai_output()}</summary><pre class="ai-code">{JSON.stringify(result, null, 2)}</pre>
    </details>
  </div>
{/if}
