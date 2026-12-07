import puppeteer from "puppeteer-core";

const base = process.env.SFU || "http://127.0.0.1:8091";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const sleep = ms => new Promise(r => setTimeout(r, ms));
let failed = 0;
const check = (ok, msg) => { console.log(`${ok ? "PASS" : "FAIL"} ${msg}`); if (!ok) failed++; };
const metrics = async () => (await fetch(`${base}/metrics`)).text();
const value = (text, re) => { const m = text.match(re); return m ? Number(m[1]) : null; };

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
try {
  const before = await metrics();
  check(value(before, /^sfu_publishers_live (\S+)$/m) === 0, "no publishers before the test");

  const pub = await browser.newPage();
  await pub.goto(`${base}/simulcast.html?room=dash&user=alice`);
  await pub.evaluate(() => document.getElementById("start").click());
  await sleep(6000);
  const view = await browser.newPage();
  await view.goto(`${base}/simulcast-view.html?room=dash&from=alice`);
  await view.evaluate(() => document.querySelector('button.L[data-l="autobwe"]').click());
  await view.evaluate(() => document.getElementById("sub").click());
  await sleep(8000);
  await view.evaluate(() => document.querySelector('button.I[data-q="cap=300&loss=0"]').click());
  await sleep(8000);

  const m = await metrics();
  console.log(m.split("\n").filter(l => l.startsWith("sfu_publisher_layer_kbps")).join("\n") || "(no sfu_publisher_layer_kbps lines)");
  check(value(m, /^sfu_publishers_live (\S+)$/m) === 1, "one live publisher");
  for (const l of ["q", "h", "f"]) {
    const v = value(m, new RegExp(String.raw`^sfu_publisher_layer_kbps\{room="dash",user="alice",layer="${l}"\} (\S+)$`, "m"));
    check(v !== null && v > 20, `layer ${l} has a receive rate: ${v}`);
  }
  check(value(m, /^sfu_viewers\{room="dash",user="alice"\} (\S+)$/m) === 1, "one viewer on alice");
  const send = value(m, /^sfu_viewer_send_kbps\{[^}]*\} (\S+)$/m);
  check(send !== null && send > 0, `viewer send rate is reported: ${send}`);
  check(value(m, /^sfu_viewer_cap_kbps\{[^}]*\} (\S+)$/m) === 300, "the 300 kbps cap shows up");
  const rtt = value(m, /^sfu_viewer_rtt_ms\{[^}]*\} (\S+)$/m);
  check(rtt !== null && rtt >= 0 && rtt < 1000, `viewer round-trip time is reported: ${rtt} ms`);
  check(/^sfu_viewer_layer\{[^}]*layer="[qhf]",policy="bwe"\} 1$/m.test(m), "the viewer's layer and policy are reported");
  const kf = value(m, /^sfu_keyframe_requests_total\{room="dash",user="alice",reason="layer_switch"\} (\S+)$/m);
  check(kf !== null && kf >= 1, `layer-switch keyframe requests are counted: ${kf}`);
  check(!/[0-9a-f]{32}/.test(m), "no full-length viewer id appears in the metrics");

  await view.evaluate(() => document.getElementById("stop").click());
  await pub.evaluate(() => document.getElementById("stop").click());
  await sleep(6000);
  const after = await metrics();
  check(value(after, /^sfu_publishers_live (\S+)$/m) === 0, "publisher disappears from the metrics after it leaves");
} finally {
  await browser.close();
}
console.log(failed ? `\n${failed} check(s) failed` : "\nall checks passed");
process.exit(failed ? 1 : 0);
