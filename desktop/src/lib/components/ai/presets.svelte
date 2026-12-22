<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { parseParameters } from "./model.ts";
  let { instruction = $bindable(), raw = $bindable(), onchange }: { instruction:string; raw:string; onchange:()=>void } = $props();
  type Preset = { name:string; prompt:string; raw:string };
  const storage = "ldos.image-edit.presets.v1";
  let presets = $state.raw<Preset[]>([]);
  let name = $state("");
  let error = $state("");
  onMount(() => {
    try {
      const saved = JSON.parse(localStorage.getItem(storage) || "[]");
      if (Array.isArray(saved)) presets = saved.filter(p => typeof p?.name === "string" && typeof p?.prompt === "string" && typeof p?.raw === "string").slice(0,50);
    } catch { error = m.ai_presets_error(); }
  });
  function change(remove: boolean) {
    error = "";
    try {
      const next = presets.filter(v => v.name !== name.trim());
      if (!remove) {
        parseParameters(raw);
        if (/api[_-]?key|authorization|cookie|password|token|secret|credential/i.test(raw) || raw.length > 32768 || next.length >= 50) { error = m.ai_presets_error(); return; }
        next.push({name:name.trim(),prompt:instruction,raw});
      }
      localStorage.setItem(storage,JSON.stringify(next));
      presets = next;
      name = "";
    } catch { error = m.ai_presets_error(); }
  }
</script>

<details class="ai-disclosure">
  <summary>{m.ai_presets()} · {presets.length}</summary>
  <div class="grid gap-2">
    {#each presets as p}
      <div class="flex gap-2">
        <button type="button" class="flex-1 truncate text-left hover:underline" onclick={() => {instruction=p.prompt; raw=p.raw; name=p.name; onchange();}}>{p.name}</button>
        <Button variant="ghost" size="xs" onclick={() => {name=p.name; change(true);}}>{m.ai_preset_drop()}</Button>
      </div>
    {/each}
    <div class="flex gap-2"><input aria-label={m.ai_preset_name()} placeholder={m.ai_preset_name()} maxlength="60" bind:value={name} />
      <Button disabled={!name.trim() || !instruction.trim()} onclick={() => change(false)}>{m.ai_preset_save()}</Button></div>
    <p class="text-2xs text-fg3">{m.ai_preset_storage()}</p>
    {#if error}<p role="alert" class="text-warn">{error}</p>{/if}
  </div>
</details>
