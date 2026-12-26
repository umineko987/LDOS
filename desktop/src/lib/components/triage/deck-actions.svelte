<script lang="ts">
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import Undo2Icon from "@lucide/svelte/icons/undo-2";

  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { currentGroup, groupStatus, keepOf } from "#lib/keys/triage.ts";
  import { m } from "#lib/paraglide/messages.js";

  import KeyHints from "./key-hints.svelte";
  import type { TriageSession } from "./triage-session.svelte.ts";

  let { stage, session, finished }: {
    stage: "clean" | "dedup";
    session: TriageSession;
    finished: boolean;
  } = $props();

  const state = $derived(session.state);
  const group = $derived(currentGroup(state));
  const count = $derived(group?.items.length ?? 0);
  const kept = $derived(group ? keepOf(state, group.id).size : 0);
  const status = $derived(group && groupStatus(state, group.id));
  // 与 adopt 一致：最后一组仍可能回到前面跳过的待定组；筛选后只考虑当前列表。
  const advances = $derived(state.group + 1 < state.groups.length ||
    state.groups.some((item, i) => i !== state.group && !state.decided.has(item.id)));
  const decided = $derived(status === "decided");
</script>

<div class="flex flex-none flex-wrap items-center justify-end gap-x-3 gap-y-1 border-t border-line bg-bg1 px-4 py-2" data-testid={`${stage}-deckbar`}>
  <div class="mr-auto min-w-0"><KeyHints {count} zoom={stage === "dedup"} /></div>
  <div class="flex flex-wrap items-center justify-end gap-1">
    {#if stage === "clean"}
      <Button variant="ghost" disabled={!group} onclick={() => group && session.dispatch({ type: "set", keep: group.items })}>
        {m.clean_keep_all()}
      </Button>
      <Button variant="ghost" disabled={!group} onclick={() => session.dispatch({ type: "set", keep: [] })}>
        {m.clean_drop_all()}
      </Button>
    {/if}
    <Button variant="ghost" onclick={() => session.undo()} disabled={session.undoing} data-testid={`${stage}-undo`}>
      <Undo2Icon />{m.triage_undo()} <Kbd>Z</Kbd>
    </Button>
    <Button
      variant={finished && decided ? "outline" : "primary"}
      class="ml-1 h-row tabular-nums"
      onclick={() => session.adopt()}
      disabled={!group || session.undoing || (decided && (finished || !advances))}
      data-testid={`${stage}-adopt`}
    >
      {#if decided}
        {finished || !advances ? m.triage_group_decided() : m.triage_next_group()}
      {:else}
        {m.triage_decision_counts({ kept, rejected: count - kept })}
        {#if advances}
          <ArrowRightIcon />{m.triage_next_group()}
        {:else}
          <span>· {status === "changed" ? m.triage_update() : m.triage_confirm_group()}</span>
        {/if}
      {/if}
      <Kbd class="border-current/25 bg-transparent text-current shadow-none">Enter</Kbd>
    </Button>
  </div>
</div>
