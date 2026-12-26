import { m } from "#lib/paraglide/messages.js";

export type FileTarget = { readonly kind: "source" | "copy"; readonly name: string; readonly path: string };
export type WriteTarget = { readonly kind: "dataset"; readonly name: string } | FileTarget;
export type Extension = ".txt" | ".caption";

export function writeAction(target: WriteTarget, count: number, extension: Extension) {
  switch (target.kind) {
    case "dataset": return extension === ".txt" ? m.studio_op_apply({ count }) : m.prose_apply({ count });
    case "source": return m.studio_target_source_apply({ count, extension });
    case "copy": return m.studio_target_copy_apply({ count, extension });
  }
}
