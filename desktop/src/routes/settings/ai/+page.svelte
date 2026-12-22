<script lang="ts">
  import Plus from "@lucide/svelte/icons/plus";
  import Cable from "@lucide/svelte/icons/cable";
  import { onMount } from "svelte";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import ProfileEditor from "#lib/components/ai/settings-profile.svelte";
  import { roles, roleNames, type Provider, type Schema } from "#lib/components/ai/model.ts";
  import { errorMessage } from "#lib/components/ai/labels.ts";
  import "#lib/components/ai/controls.css";

  const api = useApi();
  let providers = $state.raw<Provider[]>([]);
  let catalog = $state.raw<Schema["AIModels"]>();
  let selected = $state<string | null>(null);
  let message = $state("");
  let saved = $state(false);
  let busy = $state(false);
  let dirty = $state(false);
  let pending = $state<string | null>(null);
  const current = $derived(providers.find(p => p.id === selected));
  async function load(id?: string) {
    busy = true;
    message = "";
    try {
      const [profiles, models] = await Promise.all([data(api.client.GET("/api/v1/ai/providers")), data(api.client.GET("/api/v1/ai/models"))]);
      providers = profiles.items;
      catalog = models;
      selected = id || providers[0]?.id || "";
      dirty = false;
    } catch (error) { message = errorMessage(error); }
    finally { busy = false; }
  }
  function select(id: string, discard = false) {
    if (busy || selected === id) return;
    if (dirty && !discard) { pending = id; return; }
    pending = null;
    dirty = false;
    saved = false;
    selected = id;
  }
  async function updated(id: string) {
    pending = null;
    saved = !!id;
    window.dispatchEvent(new Event("ldos-ai-providers"));
    await load(id);
  }
  onMount(() => { void load(); });
</script>

<PageHeader title={m.ai_services()}>
  {#snippet actions()}
    <Button onclick={() => select("")} disabled={busy || selected === ""} data-testid="ai-add"><Plus />{m.ai_add()}</Button>
  {/snippet}
  <p class="mt-1 text-xs text-fg3">{m.ai_settings_intro()}</p>
</PageHeader>
{#if message}
  <div role="alert" class="flex items-center gap-3 p-6 text-danger">{message}<Button onclick={() => load()}>{m.common_retry()}</Button></div>
{/if}
{#if catalog && selected !== null}
  <div class="grid min-h-0 flex-1 grid-cols-[minmax(178px,22%)_1fr] max-[860px]:flex max-[860px]:flex-col" aria-busy={busy}>
    <div class="overflow-y-auto border-r border-line bg-bg1/30 px-3 py-4 max-[860px]:max-h-40">
      <h2 class="px-2 pb-2 text-xs font-medium text-fg2">{m.ai_provider()} · {providers.length}</h2>
      {#each providers as p (p.id)}
        <button type="button" class="mb-1 flex w-full items-start gap-2 rounded-md px-2 py-2 text-left text-fg2 hover:bg-bg2 aria-pressed:bg-bg2 aria-pressed:text-fg" aria-pressed={selected === p.id} onclick={() => select(p.id)}>
          <span class="mt-1.5 size-1.5 shrink-0 rounded-full {p.auth !== 'none' && !p.has_key ? 'bg-warn' : 'bg-fg3'}"></span>
          <span class="grid min-w-0 gap-1"><span class="truncate font-medium">{p.name}</span><span class="truncate font-mono text-2xs text-fg3" title={p.model}>{p.model}</span></span>
        </button>
      {:else}
        <div class="p-2 text-xs leading-relaxed text-fg3"><Cable class="mb-3 size-5" />{m.ai_add_hint()}</div>
      {/each}
      <div class="mx-2 mt-4 grid gap-3 border-t border-line pt-4">
        {#each roles as role}
          {@const assigned = providers.find(p => p.roles.includes(role))}
          <div><div class="text-2xs text-fg3">{roleNames[role]()}</div>
            {#if assigned}<button class="block max-w-full truncate text-xs text-fg2 hover:underline" onclick={() => select(assigned.id)}>{assigned.name}</button>
            {:else}<span class="text-xs text-fg3">{m.ai_unset()}</span>{/if}
          </div>
        {/each}
      </div>
      {#if pending !== null}
        <div class="m-2 space-y-2 text-xs text-warn" role="alert">
          <p>{m.ai_settings_dirty()}</p>
          <Button size="sm" onclick={() => select(pending!, true)}>{m.ai_settings_discard()}</Button>
          <Button size="sm" variant="ghost" onclick={() => pending = null}>{m.common_cancel()}</Button>
        </div>
      {/if}
    </div>
    <div class="flex min-h-0 min-w-0 flex-1 flex-col">
      {#key [selected, current?.revision].join(":")}
        <ProfileEditor initial={current} {catalog} {providers} {saved} bind:dirty onupdate={updated} />
      {/key}
    </div>
  </div>
{/if}
