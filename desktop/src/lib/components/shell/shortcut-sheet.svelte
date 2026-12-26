<script lang="ts">
  import XIcon from "@lucide/svelte/icons/x";

  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
  import { keymapView } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 注册表从外壳到内层页面生成分组；查键时先看当前工具，再看页面和全局。
  let { open = $bindable(false) }: { open?: boolean } = $props();

  const keymap = useKeymap();
  const view = keymapView();
  let list: HTMLDivElement;
</script>

<Dialog.Root bind:open>
  <Dialog.Content
    class="top-1/2 flex max-h-[calc(100vh-4rem)] w-[min(816px,92vw)] -translate-y-1/2 flex-col gap-0 rounded-lg p-0"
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
      class="min-h-0 space-y-5 overflow-y-auto overscroll-contain px-6 py-5 focus-visible:outline-offset-[-2px]"
    >
      {#each view.sections.reverse() as section (section.title)}
        <section>
          <h3 class="mb-1 flex items-center gap-3 text-xs font-medium text-fg2 after:h-px after:flex-1 after:bg-line2">
            {section.title}
          </h3>
          <div class="grid grid-cols-1 gap-x-10 md:grid-cols-2">
            {#each section.items as item (item.id)}
              <div class="flex min-h-row min-w-0 items-center justify-between gap-3 py-1" data-shortcut={item.id}>
                <span class="min-w-0 text-pretty wrap-anywhere">{item.label}</span>
                <span class="flex max-w-[52%] shrink-0 flex-wrap justify-end gap-1">
                  {#each item.keys as chord (chord)}
                    <KbdGroup class="shrink-0 gap-0.5">
                      {#each formatChord(chord, keymap.isMac) as part}<Kbd class="h-5 min-w-5">{part}</Kbd>{/each}
                    </KbdGroup>
                  {/each}
                </span>
              </div>
            {/each}
          </div>
        </section>
      {/each}
    </div>
  </Dialog.Content>
</Dialog.Root>
