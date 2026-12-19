<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/triangle-alert";

  import type { SubscriptionPatchRequest, SubscriptionView } from "#lib/api/queries/subscriptions.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Label } from "#lib/components/ui/label/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  let {
    subscription = $bindable<SubscriptionView | null>(null),
    saving = false,
    onsave,
  }: {
    subscription: SubscriptionView | null;
    saving?: boolean;
    onsave: (sub: SubscriptionView, patch: SubscriptionPatchRequest) => Promise<void> | void;
  } = $props();

  const uid = $props.id();
  let label = $state("");
  let enabled = $state(true);
  let checkLimit = $state("200");
  let queryValue = $state("");
  let urlValue = $state("");

  const open = $derived(subscription !== null);

  const hasQueryField = $derived(
    subscription !== null &&
      (subscription.kind === "search" || subscription.kind === "eh_search"),
  );
  const hasUrlField = $derived(
    subscription !== null &&
      !hasQueryField &&
      Boolean(subscription.source.url),
  );

  $effect(() => {
    if (!subscription) return;
    label = subscription.label;
    enabled = subscription.enabled;
    checkLimit = String(subscription.check_limit || 200);
    queryValue = subscription.source.query ?? "";
    urlValue = subscription.source.url ?? "";
  });

  const sourceModified = $derived.by(() => {
    if (!subscription) return false;
    if (hasQueryField) return queryValue.trim() !== (subscription.source.query ?? "").trim();
    if (hasUrlField) return urlValue.trim() !== (subscription.source.url ?? "").trim();
    return false;
  });

  const validSource = $derived(hasQueryField ? Boolean(queryValue.trim()) : !hasUrlField || Boolean(urlValue.trim()));

  const parsedLimit = $derived.by(() => {
    const n = Number.parseInt(checkLimit, 10);
    return Number.isFinite(n) ? Math.max(1, Math.min(2000, n)) : 200;
  });

  useOverlay(() => open, { id: "subs-edit-dialog" });

  function ehOriginOf(rawUrl?: string | null): string {
    if (!rawUrl) return "https://exhentai.org";
    try {
      const parsed = new URL(rawUrl);
      const host = parsed.hostname.toLowerCase();
      if (host === "e-hentai.org" || host === "www.e-hentai.org") return "https://e-hentai.org";
      if (host === "exhentai.org" || host === "www.exhentai.org") return "https://exhentai.org";
    } catch {
      // ignore invalid URL
    }
    return "https://exhentai.org";
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!subscription || saving || !validSource) return;
    const trimmedLabel = label.trim() || subscription.label;
    const trimmedQuery = queryValue.trim();
    const trimmedUrl = urlValue.trim();
    const patch: SubscriptionPatchRequest = {
      label: trimmedLabel,
      enabled,
      check_limit: parsedLimit,
      ...(sourceModified
        ? {
            source: {
              // 不沿用旧来源的 ID、reference 或缓存字段，规范身份由后端从本次输入重建。
              id: "",
              site: subscription.site,
              kind: subscription.kind,
              label: trimmedLabel,
              unit_kind: subscription.source.unit_kind,
              default_mode: subscription.source.default_mode,
              ...(hasQueryField ? { query: trimmedQuery } : { url: trimmedUrl }),
              ...(subscription.kind === "eh_search"
                ? { url: `${ehOriginOf(subscription.source.url)}/?f_search=${encodeURIComponent(trimmedQuery)}` }
                : {}),
            },
          }
        : {}),
    };
    await onsave(subscription, patch);
  }
</script>

<Dialog.Root
  {open}
  onOpenChange={(next) => {
    if (!next) subscription = null;
  }}
>
  <Dialog.Content class="max-w-md" data-testid="subs-edit-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.subs_edit_title()}</Dialog.Title>
    </Dialog.Header>

    <form class="flex flex-col gap-3.5" onsubmit={submit}>
      <div class="flex flex-col gap-1.5">
        <Label for="{uid}-label">{m.subs_edit_label()}</Label>
        <Input
          id="{uid}-label"
          bind:value={label}
          required
          maxlength={120}
          data-testid="subs-edit-label-input"
        />
      </div>

      {#if hasQueryField}
        <div class="flex flex-col gap-1.5">
          <Label for="{uid}-query">{m.subs_edit_query()}</Label>
          <Input
            id="{uid}-query"
            bind:value={queryValue}
            required
            class="font-mono text-xs"
            data-testid="subs-edit-query-input"
          />
        </div>
      {:else if hasUrlField}
        <div class="flex flex-col gap-1.5">
          <Label for="{uid}-url">{m.subs_edit_url()}</Label>
          <Input
            id="{uid}-url"
            bind:value={urlValue}
            required
            class="font-mono text-xs"
            data-testid="subs-edit-url-input"
          />
        </div>
      {/if}

      {#if sourceModified}
        <div
          class="flex items-start gap-2 rounded-md border border-warn/35 bg-warn-12/50 px-2.5 py-2 text-2xs text-warn"
          role="status"
          data-testid="subs-edit-rebaseline-warn"
        >
          <AlertTriangleIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          <span>{m.subs_edit_query_warn()}</span>
        </div>
      {/if}

      <div class="flex flex-col gap-1.5">
        <Label for="{uid}-limit">{m.subs_edit_check_limit()}</Label>
        <Input
          id="{uid}-limit"
          type="number"
          min={1}
          max={2000}
          bind:value={checkLimit}
          class="w-32 tabular-nums"
          data-testid="subs-edit-limit-input"
        />
        <p class="text-2xs text-fg3">{m.subs_edit_check_limit_hint()}</p>
      </div>

      <label class="flex items-center gap-2 text-xs text-fg2">
        <Checkbox
          checked={enabled}
          onCheckedChange={(val) => {
            enabled = val === true;
          }}
          data-testid="subs-edit-enabled-checkbox"
        />
        <span>{m.subs_edit_enabled()}</span>
      </label>

      <Dialog.Footer>
        <Dialog.Close>
          {#snippet child({ props })}
            <Button type="button" variant="ghost" {...props}>{m.common_cancel()}</Button>
          {/snippet}
        </Dialog.Close>
        <Button type="submit" variant="primary" disabled={saving || !label.trim() || !validSource} data-testid="subs-edit-save">
          {m.subs_edit_save()}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>
