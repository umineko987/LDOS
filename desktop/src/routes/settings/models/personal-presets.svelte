<script lang="ts">
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    deleteKnowledgePersonalCard,
    invalidateKnowledge,
    knowledgePersonalCardsQuery,
    type KnowledgePersonalCard,
  } from "#lib/api/queries/knowledge.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { count }: { count: number } = $props();
  const api = useApi();
  const client = useQueryClient();
  let open = $state(false);
  let confirming = $state<string | null>(null);
  let deleting = $state(false);
  const cards = createQuery(() => ({ ...knowledgePersonalCardsQuery(api), enabled: open, retry: false }));
  const kinds = { character: m.dataset_kind_character, style: m.dataset_kind_style, concept: m.dataset_kind_concept };

  async function remove(card: KnowledgePersonalCard) {
    if (!card.id || deleting || confirming !== card.id) return;
    deleting = true;
    try {
      const result = await deleteKnowledgePersonalCard(api, card.id);
      confirming = null;
      await invalidateKnowledge(client);
      if (result.deleted) toast.success(m.knowledge_card_deleted({ name: card.name }));
    } catch (error) {
      toast.error(m.knowledge_card_delete_failed({ reason: apiErrorMessage(error) }));
    } finally {
      deleting = false;
    }
  }
</script>

<details bind:open class="border-t border-line pt-3 text-xs" data-testid="knowledge-presets">
  <summary class="cursor-pointer font-medium text-fg2 hover:text-fg">{m.knowledge_cards({ count })}</summary>
  {#if open}
    {#if cards.isPending}
      <p class="mt-2 text-fg3" role="status">{m.knowledge_cards_loading()}</p>
    {:else if cards.isError}
      <div class="mt-2 flex items-center gap-2">
        <p class="text-danger" role="alert">{m.knowledge_cards_error({ reason: apiErrorMessage(cards.error) })}</p>
        <Button variant="outline" size="xs" onclick={() => void cards.refetch()}>{m.common_retry()}</Button>
      </div>
    {:else}
      <ul class="mt-2 divide-y divide-line">
        {#each cards.data ?? [] as card (card.id)}
          <li class="flex flex-wrap items-start justify-between gap-2 py-2">
            <div class="min-w-0 flex-1 space-y-1 wrap-anywhere">
              <div class="flex flex-wrap items-baseline gap-x-2">
                <strong class="font-medium text-fg">{card.name}</strong>
                <span class="text-fg3">{kinds[card.kind]()} {card.is_oc ? "OC" : ""}</span>
                {#if card.canonical_tag}<span class="font-mono text-fg2">{card.canonical_tag}</span>{/if}
              </div>
              {#if card.looks?.length}<p class="text-fg2">{card.looks.join(", ")}</p>{/if}
              {#if card.style_medium_tags?.length}<p class="text-fg2">{card.style_medium_tags.join(", ")}</p>{/if}
              {#if card.notes}<p class="whitespace-pre-wrap text-fg3">{card.notes}</p>{/if}
            </div>
            {#if confirming === card.id}
              <div class="flex basis-full flex-wrap items-center gap-2">
                <span class="wrap-anywhere text-fg2" role="alert">{m.knowledge_card_confirm({ name: card.name })}</span>
                <Button size="xs" variant="outline" disabled={deleting} onclick={() => (confirming = null)}>{m.common_cancel()}</Button>
                <Button size="xs" variant="outline" class="text-danger" disabled={deleting} onclick={() => void remove(card)}>
                  {m.knowledge_card_delete()}
                </Button>
              </div>
            {:else}
              <Button size="xs" variant="outline" disabled={deleting || !card.id} onclick={() => (confirming = card.id ?? null)}>
                <Trash2Icon class="size-3" data-icon="inline-start" />
                {m.knowledge_card_delete()}
              </Button>
            {/if}
          </li>
        {:else}
          <li class="text-fg3">{m.knowledge_cards_empty()}</li>
        {/each}
      </ul>
    {/if}
  {/if}
</details>
