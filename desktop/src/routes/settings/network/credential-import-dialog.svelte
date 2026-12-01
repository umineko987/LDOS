<script lang="ts" module>
  export interface ImportTarget {
    readonly site: "twitter" | "exhentai" | "pixiv";
    readonly label: string;
    /** Pixiv 已有进行中的 OAuth 会话时直接进入粘贴回调态。 */
    readonly hasActiveSession?: boolean;
  }
</script>

<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { accounts, networkKeys } from "#lib/api/queries/network.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Label } from "#lib/components/ui/label/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { target = $bindable(null) }: { target: ImportTarget | null } = $props();

  const api = useApi();
  const queryClient = useQueryClient();

  type PixivMode = "pkce" | "token";

  let pixivMode = $state<PixivMode>("pkce");
  let cookieText = $state("");
  let pixivAuthUrl = $state("");
  let pixivCode = $state("");
  let pixivToken = $state("");
  let submitting = $state(false);
  let generatingUrl = $state(false);
  let errorMessage = $state<string | null>(null);
  let fileInput = $state<HTMLInputElement | null>(null);

  useOverlay(() => target !== null, { id: "network.import" });

  function resetDraft() {
    pixivMode = "pkce";
    cookieText = "";
    pixivAuthUrl = "";
    pixivCode = "";
    pixivToken = "";
    submitting = false;
    generatingUrl = false;
    errorMessage = null;
  }

  // 父级直接切换 target 时清空内存中的敏感输入草稿。
  $effect(() => {
    void target;
    resetDraft();
  });

  const pixivOptions = $derived<{ value: PixivMode; label: string }[]>([
    { value: "pkce", label: m.network_account_import_pixiv_mode_pkce() },
    { value: "token", label: m.network_account_import_pixiv_mode_token() },
  ]);

  const canSubmit = $derived.by(() => {
    if (!target || submitting || generatingUrl) return false;
    if (target.site === "pixiv") {
      return pixivMode === "pkce" ? pixivCode.trim().length > 0 : pixivToken.trim().length > 0;
    }
    return cookieText.trim().length > 0;
  });

  function close() {
    if (submitting) return;
    resetDraft();
    target = null;
  }

  async function refreshAccounts() {
    await queryClient.invalidateQueries({ queryKey: networkKeys.accounts() }).catch(() => undefined);
  }

  async function onFileChange(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    errorMessage = null;
    try {
      cookieText = await file.text();
    } catch (error) {
      errorMessage = apiErrorMessage(error);
    }
  }

  async function generatePixivLink() {
    generatingUrl = true;
    errorMessage = null;
    try {
      const started = await accounts.startPixivManual(api);
      pixivAuthUrl = started.authorization_url ?? "";
      await refreshAccounts();
    } catch (error) {
      errorMessage = apiErrorMessage(error);
    } finally {
      generatingUrl = false;
    }
  }

  async function copyPixivLink() {
    if (!pixivAuthUrl) return;
    try {
      await navigator.clipboard.writeText(pixivAuthUrl);
      toast.success(m.network_account_import_pixiv_copied());
    } catch {
      // Clipboard may be unavailable in restricted contexts; the read-only input remains selectable.
    }
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    const current = target;
    if (!current || !canSubmit) return;
    submitting = true;
    errorMessage = null;
    try {
      if (current.site === "pixiv") {
        if (pixivMode === "pkce") {
          await accounts.completePixivOAuth(api, pixivCode);
        } else {
          await accounts.importPixivToken(api, pixivToken);
        }
      } else {
        await accounts.importCookies(api, current.site, cookieText);
      }
      await refreshAccounts();
      toast.success(m.network_account_imported());
      resetDraft();
      target = null;
    } catch (error) {
      errorMessage = apiErrorMessage(error);
    } finally {
      submitting = false;
    }
  }
</script>

<Dialog.Root
  open={target !== null}
  onOpenChange={(open) => {
    if (!open) close();
  }}
>
  <Dialog.Content class="sm:max-w-[540px]" data-testid="network-credential-import">
    <Dialog.Header>
      <Dialog.Title>{target ? m.network_account_import_title({ site: target.label }) : ""}</Dialog.Title>
      {#if target && target.site !== "pixiv"}
        <Dialog.Description>
          {target.site === "twitter" ? m.network_account_import_cookie_hint_x() : m.network_account_import_cookie_hint_eh()}
        </Dialog.Description>
      {/if}
    </Dialog.Header>

    {#if target}
      <form class="flex flex-col gap-3.5" onsubmit={(event) => void submit(event)}>
        {#if target.site === "pixiv"}
          <div class="flex items-center justify-between gap-2">
            <Segmented
              options={pixivOptions}
              value={pixivMode}
              onchange={(next) => {
                pixivMode = next;
                errorMessage = null;
              }}
              label={target.label}
              size="sm"
            />
          </div>

          {#if pixivMode === "pkce"}
            <p class="text-xs leading-relaxed text-fg3">{m.network_account_import_pixiv_pkce_hint()}</p>
            <div class="flex flex-col gap-2 rounded-md border border-line bg-bg2/40 p-3">
              <div class="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={generatingUrl || submitting}
                  onclick={() => void generatePixivLink()}
                  data-testid="pixiv-manual-generate"
                >
                  {m.network_account_import_pixiv_generate()}
                </Button>
                {#if pixivAuthUrl}
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onclick={() => void copyPixivLink()}
                    data-testid="pixiv-manual-copy"
                  >
                    {m.network_account_import_pixiv_copy()}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    href={pixivAuthUrl}
                    target="_blank"
                    rel="noreferrer"
                    data-testid="pixiv-manual-open"
                  >
                    {m.network_account_import_pixiv_open()}
                  </Button>
                {/if}
              </div>
              {#if pixivAuthUrl}
                <Input
                  readonly
                  value={pixivAuthUrl}
                  class="font-mono text-xs"
                  data-testid="pixiv-manual-url"
                />
              {/if}
            </div>

            <div class="flex flex-col gap-1.5">
              <Label for="pixiv-callback-code">{m.network_account_import_pixiv_code_label()}</Label>
              <Input
                id="pixiv-callback-code"
                bind:value={pixivCode}
                placeholder={m.network_account_import_pixiv_code_placeholder()}
                autocomplete="off"
                spellcheck={false}
                class="font-mono text-xs"
                disabled={submitting}
                data-testid="pixiv-manual-code"
              />
            </div>
          {:else}
            <p class="text-xs leading-relaxed text-fg3">{m.network_account_import_pixiv_token_hint()}</p>
            <Input
              type="password"
              bind:value={pixivToken}
              placeholder={m.network_account_import_pixiv_token_placeholder()}
              autocomplete="off"
              spellcheck={false}
              class="font-mono text-xs"
              disabled={submitting}
              data-testid="pixiv-token-input"
            />
          {/if}
        {:else}
          <div class="flex items-center justify-between gap-2">
            <input
              bind:this={fileInput}
              type="file"
              accept=".txt,.json,text/plain,application/json"
              class="sr-only"
              onchange={(event) => void onFileChange(event)}
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={submitting}
              onclick={() => fileInput?.click()}
              data-testid="cookie-import-file"
            >
              {m.network_account_import_cookie_file()}
            </Button>
          </div>
          <Textarea
            bind:value={cookieText}
            rows={6}
            placeholder={m.network_account_import_cookie_placeholder()}
            spellcheck={false}
            class="max-h-56 font-mono text-xs"
            disabled={submitting}
            data-testid="cookie-import-textarea"
          />
        {/if}

        {#if errorMessage}
          <p class="text-xs text-danger" role="alert" data-testid="credential-import-error">{errorMessage}</p>
        {/if}

        <Dialog.Footer>
          <Button type="button" variant="outline" disabled={submitting} onclick={close}>
            {m.settings_cancel()}
          </Button>
          <Button type="submit" disabled={!canSubmit} data-testid="credential-import-submit">
            {m.network_account_import_save()}
          </Button>
        </Dialog.Footer>
      </form>
    {/if}
  </Dialog.Content>
</Dialog.Root>
