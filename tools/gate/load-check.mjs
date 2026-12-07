import puppeteer from "puppeteer-core";

const base = process.env.SFU || "http://127.0.0.1:8091";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const N = Number(process.env.LOAD_PUBLISHERS || 10);
const V = Number(process.env.LOAD_VIEWERS || 3);
const SECONDS = Number(process.env.LOAD_SECONDS || 60);
const room = "load";
const sleep = ms => new Promise(r => setTimeout(r, ms));
let failed = 0;
const check = (ok, msg) => { console.log(`${ok ? "PASS" : "FAIL"} ${msg}`); if (!ok) failed++; };
const metrics = async () => (await fetch(`${base}/metrics`)).text();
const one = (t, re) => { const m = t.match(re); return m ? Number(m[1]) : null; };
const sum = (t, name) => [...t.matchAll(new RegExp(String.raw`^${name}\{[^}]*\} (\S+)$`, "gm"))].reduce((a, m) => a + Number(m[1]), 0);

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
const rows = [];
try {
  const base0 = await metrics();
  const g0 = one(base0, /^sfu_goroutines (\S+)$/m);
  check(one(base0, /^sfu_publishers_live (\S+)$/m) === 0, `SFU is idle before the test (goroutines ${g0})`);

  const pubs = [];
  for (let i = 0; i < N; i++) {
    const p = await browser.newPage();
    await p.goto(`${base}/simulcast.html?room=${room}&user=u${i}`);
    await p.evaluate(() => document.getElementById("start").click());
    pubs.push(p);
    await sleep(500);
  }
  await sleep(8000);
  const up = await metrics();
  check(one(up, /^sfu_publishers_live (\S+)$/m) === N, `${N} publishers live`);

  const grids = [];
  for (let i = 0; i < V; i++) {
    const g = await browser.newPage();
    await g.goto(`${base}/simulcast-grid.html?room=${room}`);
    grids.push(g);
    await sleep(500);
  }
  await sleep(12000);

  const t0 = Date.now();
  while (Date.now() - t0 < SECONDS * 1000) {
    await sleep(5000);
    const m = await metrics();
    rows.push({
      t: Math.round((Date.now() - t0) / 1000),
      viewers: one(m, /^sfu_viewers_total (\S+)$/m),
      gor: one(m, /^sfu_goroutines (\S+)$/m),
      heapMB: Math.round(one(m, /^sfu_heap_bytes (\S+)$/m) / 1e6),
      inKbps: Math.round(sum(m, "sfu_publisher_layer_kbps")),
      outKbps: Math.round(sum(m, "sfu_viewer_send_kbps")),
      kf: sum(m, "sfu_keyframe_requests_total"),
    });
  }
  console.log("  t(s) viewers goroutines heapMB in_kbps out_kbps keyframes");
  for (const r of rows) console.log(`  ${String(r.t).padStart(4)} ${String(r.viewers).padStart(7)} ${String(r.gor).padStart(10)} ${String(r.heapMB).padStart(6)} ${String(r.inKbps).padStart(7)} ${String(r.outKbps).padStart(8)} ${String(r.kf).padStart(9)}`);

  const last = rows[rows.length - 1];
  check(last.viewers === N * V, `every grid subscribed to every publisher: ${last.viewers} of ${N * V}`);
  let playing = 0;
  for (const g of grids) playing += await g.evaluate(() => [...document.querySelectorAll(".tile video")].filter(v => v.videoWidth > 0).length);
  check(playing >= Math.ceil(N * V * 0.9), `at least 90% of tiles show video: ${playing} of ${N * V}`);
  check(last.outKbps > 0, `SFU sends media to viewers: ${last.outKbps} kbps total`);
  const mid = rows[Math.floor(rows.length / 2)];
  check(last.gor - mid.gor < 50, `goroutines do not keep climbing while running: ${mid.gor} -> ${last.gor}`);
  check(last.kf - rows[0].kf < 20 * N, `keyframe requests stay bounded: +${last.kf - rows[0].kf} in the run`);

  for (const g of grids) await g.close();
  for (const p of pubs) await p.evaluate(() => document.getElementById("stop").click());
  const tEnd = Date.now();
  let end = await metrics();
  while (Date.now() - tEnd < 90000 && one(end, /^sfu_viewers_total (\S+)$/m) !== 0) {
    await sleep(3000);
    end = await metrics();
  }
  console.log(`  viewers and publishers took ${Math.round((Date.now() - tEnd) / 1000)} s to disappear after the pages closed`);
  const g1 = one(end, /^sfu_goroutines (\S+)$/m);
  check(one(end, /^sfu_publishers_live (\S+)$/m) === 0, "all publishers gone after teardown");
  check(one(end, /^sfu_viewers_total (\S+)$/m) === 0, "all viewers gone after teardown");
  check(g1 <= g0 + 20, `goroutines return near baseline: ${g0} -> ${g1}`);
} finally {
  await browser.close();
}
console.log(failed ? `\n${failed} check(s) failed` : "\nall checks passed");
process.exit(failed ? 1 : 0);
