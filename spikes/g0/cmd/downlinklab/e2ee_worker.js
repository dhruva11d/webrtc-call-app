'use strict';
// Throwaway frame cryptor for spike G0-e (docs/group-call/reports/G0.md). It writes the frame format of the plugin's browser cryptor
// (dart_webrtc 1.9.0, e2ee.frame_cryptor.dart), so the lab can test it against the plugin's own worker:
//   frame = [clear header][AES-GCM ciphertext + 16-byte tag][12-byte IV][12][key index]
//   clear header: VP8 key frame 10 bytes, delta frame 3 bytes, audio 1 byte (additional data of the tag)
//   IV = ssrc | rtp timestamp | timestamp - (send count % 0xffff), all 32 bit big endian
//   key = PBKDF2-SHA256(material, salt, 100000 iterations) -> AES-GCM 128 bit
// The key material arrives by postMessage from the page and is never logged.

const IV_LEN = 12;
const keys = new Map(); // "group:index" -> CryptoKey
const sendIndex = new Map(); // group -> key index used to encrypt
const counts = new Map(); // ssrc -> send count
const stats = new Map(); // label -> counters

function counters(label) {
  let s = stats.get(label);
  if (!s) {
    s = { frames: 0, keyFrames: 0, empty: 0, plainBytes: 0, outBytes: 0, ok: 0, failed: 0, missingKey: 0, byIndex: {}, firstBytes: {}, payloadTypes: {}, minPlain: 1e9, maxPlain: 0 };
    stats.set(label, s);
  }
  return s;
}

async function derive(material, salt) {
  const base = await crypto.subtle.importKey('raw', material, 'PBKDF2', false, ['deriveKey']);
  return crypto.subtle.deriveKey({ name: 'PBKDF2', salt, iterations: 100000, hash: 'SHA-256' }, base, { name: 'AES-GCM', length: 128 }, false, ['encrypt', 'decrypt']);
}

function clearBytes(kind, frame, mode) {
  if (mode === 'all') return 0;
  if (kind === 'audio') return 1;
  return frame.type === 'key' ? 10 : 3;
}

function makeIv(ssrc, ts) {
  if (!counts.has(ssrc)) counts.set(ssrc, Math.floor(Math.random() * 0xffff));
  const n = counts.get(ssrc);
  counts.set(ssrc, n + 1);
  const iv = new DataView(new ArrayBuffer(IV_LEN));
  iv.setUint32(0, ssrc >>> 0);
  iv.setUint32(4, ts >>> 0);
  iv.setUint32(8, (ts - (n % 0xffff)) >>> 0);
  return new Uint8Array(iv.buffer);
}

async function encode(frame, o, s) {
  const data = new Uint8Array(frame.data);
  s.frames++;
  if (frame.type === 'key') s.keyFrames++;
  const meta = frame.getMetadata ? frame.getMetadata() : {};
  if (meta.payloadType !== undefined) s.payloadTypes[meta.payloadType] = (s.payloadTypes[meta.payloadType] || 0) + 1;
  if (data.length === 0) { s.empty++; return frame; }
  if (o.kind === 'audio') s.firstBytes[data[0]] = (s.firstBytes[data[0]] || 0) + 1;
  s.plainBytes += data.length;
  s.minPlain = Math.min(s.minPlain, data.length);
  s.maxPlain = Math.max(s.maxPlain, data.length);
  const idx = sendIndex.get(o.group) || 0;
  const key = keys.get(o.group + ':' + idx);
  if (!key) { s.missingKey++; return null; }
  const hl = Math.min(clearBytes(o.kind, frame, o.mode), data.length);
  const iv = makeIv(meta.synchronizationSource || 0, frame.timestamp || 0);
  const ct = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: data.subarray(0, hl) }, key, data.subarray(hl)));
  const out = new Uint8Array(hl + ct.length + IV_LEN + 2);
  out.set(data.subarray(0, hl), 0);
  out.set(ct, hl);
  out.set(iv, hl + ct.length);
  out[hl + ct.length + IV_LEN] = IV_LEN;
  out[hl + ct.length + IV_LEN + 1] = idx;
  s.outBytes += out.length;
  s.byIndex[idx] = (s.byIndex[idx] || 0) + 1;
  frame.data = out.buffer;
  s.ok++;
  return frame;
}

async function decode(frame, o, s) {
  const data = new Uint8Array(frame.data);
  s.frames++;
  if (data.length === 0) { s.empty++; return frame; }
  const meta = frame.getMetadata ? frame.getMetadata() : {};
  if (meta.payloadType !== undefined) s.payloadTypes[meta.payloadType] = (s.payloadTypes[meta.payloadType] || 0) + 1;
  if (data.length < IV_LEN + 3) { s.failed++; return null; }
  const ivLen = data[data.length - 2];
  const idx = data[data.length - 1];
  if (ivLen !== IV_LEN) { s.failed++; return null; }
  const key = keys.get(o.group + ':' + idx);
  if (!key) { s.missingKey++; return null; }
  const hl = Math.min(clearBytes(o.kind, frame, o.mode), data.length - IV_LEN - 2);
  const iv = data.subarray(data.length - 2 - IV_LEN, data.length - 2);
  try {
    const pt = new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv, additionalData: data.subarray(0, hl) }, key, data.subarray(hl, data.length - 2 - IV_LEN)));
    const out = new Uint8Array(hl + pt.length);
    out.set(data.subarray(0, hl), 0);
    out.set(pt, hl);
    frame.data = out.buffer;
    s.ok++;
    s.byIndex[idx] = (s.byIndex[idx] || 0) + 1;
    if (o.kind === 'audio' && out.length) s.firstBytes[out[0]] = (s.firstBytes[out[0]] || 0) + 1;
    return frame;
  } catch (e) {
    s.failed++;
    return null;
  }
}

self.onrtctransform = (event) => {
  const o = event.transformer.options;
  const s = counters(o.label);
  const run = o.operation === 'encode' ? encode : decode;
  event.transformer.readable
    .pipeThrough(new TransformStream({
      async transform(frame, controller) {
        const out = await run(frame, o, s);
        if (out) controller.enqueue(out);
      },
    }))
    .pipeTo(event.transformer.writable);
};

self.onmessage = async (e) => {
  const m = e.data;
  if (m.type === 'setKey') {
    keys.set(m.group + ':' + m.index, await derive(m.material, m.salt));
    self.postMessage({ type: 'ack', id: m.id });
  } else if (m.type === 'sendIndex') {
    sendIndex.set(m.group, m.index);
    self.postMessage({ type: 'ack', id: m.id });
  } else if (m.type === 'getStats') {
    self.postMessage({ type: 'stats', id: m.id, stats: Object.fromEntries(stats) });
  }
};
