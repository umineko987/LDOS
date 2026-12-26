<script lang="ts">
  import { onDestroy, untrack } from "svelte";
  import { readTextPreferencesEnabled } from "#lib/prefs/prefs.ts";
  import ArrowLeft from "@lucide/svelte/icons/arrow-left";
  import ArrowUpRight from "@lucide/svelte/icons/arrow-up-right";
  import Bookmark from "@lucide/svelte/icons/bookmark";
  import Trash from "@lucide/svelte/icons/trash-2";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { errorMessage } from "../ai/labels.ts";
  import type { Schema } from "../ai/model.ts";
  import Preferences from "../ai/preferences.svelte";
  import { auditEvidence, describeGoal, estimate, type Suggestion } from "./text-tools.ts";
  import type { StudioSession } from "./text-session.svelte.ts";
  import TextService from "./text-service.svelte";
  import { useTextServices } from "./text-services.svelte.ts";

  let {
    session,
    idsByTag,
    targetEntityTag,
    rules,
    blacklist,
    saving,
    onclose,
    onfocus,
    onremove,
    onblacklist,
    onremember,
  }: {
    session: StudioSession;
    idsByTag: ReadonlyMap<string, string[]>;
    targetEntityTag: string | null;
    rules: ReadonlyMap<string, Suggestion["decision"]>;
    blacklist: readonly string[];
    saving: boolean;
    onclose: () => void;
    onfocus: (ids: string[]) => void;
    onremove: (tags: string[]) => void;
    onblacklist: (tags: string[]) => Promise<boolean>;
    onremember: (tags: string[], preference: "bind_to_trigger" | "keep_for_prompt") => Promise<void>;
  } = $props();
  const api = useApi();
  const form = untrack(() => session.audit);
  const params = untrack(() => ({ path: { dataset_id: session.dataset } }));
  form.preferences = readTextPreferencesEnabled();
  const services = useTextServices(form);
  const controller = new AbortController();
  let running = $state.raw<AbortController>();
  let preview = $state.raw<Schema["AITagAuditPreview"]>();
  let adjusting = $state(untrack(() => !session.suggestions));
  let editing = $state(false);
  let loading = $state(false),
    applying = $state(false),
    error = $state(""),
    notice = $state("");
  const locked = $derived(saving || applying || !!running);
  const evidence = $derived(auditEvidence(idsByTag, session.suggestions?.items ?? [], blacklist, rules));
  const preferenceScope = $derived(targetEntityTag
    ? m.studio_preference_scope_entity({ entity: targetEntityTag })
    : m.studio_override_scope_global());
  const groups = $derived([
    { key: "bind", title: m.audit_bind(), rows: evidence.filter((s) => s.decision === "bind") },
    { key: "keep", title: m.audit_keep(), rows: evidence.filter((s) => s.decision === "keep") },
    {
      key: "noise",
      title: m.audit_noise(),
      rows: evidence.filter((s) => s.decision === "inspect" || s.decision === "remove"),
    },
    { key: "check", title: m.audit_check(), rows: evidence.filter((s) => s.decision === "check") },
  ]);
  const selected = $derived(evidence.filter((s) => form.checked.includes(s.tag) && s.ids.length));
  const additions = $derived(selected.filter((s) => !s.blocked).map((s) => s.tag));
  const rememberable = $derived(selected.filter((s) => s.decision === "bind" || s.decision === "keep"));
  useOverlay(() => true, { id: "tag-audit" });
  onDestroy(() => {
    controller.abort();
    running?.abort();
  });
  async function load() {
    loading = true;
    preview = undefined;
    try {
      preview = await data(
        api.client.GET("/api/v1/datasets/{dataset_id}/ai/tag-audit", { params, signal: controller.signal }),
      );
    } catch (e) {
      if (!controller.signal.aborted) error = errorMessage(e);
    } finally {
      loading = false;
    }
  }
  $effect(() => {
    if (adjusting && services.items.length) untrack(() => void load());
  });
  async function analyze() {
    const provider = services.current;
    if (locked || !preview?.analyzed_tags || !provider) return;
    const run = new AbortController();
    running = run;
    error = notice = "";
    try {
      const result = await data(
        api.client.POST("/api/v1/datasets/{dataset_id}/ai/tag-audit", {
          params,
          signal: run.signal,
          headers: services.nextRequest(),
          body: {
            snapshot: preview.snapshot,
            language: i18n.current,
            instruction: form.instruction.trim(),
            provider_id: provider.id,
            provider_revision: provider.revision,
            include_preferences: form.preferences,
          },
        }),
      );
      if (run.signal.aborted) return;
      session.suggestions = result;
      form.model = provider.model;
      form.checked = [];
      adjusting = false;
    } catch (e) {
      if (!run.signal.aborted) {
        error = errorMessage(e);
        if (isApiError(e) && e.code === "audit_changed") await load();
      }
    } finally {
      running = undefined;
    }
  }
  function toggle(tags: string[], checked: boolean) {
    const next = new Set(form.checked);
    for (const t of tags) {
      if (checked) next.add(t);
      else next.delete(t);
    }
    form.checked = [...next];
    notice = "";
  }
  async function remember() {
    applying = true;
    try {
      for (const action of ["bind", "keep"] as const) {
        const tags = rememberable.filter((s) => s.decision === action).map((s) => s.tag);
        if (tags.length) await onremember(tags, action === "bind" ? "bind_to_trigger" : "keep_for_prompt");
      }
    } finally {
      applying = false;
    }
  }
  async function block() {
    applying = true;
    try {
      if (await onblacklist(additions)) {
        form.checked = [];
        notice = m.text_ai_saved();
      }
    } finally {
      applying = false;
    }
  }
</script>

<Dialog.Root
  open
  onOpenChange={(open) => {
    if (!open && !locked) onclose();
  }}
>
  <Dialog.Content
    class={[
      "ai-form top-[7vh] flex max-h-[86vh] w-[min(650px,94vw)] flex-col gap-0 overflow-hidden bg-bg1 p-0",
      !adjusting && "w-[min(950px,94vw)]",
    ]
      .filter(Boolean)
      .join(" ")}
    data-testid="tag-audit"
    showCloseButton={!locked}
    escapeKeydownBehavior={locked ? "ignore" : "close"}
    interactOutsideBehavior="ignore"
  >
    <header class="shrink-0 space-y-1.5 border-b border-line px-5 py-4 pr-12">
      <Dialog.Title class="text-base font-medium">{m.audit_title()}</Dialog.Title>
      <Dialog.Description class="text-xs leading-5 text-fg2">
        {adjusting ? m.audit_intro() : m.audit_no_changes()}
      </Dialog.Description>
    </header>
    {#if editing}
      <Preferences ondefault={(value) => (form.preferences = value)} />
      <div class="border-t border-line px-5 py-3">
        <Button variant="ghost" size="sm" onclick={() => (editing = false)}><ArrowLeft />{m.text_ai_return()}</Button>
      </div>
    {:else if adjusting}
      <div class="min-h-0 space-y-4 overflow-y-auto px-5 py-4 text-xs leading-5">
        {#if loading || services.loading}<p role="status" class="text-fg2">{m.text_ai_loading()}</p>{/if}
        {#if services.error}<p class="text-danger" role="alert">
            {services.error}
            <Button size="sm" onclick={services.load}>{m.common_retry()}</Button>
          </p>
        {:else if !services.loading}
          {#if preview}
            <div class="space-y-1.5">
              <p class="wrap-anywhere text-fg2">{m.audit_goal()} · {describeGoal(preview.goal)}</p>
              <p class="text-sm font-medium tabular-nums" data-testid="audit-count">
                {m.audit_count({ images: preview.images, count: preview.analyzed_tags, total: preview.total_tags })}
              </p>
              {#if preview.analyzed_tags < preview.total_tags}<p class="text-fg3">{m.audit_limit()}</p>{/if}
              {#if preview.unreadable}<p class="text-warn">{m.audit_unreadable({ count: preview.unreadable })}</p>{/if}
              {#if !preview.analyzed_tags}<p class="text-warn">{m.audit_empty()}</p>{/if}
            </div>
          {/if}
          {#if services.items.length}
            <label class="ai-field">
              {m.audit_hint()}<textarea
                rows="3"
                maxlength="2000"
                bind:value={form.instruction}
                disabled={locked}
                placeholder={m.audit_example()}
                data-testid="audit-instruction"></textarea>
            </label>
          {/if}
          <TextService
            providers={services.items}
            bind:chosen={form.provider}
            bind:preferences={form.preferences}
            {locked}
            onedit={() => (editing = true)}
          />
          {#if services.current}<div class="border-t border-line pt-3 text-fg2">
              <p>{m.audit_send()}</p>
              <p class="mt-1 font-medium wrap-anywhere text-fg">{estimate(services.current, 1)}</p>
            </div>{/if}
        {/if}
        {#if error}<p role="alert" class="text-danger">
            {error}
            {#if !preview}<Button
                size="sm"
                onclick={() => {
                  error = "";
                  void load();
                }}
              >
                {m.common_retry()}
              </Button>{/if}
          </p>{/if}
      </div>
      {#if services.current || session.suggestions}
        <div class="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-line bg-bg2 px-5 py-3">
          {#if session.suggestions}<Button
              variant="ghost"
              size="sm"
              disabled={locked}
              onclick={() => (adjusting = false)}
            >
              {m.audit_back()}
            </Button>{/if}
          {#if running}<span class="mr-auto text-xs text-info" role="status">
              {m.audit_busy()}
              {#if services.characters}{m.text_ai_receiving({ count: services.characters })}{/if}
            </span><Button data-testid="audit-stop" onclick={() => running?.abort()}>
              {m.ai_stop()}
            </Button>
          {:else}<Button
              variant="primary"
              disabled={locked || !preview?.analyzed_tags || !services.current}
              data-testid="audit-start"
              onclick={analyze}
            >
              {session.suggestions ? m.audit_again() : m.audit_start()}
            </Button>{/if}
        </div>
      {/if}
    {:else if session.suggestions}
      {@const p = session.suggestions.preview}
      <div class="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-5 py-2.5 text-xs">
        <span class="font-medium tabular-nums">
          {m.audit_count({ images: p.images, count: p.analyzed_tags, total: p.total_tags })}
        </span>
        <span class="min-w-0 flex-1 truncate text-fg3">{m.audit_previous({ model: form.model })}</span>
        <Button
          variant="outline"
          size="sm"
          disabled={locked}
          onclick={() => {
            adjusting = true;
            error = notice = "";
          }}
          data-testid="audit-adjust"
        >
          {m.audit_adjust()}
        </Button>
      </div>
      <div class="min-h-0 overflow-y-auto bg-bg0 px-5 pb-4" data-testid="audit-results">
        {#each groups as group (group.key)}
          {#if group.key !== "check" || group.rows.length}
            {@const active = group.rows.filter((r) => r.ids.length)}
            <section class="pt-4" data-group={group.key}>
              <h3 class="flex items-center gap-2 pb-2 text-[13px] font-medium">
                <input
                  type="checkbox"
                  aria-label={m.audit_select_group({ group: group.title })}
                  disabled={locked || !active.length}
                  checked={!!active.length && active.every((r) => form.checked.includes(r.tag))}
                  onchange={(e) =>
                    toggle(
                      active.map((r) => r.tag),
                      e.currentTarget.checked,
                    )}
                />
                {group.title}<span class="text-xs font-normal text-fg3 tabular-nums">{group.rows.length}</span>
              </h3>
              {#each group.rows as row (row.tag)}
                <div
                  data-tag={row.tag}
                  class="grid grid-cols-[minmax(0,1fr)_minmax(0,2.1fr)_8rem_7rem] items-center gap-3 border-t border-line py-2 text-xs hover:bg-bg1 has-checked:bg-gold-12 max-md:grid-cols-2"
                >
                  <label class="min-w-0 font-medium">
                    <input
                      type="checkbox"
                      aria-label={m.audit_select({ tag: row.tag })}
                      disabled={locked || !row.ids.length}
                      checked={form.checked.includes(row.tag)}
                      onchange={(e) => toggle([row.tag], e.currentTarget.checked)}
                    /><span class="wrap-anywhere">{row.tag}</span>
                  </label>
                  <p class="leading-5 wrap-anywhere text-fg2">
                    {#if row.decision === "inspect" || row.decision === "remove"}<span class="mr-2 text-fg">
                        {row.decision === "inspect" ? m.audit_inspect() : m.audit_remove()}
                      </span>{/if}{row.reason}
                  </p>
                  <div class="space-y-0.5 text-2xs leading-4">
                    <p class={row.diff ? "text-info" : "text-fg3"}>
                      {!row.local ? m.audit_new() : row.diff ? m.audit_diff() : m.audit_match()}
                    </p>
                    {#if row.blocked}<p class={row.conflict ? "text-warn" : "text-fg2"}>
                        {row.conflict ? m.audit_block_diff() : m.audit_blocked()}
                      </p>{/if}
                  </div>
                  {#if row.ids.length}<Button
                      variant="ghost"
                      class="justify-self-end tabular-nums"
                      size="sm"
                      disabled={locked}
                      data-action="focus"
                      onclick={() => onfocus(row.ids)}
                    >
                      {m.audit_focus({ count: row.ids.length })}<ArrowUpRight />
                    </Button>
                  {:else}<span class="text-2xs text-fg3">{m.audit_removed()}</span>{/if}
                </div>
              {:else}<p class="py-1 text-xs text-fg3">{m.audit_nogroup()}</p>{/each}
            </section>
          {/if}
        {/each}
      </div>
      <footer class="flex shrink-0 flex-wrap items-end gap-3 border-t border-line bg-bg1 px-5 py-3">
        <span class="mr-auto self-center text-xs text-fg2 tabular-nums" role="status">
          {notice || m.audit_selection({ count: selected.length })}
        </span>
        <div class="flex min-w-0 flex-col gap-1">
          <span class="max-w-56 truncate text-2xs text-fg2" title={preferenceScope}>
            {m.audit_prefs_hint({ scope: preferenceScope })}
          </span>
          <Button variant="ghost" size="sm" disabled={locked || !rememberable.length}
            data-testid="audit-remember" onclick={remember}>
            <Bookmark />{m.audit_prefs({ count: rememberable.length })}
          </Button>
        </div>
        <div class="flex flex-col gap-1">
          <span class="text-2xs text-fg2">{m.audit_delete_hint()}</span>
          <Button variant="outline" size="sm" disabled={locked || !selected.length}
            data-testid="audit-delete" onclick={() => onremove(selected.map((s) => s.tag))}>
            <Trash />{m.audit_delete({ count: selected.length })}
          </Button>
        </div>
        <div class="flex flex-col gap-1">
          <span class="text-2xs text-fg2">{m.audit_blacklist_hint()}</span>
          <Button variant="primary" size="sm" disabled={locked || !additions.length}
            data-testid="audit-blacklist" onclick={block}>
            {m.audit_blacklist({ count: additions.length })}
          </Button>
        </div>
      </footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>
