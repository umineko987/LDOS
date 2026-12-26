<script lang="ts">
  import { featureIndex, findFeatures } from "#lib/components/ai/guide.ts";
  import { openGuide } from "#lib/components/ai/open-guide.ts";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import * as Command from "#lib/components/ui/command/index.ts";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
  import { keymapView } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord, type KeyBinding } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { open = $bindable(false) }: { open?: boolean } = $props();

  const keymap = useKeymap();
  const view = keymapView();
  const workspace = useWorkspace();
  const dataset = $derived(workspace.route?.dataset_id);
  let search = $state("");
  let selected = $state("");
  const index = $derived(featureIndex(view.commands, !!dataset, (to) => void openGuide(workspace, to, dataset)));
  const results = $derived(findFeatures(index, search));

  function select(command: KeyBinding) {
    open = false;
    command.run();
  }
</script>

<Command.Dialog
  bind:open
  bind:value={selected}
  label={m.palette_title()}
  title={m.palette_title()}
  description={m.palette_placeholder()}
  data-testid="command-palette"
  vimBindings={false}
  shouldFilter={false}
  onOpenChangeComplete={(next) => {
    if (!next) {
      search = "";
      selected = "";
    }
  }}
>
  <Command.Input placeholder={m.palette_placeholder()} bind:value={search} />
  <Command.List aria-label={m.palette_title()} hidden={!results.length} class="max-h-[min(380px,calc(88vh-100px))]">
    {#each results as { command, label, location } (command.id)}
      {@const keys = typeof command.keys === "string" ? [command.keys] : command.keys ?? []}
      <Command.Item
        value={command.id}
        data-command-id={command.id}
        class="h-auto min-h-row gap-4 py-1"
        onSelect={() => select(command)}
      >
        <span class="truncate">{label}</span>
        <Command.Shortcut class="max-w-1/2 items-center gap-3">
          <span class="truncate text-xs">{location}</span>
          {#each keys as key}
            <KbdGroup>{#each formatChord(key, keymap.isMac) as part}<Kbd>{part}</Kbd>{/each}</KbdGroup>
          {/each}
        </Command.Shortcut>
      </Command.Item>
    {/each}
  </Command.List>
  <div class="flex items-center gap-3.5 px-3.5 py-2 text-2xs text-fg3" class:border-t={results.length > 0} class:border-line={results.length > 0}>
    {#if results.length}
      <span><Kbd>↑</Kbd> <Kbd>↓</Kbd> {m.palette_foot_move()}</span>
      <span><Kbd>Enter</Kbd> {m.palette_foot_open()}</span>
    {:else}
      <p role="status" class="mr-auto py-1 text-xs">
        {search.trim() ? m.palette_empty() : dataset ? m.palette_hint_dataset() : m.palette_hint()}
      </p>
    {/if}
    <span class="shrink-0"><Kbd>Esc</Kbd> {m.palette_foot_close()}</span>
  </div>
</Command.Dialog>
