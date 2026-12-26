<script lang="ts">
  import Refresh from "@lucide/svelte/icons/refresh-cw";
  import ExternalLink from "@lucide/svelte/icons/arrow-up-right";
  import { onDestroy, untrack } from "svelte";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { getLocale } from "#lib/paraglide/runtime.js";
  import { errorMessage, note } from "./labels.ts";
  import type { Provider, Schema } from "./model.ts";

  let {
    account,
    disabled = false,
    allowLogin = true,
    busy = $bindable(false),
    onupdate,
  }: {
    account?: Provider;
    disabled?: boolean;
    allowLogin?: boolean;
    busy?: boolean;
    onupdate: (id: string, info?: { welcome?: boolean; notice?: string }) => Promise<void>;
  } = $props();
  const api = useApi();
  let model = $state(untrack(() => account?.model ?? ""));
  const enabled = $derived(!!account?.has_key && !!account.chatgpt?.enabled);
  const assigned = $derived(!!account?.defaults.includes("text"));
  let authorization = $state.raw<Schema["AIAuthorization"]>();
  let confirming = $state(false);
  let error = $state("");
  let disposed = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  async function perform(action: () => Promise<void>) {
    if (busy || disabled) return;
    error = "";
    busy = true;
    try {
      await action();
    } catch (e) {
      error = errorMessage(e);
    } finally {
      if (!authorization && !disposed) busy = false;
    }
  }
  async function end(id: string) {
    return data(
      api.client.DELETE("/api/v1/ai/chatgpt/authorizations/{authorization_id}", {
        params: { path: { authorization_id: id } },
      }),
    );
  }
  async function check(id: string, cancel = false) {
    clearTimeout(timer);
    if (cancel) authorization = undefined;
    try {
      const result = cancel
        ? await end(id)
        : await data(
            api.client.GET("/api/v1/ai/chatgpt/authorizations/{authorization_id}", {
              params: { path: { authorization_id: id } },
            }),
          );
      if (disposed || (!cancel && authorization?.id !== id)) return;
      if (result.status === "pending") {
        if (!result.url && authorization?.url) authorization = { ...authorization, url: undefined };
        timer = setTimeout(() => void check(id), 850);
        return;
      }
      authorization = undefined;
      if (result.status === "completed" && result.provider_id) {
        await onupdate(result.provider_id, { welcome: true });
      } else if (result.status !== "cancelled") error = note(result.error || "authorization_failed");
    } catch (e) {
      if (disposed || (!cancel && authorization?.id !== id)) return;
      authorization = undefined;
      if (!cancel) void end(id).catch(() => undefined);
      error = errorMessage(e);
    }
    if (!disposed) busy = false;
  }
  function signIn() {
    void perform(async () => {
      const result = await data(
        api.client.POST("/api/v1/ai/chatgpt/authorizations", {
          body: { provider_id: enabled ? undefined : account?.id, language: getLocale() },
        }),
      );
      if (disposed || !result.url || !/^http:\/\/127\.0\.0\.1:\d{1,5}\/open\/[A-Za-z0-9_-]+$/.test(result.url)) {
        await end(result.id);
        error = note("callback_unavailable");
        return;
      }
      authorization = result;
      timer = setTimeout(() => void check(result.id), 850);
      window.open(result.url, "_blank", "noopener,noreferrer");
    });
  }
  onDestroy(() => {
    disposed = true;
    clearTimeout(timer);
    if (authorization) void end(authorization.id).catch(() => undefined);
  });
  function disconnect(p: Provider) {
    if (!confirming) {
      confirming = true;
      return;
    }
    void perform(async () => {
      if (!p.has_key) {
        await data(
          api.client.DELETE("/api/v1/ai/services/{provider_id}", {
            params: { path: { provider_id: p.id }, query: { revision: p.revision } },
          }),
        );
        await onupdate("");
        return;
      }
      const result = await data(
        api.client.POST("/api/v1/ai/chatgpt/accounts/{provider_id}/sign-out", {
          params: { path: { provider_id: p.id } },
        }),
      );
      const issues = [
        !result.revoked && m.ai_remote_revoke_failed(),
        !result.cleared && m.ai_local_revoke_failed(),
      ].filter(Boolean);
      await onupdate(p.id, { notice: issues.join(" ") || m.ai_signout_done() });
    });
  }
  function discover(p: Provider) {
    void perform(async () => {
      await data(
        api.client.POST("/api/v1/ai/services/{provider_id}/discover", { params: { path: { provider_id: p.id } } }),
      );
      await onupdate(p.id);
    });
  }
  function save(p: Provider, assign: boolean) {
    void perform(async () => {
      const next = await data(
        api.client.POST("/api/v1/ai/services", {
          body: {
            id: p.id,
            revision: p.revision,
            template: "chatgpt",
            capability: "text",
            name: p.name,
            base_url: p.base_url,
            model,
            default: assign,
            unit_price: null,
            currency: p.currency,
            system_proxy: p.system_proxy,
          },
        }),
      );
      await onupdate(next.id);
    });
  }
</script>

<section
  class="ai-form w-full space-y-3 rounded-md border border-line bg-bg0/30 p-3.5"
  data-testid="ai-chatgpt"
  aria-busy={busy}
>
  <div class="flex flex-wrap items-center gap-x-5 gap-y-3">
    {#if allowLogin}<div class="min-w-[min(100%,16rem)] flex-1">
        <h3 class="flex flex-wrap items-center gap-x-2 text-sm font-semibold">
          {m.ai_plan_title()}
        </h3>
        <p class="mt-1 max-w-prose text-xs leading-relaxed text-fg2">{m.ai_plan_intro()}</p>
      </div>{/if}
    {#if !authorization && allowLogin}
      <button
        type="button"
        data-oai-siwc-button
        data-testid="ai-chatgpt-login"
        class="inline-flex h-10 shrink-0 items-center gap-2.5 rounded-full border border-white/20 bg-black px-4 text-sm font-medium text-white hover:bg-[#212121] disabled:opacity-50"
        disabled={busy || disabled}
        onclick={signIn}
      >
        <img crossorigin="anonymous" src="/chatgpt-logo-white.svg" alt="" width="20" height="20" />{enabled
          ? m.ai_add_account()
          : m.ai_sign_in()}
      </button>
    {/if}
  </div>
  {#if authorization}
    <div class="flex flex-wrap items-center gap-3 border-l-2 border-gold pl-3 text-xs" role="status">
      <span>{m.ai_browser_pending()}</span>
      {#if authorization.url}
        <a
          class="text-fg2 underline underline-offset-4"
          href={authorization.url}
          target="_blank"
          rel="noopener noreferrer"
        >
          {m.ai_browser_open()}
        </a>
      {/if}
      <Button size="sm" onclick={() => check(authorization!.id, true)}>{m.common_cancel()}</Button>
    </div>
  {:else if account}
    {@const p = account}
    <div class="space-y-2 border-t border-line pt-4 text-xs text-fg2">
      <p class="break-words">
        {p.has_key ? m.ai_logged_as() : m.ai_account_offline()} <strong class="text-fg">{p.name}</strong>
      </p>
      {#if enabled}
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
          <span>{m.ai_plan_usage()}</span>
          <a
            class="inline-flex items-center gap-0.5 underline underline-offset-4"
            href="https://chatgpt.com/settings/usage"
            rel="noopener noreferrer"
            target="_blank"
          >
            {m.ai_manage_usage()}<ExternalLink class="size-3.5" />
          </a>
        </div>
      {:else if p.has_key}<p class="text-warn">{m.ai_usage_disabled()}</p>{/if}
      {#if p.has_key}<p class={p.storage === "session" ? "text-warn" : "text-fg3"}>
          {p.storage === "session" ? m.ai_storage_session() : m.ai_storage_keyring()}
        </p>{/if}
    </div>
    {#if enabled && p.chatgpt}
      <div class="flex flex-wrap items-end gap-3 border-t border-line py-4">
        <label class="ai-field min-w-44 flex-1">
          {m.ai_models()}
          <select bind:value={model} disabled={busy || !p.chatgpt.models.length} data-testid="ai-chatgpt-model">
            {#each p.chatgpt.models as item (item.slug)}<option value={item.slug}>{item.display_name}</option>
            {:else}<option value="">{m.ai_note_model_unavailable()}</option>{/each}
          </select>
        </label>
        <Button disabled={busy} onclick={() => discover(p)}><Refresh />{m.ai_model_refresh()}</Button>
        {#if model !== p.model}<Button disabled={busy || !model} variant="primary" onclick={() => save(p, assigned)}>
            {m.ai_workbench_save_model()}
          </Button>{/if}
        {#if !assigned}<Button disabled={busy || !model} variant="primary" onclick={() => save(p, true)}>
            {m.ai_workbench_make_default()}
          </Button>
        {:else}<span class="py-1.5 text-xs text-fg2">{m.ai_account_active()}</span>{/if}
      </div>
    {/if}
    <div class="flex flex-wrap items-center gap-2 border-t border-line pt-4">
      {#if confirming}
        <span class="mr-auto text-xs text-warn">{p.has_key ? m.ai_signout_confirm() : m.ai_remove_hint()}</span>
        <Button disabled={busy} onclick={() => (confirming = false)}>{m.common_cancel()}</Button>
      {/if}
      <Button disabled={busy} variant={confirming ? "destructive" : "outline"} onclick={() => disconnect(p)}>
        {p.has_key ? m.ai_signout() : m.ai_remove()}
      </Button>
    </div>
  {/if}
  {#if error}<p role="alert" class="text-xs text-danger">{error}</p>{/if}
</section>
