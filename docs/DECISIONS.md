# Architecture decision records

Each record: what was decided, why, what it costs, and when to look again. The product decisions behind them are in `PRODUCT_DESIGN.md` section 1.

## ADR 1: control plane and media plane are separate, in one process
**Decision.** Accounts, calls and events are new packages; the SFU stays as it is and only enforces tokens. One Go program, clear package boundaries.
**Why.** The two have different needs (correctness versus speed). One process is the cheapest thing to run on a PC.
**Cost.** A crash takes both down.
**Revisit** when a second SFU or a second server is needed.

## ADR 2: the call state lives in Postgres and changes conditionally
**Decision.** Every transition changes a call only if it is still in the expected state (and, where there is a deadline, on the right side of it), in one statement or transaction. The rules that must never break are also enforced by the database: one open call per user (partial unique index), ended is final and ending frees participants (triggers).
**Why.** Two phones, a timer and retries all act at once; memory is lost on restart.
**Cost.** Triggers are logic you do not see when reading the Go code, so they are listed here and tested.
**Evidence.** `internal/calls` tests; removing the deadline condition or the fixed insert order makes them fail.
**Revisit** if the database becomes the bottleneck (very unlikely at this size).

## ADR 3: a small migration runner of our own
**Decision.** Numbered SQL files built into the binary, applied once each, recorded with a checksum, one transaction per file, a lock so two starts cannot collide. No down-migrations.
**Why.** About 70 readable lines, and you learn what migration tools do.
**Cost.** Fewer features than `goose` or `golang-migrate`; cannot run statements that refuse a transaction (for example `CREATE INDEX CONCURRENTLY`).
**Revisit** at the first such statement, or when a team joins: switch to an established tool.

## ADR 4: own accounts with passwords, and invite codes
**Decision.** Username and password (Argon2id, phase P1); people connect by redeeming a personal code. No email.
**Why.** Your choice. Nothing about sign-in leaves the PC.
**Cost.** Password security is our responsibility; no self-service reset.
**Revisit** before any public audience.

## ADR 5: keep the SFU for 1:1 calls
**Decision.** Media goes phone to SFU to phone, not directly between phones.
**Why.** It exists, adapts quality per receiver, gives one place to measure, and is the path to groups.
**Cost.** All media crosses your PC's connection; the PC can see the media; direct peer-to-peer would use none of your bandwidth.
**Revisit** if your upload bandwidth limits call quality.

## ADR 7: access tokens are JWTs that are also checked against the session
**Decision.** (2026-12-03) A 15-minute HS256 JWT carrying a session-family id, verified for algorithm, signature, expiry, issuer and audience, and then checked in the database. Refresh tokens are opaque and rotating. Details: `PROTOCOL.md` section 7.
**Why.** You chose it to learn JWT properly without giving up immediate revocation. HS256 because one program both signs and verifies.
**Cost.** A signing key to protect **and** a database lookup per request. A plain random token would be simpler; a plain JWT would avoid the lookup but stay valid after logout.
**Revisit** if another service must verify tokens (then an asymmetric algorithm), or if the lookup ever matters (then cache it for a few seconds).

## ADR 6: encryption on each hop now, end-to-end later
**Decision.** DTLS-SRTP phone to server. Nothing built for end-to-end, but the SFU must go on needing only the RTP header and the first payload bytes.
**Why.** End-to-end is its own project.
**Cost.** The privacy text must say the server can see media.
**Revisit** before serving anyone who needs privacy from the operator.
**Update (2026-12-15).** The "later" has come: ADR 22 adds end-to-end encryption on top of this decision. Hop-by-hop encryption stays; it is not replaced.

## ADR 8: media tickets from the call service, in a header, with a second limit at the SFU
**Decision.** (2026-12-07) The call service makes each person's SFU ticket when a call is accepted: one call room, one participant name, 5 minutes, renewable with `call.media`. The SFU takes it from the `Authorization` header (the query form stays for the lab pages) and, with `-room-capacity 2`, refuses a third publisher name.
**Why.** The control plane decides who is in which call and the media plane only enforces it. A header keeps tickets out of URLs and logs. A second limit at the SFU means one bug in the call service cannot let a stranger in.
**Cost.** The API and the SFU must share `SFU_ROOM_SECRET`. Anyone holding a valid ticket can hand it to someone else for 5 minutes; viewers are not counted against the capacity.
**Revisit** when the two programs become one process (later in P3), and before groups.

## ADR 9: one process, and the SFU is the witness of media
**Decision.** (2026-12-07) `cmd/api` serves the media server too (only if `SFU_ROOM_SECRET` exists), and the SFU tells the call service when a person's media starts or stops: on a closed connection at once, and after 3 s with no packets. The call service ends a finished call's room. A phone's own `media.state` no longer moves the call.
**Why.** An `active` call used to have no deadline and nothing noticed a dead phone, so both people stayed busy for ever. The only party that sees the packets is the SFU, and a phone could otherwise claim "connected" while nothing flows.
**Cost.** One process: a media crash takes down calls and the API, and the lab server (`cmd/sfu`) is now a second copy of the same code. A 3 s outage makes the call show `reconnecting` for a moment. Presence is kept in memory, so after a restart both people count as gone until packets arrive (the call then recovers if they are still there).
**Revisit** if the media load needs its own machine, or before groups (presence is per person and already works for more than two).


## ADR 10: a data-only high-priority push for every new ringing call (P5)
**Decision.** When a call starts ringing, the server also sends a Firebase push (`internal/push`, behind a `Sender` interface) to the callee's one registered phone, whether or not that phone has a socket open. The message has data fields only (`type=incoming_call`, `call_id`, `caller_name`, `expires_at`), priority HIGH, and a time to live equal to the time left in the ring. It is sent once per new call (a retried `call.start` does not push again), in the background, so the caller's answer is never delayed. A token Firebase calls dead (`UNREGISTERED`, or an invalid `message.token`) is deleted; any other failure only logs a status. The key is `db/firebase-key.json`; without it the server runs and rings only phones with the app open.
**Why.** A phone whose app is closed has no socket, so only a push can wake it. A `notification` field would let Android show the message itself and skip the app, which must run to show the full-screen call screen. Sending even when a socket is open avoids trusting a socket that may be dead for up to 35 s; the app ignores a push for a call it already shows.
**Cost.** Caller's display name and the call id pass through Google. A phone with the app open may get the same call twice (the app deduplicates by `call_id`, built in 5.3). A callee with no device and no socket still rings for 45 s before `missed`; `unavailable` is not built yet.
**Revisit** if Firebase becomes unavailable (the interface lets another sender replace it), or before groups.

## ADR 11: the incoming-call screen is the app's own call screen, shown over the lock screen (P5)
**Decision.** No separate `IncomingCallActivity` and no Kotlin `FirebaseMessagingService`, unlike the drawing in `PRODUCT_DESIGN.md` section 10. The background push handler (Dart) posts a notification with a full-screen intent and a repeating ringtone; Android opens `MainActivity`, which shows itself over the lock screen only for that notification and only while there is a call. Kotlin does only what Dart cannot: lock-screen flags, the ringtone while the app is on screen, and the full-screen permission.
**Why.** A native screen would need its own copy of the login, to decline, and of the call state. The Flutter screen already has both.
**Cost.** From a closed app the screen appears only after Flutter has started (a second or two, longer in a debug build); the notification rings meanwhile.
**Revisit** if the test phones are too slow to show the screen, or a native screen is needed for other reasons.

## ADR 12: a foreground service keeps a call's camera and microphone alive (P5)
**Decision.** `CallService` (Kotlin, types camera and microphone) runs while this phone has made or accepted a call, and shows "Call in progress". It holds no media: it only tells Android the call is running. It is never started for a ringing incoming call, and only while the app is on screen. Audio focus is left to `flutter_webrtc`, which takes it when the camera opens.
**Why.** Without it Android may cut the camera and microphone once the screen is off or another app is in front, and it refuses to start such a service from the background.
**Cost.** The camera keeps sending while you use another app; the notification and Android's camera indicator are the only signs. The notification has no hang-up button.
**Revisit** if the camera should switch off when the app leaves the screen, as some calling apps do.

## ADR 13: after a restart every running call must join a new media room (P6)
**Decision.** At start, before taking requests, `cmd/api` moves each answered, unfinished call to a new `media_room` with a fresh deadline (`calls.Store.RecoverAfterRestart`).
**Why.** The SFU lives in the same process and forgets every connection. Without this an `active` call has no deadline and nothing reports its media gone, so both people stay busy for ever. A new room makes a phone drop a connection that looks healthy but leads nowhere, with no change to the app.
**Cost.** A call is silent for the length of the restart plus a few seconds. A second server on another address, sharing the database, would disturb the first one's calls; v1 runs one server.
**Revisit** if the SFU moves to its own process: calls then survive an API restart.

## ADR 14: the server can run on a free Oracle Cloud VM behind HTTPS
**Decision.** (2026-12-10) `deploy/cloud/` installs `cmd/api`, PostgreSQL and Caddy on one Ubuntu VM. HTTP stays on loopback and Caddy adds HTTPS for a free domain name. Media goes straight to the program: UDP 50000 for senders, 50001-50100 for viewers, with the VM's public address in `-public-ip`. This replaces the "Tailscale only" decision (D9) for this server; the laptop setup still works.
**Why.** Calls no longer need the laptop to be on, or Tailscale on the phones.
**Cost.** The server is on the public internet: anyone who finds the name can register (they still cannot call anyone without an invite code). There is still no TURN, so a network that blocks UDP cannot make a call. Oracle may reclaim an idle free VM, and there are no database backups.
**Revisit** before giving the address to anyone you do not know: close registration, add backups, consider TURN.

## ADR 15: group calls reuse `calls` and `call_participants` (group calls, design phase)
**Decision.** (2026-12-15) A group call is a row in `calls` with `kind = 'group'`, a `host_id`, `max_participants` (up to 10) and a `participants_version`. Its people are rows in `call_participants` with a `status` and a `seat`. The migration `0003` only adds columns, a table (`call_blocks`) and triggers. Details: `group-call/05_DATA_MODEL.md`.
**Why.** The rule "one open call per person" is one partial unique index. A second set of tables would put that rule in two places that can disagree. Adding only (never renaming) lets the previous program run on the new schema, which makes rollback safe.
**Cost.** Direct calls carry columns they do not use; the two kinds are told apart by `kind`. A trigger counts open participants under a lock on the call row, which is logic that is not visible in the Go code, so it is listed here and tested (T-DATA-03).
**Revisit** if group calls need history or features that do not fit a participant row.

## ADR 16: one uplink and one downlink with 10 fixed slots, decided by an early proof (G0)
**Decision.** (2026-12-15) Each person has one connection to send (as today) and **one** connection to receive, built once with 10 audio and 10 video receive-only slots numbered by seat (audio line k and video line 10+k). A new person only fills a free slot, so nobody renegotiates. The server keeps one bandwidth estimate and one layer allocator per receiver. If the proof G0 fails, the fallback is one connection per sender with a limit of 6 people (`group-call/04_ARCHITECTURE.md` section 4, option A).
**Why.** With one connection per other person, a 10-person call needs 9 receiving connections per phone and 90 across the call; the viewer ports (100) and the estimators would be the limit, and each estimate would fight over the same line. One downlink has one estimate, which is how the line really behaves.
**Cost.** The biggest change in the plan: new media endpoints, per-slot selectors and a client media session. It rests on two unproven things (Pion answering 20 receive lines, `flutter_webrtc` building and using them), so it has a proof gate before anything else depends on it.
**Revisit** after G0, and if a phone cannot decode three videos at once.
**Update (2026-12-15, G0 part 2).** The server half works with Pion clients and the web half works in Chrome 158: 9 people on 9 slots at full frame rate, a seat change without a new offer or track, layers switched and turned off. Open: the phone (`flutter_webrtc`). Two rules came out of it: the forward path clears the publisher's RTP header extensions, and a keyframe on a Chrome publisher takes up to about 3 s after a recent one (R-25, R-26). See `docs/group-call/reports/G0.md`.

## ADR 17: the server decides who is speaking, from the audio level in each packet
**Decision.** (2026-12-15) Phones add the RFC 6464 audio level header extension to their voice packets. The server reads it, runs one detector per call (parameters in `group-call/07_ALGORITHMS_STATE.md` section 9) and sends `call.speaking` to everyone. Opus silence suppression (DTX) is switched on to keep the packet rate down.
**Why.** The server already receives every voice packet, so no audio is decoded and nothing extra is sent. One decision for the call means everyone sees the same speaker, which phones deciding alone could not guarantee.
**Cost.** The detector's numbers are first guesses and need real voices. DTX changes the receiver's voice statistics, so the stats reader must subtract silent concealment. Muted people send nothing and so are never named.
**Revisit** if the detector flickers in real calls, or if voice must be last-N limited at larger sizes.

## ADR 18: the join link is stateless
**Decision.** (2026-12-15) The link is `https://DOMAIN/join#CALLID.TOKEN`. The token is the first 16 bytes of an HMAC of the call id and a `link_version`, with a key derived from the existing `CALL_JWT_SECRET` by domain separation. Reset raises `link_version`; off clears `link_enabled`; an ended call makes every link useless. No table and no new secret.
**Why.** Nothing to store, nothing to clean up, and the part after `#` is never sent to a server, so it is in no log. A wrong, old, switched-off or ended link gives the same `link_invalid`.
**Cost.** One link per call at a time (a reset replaces it); a link cannot be revoked for one person except by removing and blocking that person. Changing `CALL_JWT_SECRET` ends every link.
**Revisit** if per-person or expiring links are needed.

## ADR 19: which tiles are shown is one pure function with shared test vectors
**Decision.** (2026-12-15) The layout (pinned, then speaker, then join order; three tiles and "+N") is a function with no clock and no randomness inside, written once in Dart and once in TypeScript, both tested against the same `testdata/layout_vectors.json`. Time is passed in.
**Why.** The phone app and the web app must show the same tiles for the same facts, and a screen rule is the easiest thing to get subtly different in two languages. The vectors are the contract.
**Cost.** Two implementations to keep equal, and a check that the two copies of the vectors file are identical.
**Revisit** if a third client appears, or the rule needs the server's view of the screen.

## ADR 20: the server sends the whole participant list, never differences
**Decision.** (2026-12-15) Every change to who is in, who is host, or anyone's mute or camera state sends a full `call.participants` snapshot with a rising `version`. A client applies it only if its version is higher. There is no replay; a client that is unsure sends `hello` again.
**Why.** This is the existing rule "send the whole current truth" (`PROTOCOL.md`). With 10 people a snapshot is about 2 KB, and it can be repaired by the next snapshot or by `hello`, which differences cannot.
**Cost.** More bytes than differences, which does not matter at this size. A burst of changes sends several snapshots.
**Revisit** if the size per call grows well beyond 10.

## ADR 21: old apps are protected by capabilities, an app version gate and server flags
**Decision.** (2026-12-15) `hello` carries `caps`; the server answers `server_caps`. A person whose registered `app_version` is below `GROUP_MIN_APP_VERSION` cannot be invited into a group call (`update_required`), and an app without the capability is never sent a group message. Server settings `GROUP_CALLS` (master switch) and `ADMISSION_MAX_PEOPLE` (people at once, first 30) decide what runs. Group calls ship off, then on step by step (`group-call/13_RELEASE_OPS.md`).
**Why.** Phones are updated by hand, so old and new apps will meet. A flag turns a bad release off in a minute without a deploy, and the cap protects a free machine from a call it cannot carry.
**Cost.** More states to test (`13` section 7 matrix) and settings to remember; the cap is a guess until the load test replaces it.
**Revisit** when every phone is on the new app (the version gate can go) and after the load test (the cap).

## ADR 22: end-to-end encryption on top of hop-by-hop encryption
**Decision.** (2026-12-15) Keep DTLS-SRTP between each phone or browser and the server, and add per-frame encryption between the apps. Each frame is encrypted (AES-GCM) before it is cut into packets, with the first bytes of the frame left clear so the server can still find keyframes (`internal/vp8/keyframe.go`). The phone uses the `flutter_webrtc` 1.7.0 frame encryptor; the browser uses an encoded-frame transform in a Worker written to the same frame format. The call key is made by the host's app and sent to each device in an envelope sealed to that device's public key (ECDH P-256, HKDF, AES-GCM, signed by the sender device); the server only relays. A new key is made when anyone leaves, is removed or is dropped. The lock icon is drawn only from this app's own proof. Details: `group-call/16_E2EE_DESIGN.md`.
**Why.** The SFU was already built to read only RTP headers and the first payload bytes (`PRODUCT_DESIGN.md`, ADR 6), so this needs no new media server. It removes the operator and an intruder on the server from the list of people who can see picture and sound, which matters once strangers can join by link.
**Cost.** About 11 to 14 working days, a proof first (G0-e: can the phone's frame format and a browser worker match, and do RED and silence suppression still work). Exactly 30 bytes more per frame (measured in the browser, G0-e). No RED in encrypted calls, because the server cannot read RED once it is encrypted (G0-e); a new key must reach every receiver before a sender uses it. G0-e is proven for the browser only; the phone's native encryptor is still to be proven. The server still sees who is in a call, when, and when people speak (it needs the audio level). A server that substitutes public keys is caught only if people compare the security code. A first version of the plan said this was impossible; that was a mistake (P62).
**Revisit** after G0-e (a no-go means groups ship without it and ADR 6 stays in force), after the first real use, and if a client appears that cannot do frame encryption.

## ADR 23: a TCP path first, and TURN over TLS on 443 only if tests show a need
**Decision.** (2026-12-15) The media server also listens on one TCP port (ICE-TCP, `TCP_MEDIA_PORT`, off by default) for networks that block UDP; at most `MAX_TCP_PEERS` people use it, and their estimate counts at 0.6. TURN over TLS on port 443, inside `cmd/api` using the Pion TURN library already in `go.mod`, is a separate optional gate (G7a), built only if real network tests (`group-call/17_NETWORK_REACH.md` section 6) show a network that allows nothing else. If built, it relays only to the media server's own address and ports, with short-lived credentials from `CALL_JWT_SECRET`. Details: `group-call/17_NETWORK_REACH.md`.
**Why.** Every call goes through our own server, which has a public address, so NAT is not the problem; only UDP blocking is. A TCP path on the server answers that with no new program and about 3 to 4 days. TURN is more work (about 6 to 8 days) and runs into port 443 already belonging to Caddy.
**Cost.** Media over TCP is worse on a lossy line (waits for lost packets), so those people get smaller pictures. One more open port on the internet, which you must also add in the Oracle console. A network that allows only an HTTP proxy still cannot join.
**Revisit** after G0-f and G0-g (can ICE-TCP and 443 sharing be done on this VM), and after the real network tests. This replaces the "consider TURN" note in ADR 14.
