<script lang="ts">
  import XIcon from "@lucide/svelte/icons/x";

  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
  import { keymapView } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatShortcutKeys, type KeySection } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { open = $bindable(false) }: { open?: boolean } = $props();

  const keymap = useKeymap();
  const view = keymapView();
  const sections = $derived(view.sections);
  const hasPage = $derived(sections.some((section) => section.scope === "page"));
  const arrows = $derived(m.keys_arrows());
  let list: HTMLDivElement;
</script>

{#snippet shortcuts(section: KeySection)}
  <dl>
    {#each section.items as item (item.id)}
      <div class="flex min-h-row min-w-0 items-center justify-between gap-3 py-1" data-shortcut={item.id}>
        <dt class="flex min-w-0 flex-wrap items-baseline gap-x-2 text-pretty wrap-anywhere">
          <span>{item.label}</span>
          {#if item.blockedBy}<span class="text-xs text-fg3">{item.blockedBy}</span>{/if}
        </dt>
        <dd class="flex shrink-0 items-center gap-1.5 text-xs whitespace-nowrap text-fg3">
          {#each formatShortcutKeys(item.keys, keymap.isMac, arrows) as chord, i}
            {#if i > 0} / {/if}
            <KbdGroup class="gap-1">
              {#each chord as part, j}
                {#if j > 0} + {/if}
                <Kbd class="h-5 min-w-5">{part}</Kbd>
              {/each}
            </KbdGroup>
          {/each}
        </dd>
      </div>
    {/each}
  </dl>
{/snippet}

<Dialog.Root bind:open>
  <Dialog.Content
    class="top-1/2 flex max-h-[calc(100vh-4rem)] -translate-y-1/2 flex-col gap-0 rounded-lg p-0"
    data-testid="shortcut-sheet"
    showCloseButton={false}
    onOpenAutoFocus={(event) => {
      event.preventDefault();
      list.focus();
    }}
  >
    <Dialog.Header class="flex h-14 shrink-0 flex-row items-center justify-between border-b border-line px-6">
      <Dialog.Title class="text-base">{m.shell_shortcuts()}</Dialog.Title>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button variant="ghost" aria-label={m.common_close()} {...props}>
            <Kbd>Esc</Kbd><XIcon />
          </Button>
        {/snippet}
      </Dialog.Close>
    </Dialog.Header>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (键盘焦点落在滚动区，支持翻页和首尾跳转) -->
    <div
      bind:this={list}
      role="region"
      aria-label={m.shell_shortcuts()}
      tabindex="0"
      class="min-h-0 divide-y divide-line overflow-y-auto overscroll-contain px-6 focus-visible:outline-offset-[-2px]"
    >
      {#each sections as section (`${section.scope}:${section.title}`)}
        {#if section.scope === "global"}
          <details class="py-2" open={!hasPage}>
            <summary class="cursor-pointer rounded-sm py-2 font-medium text-fg2 hover:text-fg">{section.title}</summary>
            {@render shortcuts(section)}
          </details>
        {:else}
          <section class="py-3">
            <h3 class="mb-1 text-xs font-medium text-fg2">{section.title}</h3>
            {@render shortcuts(section)}
          </section>
        {/if}
      {/each}
    </div>
  </Dialog.Content>
</Dialog.Root>
