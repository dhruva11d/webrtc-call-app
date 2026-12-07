import puppeteer from "puppeteer-core";
import { defaultTokenBin } from "./paths.mjs";
import { execFileSync } from "node:child_process";

const base = process.env.SFU || "http://127.0.0.1:8091";
const chrome = process.env.GATE_CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe";
const tokenBin = process.env.GATE_TOKEN_BIN || defaultTokenBin;
const sleep = ms => new Promise(r => setTimeout(r, ms));
let failed = 0;
const check = (ok, msg) => { console.log(`${ok ? "PASS" : "FAIL"} ${msg}`); if (!ok) failed++; };

const mint = (role, room, user = "") =>
  execFileSync(tokenBin, ["-role", role, "-room", room, ...(user ? ["-user", user] : []), "-ttl", "10m"], { env: process.env }).toString().trim();

const browser = await puppeteer.launch({
  executablePath: chrome,
  headless: "new",
  args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--autoplay-policy=no-user-gesture-required"],
});
const live = async (room, token) => (await (await fetch(`${base}/simulcast-room?room=${room}&token=${token}`)).json()).publishers;
async function publisher(room, user) {
  const p = await browser.newPage();
  await p.goto(`${base}/simulcast.html?room=${room}&user=${user}&token=${mint("pub", room, user)}`);
  await p.evaluate(() => document.getElementById("start").click());
  return p;
}
async function viewer(room, from) {
  const p = await browser.newPage();
  await p.goto(`${base}/simulcast-view.html?room=${room}&from=${from}&token=${mint("sub", room)}`);
  await p.evaluate(() => document.querySelector('button.L[data-l="h"]').click());
  await p.evaluate(() => document.getElementById("sub").click());
  await sleep(1500);
  return p;
}
const flowing = async (v, room = "demo") => {
  const id = await v.evaluate(() => subId);
  const st = await (await fetch(`${base}/simulcast-sub-stats?id=${id}&token=${mint("sub", room)}`)).json();
  return st.send_kbps > 50;
};
const playingTiles = g => g.evaluate(() => [...document.querySelectorAll(".tile video")].filter(v => v.videoWidth > 0).length);
const tileCount = g => g.evaluate(() => document.querySelectorAll(".tile").length);
const stop = p => p.evaluate(() => document.getElementById("stop").click());

try {
  const viewTok = mint("sub", "demo");
  const probe = async (path, token) => (await fetch(`${base}${path}${token ? "&token=" + token : ""}`, { method: "POST" })).status;
  const noTok = await fetch(`${base}/simulcast?room=demo&user=alice`, { method: "POST", body: "{}" });
  check(noTok.status === 401, "publish without a token is rejected with 401");
  const wrongRole = await fetch(`${base}/simulcast?room=demo&user=alice&token=${viewTok}`, { method: "POST", body: "{}" });
  check(wrongRole.status === 401, "a viewer token cannot publish");
  const otherRoom = await fetch(`${base}/simulcast-room?room=elsewhere&token=${viewTok}`);
  check(otherRoom.status === 401, "a viewer token for demo cannot list room elsewhere");

  const alice = await publisher("demo", "alice");
  const bob = await publisher("demo", "bob");
  const carol = await publisher("elsewhere", "carol");
  await sleep(5000);
  check(JSON.stringify(await live("demo", viewTok)) === '["alice","bob"]', `room demo lists alice and bob: ${JSON.stringify(await live("demo", viewTok))}`);
  check(JSON.stringify(await live("elsewhere", mint("sub", "elsewhere"))) === '["carol"]', "room elsewhere lists only carol");

  const va = await viewer("demo", "alice");
  const vb = await viewer("demo", "bob");
  await sleep(6000);
  check(await flowing(va), "viewer of alice receives media");
  check(await flowing(vb), "viewer of bob receives media");

  const subId = await va.evaluate(() => subId);
  check((await probe(`/simulcast-impair?id=${subId}&cap=300&loss=0`, "")) === 401, "impair without a token is rejected");
  check((await probe(`/simulcast-select?id=${subId}&layer=q`, mint("sub", "elsewhere"))) === 401, "select with another room's viewer token is rejected");
  check((await probe(`/simulcast-select?id=${subId}&layer=h`, viewTok)) === 204, "select with the right viewer token works");
  const legacy = await Promise.all(["/ws", "/offer", "/publish", "/subscribe"].map(async p => (await fetch(`${base}${p}`, { method: "POST" })).status));
  check(legacy.every(s => s === 404), `the lab endpoints are not part of call-app (404 each): ${legacy.join(",")}`);

  const grid = await browser.newPage();
  await grid.goto(`${base}/simulcast-grid.html?room=demo&token=${viewTok}`);
  await sleep(9000);
  check((await tileCount(grid)) === 2 && (await playingTiles(grid)) === 2, `grid shows 2 playing tiles: ${await tileCount(grid)} tiles, ${await playingTiles(grid)} playing`);

  const dave = await publisher("demo", "dave");
  await sleep(10000);
  check((await tileCount(grid)) === 3 && (await playingTiles(grid)) === 3, `a third publisher adds a tile: ${await tileCount(grid)} tiles, ${await playingTiles(grid)} playing`);

  await stop(alice);
  await sleep(10000);
  check((await tileCount(grid)) === 2, `alice leaving removes her tile: ${await tileCount(grid)} tiles`);
  check(await flowing(vb), "viewer of bob keeps receiving after alice stops");

  const badGrid = await browser.newPage();
  await badGrid.goto(`${base}/simulcast-grid.html?room=demo&token=bad`);
  await sleep(4000);
  check((await tileCount(badGrid)) === 0 && (await badGrid.evaluate(() => document.getElementById("log").textContent)).includes("token rejected"), "grid with a bad token shows no tiles and says why");
} finally {
  await browser.close();
}
console.log(failed ? `\n${failed} check(s) failed` : "\nall checks passed");
process.exit(failed ? 1 : 0);
