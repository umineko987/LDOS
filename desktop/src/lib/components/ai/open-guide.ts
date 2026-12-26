import { tick } from "svelte";
import { goto } from "$app/navigation";
import { controls, guideRoute, isDestination, type Destination } from "./guide.ts";
import type { WorkspaceState } from "./workspace.svelte.ts";

// Only these locally mapped controls receive focus. Never execute a generated
// selector, URL or DOM action. Wait for data-dependent controls to mount.
export type ExportFocus = "trigger" | "target";
function locate(to: Destination, field?: ExportFocus) {
  const key = to === "export" && field ? (field === "trigger" ? "export-trigger" : "export-pick") : controls[to];
  if (!key) return;
  const url = location.href;
  const focus = () => {
    if (location.href !== url) return true;
    const el = document.querySelector<HTMLElement>(`[data-testid="${key}"]`);
    if (!el || document.querySelector('[data-testid="inspection-drawer"]')) return false;
    // A collapsed section still owns its input. Reveal disclosure ancestors
    // without toggling checkboxes or changing the export form.
    for (let ancestor = el.parentElement; ancestor; ancestor = ancestor.parentElement) {
      if (ancestor instanceof HTMLDetailsElement && !ancestor.open) ancestor.open = true;
    }
    if (!el.getClientRects().length) return false;
    if (el.tabIndex < 0 && !el.hasAttribute("tabindex")) el.tabIndex = -1;
    el.scrollIntoView({ block: "center", behavior: "instant" });
    el.focus({ preventScroll: true });
    if (!matchMedia("(prefers-reduced-motion: reduce)").matches) {
      el.animate(
        [
          { outline: "2px solid var(--gold)", outlineOffset: "3px" },
          { outline: "2px solid transparent", outlineOffset: "3px" },
        ],
        { duration: 1600, easing: "ease-out" },
      );
    }
    return true;
  };
  if (focus()) return;
  const observer = new MutationObserver(() => {
    if (focus()) observer.disconnect();
  });
  observer.observe(document.body, { childList: true, subtree: true });
  setTimeout(() => observer.disconnect(), 5000);
}
export async function openGuide(
  a: WorkspaceState,
  to: Destination,
  dataset?: string,
  ids?: string[],
  field?: ExportFocus,
  automatic = false,
) {
  if (!isDestination(to)) return;
  const same = dataset && a.route?.dataset_id === dataset;
  const stays = same && (to === "brief" || to === "overview");
  a.close();
  a.request = null;
  if (
    dataset &&
    (["studio", "audit", "rewrite", "thresholds", "prose", "tag", "writeback"].includes(to) ||
      (ids?.length && (to === "clean" || to === "dedup")))
  ) {
    a.request = { dataset, to, ids: ids?.slice(), automatic };
  } else if (to === "jobs" && ids?.length) {
    a.request = { dataset: "", to, ids: [ids[0]!] };
  }
  const target = guideRoute(to, dataset);
  await tick();
  if (!stays && location.hash !== target) await goto(target);
  await tick();
  requestAnimationFrame(() => locate(to, field));
}
