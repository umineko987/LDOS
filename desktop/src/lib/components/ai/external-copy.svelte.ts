import { data, type Api } from "#lib/api/client.ts";
import { isApiError } from "#lib/api/errors.ts";
import { usePlatform } from "#lib/platform/context.ts";
import { m } from "#lib/paraglide/messages.js";
import { target, type Member } from "./darkroom.ts";
import { errorMessage } from "./labels.ts";
import type { Schema } from "./model.ts";

type Copy = Schema["ImageCopyStatus"];

/** Only an opaque ticket crosses the webview. The host and backend agree on the scratch directory. */
export class ExternalCopy {
  private platform = usePlatform();
  supported = this.platform.capabilities.imageEditor;
  editor = $state("");
  copy = $state.raw<Copy>();
  busy = $state(false);
  reading = $state(false);
  error = $state("");
  private timer?: ReturnType<typeof setTimeout>;
  private lastVersion = "";
  private disposed = false;
  constructor(
    private api: Api,
    private path: { dataset_id: string },
    private ready: (id: string) => void,
  ) {}
  async choose(action: "choose" | "default" | "current") {
    if (!this.supported || this.busy) return;
    this.error = "";
    this.busy = true;
    try {
      this.editor = await this.platform.imageEditor(action);
    } catch {
      this.error = m.dark_editor_error();
    } finally {
      this.busy = false;
    }
  }
  async open(member: Member) {
    if (!this.supported || this.busy || this.copy) return;
    this.busy = true;
    this.error = "";
    try {
      this.copy = await data(
        this.api.client.POST("/api/v1/datasets/{dataset_id}/external-edits", {
          params: { path: this.path },
          body: target(member),
        }),
      );
      if (this.disposed) {
        await this.close();
        return;
      }
      await this.platform.openImageCopy(this.copy.id);
      this.schedule();
    } catch (e) {
      this.error = isApiError(e) ? errorMessage(e) : m.dark_editor_error();
      await this.close();
    } finally {
      this.busy = false;
    }
  }
  private schedule() {
    clearTimeout(this.timer);
    if (this.copy && !this.disposed) this.timer = setTimeout(() => void this.read(), 950);
  }
  async read(force = false) {
    const id = this.copy?.id;
    if (!id || this.reading || this.busy || this.disposed) return;
    this.reading = true;
    clearTimeout(this.timer);
    try {
      const next = await data(
        this.api.client.POST("/api/v1/datasets/{dataset_id}/external-edits/{copy_id}/read", {
          params: { path: { ...this.path, copy_id: id } },
          body: { force },
        }),
      );
      if (this.copy?.id !== id || this.disposed) return;
      this.error = "";
      this.copy = next;
      if (next.state === "ready" && next.version_id && next.version_id !== this.lastVersion) {
        this.lastVersion = next.version_id;
        this.ready(next.version_id);
      }
      this.schedule();
      return next;
    } catch (e) {
      if (this.copy?.id === id) this.error = errorMessage(e);
    } finally {
      this.reading = false;
    }
  }
  async close() {
    clearTimeout(this.timer);
    const id = this.copy?.id;
    this.copy = undefined;
    this.lastVersion = "";
    if (!id) return;
    try {
      await data(
        this.api.client.DELETE("/api/v1/datasets/{dataset_id}/external-edits/{copy_id}", {
          params: { path: { ...this.path, copy_id: id } },
        }),
      );
    } catch (e) {
      this.error = errorMessage(e);
    }
  }
  dispose() {
    this.disposed = true;
    void this.close();
  }
}
