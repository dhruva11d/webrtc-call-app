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
