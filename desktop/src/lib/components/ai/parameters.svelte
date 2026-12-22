<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import { parseParameters, type Provider, type Schema } from "./model.ts";
  let { model, profile, raw = $bindable() }: { model?: Schema["AIModel"]; profile?: Provider; raw: string } = $props();
  const override = $derived.by(() => { try { return parseParameters(raw); } catch { return null; } });
  const gemini = $derived(model?.family === "gemini");
  const limited = $derived(profile?.protocol === "responses" || profile?.protocol === "openrouter" || profile?.protocol === "chat");
  const size = $derived(gemini ? "image_size" : "size");
  const values = $derived({ ...model?.defaults, ...profile?.parameters, ...override });
  const supported = (field: string) => !!model?.parameters.includes(field);
  const fieldNames = {quality:m.ai_quality, complexity:m.ai_complexity, background:m.ai_background, output_format:m.ai_format, aspect_ratio:m.ai_ratio, mime_type:m.ai_format};
  const choices = $derived({
    quality: model?.quality ?? [], complexity:["low","medium","high"], background:["auto","opaque","transparent"],
    output_format:["png","jpeg","webp"], aspect_ratio:["1:1","2:3","3:2","3:4","4:3","4:5","5:4","9:16","16:9","21:9","1:4","4:1","1:8","8:1"],
    mime_type:["image/png","image/jpeg"],
  });
  function set(field: string, value: unknown) {
    const next = {...override};
    if (value === "" || value === undefined) delete next[field]; else next[field] = value;
    raw = JSON.stringify(next, null, 2);
  }
</script>

<details class="ai-disclosure border-t border-line pt-1">
  <summary>{m.ai_model_params()}{override && Object.keys(override).length ? " · "+Object.keys(override).length : ""}</summary>
  {#if model && override}
    <div class="my-2 grid grid-cols-2 gap-2">
      {#if supported(size) && !limited}
        <label class="ai-field col-span-2">{m.ai_size()}
          <input list="ai-edit-sizes" value={String(override[size] ?? "")} placeholder={String(values[size] ?? m.ai_model_default())} onchange={e => set(size,e.currentTarget.value.trim())} />
          <datalist id="ai-edit-sizes">{#each model.sizes.filter(v => v !== "custom") as option}<option value={option}></option>{/each}</datalist>
          <span class="text-2xs text-fg3">{model.sizes.map(v => v === "custom" ? m.ai_custom_size() : v).join(" · ")}</span>
        </label>
      {/if}
      {#each Object.entries(choices) as [key, options]}
        {#if supported(key) && (!limited || (profile?.protocol === "responses" && model.family === "gpt"))}
          <label class="ai-field">{fieldNames[key as keyof typeof fieldNames]()}
            <select value={String(override[key] ?? "")} onchange={e => set(key,e.currentTarget.value)}>
              <option value="">{String(profile?.parameters[key] ?? model.defaults[key] ?? m.ai_model_default())}</option>
              {#each options as option}<option value={option}>{option}</option>{/each}
            </select>
          </label>
        {/if}
      {/each}
      {#if supported("n") && profile?.protocol !== "responses"}
        <label class="ai-field">{m.ai_n()}<input type="number" min="1" max="10" value={Number(values.n ?? 1)} onchange={e => set("n", e.currentTarget.value ? e.currentTarget.valueAsNumber : undefined)} /></label>
      {/if}
      {#if supported("watermark") && !limited}
        <label class="col-span-2 text-xs"><input type="checkbox" checked={values.watermark === true} onchange={e => set("watermark", e.currentTarget.checked)} />{m.ai_watermark_out()}</label>
      {/if}
    </div>
  {/if}
  <label class="ai-field">{m.ai_parameters()} · JSON<textarea class="font-mono" bind:value={raw} data-testid="edit-parameters" rows="4" spellcheck="false"></textarea></label>
  <p class="mt-1 text-2xs text-fg3">{m.ai_full_hint()}</p>
  {#if !override}<p class="text-xs text-warn">{m.ai_json_invalid()}</p>{/if}
</details>
