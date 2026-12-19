<script lang="ts">
  import { bootMessage, bootTitle } from "#lib/boot/messages.ts";
  import type { BootSnapshot } from "#lib/boot/gate.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { prefs } from "#lib/prefs/prefs.svelte.ts";

  let { snapshot, onretry }: { snapshot: BootSnapshot; onretry: () => void } = $props();

  const failed = $derived(snapshot.phase === "failed");
</script>

<main
  class="launch h-screen overflow-auto bg-bg0 text-center"
  data-testid="boot-screen"
  data-boot-phase={snapshot.phase}
  aria-labelledby="boot-title"
>
  <svg
    class="row-start-2 overflow-visible"
    width="232"
    height="64"
    viewBox="0 0 232 64"
    role="img"
    aria-label={m.app_name()}
  >
    {#if failed || prefs.reducedMotion}
      <use href="/ldos.svg#mark" />
    {:else}
      <use class="outer" href="/ldos.svg#outer" />
      <use class="inner" href="/ldos.svg#inner" />
      <use class="proof" href="/ldos.svg#proof" />
    {/if}
    <use href="/ldos.svg#wordmark" />
  </svg>
  <div class="row-start-3 flex max-w-md flex-col items-center gap-2 px-6 pt-8">
    <h1 id="boot-title" class={failed ? "text-lg font-semibold" : "sr-only"}>{bootTitle(snapshot)}</h1>
    <p class="text-sm wrap-anywhere text-fg2" role="status">{bootMessage(snapshot)}</p>
    {#if failed}
      <div class="mt-3 flex flex-wrap items-center justify-center gap-3">
        <Button variant="outline" size="sm" onclick={onretry}>{m.common_retry()}</Button>
        <span class="text-xs text-fg3">{m.boot_retrying()}</span>
      </div>
    {/if}
    {#if snapshot.backendVersion}
      <small class="text-2xs text-fg3">{m.boot_backend_version({ version: snapshot.backendVersion })}</small>
    {/if}
  </div>
</main>

<style>
  .launch {
    display: grid;
    grid-template-rows: minmax(24px, 1fr) auto minmax(max-content, 1fr);
    justify-items: center;
    padding-bottom: var(--launch-foot);
  }

  svg {
    width: var(--launch-width);
    height: auto;
  }

  /* Keep the lettering fixed. Register the paper edges once; only the active
     layer breathes during a long wait. No animation ever gates the shell. */
  .outer {
    --shift: 6px;
    animation: register 520ms ease-in-out;
  }

  .inner {
    --shift: 3px;
    animation: register 420ms ease-in-out;
  }

  [data-boot-phase="starting"] .inner {
    animation: register 420ms ease-in-out, exposure 2s 420ms ease-in-out infinite;
  }

  [data-boot-phase="connecting"] .proof {
    --shift: -4px;
    animation: register 380ms ease-in-out, exposure 1.8s 380ms ease-in-out infinite;
  }

  /* Start and finish at the static first-paint position. */
  @keyframes register {
    32% {
      transform: translate(calc(-1 * var(--shift)), var(--shift));
      animation-timing-function: var(--ease);
    }
  }

  @keyframes exposure {
    50% { opacity: 0.68; }
  }
</style>
