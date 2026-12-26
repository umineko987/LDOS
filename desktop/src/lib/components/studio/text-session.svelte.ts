import type { Provider, Schema } from "../ai/model.ts";
import { readTextPreferencesEnabled } from "#lib/prefs/prefs.ts";
import { m } from "#lib/paraglide/messages.js";
import type { RewritePreset, RewriteRow, RewriteScope } from "./text-tools.ts";

/** Window memory only. Keep review work when the studio, viewer or filters
 * change, without persisting any generated or inherited text to disk. */
export class StudioSession {
  constructor(readonly dataset: string) {}
  audit = $state({
    instruction: "",
    preferences: readTextPreferencesEnabled(),
    provider: "",
    checked: [] as string[],
    model: "",
  });
  suggestions = $state.raw<Schema["AITagAuditResult"]>();
  rewrite = $state({
    scope: "filtered" as RewriteScope,
    preset: "decouple" as RewritePreset,
    instruction: m.rewrite_decouple_prompt() as string,
    preferences: readTextPreferencesEnabled(),
    provider: "",
  });
  rows = $state<RewriteRow[]>([]);
  runProvider = $state.raw<Provider>();
  runPattern = $state.raw<RegExp | null>(null);
}
