// Opens the lab page in real Chrome (fake devices), waits for the page to finish and prints its result as JSON.
// Usage: node spikes/g0/cmd/downlinklab/drive.mjs "?p=6&sim=1" [screenshot.png]
// Needs playwright-core and Chrome; it is found in the web app folder (override with PLAYWRIGHT_FROM).
//
// For the encryption spike (G0-e) the test keys are made here, handed to the page before it loads (not in the URL, not printed),
// and used again to decrypt, with Node's own crypto (OpenSSL), the audio payloads the lab server captured.
import { createRequire } from "node:module";
import { join } from "node:path";
import { randomBytes, pbkdf2Sync, createDecipheriv } from "node:crypto";

const from = process.env.PLAYWRIGHT_FROM || "D:/web-application";
const { chromium } = createRequire(join(from, "package.json"))("playwright-core");
const base = process.env.LAB || "http://127.0.0.1:18090";
const query = process.argv[2] || "?p=6";
const shot = process.argv[3];
if (!/^http:\/\/(127\.0\.0\.1|localhost):/.test(base)) throw new Error("the lab runs against this PC only");

// LAB_PUBLIC_KEY=1: the phone test app has the same fixed test key (bytes 0..31 and 32..63; a public value, not a secret), so both sides share it without anything secret being passed.
const pub = process.env.LAB_PUBLIC_KEY === "1";
const key0 = pub ? Buffer.from(Array.from({ length: 32 }, (_, i) => i)) : randomBytes(32);
const key1 = pub ? Buffer.from(Array.from({ length: 32 }, (_, i) => 32 + i)) : randomBytes(32);
const aesKey = (material) => pbkdf2Sync(material, Buffer.from("g0-lab-salt"), 100000, 16, "sha256");
const keys = { 0: aesKey(key0), 1: aesKey(key1) };

// frame = [clear header][ciphertext][16-byte tag][12-byte IV][12][key index]
function decryptFrame(buf, clear) {
  const n = buf.length;
  if (n < clear + 16 + 12 + 2) return { ok: false, why: "too short" };
  if (buf[n - 2] !== 12) return { ok: false, why: `IV length byte ${buf[n - 2]}` };
  const key = keys[buf[n - 1]];
  if (!key) return { ok: false, why: `no key ${buf[n - 1]}` };
  const iv = buf.subarray(n - 14, n - 2);
  const tag = buf.subarray(n - 30, n - 14);
  try {
    const d = createDecipheriv("aes-128-gcm", key, iv);
    d.setAAD(buf.subarray(0, clear));
    d.setAuthTag(tag);
    const plain = Buffer.concat([d.update(buf.subarray(clear, n - 30)), d.final()]);
    return { ok: true, plainBytes: clear + plain.length, keyIndex: buf[n - 1] };
  } catch {
    return { ok: false, why: "tag mismatch" };
  }
}

// RFC 2198: headers with the top bit set are redundant blocks (4 bytes); the last header is 1 byte; then the data
function redPrimary(buf) {
  let i = 0;
  let redundant = 0;
  while (i < buf.length && buf[i] & 0x80) {
    if (i + 4 > buf.length) return null;
    redundant += ((buf[i + 2] & 0x03) << 8) | buf[i + 3];
    i += 4;
  }
  const start = i + 1 + redundant;
  return i < buf.length && start <= buf.length ? { blocks: i / 4 + 1, primary: buf.subarray(start) } : null;
}

function verifyAudio(result) {
  const params = result?.steps?.e2ee?.params;
  const audio = Object.values(result?.steps?.e2ee?.server?.pubs || {}).find((p) => p.audio?.samples?.length)?.audio;
  if (!audio?.samples?.length || !params) return undefined;
  if (params.enc === "off" && params.role !== "viewonly") return undefined;
  return audio.samples.map((s) => {
    const raw = Buffer.from(s.hex, "hex");
    const out = { pt: s.pt, bytes: raw.length, wholePayload: decryptFrame(raw, 1) };
    const red = redPrimary(raw);
    if (red && (raw[0] & 0x7f) !== s.pt) out.note = "first byte does not carry this payload type";
    if (red) out.redPrimary = { blocks: red.blocks, ...decryptFrame(red.primary, 1) };
    return out;
  });
}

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
  await page.addInitScript(({ k0, k1 }) => {
    window.__labKey = k0;
    window.__labKey1 = k1;
  }, { k0: [...key0], k1: [...key1] });
  await page.goto(`${base}/${query}`);
  await page.waitForFunction(() => window.__done === true, null, { timeout: Number(process.env.LAB_TIMEOUT || 120000) });
  const result = await page.evaluate(() => window.__result);
  const nodeCheck = verifyAudio(result);
  if (nodeCheck) result.nodeCheck = nodeCheck;
  if (shot) await page.screenshot({ path: shot });
  console.log(JSON.stringify(result, null, 1));
} finally {
  await browser.close();
}
