<script lang="ts">
  import ArrowLeftIcon from "@lucide/svelte/icons/arrow-left";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import BookOpenIcon from "@lucide/svelte/icons/book-open";
  import CheckIcon from "@lucide/svelte/icons/check";
  import FileTextIcon from "@lucide/svelte/icons/file-text";
  import ImageIcon from "@lucide/svelte/icons/image";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import { tick } from "svelte";

  import ThresholdSlider from "#lib/components/tag/threshold-slider.svelte";
  import DeckCard from "#lib/components/triage/deck-card.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { captionFromTags, groupScores, selectTags, type SelectionModel } from "#lib/domain/tagger-select.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { open = $bindable(false), oncreate }: { open: boolean; oncreate: () => void } = $props();

  // 只用随包样图和预置分数。复用工作台的保留卡、阈值滑块和标签筛选，不访问图库或启动推理。
  const samples = ["sunset", "moonrise"] as const;
  const initialThreshold = 0.35;
  const titles = [m.tutorial_pick, m.tutorial_tag, m.tutorial_export];
  const hints = [m.tutorial_pick_hint, m.tutorial_tag_hint, m.tutorial_export_hint];
  let step = $state(0);
  let excluded = $state<number | null>(null);
  let blocked = $state(false);
  let threshold = $state(initialThreshold);
  let content = $state<HTMLElement | null>(null);
  let creating = false;

  const sample = $derived(samples[excluded === 0 ? 1 : 0]);
  const model: SelectionModel = $derived({
    key: "sample",
    categories: ["general"],
    default_thresholds: { general: initialThreshold },
    tags: [["sailboat", "general"], [sample === "sunset" ? "sunset" : "moon", "general"], ["mountain", "general"], ["car", "general"]],
  });
  const scores = $derived(groupScores(model, [
    [0, 0.98], [1, 0.89], [2, 0.65], [3, 0.42],
  ]));
  const candidates = $derived(selectTags([{ model, scores }], {}));
  const selected = $derived(selectTags([{ model, scores }], { thresholds: { general: threshold } }));
  const hasCar = $derived(selected.some((tag) => tag.name === "car"));
  const caption = $derived(captionFromTags(selected));

  function toggle(index: number) {
    blocked = excluded !== null && excluded !== index;
    if (!blocked) excluded = excluded === index ? null : index;
  }

  useOverlay(() => open, {
    id: "dataset-tutorial",
    bindings: [{
      id: "tutorial.toggle",
      keys: ["1", "2"],
      group: m.tutorial_title,
      label: m.triage_key_toggle,
      when: () => step === 0,
      run: (event) => toggle(Number(event?.key) - 1),
    }],
  });

  async function show(next: number) {
    step = next;
    await tick();
    content?.querySelector<HTMLElement>('button[aria-pressed], [role="slider"], [data-finish]')?.focus();
  }

  function afterChange(visible: boolean) {
    if (visible) return;
    step = 0;
    excluded = null;
    blocked = false;
    threshold = initialThreshold;
    if (creating) {
      creating = false;
      oncreate();
    }
  }
</script>

<Dialog.Root bind:open onOpenChangeComplete={afterChange}>
  <Dialog.Trigger>
    {#snippet child({ props })}
      <Button {...props} variant="ghost" data-testid="tutorial-open"><BookOpenIcon />{m.tutorial_title()}</Button>
    {/snippet}
  </Dialog.Trigger>
  <Dialog.Content
    bind:ref={content}
    showCloseButton={false}
    data-testid="dataset-tutorial"
    class="top-1/2 max-h-[calc(100vh-32px)] w-[min(608px,94vw)] -translate-y-1/2 gap-4 overflow-y-auto p-6"
    onCloseAutoFocus={(event) => { if (creating) event.preventDefault(); }}
  >
    <div aria-live="polite" class="grid gap-2">
      <div class="flex items-center justify-between gap-3">
        <Dialog.Title class="text-lg">{titles[step]!()}</Dialog.Title>
        <span class="shrink-0 text-xs text-fg2 tabular-nums">{m.tutorial_title()} · {step + 1} / 3</span>
      </div>
      <Dialog.Description class="min-h-10 text-sm text-fg2">{hints[step]!()}</Dialog.Description>
    </div>

    {#if step === 0}
      <div class="grid grid-cols-2 gap-3">
        {#each samples as name, index (name)}
          <DeckCard {index} src={`/${name}.webp`} alt={`${name}.webp`} kept={excluded !== index}
            status="pending" focused={false} onclick={() => toggle(index)} />
        {/each}
      </div>
      <p role="status" class="text-sm text-fg2">
        {blocked ? m.triage_min_keep() : excluded === null ? m.tutorial_safe() : m.tutorial_excluded({ name: sample + ".webp" })}
      </p>
    {:else}
      <div class="grid grid-cols-[42%_1fr] items-center gap-5">
        <img crossorigin="anonymous" src={`/${sample}.webp`} alt={`${sample}.webp`} class="aspect-[5/4] w-full rounded-md" />
        {#if step === 1}
          <div class="grid gap-4">
            <ThresholdSlider label={m.tutorial_threshold()} tone="text-fg" value={threshold} defaultValue={initialThreshold}
              min={0.05} max={1} step={0.01} onchange={(value) => (threshold = value)} />
            <ul class="divide-y divide-line2">
              {#each candidates as tag (tag.name)}
                {@const keep = selected.some((chosen) => chosen.name === tag.name)}
                <li class="flex items-center gap-2 py-1.5 text-sm" class:text-fg3={!keep}>
                  <span class="size-4">{#if keep}<CheckIcon class="size-4 text-ok" />{/if}</span>
                  <span class:line-through={!keep}>{tag.text}</span>
                  <span class="ml-auto font-mono text-xs tabular-nums">{tag.score.toFixed(2)}</span>
                </li>
              {/each}
            </ul>
          </div>
        {:else}
          <div class="grid gap-3">
            <p class="flex items-center gap-2 font-medium text-ok"><CheckIcon class="size-4" />{m.tutorial_result()}</p>
            <div class="grid gap-2 border-t border-line2 pt-3 font-mono text-sm">
              <span class="flex items-center gap-2"><ImageIcon class="size-4 text-fg2" />{sample}.webp</span>
              <span class="flex items-center gap-2"><FileTextIcon class="size-4 text-fg2" />{sample}.txt</span>
              <p class="pl-6 text-fg2" data-testid="tutorial-caption">{caption}</p>
            </div>
          </div>
        {/if}
      </div>
      <p role="status" class="text-sm text-fg2">
        {#if step === 2}
          {m.tutorial_start()}
        {:else if !selected.length}
          {m.tutorial_empty()}
        {:else if hasCar}
          {m.tutorial_raise()}
        {:else}
          {m.tutorial_preview({ tags: caption })}
        {/if}
      </p>
    {/if}

    <div class="flex items-center gap-2 border-t border-line pt-4">
      <Button variant="ghost" class="mr-auto" data-finish onclick={() => (open = false)}>
        {step === 2 ? m.tutorial_finish() : m.tutorial_skip()}
      </Button>
      {#if step > 0}
        <Button variant="ghost" onclick={() => show(step - 1)}><ArrowLeftIcon />{m.tutorial_back()}</Button>
      {/if}
      {#if step === 0}
        <Button variant="primary" disabled={excluded === null} onclick={() => show(1)}>{m.tutorial_to_tag()}<ArrowRightIcon /></Button>
      {:else if step === 1}
        <Button variant="primary" disabled={hasCar || !selected.length} onclick={() => show(2)}>{m.tutorial_to_export()}<ArrowRightIcon /></Button>
      {:else}
        <Button variant="primary" onclick={() => { creating = true; open = false; }}><PlusIcon />{m.home_create()}</Button>
      {/if}
    </div>
  </Dialog.Content>
</Dialog.Root>
