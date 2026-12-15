// Opens the lab page in real Chrome (fake devices), waits for the page to finish and prints its result as JSON.
// Usage: node spikes/g0/cmd/downlinklab/drive.mjs "?p=6&sim=1" [screenshot.png]
// Needs playwright-core and Chrome; it is found in the web app folder (override with PLAYWRIGHT_FROM).
import { createRequire } from "node:module";
import { join } from "node:path";

const from = process.env.PLAYWRIGHT_FROM || "D:/web-application";
const { chromium } = createRequire(join(from, "package.json"))("playwright-core");
const base = process.env.LAB || "http://127.0.0.1:18090";
const query = process.argv[2] || "?p=6";
const shot = process.argv[3];
if (!/^http:\/\/(127\.0\.0\.1|localhost):/.test(base)) throw new Error("the lab runs against this PC only");

const browser = await chromium.launch({
  channel: process.env.BROWSER_CHANNEL || "chrome",
  args: [
    "--autoplay-policy=no-user-gesture-required",
    "--disable-features=WebRtcHideLocalIpsWithMdns",
    ...(process.env.CHROME_ARGS ? process.env.CHROME_ARGS.split(" ") : []),
  ],
});
try {
  const page = await browser.newPage({ viewport: { width: 1100, height: 520 } });
  page.on("pageerror", (e) => console.error("pageerror:", e.message));
  await page.goto(`${base}/${query}`);
  await page.waitForFunction(() => window.__done === true, null, { timeout: Number(process.env.LAB_TIMEOUT || 120000) });
  const result = await page.evaluate(() => window.__result);
  if (shot) await page.screenshot({ path: shot });
  console.log(JSON.stringify(result, null, 1));
} finally {
  await browser.close();
}
