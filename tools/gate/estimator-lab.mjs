// Estimator experiment on the PC: a stand-in publisher (headless Chrome, 3 simulcast layers), one viewer in
// auto(bwe) mode, and a link capped at RUN_CAP kbps. Prints what the SFU's estimator and layer selector do.
// Needs an SFU in open mode (no SFU_ROOM_SECRET), for example on 127.0.0.1:8091.
import puppeteer from "puppeteer-core";
import { labOutDir } from "./paths.mjs";
import { mkdirSync, writeFileSync } from "node:fs";

const base = process.env.SFU || "http://127.0.0.1:8091";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const cap = Number(process.env.RUN_CAP || 3000);
const seconds = Number(process.env.RUN_SECONDS || 120);
const label = process.env.RUN_LABEL || `cap${cap}`;
const outDir = process.env.OUT || labOutDir;
const sleep = ms => new Promise(r => setTimeout(r, ms));

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
const rows = [];
try {
  const pub = await browser.newPage();
  await pub.goto(`${base}/simulcast.html?room=lab&user=pub`);
  await pub.evaluate(() => document.getElementById("start").click());
  await sleep(5000);

  const view = await browser.newPage();
  await view.goto(`${base}/simulcast-view.html?room=lab&from=pub`);
  await view.evaluate(() => document.querySelector('button.L[data-l="autobwe"]').click());
  await view.evaluate(() => document.getElementById("sub").click());
  let id = "";
  for (let i = 0; i < 40 && !id; i++) { await sleep(250); id = await view.evaluate(() => (typeof subId === "string" ? subId : "")); }
  if (!id) throw new Error("the viewer did not subscribe");
  if (cap > 0) {
    const r = await fetch(`${base}/simulcast-impair?id=${id}&cap=${cap}&loss=0`, { method: "POST" });
    if (r.status !== 204) throw new Error(`impair answered ${r.status}`);
  }
  console.log(`link capped at ${cap || "no limit"} kbps; recording ${seconds} s\n  t    est  loss-b delay-b  send  layer`);
  await sleep(seconds * 1000);
  const series = await (await fetch(`${base}/simulcast-sub-series?id=${id}`)).json();
  for (const p of series) rows.push(p);
} finally {
  await browser.close();
}

let last = "", changes = 0;
const secondsAt = { q: 0, h: 0, f: 0 };
const transitions = [];
for (const p of rows) {
  if (p.layer && p.layer !== last) { if (last) { changes++; transitions.push(`${p.t.toFixed(0)}s ${last}->${p.layer}`); } last = p.layer; }
  if (p.layer in secondsAt) secondsAt[p.layer]++;
}
rows.forEach((p, i) => { if (i % 4 === 0) console.log(`${p.t.toFixed(0).padStart(4)} ${p.est.toFixed(0).padStart(6)} ${p.loss_based.toFixed(0).padStart(6)} ${p.delay_based.toFixed(0).padStart(7)} ${p.send.toFixed(0).padStart(5)}  ${p.layer}`); });
console.log(`\nlayer changes: ${changes}  (${transitions.join(", ") || "none"})`);
console.log(`seconds on q/h/f: ${secondsAt.q}/${secondsAt.h}/${secondsAt.f}`);
mkdirSync(outDir, { recursive: true });
const file = `${outDir}/${label}.csv`;
writeFileSync(file, "t,est,loss_kbps,delay_kbps,send,layer\n" + rows.map(p => [p.t, p.est, p.loss_based, p.delay_based, p.send, p.layer].join(",")).join("\n") + "\n");
console.log(`saved ${file}`);
