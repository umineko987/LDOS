import { StudioSession } from "../studio/text-session.svelte.ts";
import { createContext } from "svelte";
import type { Destination } from "./guide.ts";
import type { Schema } from "./model.ts";

export type EditorContext = { dataset_id: string; asset_id?: string; asset_ids?: string[]; name?: string };
type DestinationRequest = { dataset: string; to: Destination; ids?: string[]; automatic?: boolean };

/** Only local navigation and the currently mounted dataset belong to the shell. */
export class WorkspaceState {
  open = $state(false);
  route = $state.raw<{ dataset_id: string; name: string }>();
  request = $state.raw<DestinationRequest | null>(null);
  editor = $state.raw<EditorContext | null>(null);
  lens = $state<"content" | "style">();
  blockers = $state.raw<Schema["DatasetExportPlanResponse"]["blockers"]>();

  private studio?: StudioSession;
  textTools(dataset: string) {
    if (this.studio?.dataset !== dataset) this.studio = new StudioSession(dataset);
    return this.studio;
  }
  toggle() {
    this.open = !this.open;
  }
  close() {
    this.open = false;
  }
  edit(context: EditorContext) {
    this.close();
    this.editor = context;
  }
}
export const [useWorkspace, setWorkspace] = createContext<WorkspaceState>();
