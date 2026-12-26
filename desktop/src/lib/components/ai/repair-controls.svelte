<script lang="ts">
  import { resolve } from "$app/paths";
  import { m } from "#lib/paraglide/messages.js";
  import { Button } from "#lib/components/ui/button/index.ts";
  import Play from "@lucide/svelte/icons/play";
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import { useWorkspace } from "./workspace.svelte.ts";
  import { note } from "./labels.ts";
  import type { Provider } from "./model.ts";
  import type { Darkroom } from "./darkroom.svelte.ts";
  let { room }: { room: Darkroom } = $props();
  const workspace = useWorkspace();
  const repair = $derived(room.repair);
  const editor = $derived(repair.editor);
  const observer = $derived(repair.observer);
  const plan = $derived(room.plan);
  const selected = $derived(room.checked.has(room.id));
  const issue = $derived(room.progress?.issue);
  function recipient(p: Provider) {
    const host = URL.canParse(p.base_url) ? new URL(p.base_url).host : "";
    return [p.local ? m.dark_loopback() : m.dark_cloud(), p.name, p.model, host].filter(Boolean).join(" · ");
  }
</script>

<div class="space-y-3.5 [@media(max-height:700px)]:space-y-2" data-testid="dark-ai">
  {#if (issue || room.progress?.uncertain) && !repair.running}
    <div class="space-y-1 text-warn" data-testid="edit-issue" role="alert">
      {#if issue}<p>{note(issue)}</p>{/if}
      {#if room.progress?.uncertain}<p>{m.ai_result_uncertain()}</p>{/if}
      <Button variant="outline" size="sm" onclick={() => room.edit("external")} data-testid="edit-switch-external">
        <ExternalLink />{m.dark_try_external()}
      </Button>
    </div>
  {/if}
  {#if repair.loading}
    <p class="text-fg3">{m.text_ai_loading()}</p>
  {:else if !repair.editors.length}
    <div class="space-y-3">
      <p class="text-fg2" data-testid="edit-no-service">{m.ai_direct_no_service()}</p>
      <Button href={resolve("/settings/ai")} onclick={() => (workspace.editor = null)}>{m.text_ai_settings()}</Button>
    </div>
  {:else}
    <fieldset class="min-w-0 space-y-3 [@media(max-height:700px)]:space-y-1.5" disabled={room.locked}>
      <label class="ai-field [@media(max-height:700px)]:flex-row [@media(max-height:700px)]:items-center">
        <span class="shrink-0">{m.ai_direct_model()}</span>
        <select
          value={repair.provider}
          onchange={(e) => repair.chooseEditor(e.currentTarget.value)}
          data-testid="edit-provider"
        >
          <option value="" disabled>{m.ai_direct_pick_service()}</option>
          {#each repair.editors as profile (profile.id)}
            <option value={profile.id}>{recipient(profile)}</option>
          {/each}
        </select>
      </label>
      {#if editor}
        <label class="ai-field [@media(max-height:700px)]:flex-row [@media(max-height:700px)]:items-center">
          <span class="shrink-0">{m.dark_observer()}</span>
          <select
            value={observer?.id ?? ""}
            onchange={(e) => repair.chooseObserver(e.currentTarget.value)}
            data-testid="edit-observer"
          >
            <option value="">{m.dark_pixel_only()}</option>
            {#each repair.observers as profile (profile.id)}
              <option value={profile.id}>{recipient(profile)}</option>
            {/each}
          </select>
        </label>
      {/if}
      <label class="ai-field">
        {m.ai_direct_instruction()}
        <textarea rows="2" class="[@media(max-height:700px)]:h-11" maxlength="2000" bind:value={repair.prompt} data-testid="edit-prompt"></textarea>
      </label>
      <div class="space-y-1.5">
        <div class="flex flex-wrap items-center justify-between gap-1">
          <label class="text-fg">
            <input
              type="checkbox"
              data-testid="edit-current"
              checked={selected}
              onchange={() => room.toggle(room.id)}
            />{m.dark_include()}
          </label>
          <label>
            <input
              type="checkbox"
              checked={room.whole}
              onchange={(e) => room.setWhole(e.currentTarget.checked)}
              data-testid="edit-whole"
            />{m.dark_redraw()}
          </label>
        </div>
        {#if !selected && room.selected.length}
          <p class="text-warn" data-testid="edit-current-excluded">{m.dark_excluded()}</p>
        {:else if room.whole}<p class="text-warn">{m.ai_note_whole_image()}</p>
        {:else if room.mask.strokes.length}<p class="text-fg3">{m.ai_selection_hint_manual()}</p>
        {:else if observer}<p class="text-fg3">{m.dark_auto()}</p>{/if}
      </div>
      {#if observer}
        <div class="flex flex-wrap items-center justify-between gap-1">
          <span>{m.dark_limit()}</span>
          <div class="flex gap-1">
            {#each [1, 2, 3] as n}
              <button
                class="size-7 rounded-md border border-line2 hover:bg-bg2 aria-pressed:border-gold aria-pressed:text-gold"
                aria-pressed={repair.rounds === n}
                data-testid={"edit-rounds-" + n}
                onclick={() => (repair.rounds = n)}
              >
                {n}
              </button>
            {/each}
          </div>
        </div>
      {:else if editor}<p data-testid="edit-no-vision" class="text-fg2">{m.dark_no_vision()}</p>{/if}
    </fieldset>
    {#if !repair.running && editor && plan}
      <div class="space-y-2.5 border-t border-line pt-3 [@media(max-height:700px)]:space-y-2 [@media(max-height:700px)]:pt-2">
        <div
          class="space-y-1 text-2xs leading-snug wrap-anywhere text-fg2 tabular-nums [@media(max-height:700px)]:space-y-0.5 [@media(max-height:700px)]:leading-tight"
          data-testid="edit-disclosure"
          aria-live="polite"
        >
          {#if room.hiddenSelected}
            <p class="text-warn" data-testid="edit-hidden">{m.dark_hidden({ n: room.hiddenSelected })}</p>
          {/if}
          {#if room.targets.length > 100}<p class="text-warn">{m.dark_too_many()}</p>
          {:else if !room.targets.length}<p>{m.dark_pick_hint()}</p>
          {:else if !observer && plan.automatic}
            <p class="text-warn" data-testid="edit-need-mask">{m.dark_draw_missing({ n: plan.automatic })}</p>
          {:else}
            <p class="text-xs font-medium text-fg">
              {m.dark_send({ n: room.targets.length, rounds: plan.maxRounds, count: plan.maxRequests })}
            </p>
            <p>{m.dark_edit_count({ n: plan.edits, name: recipient(editor) })}</p>
            {#if plan.whole < room.targets.length}<p>{m.dark_patch_scope()}</p>{/if}
            {#if plan.whole}<p class="text-warn">{m.dark_whole_count({ n: plan.whole })}</p>{/if}
            {#if observer}
              <p class:text-warn={!observer.local}>
                {m.dark_observe_count({ n: plan.checks, service: recipient(observer) })}
                {#if plan.automatic}{m.dark_observe_auto({ n: plan.automatic })}{/if}
              </p>
            {/if}
            <p class="font-medium text-fg">{m.dark_estimate({ price: plan.total })}</p>
          {/if}
        </div>
        <Button
          variant="primary"
          class="w-full"
          data-testid="edit-generate"
          disabled={!room.canSubmit}
          onclick={() => room.submit()}
        >
          <Play />{m.dark_start()}
        </Button>
      </div>
    {/if}
  {/if}
</div>
