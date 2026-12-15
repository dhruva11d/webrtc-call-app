// G0-b phone: polls the lab's /stats every 100 ms for one publisher and prints, per layer, the packet counts over time
// ([packets, payload packets, key frames]) together with the phone's marks, all in this PC's clock.
// Usage: node layerwatch.mjs PUB SECONDS > out.json
const pub = process.argv[2] || '5';
const secs = Number(process.argv[3] || 60);
const base = 'http://127.0.0.1:18090';
const polls = [];
const end = Date.now() + secs * 1000;
while (Date.now() < end) {
  const t = Date.now();
  try {
    const s = await (await fetch(base + '/stats')).json();
    const p = s.pubs && s.pubs[pub];
    if (p) {
      const layers = {};
      for (const [rid, l] of Object.entries(p.layers || {})) layers[rid] = [l.packets, l.media, l.keyframes];
      polls.push({ t, layers });
    }
  } catch {
    // the lab is busy: the next poll will do
  }
  await new Promise((r) => setTimeout(r, Math.max(0, 100 - (Date.now() - t))));
}
const marks = await (await fetch(base + '/phone/marks')).json();
console.log(JSON.stringify({ pub, polls, marks }));
