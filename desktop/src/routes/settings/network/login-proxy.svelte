<script lang="ts">
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { downloadSettingsQuery, modelKeys, updateDownloadSettings, type DownloadSettings } from "#lib/api/queries/models.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import {
    proxySelectionChanges,
    validateProxySelection,
    type DownloadProxyMode,
    type ProxySelectionDraft,
    type ProxySelectionError,
  } from "#lib/domain/downloads.ts";
  import type { AuthorizationProxyView } from "#lib/domain/network.ts";
  import { m } from "#lib/paraglide/messages.js";

  import type { Writer } from "./writer.svelte.ts";

  // 站点登录代理：与「模型 → 下载」共用 /api/v1/settings/downloads，支持直连 / 代理池 / 自定义 HTTP(S) 代理。
  let { writer, authorizationProxy }: { writer: Writer; authorizationProxy: AuthorizationProxyView } = $props();

  const api = useApi();
  const queryClient = useQueryClient();
  const settings = createQuery(() => downloadSettingsQuery(api));

  let base = $state.raw<DownloadSettings | null>(null);
  let draft = $state<ProxySelectionDraft>({ proxyMode: "none", customProxy: "" });
  let touched = $state(false);

  $effect(() => {
    const view = settings.data;
    if (view && view !== base) {
      base = view;
      draft = { proxyMode: view.proxy_mode, customProxy: "" };
      touched = false;
    }
  });

  const ERRORS: Record<ProxySelectionError, () => string> = {
    proxy_required: m.downloads_error_proxy_required,
    proxy_invalid: m.downloads_error_proxy_invalid,
  };

  const options = $derived<{ value: DownloadProxyMode; label: string }[]>([
    { value: "none", label: m.downloads_proxy_none() },
    { value: "pool", label: m.downloads_proxy_pool() },
    { value: "custom", label: m.downloads_proxy_custom() },
  ]);

  const error = $derived(base ? validateProxySelection(draft, base.custom_proxy) : null);
  const changes = $derived(
    base
      ? proxySelectionChanges(base, draft) ?? (authorizationProxy.legacySelectionRequired ? { proxy_mode: draft.proxyMode } : null)
      : null,
  );

  function submit(event: SubmitEvent) {
    event.preventDefault();
    touched = true;
    if (error || !changes || writer.busy !== null) return;
    void writer.run(
      "login-proxy:save",
      async () => {
        const next = await updateDownloadSettings(api, changes);
        queryClient.setQueryData(modelKeys.downloads(), next);
      },
      m.network_login_proxy_saved,
    );
  }
</script>

<div class="rounded-md border border-line bg-bg0/55 px-3.5 py-2.5" data-testid="network-login-proxy">
  <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
    <span id="network-login-proxy-label" class="text-xs font-medium text-fg">{m.network_login_proxy_title()}</span>
    <span class="text-2xs text-fg3">{m.network_accounts_proxy_hint()}</span>
  </div>

  {#if authorizationProxy.legacySelectionRequired}
    <p class="mt-2 text-xs text-warn" role="status">{m.network_login_proxy_legacy_unselected()}</p>
  {/if}
  {#if settings.error}
    <p class="mt-2 text-xs text-danger" role="alert">{m.downloads_load_failed({ reason: apiErrorMessage(settings.error) })}</p>
  {:else if base}
    <form class="mt-2 flex flex-col gap-2" onsubmit={submit} novalidate>
      <div class="flex flex-wrap items-center gap-2">
        <Segmented
          size="sm"
          label={m.network_login_proxy_title()}
          data-testid="network-login-proxy-mode"
          value={draft.proxyMode}
          options={options}
          onchange={(proxyMode) => (draft = { ...draft, proxyMode })}
        />
        {#if draft.proxyMode === "custom"}
          <Input
            aria-labelledby="network-login-proxy-label"
            data-testid="network-login-proxy-url"
            class="h-7 min-w-[220px] max-w-[360px] flex-1 font-mono text-xs"
            placeholder={base.custom_proxy ? m.downloads_proxy_keep() : "http://127.0.0.1:7890"}
            autocomplete="off"
            spellcheck={false}
            disabled={writer.busy !== null}
            value={draft.customProxy}
            oninput={(event) => (draft = { ...draft, customProxy: event.currentTarget.value })}
            aria-invalid={touched && error !== null}
          />
        {/if}
        <Button
          type="submit"
          variant="outline"
          size="sm"
          disabled={!changes || writer.busy !== null}
          data-testid="network-login-proxy-save"
        >
          {m.network_login_proxy_save()}
        </Button>
      </div>

      {#if draft.proxyMode === "pool"}
        <p class="text-2xs text-fg3">{m.downloads_proxy_pool_hint()}</p>
      {:else if draft.proxyMode === "custom" && base.custom_proxy}
        <p class="text-2xs text-fg3" data-testid="network-login-proxy-current">
          {m.downloads_proxy_saved({ proxy: base.custom_proxy })}
        </p>
      {/if}

      {#if touched && error}
        <p class="text-xs text-danger" role="alert" data-testid="network-login-proxy-error">{ERRORS[error]()}</p>
      {/if}
      {#if authorizationProxy.restartPending}
        <p class="text-2xs text-warn" role="status" data-testid="network-login-proxy-restart">{m.network_login_proxy_restart()}</p>
      {/if}
    </form>
  {/if}
</div>
