<script lang="ts">
  import { readTextPreferencesEnabled, writeTextPreferencesEnabled } from "#lib/prefs/prefs.ts";
  import { onMount } from "svelte";
  import { m } from "#lib/paraglide/messages.js";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { errorMessage } from "./labels.ts";
  import type { Schema } from "./model.ts";
  let { ondefault }: { ondefault?: (enabled: boolean) => void } = $props();
  const api = useApi();
  let include = $state(readTextPreferencesEnabled());
  type Pref = Schema["AIPreference"];
  let items = $state.raw<Pref[]>([]);
  let editing = $state.raw<Pref>();
  let text = $state("");
  let deleting = $state("");
  let busy = $state(false);
  let error = $state("");
  let input = $state<HTMLTextAreaElement>();
  async function load() {
    items = (await data(api.client.GET("/api/v1/ai/preferences"))).items;
  }
  async function perform(fn: () => Promise<void>) {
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
  function edit(pref?: Pref) {
    editing = pref;
    text = pref?.instruction ?? "";
    deleting = "";
    input?.focus();
  }
  function save(e: SubmitEvent) {
    e.preventDefault();
    void perform(async () => {
      await data(api.client.POST("/api/v1/ai/preferences", { body: { ...editing, instruction: text.trim() } }));
      edit();
      await load();
    });
  }
  function remove(id: string) {
    if (deleting !== id) {
      deleting = id;
      return;
    }
    void perform(async () => {
      await data(
        api.client.DELETE("/api/v1/ai/preferences/{preference_id}", { params: { path: { preference_id: id } } }),
      );
      if (editing?.id === id) edit();
      deleting = "";
      await load();
    });
  }
  onMount(() => {
    void perform(load);
  });
</script>

<div class="min-h-0 flex-1 overflow-y-auto">
  <section class="mx-auto max-w-[740px] space-y-5 px-7 py-6" data-testid="ai-preferences">
    <div>
      <h2 class="text-base font-medium">{m.ai_prefs_title()}</h2>
      <p class="mt-2 max-w-prose text-[13px] leading-relaxed text-fg2">{m.ai_workbench_pref_intro()}</p>
    </div>
    <div class="space-y-1">
      <label class="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          class="accent-gold"
          checked={include}
          data-testid="ai-include-preferences"
          onchange={(e) => {
            include = e.currentTarget.checked;
            writeTextPreferencesEnabled(include);
            ondefault?.(include);
          }}
        />{m.ai_workbench_use_prefs()}
      </label>
      <p class="text-xs text-fg3">{m.ai_workbench_use_prefs_hint()}</p>
    </div>
    <form onsubmit={save} class="ai-form space-y-2 border-y border-line py-4">
      <label class="ai-field">
        {editing ? m.ai_pref_edit() : m.ai_pref_new()}
        <textarea
          bind:this={input}
          bind:value={text}
          disabled={busy}
          rows="3"
          required
          maxlength="320"
          placeholder={m.ai_pref_hint()}
          data-testid="ai-preference-input"></textarea>
      </label>
      <div class="flex flex-wrap items-center gap-2">
        <span class="mr-auto text-2xs text-fg3">{m.ai_pref_limit()}</span>
        {#if editing}<Button type="button" variant="ghost" size="sm" onclick={() => edit()}>
            {m.common_cancel()}
          </Button>{/if}
        <Button
          type="submit"
          variant="primary"
          size="sm"
          disabled={busy || !text.trim() || (!editing && items.length >= 16)}
        >
          {m.ai_pref_add()}
        </Button>
      </div>
    </form>
    {#if error}<p role="alert" class="text-xs text-danger">{error}</p>{/if}
    <ul class="divide-y divide-line">
      {#each items as item (item.id)}
        <li class="flex items-center gap-2 py-3 text-[13px]">
          <span class="min-w-0 flex-1 break-words whitespace-pre-wrap">{item.instruction}</span>
          {#if deleting === item.id}<span class="text-xs text-warn">{m.ai_pref_forget()}</span>
            <Button variant="ghost" size="sm" onclick={() => (deleting = "")}>{m.common_cancel()}</Button>
          {:else}<Button size="sm" variant="ghost" onclick={() => edit(item)}>{m.ai_pref_edit()}</Button>{/if}
          <Button size="sm" variant="ghost" disabled={busy} onclick={() => remove(item.id!)}>
            {deleting === item.id ? m.ai_delete_confirm() : m.ai_pref_delete()}
          </Button>
        </li>
      {:else}{#if !busy}<li class="text-xs text-fg3">{m.ai_pref_empty()}</li>{/if}{/each}
    </ul>
  </section>
</div>
