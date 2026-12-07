// Two participants in one room, each with a call token: alice publishes camera and microphone,
// bob watches and listens. Proves audio and video flow through the SFU and that call tokens are scoped.
// Needs an SFU started with SFU_ROOM_SECRET (the same value in this window) and fake media devices.
import puppeteer from "puppeteer-core";
import { defaultTokenBin } from "./paths.mjs";
import { execFileSync } from "node:child_process";

const base = process.env.SFU || "http://127.0.0.1:8091";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const tokenBin = process.env.GATE_TOKEN_BIN || defaultTokenBin;
const room = "call";
const sleep = ms => new Promise(r => setTimeout(r, ms));
let failed = 0;
const check = (ok, msg) => { console.log(`${ok ? "PASS" : "FAIL"} ${msg}`); if (!ok) failed++; };
const callToken = (user, r = room) =>
  execFileSync(tokenBin, ["-role", "call", "-room", r, "-user", user, "-ttl", "10m"], { env: process.env }).toString().trim();

const alice = callToken("alice");
const bob = callToken("bob");
const status = async (path, token) => (await fetch(`${base}${path}${path.includes("?") ? "&" : "?"}token=${encodeURIComponent(token)}`, { method: "POST", body: "{}" })).status;

check((await fetch(`${base}/simulcast-room?room=${room}&token=${encodeURIComponent(bob)}`)).status === 200, "a call token lists the room it was made for");
check((await fetch(`${base}/simulcast-room?room=other&token=${encodeURIComponent(bob)}`)).status === 401, "a call token cannot list another room");
check(await status(`/simulcast?room=${room}&user=carol`, alice) === 401, "alice's call token cannot publish as carol");
check(await status(`/simulcast?room=other&user=alice`, alice) === 401, "alice's call token cannot publish into another room");

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
try {
  const pub = await browser.newPage();
  await pub.goto(`${base}/simulcast.html?room=${room}&user=alice&audio=1&token=${encodeURIComponent(alice)}`);
  await pub.evaluate(() => document.getElementById("start").click());
  await sleep(6000);

  const view = await browser.newPage();
  await view.goto(`${base}/simulcast-view.html?room=${room}&from=alice&audio=1&token=${encodeURIComponent(bob)}`);
  await view.evaluate(() => document.querySelector('button.L[data-l="autobwe"]').click());
  await view.evaluate(() => document.getElementById("sub").click());
  await sleep(10000);

  const read = () => view.evaluate(async () => {
    const out = { audio: null, video: null };
    (await pc.getStats()).forEach(s => {
      if (s.type === "inbound-rtp") out[s.kind] = { bytes: s.bytesReceived, packets: s.packetsReceived, lost: s.packetsLost, energy: s.totalAudioEnergy ?? null, frames: s.framesDecoded ?? null };
    });
    return out;
  });
  const a = await read();
  await sleep(4000);
  const b = await read();
  check(!!b.audio && b.audio.bytes > 0, `bob receives audio: ${b.audio?.bytes} bytes`);
  check(!!b.audio && !!a.audio && b.audio.packets > a.audio.packets, `audio keeps arriving: ${a.audio?.packets} -> ${b.audio?.packets} packets`);
  // Chrome fills totalAudioEnergy only when audio is played out, so measure the received samples directly.
  const peak = await view.evaluate(async () => {
    const stream = document.getElementById("v").srcObject;
    const ctx = new AudioContext();
    await ctx.resume();
    const src = ctx.createMediaStreamSource(new MediaStream(stream.getAudioTracks()));
    const an = ctx.createAnalyser();
    an.fftSize = 2048;
    src.connect(an);
    const buf = new Float32Array(an.fftSize);
    let max = 0;
    const end = Date.now() + 4000;
    while (Date.now() < end) {
      an.getFloatTimeDomainData(buf);
      for (const v of buf) max = Math.max(max, Math.abs(v));
      await new Promise(r => setTimeout(r, 50));
    }
    return max;
  });
  check(peak > 0.01, `the received audio is not silence (peak sample ${peak.toFixed(3)})`);
  check(!!b.video && b.video.frames > 10 && b.video.frames > (a.video?.frames ?? 0), `bob also receives video: ${a.video?.frames} -> ${b.video?.frames} frames`);

  const pubAudioOffer = await pub.evaluate(() => /m=audio/.test(pc.localDescription.sdp));
  check(pubAudioOffer, "alice's offer contains an audio section");
} finally {
  await browser.close();
}
console.log(failed ? `\n${failed} check(s) failed` : "\nall checks passed");
process.exit(failed ? 1 : 0);
