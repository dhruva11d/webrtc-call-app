// Records the SFU's own measurements (every /metrics series) to a CSV while you run a test case on the phones.
// Usage: set SFU_ROOM_SECRET and WATCH_CASE, run `node callwatch.mjs`, stop with Ctrl+C. Rows are written as they arrive.
import { execFileSync, execFile } from "node:child_process";
import { defaultTokenBin, callLogDir } from "./paths.mjs";
import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";

const base = process.env.SFU || "http://127.0.0.1:8090";
const label = process.env.WATCH_CASE || "case";
const tokenBin = process.env.GATE_TOKEN_BIN || defaultTokenBin;
const outDir = process.env.OUT || callLogDir;
if (!/^[A-Za-z0-9_-]{1,40}$/.test(label)) { console.error("WATCH_CASE needs letters, digits, - or _"); process.exit(2); }

let token = "";
if (process.env.SFU_ROOM_SECRET) {
  token = execFileSync(tokenBin, ["-role", "metrics", "-ttl", "12h"], { env: process.env }).toString().trim();
}
const csvCell = v => `"${String(v).replaceAll('"', '""')}"`;
mkdirSync(outDir, { recursive: true });
const stamp = new Date().toISOString().replace(/[-:]/g, "").slice(0, 15).replace("T", "-");
const file = `${outDir}/${stamp}-${label}-sfu.csv`;
writeFileSync(file, "time,case,series,labels,value\n");
console.log(`recording the SFU's metrics every 2 s to ${file}\nstop with Ctrl+C`);

let rows = 0, errors = 0;
const tick = async () => {
  try {
    const res = await fetch(`${base}/metrics`, { headers: token ? { Authorization: `Bearer ${token}` } : {} });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const now = new Date().toISOString();
    let out = "";
    for (const line of (await res.text()).split("\n")) {
      if (!line || line.startsWith("#")) continue;
      const m = line.match(/^([a-z_0-9]+)(\{.*\})? (\S+)$/);
      if (!m) continue;
      out += [now, label, m[1], m[2] ?? "", m[3]].map(csvCell).join(",") + "\n";
      rows++;
    }
    appendFileSync(file, out);
  } catch (e) {
    if (errors++ < 3) console.log(`metrics read failed: ${e.message}`);
  }
};
// Which path Tailscale uses to each peer: a direct address, or a relay (DERP) region. Recorded as series tailscale_peer.
const pathTick = () => execFile("tailscale", ["status", "--json"], { timeout: 4000, maxBuffer: 4 << 20 }, (err, out) => {
  if (err) return;
  try {
    const now = new Date().toISOString();
    let rowsOut = "";
    for (const p of Object.values(JSON.parse(out).Peer ?? {})) {
      if (!p.Online) continue;
      // Only the kind of address is stored, not the address itself.
      const a = p.CurAddr || "";
      const kind = !a ? "none" : a.startsWith("[") ? "ipv6" : /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(a) ? "lan" : "internet";
      const labels = `{host="${p.HostName}",path="${a ? "direct" : p.Relay ? "relay-" + p.Relay : "none"}",addr_kind="${kind}"}`;
      rowsOut += [now, label, "tailscale_peer", labels, p.Active ? "1" : "0"].map(csvCell).join(",") + "\n";
    }
    if (rowsOut) appendFileSync(file, rowsOut);
  } catch {}
});
const pathTimer = setInterval(pathTick, 2000);
const timer = setInterval(tick, 2000);
process.on("SIGINT", () => { clearInterval(timer); clearInterval(pathTimer); console.log(`\nstopped: ${rows} rows in ${file}`); process.exit(0); });
