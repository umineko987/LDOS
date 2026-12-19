// Run only when the artwork changes. Normal builds use the checked-in exports.
import { readFile, writeFile } from "node:fs/promises";
import { chromium } from "@playwright/test";

const file = (path) => new URL(`../${path}`, import.meta.url);
const source = await readFile(file("static/ldos.svg"), "utf8");
const browser = await chromium.launch({ executablePath: process.env.LDOS_CHROMIUM_PATH });
try {
  const page = await browser.newPage();
  const mark = await page.evaluate((svg) => {
    const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
    return doc.getElementById("mark").innerHTML;
  }, source);

  // In a browser tab the mark needs more of the square to keep both gutters open.
  function icon(size, inset) {
    return `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 96 96">
  <title>LDOS</title>
  <rect x=".5" y=".5" width="95" height="95" rx="22" fill="#181b21" stroke="#383d46"/>
  <g id="mark" transform="translate(${inset} ${inset}) scale(${(96 - 2 * inset) / 64})">${mark}</g>
</svg>
`;
  }

  async function png(svg, path) {
    const base64 = await page.evaluate(async (source) => {
      const image = new Image();
      image.src = `data:image/svg+xml,${encodeURIComponent(source)}`;
      await image.decode();
      const canvas = document.createElement("canvas");
      canvas.width = image.naturalWidth;
      canvas.height = image.naturalHeight;
      canvas.getContext("2d").drawImage(image, 0, 0);
      return canvas.toDataURL().split(",")[1];
    }, svg);
    await writeFile(file(path), Buffer.from(base64, "base64"));
  }

  const app = icon(1024, 16);
  await writeFile(file("src-mygo/icon.svg"), app);
  await png(app, "src-mygo/icon.png");
  await png(icon(32, 12), "static/favicon.png");
} finally {
  await browser.close();
}
