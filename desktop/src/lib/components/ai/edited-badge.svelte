<script lang="ts">
  import Layers from "@lucide/svelte/icons/layers";
  import { m } from "#lib/paraglide/messages.js";
</script>

<span
  data-testid="image-edited"
  class="inline-flex items-center gap-1 rounded-sm border border-white/15 bg-black/80 px-1.5 py-0.5 text-2xs font-medium leading-4 text-white shadow-sm"
  title={m.dark_version_hint()}
>
  <Layers class="size-3 text-gold" />{m.dark_edited()}
</span>
