# 16 End-to-end encryption (E2EE) on top of hop-by-hop encryption

Decision: ADR 22. Replaces the sentence in `04` section 9 that said E2EE was "not possible with this SFU design".
That sentence was wrong (mistake P62): `PRODUCT_DESIGN.md` already recorded that the SFU reads only the RTP header and the
first payload bytes, and the code agrees (section 2).

## 1. What this gives, in plain words
Two layers, both kept:
1. **Hop-by-hop (exists):** DTLS-SRTP between each phone or browser and the server. Needed anyway; browsers refuse
   unencrypted WebRTC. It protects the network path. The server can open this layer.
2. **End-to-end (new):** before a video or voice frame is cut into packets, the sender's app encrypts it with a key
   that only the people in the call have. The server forwards the packets and **cannot open them**.

| | Today | With E2EE |
|---|---|---|
| Someone on the internet between phone and server | cannot read | cannot read |
| The server program and its operator (you) | can read picture and sound | **cannot read** picture and sound |
| Someone who breaks into the server | can read live media | cannot read media |
| Who is in which call, when, for how long | visible | **still visible** |
| Who is speaking (the audio level number) | visible | **still visible** (the server needs it, section 3) |
| Sizes and timing of packets, picture size layers | visible | still visible |
| What a person who is in the call sees | everything | everything (a member can always share what they see) |

Not promised: a phone with malware, a person recording the screen, and a **server that lies about whose key is whose**
unless people compare the security code (section 4.5).

## 2. Why this SFU can do it (verified in the code, 2026-12-15)
- `internal/vp8/keyframe.go`: the server reads the VP8 payload descriptor (added by the packetizer **after**
  encryption, so it stays readable) and **one byte of the frame** (`frame[0] & 0x01`, the keyframe bit).
- `internal/simulcast`: frames are counted with the RTP marker bit; speaker, layer choice, NACK, PLI, bandwidth
  estimates and `want` all use RTP headers, header extensions and RTCP only.
- `internal/h264/keyframe.go` reads an H.264 byte too, but the phone prefers VP8 (`_preferVp8` in
  `webrtc_media_engine.dart`) because hardware H.264 often cannot send simulcast. **E2EE calls use VP8 in v1.**
- Therefore the rule for the encryption: **leave the first bytes of each frame unencrypted** (as the common
  frame-encryption schemes do for VP8: some bytes for keyframes, fewer for other frames) so `IsKeyframe` keeps working. The
  count is **10 bytes on a key frame, 3 on a delta frame, 1 on audio**, read from the plugin's source and proven in the
  browser in G0-e (`reports/G0.md`): `IsKeyframe` found every key frame, and with everything encrypted it answered like a coin
  flip and switching became 13 to 14 times slower. **The phone's native encryptor does the same: 10 clear bytes on a key frame (G0-e phone half, 2026-12-15).** Had it
  failed, the fallback is to move the keyframe flag into a place the server can read (an RTP header extension), which means
  changing `IsKeyframe`.

Guard so nobody breaks this later: a Go test (T-E2EE-01) feeds the selector packets whose payload is random after
the first bytes and demands that keyframes are still found and layers still switch.

## 3. What the server still needs from clear packets
| Server feature | Reads | Works under E2EE |
|---|---|---|
| Speaker detection (ADR 17) | audio level header extension (RFC 6464) | yes (this also shows the server when someone talks; accepted) |
| Silence suppression (DTX) | nothing | yes |
| Layer choice and gating | RTP header, marker bit, VP8 descriptor, keyframe bit | yes, with the unencrypted first bytes |
| NACK, PLI, bandwidth estimate | RTCP and RTP headers | yes |
| Frame counting and starved-layer rule (P61) | marker bit and timing | yes |
| Silence suppression (DTX) and audio level | the RTP header extension, outside the frame | yes, measured in G0-e: 4 to 9 packets per second in silence, level on every packet |
| Opus RED (redundant audio) | **the server cannot read it**: the encryptor sees the whole RED packet and encrypts everything after its first byte (G0-e) | **only if every receiver takes RED and the server forwards it unchanged.** The server cannot give plain Opus to one viewer and RED to another (its RED reader failed on 723 of 751 packets). Default: E2EE calls run **without RED** and rely on NACK (decision E-5) |
| Recording, captions, AI | payload | not offered (also non-goals) |

## 4. The design

### 4.1 Pieces
| Piece | Phone (Android) | Browser |
|---|---|---|
| Frame encryption of each outgoing and incoming frame | `flutter_webrtc` 1.7.0 `FrameCryptorFactory.createFrameCryptorForRtpSender/Receiver` and `KeyProvider` (present in the plugin source, native only) | an encoded-frame transform running in a Web Worker, using WebCrypto AES-GCM |
| Key agreement and signing | platform crypto in Dart (a vetted package, never hand-written ciphers) | WebCrypto |
| Key storage | secure storage with the same protection as the login tokens; excluded from backup | non-extractable keys in IndexedDB; the call key only in memory |
| **Interop** | the browser code must read and write the **same frame format** as the phone's native encryptor. This is the main risk of the whole feature (R-18) and is proven in G0-e before anything else is built. **Status: both halves are proven** (two browser workers, Node's OpenSSL and Go agree, section 4.7; the phone's native encryptor and the browser worker decrypt each other, both directions, through the server) |
| Web worker | the web app writes its own worker (`spikes/g0/cmd/downlinklab/e2ee_worker.js` is the first version, about 150 lines); the plugin's web worker is for Flutter web and does nothing until each track is enabled with a participant id |

Rule: no home-made cipher anywhere. Only the plugin's encryptor, WebCrypto, `crypto/rand`, and a maintained Dart crypto package.

### 4.2 Keys
| Key | What | Where it lives |
|---|---|---|
| Device identity (two pairs) | ECDH P-256 for key agreement, ECDSA P-256 for signing; made on first login of a device | private halves never leave the device; public halves are registered with the server (`PUT /v1/e2ee/keys`) |
| Call key | 32 random bytes made by the **key leader's** app (the host) | memory of each participant device only |
| Epoch | number 0, 1, 2 ... of the call key; the frame carries a one-byte key index into a ring of 16 (the plugin's default; epoch modulo 16) | |

### 4.3 Delivering the call key (the server only relays)
```
leader  --call.key{epoch, envelope for device B}-->  server  --call.key-->  device B
envelope = ephemeral-ECDH(B.ecdh_public) -> HKDF-SHA256(info "call-key-v1|call_id|epoch")
           -> AES-256-GCM(call key), additional data = call_id|epoch|from_device|to_device,
           signed by the leader device's ECDSA key
```
- The server cannot open an envelope (it has no private key) and stores none: it is a relay. If the receiver is offline the
  envelope is dropped; the receiver asks again with `call.key.request` when it is back.
- **Start:** the host's app makes epoch 0 and sends it to each person who joins.
- **Join (ring accept or link):** after `call.accepted` the joiner sends `call.key.request`; the server tells the key leader
  (and, after 2 s with no answer, any joined member); the leader sends the envelope. The joiner sends and shows media only
  after the key arrives ("Securing..."). Target: under 1 s typical (NFR-31).
- **Rekey** when anyone **leaves, is removed, or is dropped**: the key leader makes epoch+1 and sends it to every remaining
  device. **Make before break (measured in G0-e, risk R-28):** a receiver must hold epoch+1 *before* a sender uses it. A frame whose key
  index a receiver does not have is dropped, and the picture then stops for the whole delay and at least about 3 s (key 1.5, 3
  and 6 s late: 3.0, 3.2 and 6.1 s; key in time: no gap). So every device installs epoch+1 at once when it arrives, but a sender
  starts **using** it `KEY_SWITCH_DELAY` after it arrived (default 1 s, decision E-6); receivers keep the previous key for 10 s
  for frames in flight. The cost is stated plainly: for that delay a removed person can still read what is sent. A removed
  person never receives epoch+1, so they cannot read anything sent after the switch (they keep what they already saw).
  A receiver that decrypts its first frame after a gap asks for a keyframe at once (untested: expected to bring the picture
  back sooner than the keyframe wait seen in G0-e; check in G6a).
  A person who joins does not need a rekey (the server never stored past media).
- **Key leader** = the host; when the host changes (UC-34) the new host becomes leader and sends a fresh epoch at once.
- **1:1 calls** use the same mechanism with two devices (the caller is the leader).
- Link joins: the link carries **no key**; a joiner gets the key like anyone else, from a member, so removing a person and
  resetting the link keep working as designed.

### 4.4 The `e2ee` setting of a call
- `call.start` carries `e2ee: true` (default for new calls when the server flag is on and the app has the capability).
  It is stored in `calls.e2ee` and cannot change during the call (no silent downgrade).
- An app without the `e2ee` capability cannot join an E2EE call: `e2ee_required` (like `update_required`).
- **The lock icon is local truth.** It shows only after this app itself turned on frame encryption **and** decrypted a
  frame from every person in the call. A server flag alone never shows a lock.

### 4.5 Who is who (the weak point of every E2EE system, so stated plainly)
The server hands out public keys, so a hostile server could give you its own key in place of Sam's. Defences:
1. **Pin on first sight (TOFU):** each app stores the key fingerprint it first saw for a person. If it later changes, the app
   shows "Sam's security key changed" and shows the lock as **unverified** until you tap Continue.
2. **Security code:** the call info screen shows a short code (for example 6 groups of 4 digits) computed from the call id and
   the sorted fingerprints of all participants' devices. People read it out and compare. Same code on every device means no
   key was swapped. (A code per call, not per pair, so 10 people can check at once.)
3. Link joiners have no earlier contact, so their tile says "Joined by link, not verified".
This is optional protection: nobody is forced to compare codes; without it you are safe from the network and from a server that
only reads, but not from a server that actively substitutes keys.

### 4.6 What happens when things go wrong
| Case | What the app does |
|---|---|
| A frame cannot be decrypted (wrong key, damage) | the tile shows "Can't decrypt" after 2 s; the call goes on; the app asks for the key again once |
| The phone's app restarts in a call | the key is gone (memory only); the app rejoins and asks for the key |
| The leader is offline when a key is requested | after 2 s any joined member answers |
| Rekey while someone is reconnecting | they ask again when they return; frames sent with an old key are dropped after 10 s |
| The server tampers with packets | decryption fails (authenticated encryption): "Can't decrypt", no crash |
| Server restart | keys are on the devices, so no change; connections come back and reuse the key |

### 4.7 The frame format (read from the plugin's source, proven in the browser in G0-e)
```
frame = [clear bytes][AES-GCM ciphertext][16-byte tag][12-byte IV][12][key index]
clear bytes: VP8 key frame 10, VP8 delta frame 3, audio 1 (= the additional data of the tag; changing one fails)
key  = PBKDF2-SHA256(call key bytes, salt, 100000 rounds) -> AES-GCM 128 bit, one key per index in a ring of 16
IV   = ssrc | rtp timestamp | timestamp - (send count mod 65535), 4 bytes each, big-endian; the receiver reads it from the frame
```
- Overhead is **exactly 30 bytes per frame** (16 + 12 + 2), measured on audio and on video.
- The IV is read from the frame, so the server rewriting SSRC and timestamps does not matter (the browser tests go through the rewriting server).
- An empty frame (zero bytes, as silence suppression can make) is passed on as it is; a silent frame of 1 to 3 bytes becomes about 32.
- The phone and the web app must pass the **same salt** (a constant of this app, e.g. its name and version; it is not a secret and the plugin has no default),
  the same derivation (PBKDF2) and the same ring size. The salt is fixed once and written into `testdata/e2ee_vectors.json`.
- Shared vector and Go reader/writer: `spikes/g0/e2ee_test.go` (the vector was made with Node's OpenSSL). It moves to `internal/` and `testdata/` with T-E2EE-01.
- **Proven on a phone (G0-e phone half):** the plugin's native `FrameCryptor` (Motorola edge 60 pro, Android 17, `flutter_webrtc` 1.7.0) writes and reads exactly this: 632 of 632 audio and 364 of 364 video frames
  decrypted in Chrome, 0 failed; Chrome's frames played on the phone; 30 extra bytes; 10 clear bytes on a key frame. A wrong salt or HKDF instead of PBKDF2 fails every frame and the sender's own state stays `Ok`.
  Options used: `sharedKey: true`, `ratchetWindowSize: 0`, `keyRingSize: 16`, `discardFrameWhenCryptorNotReady: false`, key derivation PBKDF2.
- **`failureTolerance` must be 0 or more** (tested with 10). At the plugin's default (-1) the native cryptor never reports `DecryptionFailed`: with a wrong key the phone showed nothing but 0 decoded frames.
  The lock states need that event, plus a stats check (packets in, no frames decoded for some seconds). A key that is missing reports `MissingKey` (seen: 3.4 s).
- A new key on the phone: install it with `setSharedKey(key, index)`, then switch senders with `setKeyIndex(index)` on each cryptor. Make before break holds on the phone too (no failed frame when the receivers had the
  key first); a key 3.4 s late froze the picture for 5 s (the picture comes back about 3 s after the key, after a key frame request).
- One key takes **17.5 to 46 ms** to make on the phone (PBKDF2, 100,000 rounds, debug build); a receiver that cannot decrypt asks for key frames about 15 times a second, so the server limits requests per publisher.
- Not measured on the phone: loss and delay, CPU and battery, H.264, a release build, a second phone model, a real mobile network.

## 5. Costs and effects on the rest of the plan
| Effect | Measured (G0-e web) or estimated (to be measured in G7) |
|---|---|
| Extra bytes per frame (IV, key index, authentication tag) | **30 bytes per frame, measured.** Voice at 50 frames per second is +12 kbps per talking person (42 -> about 54 kbps). Picture: +3.6 kbps per layer at 15 fps (+7.2 at 30 fps), so a sender with 3 layers adds about 11 kbps. Silence (4 to 9 packets per second of about 32 bytes) adds about 1 kbps. `03` section 7 is updated |
| CPU on the phone | AES-GCM is hardware assisted on phones; expected small; measured in battery test T-DEV-02 |
| CPU on the server | none (it never decrypts) |
| Join time | + up to 1 s for the key (NFR-31) |
| Picture or voice features that need the payload | none are planned |
| Layer, speaker, allocator, gating, limits | unchanged |
| Web page | needs `worker-src 'self' blob:` added to the Content-Security-Policy in `vercel.json` |

## 6. Protocol and data changes (details in `06` section 11 and `05` section 9)
New messages `call.key`, `call.key.request`, `call.key.send`, `call.key.needed`; HTTP `PUT /v1/e2ee/keys` and
`GET /v1/e2ee/keys`; `calls.e2ee`; table `device_keys`; capability `e2ee`; errors `e2ee_required`, `key_unavailable`.

## 7. Proofs and milestone
- **G0-e (spike, about 2 days):** a phone and a browser exchange encrypted video both ways through the server with the same
  call key; keyframes are still found by `IsKeyframe`; layer switching works; RED and DTX behave; note the exact format and the
  number of unencrypted bytes. **No go means no E2EE for groups until solved.**
  - **Web half: done (2026-12-15), go.** Format, clear bytes, 30 bytes, keyframes, layers, seat changes, DTX, audio level, wrong key and
    rekey are measured; RED is answered (section 3). Results in `reports/G0.md`.
  - **Phone half: done (2026-12-15), go.** The plugin's native encryptor against the browser worker, both directions, plus wrong salt, HKDF, wrong key, new key (ready and late), RED, DTX. Results in
    `reports/G0.md`. G6a is no longer blocked by this proof (it still needs everything else in G6a).
- **G6a (milestone, about 11 to 14 days):** device keys, key relay, leader and rekey logic, both clients, lock states,
  security code, tests T-E2EE-01 to T-E2EE-10.
- E2EE is built **after** groups work (G1 to G6), because rekey needs the host, leave and remove logic, and ships behind its own
  flag `E2EE_CALLS`.

## 7a. As built (G6a, 2026-12-16)

| Part | Where |
|---|---|
| Server: keys and relay | `internal/e2eekeys/`, `internal/events/e2ee.go`, `internal/calls/e2ee.go`, migration `0005` |
| Web | `src/lib/e2ee/`, `public/e2ee-worker.js` (a plain file served beside the page; no change to the security headers) |
| Android | `lib/core/managers/e2ee/` (envelopes with `webcrypto`, frames with the plugin's `FrameCryptor`) |

Four things that the design did not say and the build needs:
1. **A switched-off `FrameCryptor` sends frames in the clear**, also with `discardFrameWhenCryptorNotReady` (measured on
   Android). It is therefore always on: before the first key and after the call, every slot holds a random key (M30, P107).
2. **RED is removed from the phone's offer text.** The plugin does not apply a codec preference that leaves RED out, and
   with RED negotiated the phone could open nobody's voice (P108).
3. **Voice and video are counted apart** for the lock and for "Can't decrypt" (P109).
4. **A client never turns encryption off for a call it knows is encrypted**, whatever a later ticket says (P110).
5. **A key is given to and taken from only a person and device that are in the call**, because those are what the pins and
   the security code cover. Sender and asker are named by the server (P111).
6. **The highest epoch of each call is stored on the device** (the last 50 calls). After a reload or an app restart a
   replayed older key is refused, the call is still known to be encrypted, and a key leader makes its next key above what
   it used before (P112, G7 review).

## 8. Rules for building it (also in `14`)
1. Platform primitives only. No custom cipher, no custom key derivation.
2. Shared test vectors (`testdata/e2ee_vectors.json`) are checked by the Go test helper, the Dart code and the TypeScript code.
3. Keys, envelopes, fingerprints are never logged and never in crash reports (T-E2EE-10 greps for them).
4. A security review (`security-review` skill) and your own read of the key-handling code happen before G6a passes.
5. The server never gets a private key, a call key or a way to ask for one.
6. Any claim of "encrypted" in the interface follows section 4.4.

## 9. Decisions for you (defaults chosen)
| # | Question | My default |
|---|---|---|
| E-1 | Should 1:1 calls be end-to-end encrypted too? | yes (same code, same keys) |
| E-2 | Is the security code screen in v1? | yes (small; without it a lying server cannot be caught) |
| E-3 | May an E2EE call be joined by link? | yes, marked "not verified" |
| E-4 | Should E2EE be required for every new call, with no way to turn it off in the app? | yes when both apps support it; the server flag can switch it off for testing |
| E-5 | RED (voice sent twice) in E2EE calls? G0-e: the server cannot read it, so it cannot give RED to some and plain Opus to others | no RED in E2EE calls; voice relies on NACK and silence suppression. G0-e phone: the phone does not send RED at all (plain Opus even when asked) and plays Chrome's encrypted RED, so no phone change is needed. Revisit if a test shows bad voice on lossy networks |
| E-6 | How long may a sender wait before using a new key, so every receiver already has it? (a removed person can read until then) | 1 s (`KEY_SWITCH_DELAY`); measured: a key that is late by 1.5 s freezes the picture for 3 s |
