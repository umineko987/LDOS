<script lang="ts">
  import { untrack } from "svelte";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { errorMessage } from "./labels.ts";
  import type { Capability, Provider, ServiceConfig } from "./model.ts";

  let {
    capability,
    provider,
    onclose,
    onupdate,
  }: { capability: Capability; provider?: Provider; onclose: () => void; onupdate: () => Promise<void> } = $props();
  const api = useApi();
  const initial = untrack(() => provider);
  const text = $derived(capability === "text");
  type Template = ServiceConfig["template"];
  const defaults: Partial<Record<Template, string>> = {
    ollama: "http://127.0.0.1:11434",
    lm_studio: "http://127.0.0.1:1234",
  };
  const names = $derived<Record<Template, string>>({
    openai: text ? "OpenAI" : "OpenAI Images",
    openrouter: "OpenRouter",
    compatible: m.ai_workbench_compatible(),
    ollama: "Ollama",
    lm_studio: "LM Studio",
    google: "Gemini",
    ark: "Volcengine Ark",
    byteplus: "BytePlus",
    existing: m.ai_workbench_existing(),
    chatgpt: "ChatGPT",
  });
  const choices = $derived<Template[]>(
    provider
      ? [provider.template]
      : text
        ? ["openai", "openrouter", "compatible", "ollama", "lm_studio"]
        : ["openai", "google", "openrouter", "compatible", "ark", "byteplus"],
  );
  let template = $state<Template>(initial?.template ?? "openai");
  let name = $state(initial?.name ?? "");
  let base = $state(initial?.base_url ?? "");
  let model = $state(initial?.model ?? "");
  let key = $state("");
  let price = $state<number | undefined>(initial?.unit_price ?? undefined);
  let currency = $state(initial?.currency || "USD");
  let primary = $state(untrack(() => initial?.defaults.includes(capability) ?? false));
  let stream = $state(initial?.stream ?? true);
  let proxy = $state(initial?.system_proxy ?? true);
  let busy = $state(false);
  let error = $state("");
  let models = $state<string[]>();
  const local = $derived(template === "ollama" || template === "lm_studio");
  const address = $derived(!["openai", "openrouter", "google"].includes(template));
  const optionalKey = $derived(
    local ||
      (provider?.has_key && provider.base_url === base.trim().replace(/\/+$/, "")) ||
      (address && /^https?:\/\/(?:127\.0\.0\.1|localhost|\[::1\])(:\d+)?(\/|$)/i.test(base.trim())),
  );
  function choose(v: Template) {
    template = v;
    model = key = error = name = "";
    models = undefined;
    base = defaults[v] ?? "";
    proxy = !["ollama", "lm_studio", "compatible"].includes(v);
  }
  function config(): ServiceConfig {
    return {
      id: provider?.id,
      revision: provider?.revision,
      capability,
      template,
      name: name.trim() || names[template],
      base_url: base.trim(),
      model: model.trim(),
      key: key.trim() || undefined,
      unit_price: price ?? null,
      currency,
      default: primary,
      stream: text ? stream : undefined,
      system_proxy: local ? false : proxy,
    };
  }
  async function action(fn: () => Promise<void>) {
    if (busy) return;
    busy = true;
    error = "";
    try {
      await fn();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      busy = false;
    }
  }
  function save(e: SubmitEvent) {
    e.preventDefault();
    void action(async () => {
      await data(api.client.POST("/api/v1/ai/services", { body: config() }));
      key = "";
      await onupdate();
    });
  }
  function discover() {
    void action(async () => {
      models = (await data(api.client.POST("/api/v1/ai/services/discover", { body: config() }))).items;
    });
  }
</script>

<form class="ai-form space-y-3 border-t border-line pt-3" onsubmit={save} data-testid="service-editor">
  <h3 class="text-sm font-medium">{provider ? m.ai_workbench_edit_service() : m.ai_workbench_add_service()}</h3>
  <fieldset disabled={busy} class="min-w-0 space-y-3">
    <label class="ai-field">
      {m.ai_workbench_service()}<select
        value={template}
        onchange={(e) => choose(e.currentTarget.value as Template)}
        disabled={!!provider}
        data-testid="service-template"
      >
        {#each choices as t}<option value={t}>{names[t]}</option>{/each}
      </select>
    </label>
    {#if address}
      <label class="ai-field">
        {m.ai_workbench_address()}<input
          required
          type="url"
          bind:value={base}
          oninput={() => (models = undefined)}
          autocomplete="off"
          spellcheck="false"
          placeholder={m.ai_workbench_address_hint()}
          data-testid="service-address"
        />
      </label>
      {#if local}<p class="text-2xs leading-relaxed text-fg3">
          {m.ai_workbench_local_only()}
        </p>{:else if provider?.has_key}<p class="text-2xs text-fg3">{m.ai_workbench_key_hint()}</p>{/if}
    {/if}
    <label class="ai-field">
      {m.ai_workbench_api_key()}<input
        type="password"
        bind:value={key}
        required={!optionalKey}
        oninput={() => (models = undefined)}
        autocomplete="new-password"
        spellcheck="false"
        placeholder={provider?.has_key && optionalKey
          ? m.ai_workbench_key_saved()
          : optionalKey
            ? m.ai_workbench_check_key()
            : ""}
        data-testid="service-key"
      />
    </label>
    <div class="grid grid-cols-[minmax(0,1fr)_auto] items-end gap-2">
      <label class="ai-field">
        {m.ai_model()}<input
          required
          bind:value={model}
          autocomplete="off"
          spellcheck="false"
          data-testid="service-model"
        />
      </label>
      <Button
        type="button"
        variant="outline"
        size="sm"
        onclick={discover}
        disabled={busy || (address && !base.trim()) || (!optionalKey && !key.trim())}
        data-testid="service-discover"
      >
        {m.ai_model_refresh()}
      </Button>
    </div>
    {#if models}
      {#if models.length}
        <label class="ai-field">
          {m.ai_workbench_models_found({ count: models.length })}
          <select value={model} onchange={(e) => (model = e.currentTarget.value)} data-testid="service-model-list">
            <option value="" disabled>{m.ai_workbench_choose_model()}</option>{#each models as item}<option
                value={item}
              >
                {item}
              </option>{/each}
          </select>
        </label>
      {:else}<p class="text-xs text-fg3">{m.ai_workbench_models_empty()}</p>{/if}
    {/if}
    <details class="ai-disclosure">
      <summary>{m.ai_workbench_optional_settings()}</summary>
      <div class="grid gap-3 pt-2">
        <label class="ai-field">{m.ai_workbench_name()}<input bind:value={name} placeholder={names[template]} /></label>
        <div class="grid grid-cols-[minmax(0,1fr)_5rem] gap-2">
          <label class="ai-field">
            {m.ai_workbench_price()}<input
              type="number"
              min="0"
              step="any"
              bind:value={price}
              placeholder={m.ai_workbench_price_hint()}
              data-testid="service-price"
            />
          </label>
          <label class="ai-field">
            {m.ai_workbench_currency()}<select bind:value={currency}>
              {#each [...new Set([currency, "USD", "CNY", "EUR"])] as c}<option value={c}>{c}</option>{/each}
            </select>
          </label>
        </div>
        {#if text && (provider?.can_choose_stream ?? true)}<label class="text-xs">
            <input type="checkbox" bind:checked={stream} />{m.ai_workbench_stream()}
          </label>
          <p class="text-2xs leading-relaxed text-fg3">{m.ai_workbench_stream_hint()}</p>{/if}
        {#if !local}<label class="text-xs">
            <input type="checkbox" bind:checked={proxy} />{m.ai_workbench_system_proxy()}
          </label>{/if}
      </div>
    </details>
    <label class="text-xs">
      <input type="checkbox" bind:checked={primary} data-testid="service-primary" />{m.ai_workbench_make_default()}
    </label>
    {#if error}<p role="alert" class="text-xs text-danger">{error}</p>{/if}
    <div class="flex justify-end gap-2 border-t border-line pt-3">
      <Button type="button" variant="ghost" onclick={onclose}>{m.common_cancel()}</Button><Button
        type="submit"
        variant="primary"
        disabled={busy || !model.trim()}
        data-testid="service-save"
      >
        {m.ai_workbench_save_service()}
      </Button>
    </div>
  </fieldset>
</form>
