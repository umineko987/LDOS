<script lang="ts">
  import { onMount } from "svelte";

  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { SETTINGS_HOME } from "#lib/components/shell/nav.ts";

  // hash 路由不能在 load 里重定向；#/settings 直接换成第一个分区。
  onMount(() => {
    void goto(resolve(SETTINGS_HOME), { replace: true });
  });
</script>
