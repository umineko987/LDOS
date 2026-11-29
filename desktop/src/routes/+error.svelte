<script lang="ts">
  import { resolve } from "$app/paths";
  import { page } from "$app/state";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";

  const notFound = $derived(page.status === 404);
</script>

<PageHeader title={notFound ? m.page_not_found() : m.page_load_failed()} subtitle={notFound ? undefined : String(page.status)} />
<div class="flex gap-2 px-7 py-5" data-testid={notFound ? "not-found" : "page-load-failed"}>
  {#if !notFound}
    <Button variant="outline" size="sm" onclick={() => window.location.reload()}>{m.common_retry()}</Button>
  {/if}
  <Button href={resolve("/")} variant="outline" size="sm">{m.page_not_found_back()}</Button>
</div>
