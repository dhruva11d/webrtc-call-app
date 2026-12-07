// Stand-in for the phone: a headless Chrome publishes 3 simulcast layers from its fake camera.
// Used to test run4k.mjs and the dashboard without a phone. Stops after FAKE_SECONDS.
import puppeteer from "puppeteer-core";
import { defaultTokenBin } from "./paths.mjs";
import { execFileSync } from "node:child_process";

const base = process.env.SFU || "http://127.0.0.1:8090";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const tokenBin = process.env.GATE_TOKEN_BIN || defaultTokenBin;
const room = process.env.RUN_ROOM || "demo";
const user = process.env.RUN_USER || "phone";
const seconds = Number(process.env.FAKE_SECONDS || 120);
const secret = process.env.SFU_ROOM_SECRET || "";
const tok = secret
  ? execFileSync(tokenBin, ["-role", "pub", "-room", room, "-user", user, "-ttl", "2h"], { env: process.env }).toString().trim()
  : "";

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
const page = await browser.newPage();
await page.goto(`${base}/simulcast.html?room=${room}&user=${user}${tok ? "&token=" + tok : ""}`);
await page.evaluate(() => document.getElementById("start").click());
console.log(`fake publisher ${room}/${user} running for ${seconds}s`);
await new Promise(r => setTimeout(r, seconds * 1000));
await browser.close();
