<script lang="ts">
  import { resolve } from "$app/paths";
  import { m } from "#lib/paraglide/messages.js";
  import { Button } from "#lib/components/ui/button/index.ts";
  import type { Provider } from "../ai/model.ts";
  let {
    providers,
    chosen = $bindable(),
    preferences = $bindable(),
    locked = false,
    onedit,
  }: {
    providers: Provider[];
    chosen: string;
    preferences: boolean;
    locked?: boolean;
    onedit: () => void;
  } = $props();
</script>

{#if providers.length}
  <div class="ai-form flex flex-wrap items-end gap-x-4 gap-y-2 text-xs text-fg2">
    <label class="ai-field min-w-0 grow">
      {m.text_ai_service()}
      <select data-testid="text-provider" disabled={locked} bind:value={chosen}>
        {#each providers as p (p.id)}<option value={p.id}>{p.name} · {p.model}</option>{/each}
      </select>
    </label>
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1 py-1">
      <label>
        <input
          data-testid="text-preferences"
          type="checkbox"
          bind:checked={preferences}
          disabled={locked}
        />{m.text_ai_prefs()}
      </label>
      <Button variant="link" size="sm" disabled={locked} onclick={onedit} data-testid="text-edit-preferences">
        {m.text_ai_edit_prefs()}
      </Button>
    </div>
  </div>
{:else}
  <div class="space-y-3 text-xs leading-5" data-testid="text-setup">
    <p class="text-fg2">{m.text_ai_unavailable()} {m.text_ai_no_image()}</p>
    <Button variant="primary" size="sm" href={resolve("/settings/ai")}>{m.text_ai_settings()}</Button>
  </div>
{/if}
