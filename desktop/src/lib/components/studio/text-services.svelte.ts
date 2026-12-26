import { onMount } from "svelte";
import { createRequestId } from "#lib/api/ids.ts";
import { useEvent } from "#lib/events/context.svelte.ts";
import { useApi } from "#lib/api/context.ts";
import { data } from "#lib/api/client.ts";
import { errorMessage } from "../ai/labels.ts";
import type { Provider } from "../ai/model.ts";
import { textProviders } from "./text-tools.ts";

export function useTextServices(options: { provider: string }, pinned: () => boolean = () => false) {
  const api = useApi();
  let id = "";
  let characters = $state(0);
  useEvent("text.progress", (event) => {
    if (event.request_id === id) characters = Math.max(characters, event.characters);
  });
  let items = $state.raw<Provider[]>([]),
    loading = $state(true),
    error = $state("");
  const controller = new AbortController();
  async function load() {
    loading = true;
    error = "";
    try {
      const response = await data(api.client.GET("/api/v1/ai/services", { signal: controller.signal }));
      items = textProviders(response.items);
      if (!pinned() && !items.some((p) => p.id === options.provider)) options.provider = items[0]?.id ?? "";
    } catch (e) {
      if (!controller.signal.aborted) error = errorMessage(e);
    } finally {
      loading = false;
    }
  }
  onMount(() => {
    void load();
    return () => controller.abort();
  });
  return {
    nextRequest() {
      id = createRequestId();
      characters = 0;
      return { "X-Request-ID": id };
    },
    get characters() {
      return characters;
    },
    get items() {
      return items;
    },
    get current() {
      return items.find((p) => p.id === options.provider);
    },
    get loading() {
      return loading;
    },
    get error() {
      return error;
    },
    load,
  };
}
