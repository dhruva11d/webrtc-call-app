import puppeteer from "puppeteer-core";
import fs from "node:fs";

const policy = process.argv[2] === "loss" ? "loss" : "bwe";
const base = process.env.SFU || "http://127.0.0.1:8090";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const outDir = process.env.OUT || ".";
const sleep = ms => new Promise(r => setTimeout(r, ms));

const phases = [
  { name: "clean", button: null, secs: 40 },
  { name: "cap 800", button: 'button.I[data-q="cap=800&loss=0"]', secs: 45 },
  { name: "cap 300", button: 'button.I[data-q="cap=300&loss=0"]', secs: 45 },
  { name: "clear", button: 'button.I[data-q="cap=0&loss=0"]', secs: 100 },
];

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
try {
  const pub = await browser.newPage();
  await pub.goto(`${base}/simulcast.html`);
  await pub.click("#start");
  await sleep(5000);

  const view = await browser.newPage();
  await view.setViewport({ width: 1000, height: 900 });
  await view.goto(`${base}/simulcast-view.html`);
  await view.click(`button.L[data-l="${policy === "bwe" ? "autobwe" : "auto"}"]`);
  await view.click("#sub");
  await sleep(2000);
  const subId = await view.evaluate(() => subId);
  if (!subId) throw new Error("viewer did not subscribe");

  const t0 = Date.now();
  const marks = [];
  for (const p of phases) {
    if (p.button) await view.click(p.button);
    marks.push({ ...p, start: (Date.now() - t0) / 1000 });
    console.log(`t=${((Date.now() - t0) / 1000).toFixed(0)}s phase "${p.name}"`);
    await sleep(p.secs * 1000);
  }
  await sleep(1500);

  const series = await view.evaluate(async id => (await fetch(`/simulcast-sub-series?id=${id}`)).json(), subId);
  const stats = await view.evaluate(() => document.getElementById("stats").textContent);
  fs.writeFileSync(`${outDir}/gate-${policy}.json`, JSON.stringify({ marks, series }, null, 1));
  await view.screenshot({ path: `${outDir}/gate-${policy}.png`, fullPage: true });

  const first = series[0]?.t ?? 0;
  const at = s => series.filter(p => p.t - first >= s - 2 && p.t - first <= s + 2);
  console.log(`\npolicy ${policy}, ${series.length} samples, viewer stats:\n${stats}\n`);
  console.log("phase      | cap kbps (seen) | layers seen (in order)      | end layer | est min..max | sending avg");
  marks.forEach((m, i) => {
    const end = i + 1 < marks.length ? marks[i + 1].start : m.start + m.secs;
    const pts = series.filter(p => p.t - first >= m.start && p.t - first < end);
    if (!pts.length) return;
    const seq = pts.map(p => p.layer).filter((l, j, a) => j === 0 || l !== a[j - 1]).join(">");
    const est = pts.map(p => p.est), snd = pts.reduce((a, p) => a + p.send, 0) / pts.length;
    console.log(`${m.name.padEnd(10)} | ${String(Math.max(...pts.map(p => p.cap))).padEnd(15)} | ${seq.padEnd(27)} | ${pts.at(-1).layer.padEnd(9)} | ${Math.min(...est).toFixed(0)}..${Math.max(...est).toFixed(0)} | ${snd.toFixed(0)}`);
  });
  const capSeen = Math.max(...series.map(p => p.cap));
  console.log(capSeen > 0 ? "\nimpairment applied: cap line present" : "\nFAIL: no cap was ever applied");
} finally {
  await browser.close();
}
