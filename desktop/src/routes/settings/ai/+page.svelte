<script lang="ts">
  import Plus from "@lucide/svelte/icons/plus";
  import Type from "@lucide/svelte/icons/type";
  import Image from "@lucide/svelte/icons/image";
  import Sliders from "@lucide/svelte/icons/sliders-horizontal";
  import Back from "@lucide/svelte/icons/chevron-left";
  import { onMount } from "svelte";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import ChatGPT from "#lib/components/ai/chatgpt.svelte";
  import Preferences from "#lib/components/ai/preferences.svelte";
  import ServiceEditor from "#lib/components/ai/service-editor.svelte";
  import { errorMessage } from "#lib/components/ai/labels.ts";
  import { usable, type Provider, type Capability } from "#lib/components/ai/model.ts";

  const api = useApi();
  const cards = [
    {
      capability: "text",
      title: m.ai_workbench_text_title,
      body: m.ai_workbench_text_body,
      add: m.ai_workbench_add_text,
      icon: Type,
    },
    {
      capability: "image_edit",
      title: m.ai_workbench_image_title,
      body: m.ai_workbench_image_body,
      add: m.ai_workbench_add_image,
      icon: Image,
    },
  ] as const;
  let services = $state.raw<Provider[]>([]);
  let editing = $state.raw<{ capability: Capability; provider?: Provider }>();
  let deleting = $state("");
  let preferences = $state(false);
  let busy = $state(false);
  let signing = $state(false);
  let message = $state("");
  let notice = $state("");
  const accounts = $derived(services.filter((p) => p.template === "chatgpt"));
  const locked = $derived(busy || signing);
  async function reload(change?: () => Promise<unknown>, feedback = "") {
    if (busy) return;
    busy = true;
    message = notice = "";
    try {
      await change?.();
      services = (await data(api.client.GET("/api/v1/ai/services"))).items;
      notice = feedback;
      deleting = "";
    } catch (e) {
      message = errorMessage(e);
    } finally {
      busy = false;
    }
  }
  function configure(capability: Capability, provider?: Provider) {
    deleting = notice = message = "";
    editing = { capability, provider };
  }
  function primary(provider: Provider, capability: Capability) {
    return reload(() =>
      data(
        api.client.POST("/api/v1/ai/services/{provider_id}/default", {
          params: { path: { provider_id: provider.id } },
          body: { capability, revision: provider.revision },
        }),
      ),
    );
  }
  function remove(p: Provider) {
    if (deleting !== p.id) {
      deleting = p.id;
      return;
    }
    void reload(() =>
      data(
        api.client.DELETE("/api/v1/ai/services/{provider_id}", {
          params: { path: { provider_id: p.id }, query: { revision: p.revision } },
        }),
      ),
    );
  }
  function accountChanged(_id: string, info?: { welcome?: boolean; notice?: string }) {
    signing = false;
    return reload(undefined, info?.welcome ? m.ai_workbench_account_notice() : info?.notice);
  }
  async function saved() {
    editing = undefined;
    await reload(undefined, m.ai_settings_saved());
  }
  onMount(() => {
    void reload();
  });
</script>

<PageHeader title={m.ai_services()}>
  {#snippet actions()}
    <Button
      variant="outline"
      size="sm"
      disabled={locked || !!editing}
      onclick={() => (preferences = !preferences)}
      data-testid="ai-preferences-toggle"
    >
      {#if preferences}<Back />{m.ai_services()}{:else}<Sliders />{m.ai_prefs_title()}{/if}
    </Button>
  {/snippet}
  {#if !preferences}<p class="mt-1 text-xs leading-relaxed text-fg2">{m.ai_workbench_settings_intro()}</p>{/if}
</PageHeader>
{#if preferences}
  <Preferences />
{:else}
  <div class="min-h-0 flex-1 overflow-y-auto px-5 py-5 lg:px-7">
    <div class="mx-auto max-w-[1080px]">
      {#if message}<div class="mb-3 flex items-center gap-3 text-xs text-danger" role="alert">
          {message}<Button size="sm" variant="outline" onclick={() => reload()}>{m.ai_refresh()}</Button>
        </div>{/if}
      {#if notice}<p role="status" class="mb-3 text-xs text-fg2">{notice}</p>{/if}
      <div class="grid items-start gap-4 min-[1080px]:grid-cols-2">
        {#each cards as card (card.capability)}
          {@const capability = card.capability}
          {@const text = capability === "text"}
          {@const rows = services.filter((p) => p.template !== "chatgpt" && p.capabilities.includes(capability))}
          <section
            class="min-w-0 space-y-4 rounded-lg border border-line2 bg-bg1 px-4 py-4 lg:px-5"
            data-testid={text ? "ai-text-card" : "ai-image-card"}
          >
            <header class="space-y-1.5">
              <h2 class="flex items-center gap-2 text-[15px] font-semibold">
                <card.icon class="size-4 text-gold" />{card.title()}{#if !text}<span
                    class="ml-auto text-xs font-normal text-fg3"
                  >
                    {m.ai_workbench_optional_badge()}
                  </span>{/if}
              </h2>
              <p class="text-xs leading-relaxed text-fg2">{card.body()}</p>
            </header>
            {#if text}
              {#each accounts as account, index (account.id + ":" + account.revision)}
                <ChatGPT
                  {account}
                  allowLogin={index === 0 || !usable(account)}
                  disabled={busy}
                  onupdate={accountChanged}
                />
              {:else}<ChatGPT disabled={busy} bind:busy={signing} onupdate={accountChanged} />{/each}
            {/if}
            {#if !rows.length && !editing && !busy}<p
                class="border-t border-line pt-3 text-xs leading-relaxed text-fg3"
              >
                {text ? m.ai_workbench_no_text_service() : m.ai_workbench_no_image_service()}
              </p>{/if}
            {#each rows as p (p.id)}
              <div class="space-y-2 border-t border-line pt-3 text-xs" data-testid="ai-service-row">
                <div class="flex items-baseline justify-between gap-2">
                  <strong class="min-w-0 truncate font-medium" title={p.name}>{p.name}</strong>
                  {#if !usable(p)}<span class="shrink-0 text-warn">{m.ai_workbench_needs_key()}</span>
                  {:else if p.defaults.includes(capability)}<span class="shrink-0 text-gold">
                      {m.ai_workbench_default()}
                    </span>{/if}
                </div>
                <p class="truncate text-fg2" title={p.model}>{p.model}</p>
                <div class="flex flex-wrap items-center gap-1">
                  {#if deleting === p.id}
                    <p class="w-full text-warn">{m.ai_remove_hint()}</p>
                    <Button size="xs" variant="ghost" disabled={locked} onclick={() => (deleting = "")}>
                      {m.common_cancel()}
                    </Button>
                    <Button size="xs" variant="destructive" disabled={locked} onclick={() => remove(p)}>
                      {m.ai_delete_confirm()}
                    </Button>
                  {:else}
                    <Button
                      size="xs"
                      variant="outline"
                      disabled={locked || !!editing}
                      onclick={() => configure(capability, p)}
                      data-testid="service-edit"
                    >
                      {m.ai_pref_edit()}
                    </Button>
                    {#if usable(p) && !p.defaults.includes(capability)}<Button
                        size="xs"
                        variant="ghost"
                        disabled={locked || !!editing}
                        onclick={() => primary(p, capability)}
                        data-testid="service-default"
                      >
                        {m.ai_workbench_set_default()}
                      </Button>{/if}
                    <Button
                      size="xs"
                      variant="ghost"
                      class="ml-auto text-fg3"
                      disabled={locked || !!editing}
                      onclick={() => remove(p)}
                      data-testid="service-delete"
                    >
                      {m.ai_remove()}
                    </Button>
                  {/if}
                </div>
              </div>
            {/each}
            {#if editing?.capability === capability}
              {#key editing}<ServiceEditor
                  {capability}
                  provider={editing.provider}
                  onclose={() => (editing = undefined)}
                  onupdate={saved}
                />{/key}
            {:else}
              <Button
                size="sm"
                variant="outline"
                disabled={locked || !!editing}
                onclick={() => configure(capability)}
                data-testid={text ? "add-text-service" : "add-image-service"}
              >
                <Plus />{card.add()}
              </Button>
            {/if}
          </section>
        {/each}
      </div>
    </div>
  </div>
{/if}
