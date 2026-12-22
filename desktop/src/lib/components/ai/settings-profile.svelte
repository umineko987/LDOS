<script lang="ts">
  import Check from "@lucide/svelte/icons/check";
  import RadioTower from "@lucide/svelte/icons/radio-tower";
  import Trash2 from "@lucide/svelte/icons/trash-2";
  import { untrack } from "svelte";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { errorMessage } from "./labels.ts";
  import {
    capabilities, defaultPoll, maskNames, newProvider, parseParameters, protocols, roleNames, roles, supports, templates,
    type ProfileRole, type Protocol, type Provider, type Schema,
  } from "./model.ts";

  let { initial, providers, catalog, saved, dirty = $bindable(false), onupdate }: {
    initial?: Provider; providers: Provider[]; catalog: Schema["AIModels"]; saved: boolean; dirty: boolean;
    onupdate: (id: string) => Promise<void>;
  } = $props();
  const api = useApi();
  const seed = untrack(() => initial ?? newProvider("OpenAI", providers));
  let p = $state<Provider>(structuredClone(seed));
  let template = $state("OpenAI");
  let raw = $state(JSON.stringify(seed.parameters, null, 2));
  let omit = $state(seed.omit?.join(", ") ?? "");
  let routing = $state(seed.routing?.join(", ") ?? "");
  let poll = $state(structuredClone(seed.poll ?? defaultPoll()));
  let polling = $state(!!seed.poll);
  let env = $state(!!seed.env);
  let secret = $state("");
  let clearKey = $state(false);
  let error = $state("");
  let busy = $state(false);
  let deleting = $state(false);
  let discovered = $state<string[] | null>(null);
  let preview = $state.raw<Record<string, unknown>>();
  let role = $state<ProfileRole>(seed.roles[0] ?? "edit");
  let count = $state(1);
  let masked = $state(true);
  const preset = $derived(catalog.items.find(item => item.id === p.preset));
  const hasRouting = $derived(p.protocol === "openrouter" || p.protocol === "chat");
  const needsKey = $derived(!!initial?.has_key && !initial.env && initial.base_url !== p.base_url && !env && p.auth !== "none" && !clearKey && !secret);
  const canTest = $derived(p.id && !busy && !dirty);
  function change() { discovered = null; dirty = true; deleting = false; error = ""; preview = undefined; }
  function setup(name: string) {
    template = name;
    p = newProvider(name, providers);
    raw = "{}";
    omit = routing = secret = "";
    poll = p.poll ?? defaultPoll();
    polling = !!p.poll;
    env = clearKey = false;
    role = p.roles[0] ?? "edit";
    change();
  }
  function setProtocol(protocol: Protocol) {
    p.protocol = protocol;
    p.encoding = protocol === "images_edits" ? "multipart" : "json";
    if (protocol === "async") polling = true;
    p.roles = p.roles.filter(x => supports(p, x));
    if (!supports(p, role)) role = "edit";
    change();
  }
  const csv = (s: string) => [...new Set(s.split(/[,，]/).map(v => v.trim()).filter(Boolean))];
  async function perform(operation: () => Promise<void>) {
    if (busy) return;
    busy = true;
    error = "";
    try { await operation(); }
    catch (e) { error = errorMessage(e); }
    finally { busy = false; }
  }
  function draft() {
      const profile: Provider = {
        ...p, parameters: parseParameters(raw), unit_price: p.unit_price ?? null,
        omit: csv(omit), routing: hasRouting ? csv(routing) : [], poll: polling ? poll : undefined,
        header: p.auth === "header" ? p.header : undefined, env: env && p.auth !== "none" ? p.env?.trim() : undefined,
        tool_model: p.protocol === "responses" ? p.tool_model : undefined, capabilities: undefined,
      };
      return { profile, key: !env && p.auth !== "none" && !clearKey ? secret : undefined, clear_key: clearKey };
  }
  function save(event: SubmitEvent) {
    event.preventDefault();
    if (needsKey || deleting) return;
    void perform(async () => {
      const next = await data(api.client.POST("/api/v1/ai/providers", { body: draft() }));
      secret = "";
      await onupdate(next.id);
    });
  }
  function remove() {
    void perform(async () => {
      await data(api.client.DELETE("/api/v1/ai/providers/{provider_id}", { params: { path: { provider_id: p.id }, query: { revision: p.revision } } }));
      await onupdate("");
    });
  }
  function discover() {
    const saved = canTest;
    void perform(async () => {
      discovered = null;
      const result = saved
        ? await data(api.client.POST("/api/v1/ai/providers/{provider_id}/discover", { params: { path: { provider_id: p.id } } }))
        : await data(api.client.POST("/api/v1/ai/providers/discover", {body:draft()}));
      discovered = result.items;
    });
  }
  function inspect() {
    void perform(async () => {
      preview = undefined;
      preview = await data(api.client.POST("/api/v1/ai/providers/{provider_id}/preview", {
        params: { path: { provider_id: p.id } }, body: { role, count: role === "agent" ? 0 : count, masked: role === "edit" && masked },
      }));
    });
  }
</script>

<form class="ai-form flex min-h-0 flex-1 flex-col" onsubmit={save} data-testid="ai-profile">
  <div class="min-h-0 flex-1 overflow-y-auto">
    <fieldset disabled={busy} class="mx-auto grid max-w-[900px] min-w-0 gap-4 p-6" oninput={change}>
      {#if !initial}
        <label class="ai-field">{m.ai_protocol_template()}
          <select value={template} onchange={e => setup(e.currentTarget.value)} data-testid="ai-template">
            {#each Object.keys(templates) as name}
              <option value={name}>{name === "relay" ? m.ai_relay() : name === "async" ? m.ai_async() : name === "local" ? m.ai_local() : name}</option>
            {/each}
          </select>
        </label>
      {/if}
      <div class="grid grid-cols-2 gap-3">
        <label class="ai-field">{m.ai_name()}<input required maxlength="100" bind:value={p.name} data-testid="ai-name" /></label>
        <label class="ai-field">{m.ai_protocol()}
          <select value={p.protocol} onchange={e => setProtocol(e.currentTarget.value as Protocol)} data-testid="ai-protocol">
            {#each Object.entries(protocols) as [id, value]}<option value={id}>{id === "async" ? m.ai_async() : value[0]}</option>{/each}
          </select>
        </label>
      </div>
      <label class="ai-field">{m.ai_base_url()}
        <input type="url" required spellcheck="false" autocomplete="off" placeholder="https://…" bind:value={p.base_url} data-testid="ai-url" />
        <span class="text-2xs text-fg3">{m.ai_url_hint()}</span>
      </label>
      <div class="grid grid-cols-[minmax(120px,1fr)_2fr] gap-3">
        <label class="ai-field">{m.ai_auth()}
          <select bind:value={p.auth} data-testid="ai-auth">
            <option value="bearer">Bearer</option><option value="google">x-goog-api-key</option>
            <option value="header">{m.ai_header()}</option><option value="none">{m.ai_no_auth()}</option>
          </select>
        </label>
        {#if p.auth !== "none"}
          <div class="grid gap-2">
            {#if env}
              <label class="ai-field">{m.ai_env()}<input required pattern="LDOS_AI_[A-Z][A-Z0-9_]*" placeholder="LDOS_AI_KEY" bind:value={p.env} /></label>
            {:else}
              <label class="ai-field">{m.ai_secret()}
                <input type="password" autocomplete="new-password" spellcheck="false" disabled={clearKey} placeholder={p.has_key && !initial?.env ? m.ai_kept() : ""} bind:value={secret} data-testid="ai-key" />
              </label>
            {/if}
            <div class="flex flex-wrap gap-3 text-xs text-fg2">
              <label><input type="checkbox" bind:checked={env} onchange={() => { secret = ""; clearKey = false; }} />{m.ai_env()}</label>
              {#if !env && p.has_key && !initial?.env}<label><input type="checkbox" bind:checked={clearKey} onchange={() => secret = ""} />{m.ai_clear_secret()}</label>{/if}
            </div>
            {#if needsKey}<p class="text-xs text-warn">{m.ai_new_key()}</p>{/if}
          </div>
          {#if p.auth === "header"}<label class="ai-field col-span-2">{m.ai_header()}<input required placeholder="x-api-key" bind:value={p.header} /></label>{/if}
        {/if}
      </div>
      <div class="grid grid-cols-2 gap-3 border-t border-line pt-4">
        <label class="ai-field">{m.ai_model()}
          <input required list="ai-discovered" autocomplete="off" spellcheck="false" bind:value={p.model} data-testid="ai-model" placeholder="model-id" />
          <datalist id="ai-discovered">{#each discovered ?? [] as id}<option value={id}></option>{/each}</datalist>
        </label>
        <label class="ai-field">{m.ai_preset()}
          <select bind:value={p.preset} data-testid="ai-preset">
            <option value="">{m.ai_custom()}</option>
            {#each ["gpt", "gemini", "seedream"] as group}
              <optgroup label={group === "gemini" ? "Nano Banana" : group === "gpt" ? "GPT Image" : "Seedream"}>
                {#each catalog.items.filter(item => item.family === group) as item}<option value={item.id}>{item.id}</option>{/each}
              </optgroup>
            {/each}
          </select>
        </label>
        {#if p.protocol === "responses"}<label class="ai-field col-span-2">{m.ai_tool_model()}<input required={p.roles.includes("edit")} bind:value={p.tool_model} placeholder={p.preset || m.ai_optional()} /></label>{/if}
      </div>
      <p class="-mt-2 text-2xs text-fg3">{m.ai_choices_hint()}</p>
      {#if preset}
        <div class="grid gap-1 border-l-2 border-line2 pl-3 text-xs text-fg2">
          <p>{preset.sizes.join(" / ")} · {m.ai_max_inputs({count: preset.max_inputs})} · {maskNames[preset.mask]?.()}</p>
          {#if preset.family === "gemini"}<p>{m.ai_synthid()}</p>{/if}
          {#if preset.deprecated}<p class="text-warn">{m.ai_retire({date: preset.deprecated})}</p>{/if}
        </div>
      {/if}
      <fieldset class="flex flex-wrap gap-4 text-xs"><legend class="mb-2 text-fg2">{m.ai_default_roles()}</legend>
        {#each roles as item}
          {#if supports(p, item)}<label><input type="checkbox" value={item} bind:group={p.roles} data-testid={"ai-role-"+item} />{roleNames[item]()}</label>{/if}
        {/each}
        {#if supports(p,"agent")}<label><input type="checkbox" bind:checked={p.strict} />{m.ai_strict()}</label>{/if}
      </fieldset>
      <div class="grid grid-cols-4 gap-3 max-[1024px]:grid-cols-2">
        <label class="ai-field">{m.ai_concurrency()}<input type="number" min="1" max="8" required bind:value={p.concurrency} /></label>
        <label class="ai-field">{m.ai_timeout()}<input type="number" min="5" max="3600" required bind:value={p.timeout} /></label>
        <label class="ai-field">{m.ai_price()}<input type="number" min="0" max="100000" step="any" placeholder={m.ai_unknown()} bind:value={p.unit_price} /></label>
        <label class="ai-field">{m.ai_currency()}<select bind:value={p.currency}><option>USD</option><option>CNY</option><option>EUR</option></select></label>
      </div>
<details class="ai-disclosure border-t border-line pt-2" open={p.protocol === "async"}>
        <summary>{m.ai_advanced()} · {omit ? m.ai_omit() : m.ai_full()}</summary>
        <div class="mt-2 grid grid-cols-2 gap-3">
          <label class="ai-field">{m.ai_path()}<input required={p.protocol === "async"} bind:value={p.path} placeholder={protocols[p.protocol][1]} /></label>
          <label class="ai-field">{m.ai_list_path()}<input bind:value={p.list_path} placeholder={p.protocol.startsWith("gemini") ? "/v1beta/models" : "/v1/models"} /></label>
          <label class="ai-field">{m.ai_proxy()}<select bind:value={p.proxy}><option value="direct">{m.ai_direct()}</option><option value="system">{m.ai_system_proxy()}</option></select></label>
          <label class="ai-field">{m.ai_encoding()}<select disabled={p.protocol !== "images_edits" && p.protocol !== "async"} bind:value={p.encoding}><option value="json">JSON</option><option value="multipart">multipart/form-data</option></select></label>
          <label class="ai-field">{m.ai_result_path()}<input bind:value={p.result} placeholder="data.0.b64_json" /></label>
          {#if hasRouting}<label class="ai-field">{m.ai_routing()}<input bind:value={routing} placeholder="provider-a, provider-b" /></label>{/if}
          <label class="col-span-2 text-xs"><input type="checkbox" disabled={p.protocol === "async"} bind:checked={polling} />{m.ai_poll()}</label>
          {#if polling}
            <label class="ai-field">{m.ai_poll_path()}<input required bind:value={poll.path} /></label>
            <label class="ai-field">{m.ai_poll_interval()}<input required type="number" min="1" max="120" bind:value={poll.interval} /></label>
            <label class="ai-field">{m.ai_poll_id()}<input required bind:value={poll.id} /></label>
            <label class="ai-field">{m.ai_poll_status()}<input required bind:value={poll.status} /></label>
            <label class="ai-field">{m.ai_poll_success()}<input required bind:value={poll.success} /></label>
            <label class="ai-field">{m.ai_poll_failure()}<input required bind:value={poll.failed} /></label>
            <label class="ai-field col-span-2">{m.ai_poll_result()}<input required bind:value={poll.result} /></label>
          {/if}
          <label class="ai-field col-span-2">{m.ai_parameters()} · JSON
            <textarea class="font-mono" rows="5" spellcheck="false" bind:value={raw} data-testid="ai-parameters"></textarea>
            <span class="text-2xs text-fg3">{m.ai_full_hint()}</span>
          </label>
          <label class="ai-field col-span-2">{m.ai_omit()}<input bind:value={omit} /><span class="text-2xs text-fg3">{m.ai_omit_hint()}</span></label>
        </div>
      </details>
      {#if preset || p.capabilities}
        <details class="ai-disclosure border-t border-line pt-2">
          <summary>{m.ai_capabilities()} · {catalog.revision}</summary>
          <p class="my-1 text-2xs text-fg3">{m.ai_capability_hint()}</p>
          {#each [...new Set([...(preset?.parameters ?? []), ...Object.keys(p.capabilities ?? {})])] as name}
            {@const cap = dirty ? "unknown" : p.capabilities?.[name] ?? "unknown"}
            <div class="grid grid-cols-[1fr_auto_auto] items-center gap-4 border-b border-line py-1.5 text-xs text-fg2">
              <span class="min-w-0 font-mono break-all">{name} {name in (preset?.defaults ?? {}) ? " = " + JSON.stringify(preset?.defaults[name]) : ""}</span>
              <span>{preset?.parameters.includes(name) ? m.ai_cap_official() : ""}</span>
              <span class:text-warn={cap === "suspected_ignored" || cap === "rejected"}>{capabilities[cap]()}</span>
            </div>
          {/each}
        </details>
      {/if}
    </fieldset>
    <div class="mx-auto grid max-w-[900px] gap-3 px-6 pb-6">
        <div class="flex flex-wrap items-center gap-3 border-t border-line pt-4">
          <Button type="button" disabled={busy || needsKey || !p.base_url} onclick={discover} data-testid="ai-discover"><RadioTower />{m.ai_discover()}</Button>
          {#if initial && !dirty && p.auth !== "none"}<span class={p.has_key ? "text-xs text-fg3" : "text-xs text-warn"}>{p.has_key ? m.ai_secret_ready() : m.ai_secret_missing()}</span>{/if}
        </div>
        {#if discovered}
          <label class="ai-field">{m.ai_discovery({count: discovered.length})}
            <select value="" onchange={e => { p.model = e.currentTarget.value; change(); }}><option value="" disabled>{m.ai_models()}</option>{#each discovered as id}<option>{id}</option>{/each}</select>
          </label>
        {/if}
        {#if initial}
        <div class="flex flex-wrap items-center gap-3 text-xs">
          <select aria-label={m.ai_default_roles()} class="w-auto" bind:value={role} onchange={() => preview = undefined}>
            {#each roles.filter(r => supports(p, r)) as item}<option value={item}>{roleNames[item]()}</option>{/each}
          </select>
          {#if role !== "agent"}<input class="w-16" aria-label={m.ai_max_inputs({count: preset?.max_inputs ?? 16})} type="number" min="1" max="16" bind:value={count} oninput={() => preview = undefined} />{/if}
          {#if role === "edit"}<label><input type="checkbox" bind:checked={masked} onchange={() => preview = undefined} />{m.ai_mask()}</label>{/if}
          <Button disabled={!canTest} onclick={inspect} data-testid="ai-preview">{m.ai_preview()}</Button>
        </div>
        <p class="text-2xs text-fg3">{m.ai_local_preview()}</p>
        {#if preview}<pre class="ai-code" data-testid="ai-request-preview">{JSON.stringify(preview, null, 2)}</pre>{/if}
        {/if}
      </div>
  </div>
  <div class="flex flex-wrap items-center gap-3 border-t border-line bg-bg1 px-6 py-3">
    {#if initial && !deleting}<Button size="icon" variant="ghost" aria-label={m.ai_remove()} title={m.ai_remove()} disabled={busy} onclick={() => deleting = true}><Trash2 /></Button>{/if}
    <div class="min-w-28 flex-1 text-xs text-fg3" aria-live="polite">
      {#if error}<span class="text-danger" role="alert">{error}</span>
      {:else if deleting}<span class="text-warn">{m.ai_remove_hint()}</span>
      {:else if saved && !dirty}<span class="inline-flex items-center gap-1 text-ok"><Check class="size-3" />{m.ai_settings_saved()}</span>
      {:else}<span>{m.ai_settings_save_hint()}</span>{/if}
    </div>
    {#if deleting}
      <Button disabled={busy} onclick={() => deleting = false}>{m.common_cancel()}</Button>
      <Button disabled={busy} variant="destructive" onclick={remove}>{m.ai_remove()}</Button>
    {:else}
      <Button variant="primary" type="submit" disabled={busy || needsKey || (!!initial && !dirty)} data-testid="ai-save">{m.common_save()}</Button>
    {/if}
  </div>
</form>
