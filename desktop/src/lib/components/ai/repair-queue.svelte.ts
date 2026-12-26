import { data, type Api } from "#lib/api/client.ts";
import { m } from "#lib/paraglide/messages.js";
import { errorMessage } from "./labels.ts";
import { usable, type Provider, type Schema } from "./model.ts";
import { canObserve, observerFor, type Status } from "./darkroom.ts";

/** A single submission starts the server-owned job. Refreshes only ever read status. */
export class RepairQueue {
  profiles = $state.raw<Provider[]>([]);
  editors = $derived(this.profiles.filter((p) => p.capabilities.includes("image_edit") && usable(p)));
  provider = $state("");
  editor = $derived(this.editors.find((p) => p.id === this.provider));
  private choice = $state.raw<Provider | null>();
  observers = $derived(this.profiles.filter((p) => canObserve(p, this.editor)));
  observer = $derived(observerFor(this.profiles, this.editor, this.choice));
  prompt = $state<string>(m.dark_goal());
  rounds = $state(2);
  loading = $state(true);
  stopping = $state(false);
  sending = $state("");
  error = $state("");
  status = $state.raw<Status>();
  running = $derived(
    !!this.sending || this.stopping || this.status?.state === "running" || this.status?.state === "stopping",
  );
  byAsset = $derived(new Map(this.status?.items.map((row) => [row.asset_id, row])));
  done = $derived(this.status?.items.filter((row) => ["ready", "risk", "failed"].includes(row.state)).length ?? 0);
  current = $derived(
    this.status?.items.find((row) => !["ready", "risk", "failed", "waiting", "stopped"].includes(row.state)),
  );
  private poll?: ReturnType<typeof setTimeout>;
  private readonly controller = new AbortController();
  private serial = 0;
  constructor(
    private api: Api,
    private path: { dataset_id: string },
    private onend: (s: Status) => void,
  ) {}

  chooseEditor(id: string) {
    this.provider = id;
    this.choice = undefined;
  }
  chooseObserver(id: string) {
    this.choice = this.observers.find((p) => p.id === id) ?? null;
  }
  async init() {
    try {
      await Promise.all([this.loadServices(), this.refresh(true)]);
    } finally {
      this.loading = false;
    }
  }
  async loadServices() {
    try {
      const { items } = await data(this.api.client.GET("/api/v1/ai/services", { signal: this.controller.signal }));
      const previous = this.editor;
      this.profiles = items;
      if (!this.editor) {
        const primary = this.editors.find((p) => p.defaults.includes("image_edit"));
        this.provider = primary?.id ?? (this.editors.length === 1 ? this.editors[0].id : "");
      }
      if (previous && (previous.id !== this.editor?.id || previous.revision !== this.editor?.revision))
        this.choice = null;
    } catch (e) {
      if (!this.controller.signal.aborted) this.error = errorMessage(e);
    }
  }
  private schedule(delay = 350) {
    clearTimeout(this.poll);
    if (!this.controller.signal.aborted) this.poll = setTimeout(() => void this.refresh(), delay);
  }
  private update(result: Status, initial = false) {
    this.status = result;
    if (result.state === "running" || result.state === "stopping") this.schedule();
    else if (!initial && (result.state === "complete" || result.state === "stopped")) this.onend(result);
  }
  private async refresh(initial = false) {
    const own = ++this.serial;
    try {
      const reply = await data(
        this.api.client.GET("/api/v1/datasets/{dataset_id}/image-edits", {
          params: { path: this.path },
          signal: this.controller.signal,
        }),
      );
      if (this.serial === own) this.update(reply, initial);
    } catch (e) {
      if (this.serial !== own || this.controller.signal.aborted) return;
      this.error = errorMessage(e);
      if (this.running) this.schedule(1100);
    }
  }
  async start(body: Schema["AIImageEdit"]) {
    if (this.running || this.loading) return;
    const own = ++this.serial;
    this.error = "";
    this.status = undefined;
    this.sending = body.request_id;
    try {
      const result = await data(
        this.api.client.POST("/api/v1/datasets/{dataset_id}/image-edits", {
          params: { path: this.path },
          body,
          signal: this.controller.signal,
        }),
      );
      if (own === this.serial) this.update(result);
    } catch (e) {
      if (own !== this.serial || this.controller.signal.aborted) return;
      this.error = errorMessage(e);
      await Promise.all([this.refresh(true), this.loadServices()]);
    } finally {
      if (this.sending === body.request_id) this.sending = "";
    }
  }
  async stop() {
    const request_id = this.sending || this.status?.request_id;
    if (!request_id || this.stopping || !this.running) return;
    this.stopping = true;
    clearTimeout(this.poll);
    ++this.serial;
    try {
      const reply = await data(
        this.api.client.DELETE("/api/v1/datasets/{dataset_id}/image-edits/{request_id}", {
          params: { path: { ...this.path, request_id } },
        }),
      );
      this.update(reply);
    } catch (e) {
      this.error = errorMessage(e);
      this.schedule();
    } finally {
      this.stopping = false;
      this.sending = "";
    }
  }
  dispose() {
    ++this.serial;
    this.controller.abort();
    clearTimeout(this.poll);
  }
}
