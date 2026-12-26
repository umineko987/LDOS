import { join } from "node:path";
import { expect, type Page } from "@playwright/test";

// Keep the production layout assertions active on CI, even without a capture directory.
const controls: Record<string, string[]> = {
  "tag-audit": ["audit-blacklist", "audit-remember", "audit-delete"],
  "rewrite-diff": ["rewrite-apply"],
  crop: ["crop-size", "crop-save"],
  external: ["copy-read", "review-adopt"],
  "autonomous-plan": ["edit-prompt", "edit-disclosure", "edit-generate"],
  "autonomous-review": ["review-adopt", "review-verified"],
  "autonomous-marked": ["review-bulk", "review-adopt", "review-mark"],
};

export async function capture(page: Page, name: string) {
  const dir = process.env.LDOS_GOLDEN_SCREENSHOTS;
  const visible = controls[name];
  if (!visible && !dir) return;
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all(
      [...document.querySelectorAll<HTMLImageElement>('[data-testid="ai-editor"] img')]
        .filter((im) => im.loading !== "lazy" || im.complete)
        .map((im) => im.decode()),
    );
  });
  await page.locator('[data-sonner-toast][data-visible="true"]').first().waitFor({ state: "hidden" });
  await page.mouse.move(2, 2);
  const check = async (suffix: string) => {
    for (const id of visible ?? []) await expect(page.getByTestId(id)).toBeInViewport({ ratio: 0.99 });
    if (name === "autonomous-plan") await expect(page.getByTestId("edit-prompt")).toHaveCSS("border-top-width", "1px");
    if (dir) await page.screenshot({ path: join(dir, name + suffix + ".png") });
  };
  await check("");
  if (visible) {
    const original = page.viewportSize()!;
    try {
      await page.setViewportSize({ width: 880, height: 600 });
      await page.evaluate(
        () => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
      );
      await check("-compact");
    } finally {
      await page.setViewportSize(original);
    }
  }
}
