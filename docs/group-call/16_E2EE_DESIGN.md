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
  exact count comes from the plugin and is proven in G0-e. If a proof fails, the fallback is to move the keyframe flag
  into a place the server can read (an RTP header extension), which means changing `IsKeyframe`.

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
| Opus RED (redundant audio) | nothing on the server; the phone wraps frames | **unknown**: depends on whether the frame encryptor sees the RED wrapper. Proven in G0-e. If it does not work, E2EE calls run without RED and rely on NACK |
| Recording, captions, AI | payload | not offered (also non-goals) |

## 4. The design

### 4.1 Pieces
| Piece | Phone (Android) | Browser |
|---|---|---|
| Frame encryption of each outgoing and incoming frame | `flutter_webrtc` 1.7.0 `FrameCryptorFactory.createFrameCryptorForRtpSender/Receiver` and `KeyProvider` (present in the plugin source, native only) | an encoded-frame transform running in a Web Worker, using WebCrypto AES-GCM |
| Key agreement and signing | platform crypto in Dart (a vetted package, never hand-written ciphers) | WebCrypto |
| Key storage | secure storage with the same protection as the login tokens; excluded from backup | non-extractable keys in IndexedDB; the call key only in memory |
| **Interop** | the browser code must read and write the **same frame format** as the phone's native encryptor. This is the main risk of the whole feature (R-18) and is proven in G0-e before anything else is built |

Rule: no home-made cipher anywhere. Only the plugin's encryptor, WebCrypto, `crypto/rand`, and a maintained Dart crypto package.

### 4.2 Keys
| Key | What | Where it lives |
|---|---|---|
| Device identity (two pairs) | ECDH P-256 for key agreement, ECDSA P-256 for signing; made on first login of a device | private halves never leave the device; public halves are registered with the server (`PUT /v1/e2ee/keys`) |
| Call key | 32 random bytes made by the **key leader's** app (the host) | memory of each participant device only |
| Epoch | number 0, 1, 2 ... of the call key; the frame carries a small key index (a ring, size confirmed in G0-e) | |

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
  device. Senders switch to the new key when it arrives; receivers keep the previous key for 10 s for frames in flight. A
  removed person never receives epoch+1, so they cannot read anything sent after the removal (they keep what they already saw).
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

## 5. Costs and effects on the rest of the plan
| Effect | Estimate (to be measured in G0-e and G7) |
|---|---|
| Extra bytes per frame (IV, key index, authentication tag) | about 30 bytes per frame. Voice at 50 frames per second is then about +12 kbps per talking person (42 -> about 54 kbps). `03` model input to update after measuring |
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
- **G6a (milestone, about 11 to 14 days):** device keys, key relay, leader and rekey logic, both clients, lock states,
  security code, tests T-E2EE-01 to T-E2EE-10.
- E2EE is built **after** groups work (G1 to G6), because rekey needs the host, leave and remove logic, and ships behind its own
  flag `E2EE_CALLS`.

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
