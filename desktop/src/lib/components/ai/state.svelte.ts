import { createContext, untrack } from "svelte";
import { data, type Api } from "#lib/api/client.ts";
import { errorMessage } from "./labels.ts";
import { act, budget, live, type Action, type Run, type Scope, type Schema, type Provider } from "./model.ts";

export interface EditorContext {
  scope: Scope & { dataset_id: string };
  run?: Run;
  review?: boolean;
}
export type Context = Scope & { name?: string; filterLabel?: string; selectionLabel?: string; unavailable?: boolean };

/** Photo IDs and filenames stay local. Only the server can resolve a scope to inputs. */
export function localScope(ctx: Context): Scope {
  const { dataset_id, stage, asset_ids, filter, viewing_id } = ctx;
  return dataset_id ? { dataset_id, stage, asset_ids: asset_ids?.slice(), filter, viewing_id } : {};
}
export function mergeRuns(previous: Run[], next: Run[]) {
  const byId = new Map(previous.map(run => [run.id, run]));
  for (const run of next) {
    if (run.revision > (byId.get(run.id)?.revision ?? -1)) byId.set(run.id, run);
  }
  return [...byId.values()].sort((a,b) => a.created_at - b.created_at);
}

export class AssistantState {
  constructor(readonly api: Api) {}
  open = $state(false);
  pinned = $state(true);
  width = $state(420);
  editor = $state.raw<EditorContext | null>(null);
  route = $state.raw<Context>({});
  workspace = $state.raw<Context | null>(null);
  explicit = $state.raw<Context | null>(null);
  context = $derived<Context>(this.explicit ?? (this.workspace?.dataset_id && this.workspace.dataset_id === this.route.dataset_id ? { ...this.route, ...this.workspace } : this.route));
  blocked = $derived(!!this.context.unavailable || (this.context.asset_ids?.length ?? 0) > 5000);
  session = $state("");
  sessions = $state.raw<Schema["AISession"][]>([]);
  providers = $state.raw<Provider[]>([]);
  runs = $state.raw<Run[]>([]);
  planner = $state("");
  draft = $state("");
  limits = $state(budget());
  busy = $state(false);
  loading = $state(false);
  error = $state("");
  notify = $state(false);
  history = $state(false);
  focus = $state(0);
  #epoch = 0;
  #refresh = 0;
  #timer?: ReturnType<typeof setTimeout>;
  #selectedByUser = false;

  setContext(value: Context) {
    this.workspace = value;
    return () => { if (untrack(() => this.workspace) === value) this.workspace = null; };
  }
  toggle() {
    if (this.open) this.close(); else this.show();
  }
  close() {
    this.open = false;
    this.history = false;
    this.explicit = null;
  }
  show() {
    this.open = true;
    this.notify = false;
    this.focus++;
    void this.load();
  }
  handoff(context: Context, mode: "chat" | "edit" = "chat") {
    const ctx = { ...context, asset_ids: context.asset_ids?.slice() };
    if (mode === "edit" && ctx.dataset_id) {
      this.editor = { scope: { ...localScope(ctx), dataset_id: ctx.dataset_id } };
      return;
    }
    this.explicit = ctx;
    this.history = false;
    this.show();
  }
  editRun(run: Run, review = false) {
    if (!run.scope.dataset_id) return;
    this.editor = { scope: { ...run.scope, dataset_id: run.scope.dataset_id }, run, review };
  }
  present(run: Run) {
    this.editor = null;
    this.open = true;
    this.#selectedByUser = true;
    this.notify = false;
    this.history = false;
    this.runs = mergeRuns(this.session === run.session_id ? this.runs : [], [run]);
    this.session = run.session_id;
    void this.load();
  }
  async load() {
    const epoch = ++this.#epoch;
    this.error = "";
    this.loading = true;
    try {
      const [profiles, sessions] = await Promise.all([
        data(this.api.client.GET("/api/v1/ai/providers")), data(this.api.client.GET("/api/v1/agent/sessions")),
      ]);
      if (epoch !== this.#epoch) return;
      this.providers = profiles.items;
      this.sessions = sessions.items;
      if (!this.planner || !this.providers.some(p => p.id === this.planner)) {
        this.planner = profiles.items.find(p => p.roles.includes("agent"))?.id ?? "";
      }
      if (!this.session && !this.#selectedByUser && sessions.items.length) this.session = sessions.items[0].id;
      if (this.session) await this.sync();
    } catch (error) { if (epoch === this.#epoch) this.error = errorMessage(error); }
    finally { if (epoch === this.#epoch) this.loading = false; }
  }
  select(id: string) {
    if (this.busy) return;
    this.#selectedByUser = true;
    this.session = id;
    this.history = false;
    this.runs = [];
    this.error = "";
    this.focus++;
    if (id) void this.sync();
  }
  async sync() {
    const session = this.session;
    if (!session) return;
    const token = ++this.#refresh;
    try {
      const { items } = await data(this.api.client.GET("/api/v1/agent/sessions/{session_id}", { params: { path: { session_id: session } } }));
      if (session === this.session && token === this.#refresh) this.runs = mergeRuns(this.runs, items);
    } catch (error) { if (session === this.session && token === this.#refresh) this.error = errorMessage(error); }
  }
  event(id: string, status: string) {
    if (this.open && id === this.session) {
      if (this.#timer === undefined) this.#timer = setTimeout(() => {
        this.#timer = undefined;
        if (this.open) void this.sync();
      }, 150);
    } else if (["waiting_approval", "waiting_review", "failed", "partial", "result_unknown"].includes(status)) this.notify = true;
  }
  dispose() { clearTimeout(this.#timer); this.#epoch++; this.#refresh++; }
  async send() {
    const prompt = this.draft.trim();
    if (this.busy || this.loading || this.blocked || !this.planner || !prompt || this.runs.some(live)) return;
    const body = { prompt, provider_id: this.planner, budget: { ...this.limits }, scope: localScope(this.context) };
    this.busy = true;
    this.error = "";
    try {
      if (!this.session) {
        const session = await data(this.api.client.POST("/api/v1/agent/sessions", { body: {} }));
        this.session = session.id;
        this.#selectedByUser = true;
      }
      const result = await data(this.api.client.POST("/api/v1/agent/sessions/{session_id}/messages", { params: { path: { session_id: this.session } }, body }));
      if (this.draft.trim() === prompt) this.draft = "";
      this.runs = mergeRuns(this.runs, [result]);
      await this.sync();
    } catch (error) { this.error = errorMessage(error); }
    finally { this.busy = false; }
  }
  async action(run: Run, action: Action["action"], extra?: Pick<Action, "budget"|"edit"|"remember"|"only_one">) {
    if (this.busy) return;
    this.busy = true;
    this.error = "";
    try {
      const result = await act(this.api, run, action, extra);
      if (this.session === result.session_id) this.runs = mergeRuns(this.runs, [result]);
      if (extra?.remember) await this.load();
    } catch (error) { this.error = errorMessage(error); }
    finally { this.busy = false; await this.sync(); }
  }
}
export const [useAssistant, setAssistant] = createContext<AssistantState>();
