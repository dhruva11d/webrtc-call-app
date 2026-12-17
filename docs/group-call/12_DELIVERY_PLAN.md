# 12 Delivery plan, gates and risks

How the work is cut up, in what order, and what must be true before the next step. Same habit as the 1:1 product
(`../PRODUCT_DESIGN.md` section 15): each step ends with a **gate** with numbers.

## 1. Working agreement
- You decide scope and accept gates. I do the work and give evidence (`CLAUDE.md` rule 4). You make the commits
  (`CLAUDE.md` memory: "I give commit messages, you commit").
- Three repositories, one branch per milestone in each: `group/G2-media-downlink` and so on. A milestone merges when
  its gate is passed.
- Tests come first (red), then code (green), then the break check (`11` section 8).
- Nothing is deployed until you say so; the deploy commands are given to you.
- A change to scope, a use case or a decision is written in the documents and the traceability matrix **before** it is
  coded (change control, section 7).

## 2. Milestones

| Gate | Name | What is built | Exit numbers (all must hold) | Size* |
|---|---|---|---|---|
| **G0** | Proofs | Throwaway spikes: (a) Pion answers an offer of 10 audio + 10 video receive-only m-lines and sends a different source in each; (b) `flutter_webrtc` 1.7.0 builds that offer, maps tracks by `mid`, shows 3 to 9 videos, and turns simulcast encodings on and off; same in Chrome; (c) the audio level extension is read on the server; (d) Opus silence suppression with redundant audio; (e) E2EE: a phone and a browser exchange frame-encrypted video through the server, keyframes are still found, layers still switch, RED and DTX behave, and the exact frame format is written down (`16`); (f) ICE-TCP with Pion, Chrome and the phone (`17`); (g) only if TURN is wanted: sharing port 443 with Caddy and the same-machine path on Oracle | A spike report with a go or no-go on option B (`04` section 4), on E2EE (`16`) and on the TCP path (`17`); T-MEDIA-01 passes on the lab page; T-AUD-01 first result | 6 to 7 days (was 3 to 4) |
| **G1** | Foundation (no media) | Migration `0003`; group store (start, accept, invite, join, leave, drop, host handover, seats, blocks); admission cap; sweeper rules; protocol messages with capabilities; snapshot with version; contract fixtures; detectors M24 to M28 | T-DATA, T-STORE, T-PROTO, T-COMP-01/02, T-SEC-05 green; `validate.js` clean; 1:1 regression green | 6 to 8 days |
| **G2** | Media topology | Downlink with 10 slots; `simulcast-down`, `simulcast-want` (basic); group tickets; room capacity 10; per-participant presence; restart recovery for groups; headless clients | T-MEDIA-01/02/05, T-STORE-08, T-SEC-02 green; lab page shows 10 people | 7 to 9 days |
| **G2a** | TCP path (ICE-TCP) | A TCP media port on the server (`TCP_MEDIA_PORT`); TCP candidates; allocator factor 0.6 for TCP viewers; `MAX_TCP_PEERS`; `path` in the stats line and the "Limited network" banner; firewall rule (the Oracle console entry is yours to add) | T-NET-01, T-NET-02, T-NET-03 green; a call connects with UDP blocked on this PC | 3 to 4 days |
| **G3** | Speaker, allocator, gating | Audio level extension; detector; `call.speaking`; the allocator; layer gating and `media.layers`; silence suppression | T-SPK, T-ALLOC, T-MEDIA-03, T-AUD-01 green; speaker delay under 1 s | 5 to 6 days |
| **G4** | Web app | Pure modules (layout, participants, tracker, want); group screens; join page; e2e | T-LAY-01/02, T-E2E-01 to 06, T-COMP-04, T-SEC-09 green; web deployed to Vercel only on your word | 8 to 10 days |
| **G5** | Android app | The same modules in Dart; screens; foreground service changes; push for groups; device tests | T-LAY-01/02 (Dart), device walkthrough steps 1 to 5 pass on 2 phones | 10 to 12 days |
| **G6** | Host and link | Remove, end for all, handover, link (make, reset, off), join by link on both apps, App Link | T-STORE-05, T-LINK-01, T-SEC-01/03/04/07/08/10, T-HOST-02, T-E2E-07/08 green; walkthrough steps 6, 7, 10 | 5 to 6 days |
| **G6a** | End-to-end encryption | Migration `0005`; device keys; key relay messages; key leader, epochs and rekey on leave, remove and drop; frame encryption in both apps; lock states, "Can't decrypt", security code and key-change warning; flag `E2EE_CALLS`; detector M30 | T-E2EE-01 to T-E2EE-10 green; phone and browser decrypt each other; a removed person cannot decrypt later frames; each of `10` K1 to K7 has a passing test; your own read of the key-handling code | 11 to 14 days |
| **G7** | Hardening | The load tool; load and chaos runs; tuning of speaker, allocator and the cap from measurements; security review; accessibility; stats polish | T-LOAD-01..06, T-CHAOS-01..03, T-SEC-06, T-DEV-02/03, T-A11Y-01; NFR table in `03` filled with measured numbers | 6 to 8 days |
| **G7a** | TURN over TLS on 443 (optional) | Only if the tests in `17` section 6 show a network you care about: TURN inside `cmd/api`, restricted relay, short credentials, port 443 shared with Caddy, `ice_servers` in the media block | T-NET-04, T-NET-05, T-NET-06 green; the web page and the relay both work on 443 | 6 to 8 days |
| **G8** | Release | Deploy rehearsal and rollback rehearsal; canary with you; old-APK check; documents merged (`RUNBOOK.md`, `PROTOCOL.md`); release notes | T-OPS-01, T-COMP-03, walkthrough all steps; PRD release criteria (`01` section 11) all ticked | 2 to 3 days |

**G0 status (2026-12-15, `reports/G0.md`):** done for the server (Pion with Pion clients) and for Chrome: G0-a, G0-b web, G0-c, G0-d, G0-f.
G0-e is done on both sides: web (the browser format, the clear bytes, 30 bytes, keyframes, layers, DTX, RED, rekey) and **phone (go, 2026-12-15: the plugin's native encryptor and the browser worker decrypt each other, both directions)**; `reports/G0.md`.
**G0-b is done on the phone too (go, 2026-12-15): the 20-line offer, `mid` order, 9 pictures at once at 15 pictures/s each, and layers turned off and on with `setParameters`** (`reports/G0.md`).
Release build measured: 108, 158 and 192% of one core for 3, 6 and 9 tiles, about 15% per tile (finding 26).
A second phone (Redmi Note 8) repeated G0-b and G0-e: it works, with a hardware decoder, 9 tiles at its limit and layers that start late and pad when off (findings 28 to 31).
Open: G0-f on a real network, a third phone model, battery on an unplugged phone, and G0-g (optional). G6a is no longer blocked by the frame-format proof.

**G1 status (2026-12-15):** item 1 (migration `0003` and its tests) is done: `0003_group_calls.sql` as drafted in `05`, T-DATA-01, 02, 03 green with a break check, the 1:1 packages (`calls`, `auth`, `events`) green on the new schema.
Item 2 (store: start group) is done: `Store.StartGroup` in `internal/calls/group.go`; the 1:1 sweeper and restart recovery now skip group calls (`kind = 'direct'`); 11 new tests plus break checks (no `ON CONFLICT`, no id order, no `kind` guard).
Item 3 (accept and decline) is done: `AcceptGroup` and `DeclineGroup` in `internal/calls/group.go`; the 1:1 `transition` now has `kind = 'direct'`.
Item 4 (invite and upgrade) is done: `Store.Invite` in `internal/calls/group.go`, migration `0004_reopen_rules.sql` (a reopen obeys the limit), `group_invite_test.go`. Carried to later items: the block list is not read by invite yet (G6, AC-12-4: a host's add lifts a block); admission cap on invite (item 7); `update_required` (item 11); rate limit 10 per minute and the message and error mapping `ErrCallFull` to `call_full`, `ErrInvalid` to `bad_request` (item 9); a person in an upgraded call gets no answer from `Open` or `Get` until the snapshot (item 10).
Item 5 (leave, drop, host handover) is done: `Store.Leave`, `Store.DropIfLost` (the sweeper's primitive: it checks 30 s of lost media again under the call lock), `endGroup`, `group_leave_test.go`, and the random test `group_property_test.go` (3 seeds x 340 steps; I1 to I10, seats, version once per change; it fails if it does not reach handovers, drops, upgrades and ended calls). Migration numbers: G1 took `0004` (reopen rules), so G6a's E2EE migration is `0005`.
Item 6 (seats): `lowestFreeSeat`, the one place a seat is chosen, checked against a model. Item 7 (admission): `Store.MaxPeople` (0 = no cap; wiring `ADMISSION_MAX_PEOPLE` to it is item 9), `ErrServerBusy`, one advisory lock for every transaction that adds people, an exact count of open rows after the rows are added, in `StartGroup`, `Invite` and the 1:1 `Start`. Item 8 (sweeper rules): `Store.ExpireGroups` with `MissInvite`, `DropIfLost`, `EndIfAlone` (30 s before anyone joined, ended `missed`; 60 s afterwards, ended `completed`; not while a ring is out) and `EndIfTooOld` (8 hours); `alone_since` is kept by the transactions that change who is joined (`settleAlone`). The 7 h 50 min warning is a message and belongs to item 9. Wiring `ExpireGroups` into the one-second sweeper loop is item 9.
Item 9 (messages and `hello` capabilities) is done: `internal/events/group.go` (start with `to_user_ids`, invite, leave, group accept, decline, cancel, received), `caps` in `hello` kept on the socket, `Hub.SendGroup` (never reaches an app without `group`), `server_caps`, the error codes `call_full`, `server_busy`, `wrong_kind`, `unavailable`, `too_many_invitees`, `update_required`, rate limits (invite 10 a minute, group start 5 a minute), `ExpireGroups` inside the one-second sweeper with a personal message for each person who is out, and the flags `GROUP_CALLS`, `GROUP_MIN_APP_VERSION`, `ADMISSION_MAX_PEOPLE` in `cmd/api`. Item 10 (snapshot and version): `Store.Snapshot`, `OpenGroup`, `call.participants` after every change, the same object in `hello.ok.open_call` and in `GET /v1/calls/{id}`. Item 11: `update_required` (online without `group`, or a registered app below `GROUP_MIN_APP_VERSION`; strangers are never checked). Item 12: `testdata/protocol/direct_call.log.json` (recorded on `49e07e7`) and `testdata/protocol/group/*.json`. Item 13: detectors M24 to M28 with fixtures. Item 14: `docs/PROTOCOL.md` section 10. Not in G1 (later phases): the 7 h 50 min warning message, `call.media` for groups (G2), `not_in_call` (non-members get `not_found`), the host-only messages and the block list (G6). **G1 is complete once the full `node quality/validate.js` is clean.**

**G2 status (2026-12-16):** items 1 to 8 are built: `internal/simulcast/downlink.go` (10 slots, `simulcast-down`, `simulcast-want`, seats), group tickets and per-person presence (`internal/events/group.go`, `internal/calls/group_media.go`), restart recovery, headless people in the tests, and the lab page `web/group-lab.html` (checked in headless Chrome on this PC: video and voice from 9 of 9 after about 8 s). Exit tests T-MEDIA-01, 02, 05, T-STORE-08 and T-SEC-02 are green, also T-MEDIA-06, the G2 part of 07, and T-E2EE-01; the SFU and events packages pass with `go test -race`. Not done here: nothing was run on a phone, over a real network or on the server; the web and Android apps do not use the downlink yet (G4, G5). After an upgrade from 1:1 an app must open the downlink and close its old viewer connection.

**G3 status (2026-12-16):** built with reduced tests, on the owner's word: speaker detector (`internal/speaker`), allocator (`internal/alloc`), layer need and the room tick (`internal/simulcast/group_tick.go`), `call.speaking` and `media.layers` (`internal/events/group_live.go`). Not built: silence suppression, the forwarding-delay rule of `07` section 5, tuning with real voices. Not checked: a real line with loss or little room.

**G4 status (2026-12-16):** built in the web project: the layout engine (the ten vectors are `testdata/layout_vectors.json`), group controller, media engine, screens (ring, three tiles and "+N", all people, pin, add person, leave), start from the home page, and the upgrade of a 1:1 call. Checked with `npm run e2e:group` (five Chrome users on a local server) and `npm run e2e` (1:1). Not built: join page (with G6), own-picture drag, join and leave sounds, accessibility pass. Not checked: other browsers, a phone browser, a real network. Not deployed.

**G5 status (2026-12-16):** built in the Android project: the same layout rule and vectors, group state and media, screens (ring, three tiles and "+N", all people, pin, add person, leave), start from the home page, the upgrade of a 1:1 call, and ringing, lock screen and call service for group calls. A group ring uses the same push as a 1:1 call. Checked with `flutter analyze` and `flutter test` (fake server and fake media). Not built: statistics panel on the group screen, join link (G6). Not checked: a real phone, so no video or sound has been seen or heard in a group call on Android.

**G6 status (2026-12-16):** built with reduced tests: remove, end for all, host handover (from G1), the join link (make, new, off) and join by link, on the server, web and Android; a removed person cannot use the link again. The five-browser test covers join by link, remove and end for all. Not built: `POST /v1/calls/{id}/preview`, App Link, a block list the user can see or edit. Not checked: a real phone.

**G2a status (2026-12-16):** built: the TCP media port (off by default), the limit of people on it, small pictures for a TCP viewer, the path in the statistics and the banner in the web and Android apps, the deploy setting. Checked with a headless TCP-only client (T-NET-01, 02) and with five Chrome users whose UDP addresses were removed from the SDP. Not checked: a real firewall (T-NET-03), a phone on TCP, delay on a lossy line, the Oracle rule. A refused person sees an ordinary connection failure, not "Network too restricted".

**G6a status (2026-12-16):** built, off by default (`E2EE_CALLS`): migration `0005`, device keys, key relay, key leader, epochs and rekey, frame encryption in the web and Android apps, lock states, security code and key-change warning. Checked: Go tests with a database, web unit tests, Android unit tests, five Chrome users with encryption on, and the Android app on an emulator against Chrome (1:1 both directions with voice and video, a group of three, a rekey). Not checked: a real phone, a release APK, CPU and battery, loss and delay with encryption, two phones together. Open: the security review and your own read of the key-handling code (`16` section 8, rule 4), and the metrics of `13` section 14.

**G7 status (2026-12-17, `reports/G7.md`):** done on the development PC: load tool (`tools/groupload`), T-LOAD-01, 02, 04, 05, T-SEC-06, T-A11Y-01, T-CHAOS-01 with 5 browsers, the loss half of T-CHAOS-03. Fixed: voice lost after a reconnect (P114), resend memory (P113), key replay after a reload (P112). Open: the phone tests, the load run on the real server, the 60-minute soak.

*Size is **focused working days with AI help, plus or minus 40%**. It is the least certain number in this plan. About
69 to 87 days in total with end-to-end encryption and the TCP path (75 to 95 if TURN over TLS on 443 is also built); at part-time pace that is roughly 14 to 18 calendar weeks. Before ADR 22 and 23 it was 52 to 66. G0 exists to shrink the
uncertainty of G2 early.

## 3. Order and what can run together
```
G0 --------------------------+
G1 (independent of media) ---+--> G2 --> G3 --> G4 (web) ----+--> G6 --> G7 --> G8
                                                  \--> G5 (phone, overlaps G4) -/
```
- G1 can start while G0 runs: it has no media in it.
- The critical path is G0 -> G2 -> G3 -> G5 -> G7. Anything that delays the downlink delays the release.
- G4 (web) comes before G5 (phone): the browser is faster to iterate on and proves the rules first.
- G2a (TCP path) follows G2 because it needs the media endpoints. G6a (E2EE) follows G6 because rekey needs remove, leave and host
  handover. G7a is optional and starts only after you have read the network tests (`17` section 6).
- If G0-e fails (no common frame format between phone and browser), groups ship **without** E2EE and ADR 6 stays in force until it
  is solved; nothing else in the plan changes.
- If G0 says no to option B, G2 changes to the fallback (option A, 6 people) and the plan above shrinks by about 4
  days in G2 and keeps the rest.

## 4. Work breakdown (what each gate contains, so it can become task briefs)
- **G1:** 1 migration and its tests; 2 store: start group; 3 accept and decline; 4 invite and upgrade; 5 leave, drop and
  handover; 6 seats; 7 admission; 8 sweeper rules; 9 messages and `hello` capabilities; 10 snapshot and version; 11
  `update_required`; 12 contract fixtures; 13 detectors; 14 documents merged into `PROTOCOL.md` draft.
- **G2:** 1 downlink handler and slot answer; 2 per-slot selectors; 3 `simulcast-want` (basic: tiers to layers); 4 tickets
  and `watch`; 5 capacity and presence per participant; 6 recovery; 7 headless client helper; 8 lab page.
- **G3:** 1 extension registration and parsing; 2 detector and tests; 3 `call.speaking`; 4 allocator; 5 gating and
  `media.layers`; 6 silence suppression flag; 7 stats change for suppression.
- **G4:** 1 pure modules and vectors; 2 media session with the downlink; 3 screens; 4 pin, All people, self view; 5 add
  person and join page; 6 e2e; 7 accessibility pass.
- **G5:** 1 Dart pure modules; 2 media session; 3 screens; 4 service and notification; 5 push for groups; 6 device runs.
- **G6:** 1 host messages; 2 handover; 3 link; 4 both clients' host UI; 5 App Link; 6 security tests.
- **G7:** 1 load tool; 2 runs and numbers; 3 tuning; 4 chaos; 5 review and fixes; 6 accessibility; 7 report.
- **G2a:** 1 TCP mux and candidates; 2 allocator factor and the TCP cap; 3 path stat and banner; 4 firewall rule and the Oracle step; 5 tests.
- **G6a:** 1 migration `0005` and key endpoints; 2 key relay messages; 3 identity keys and envelope code with vectors (Go, Dart, TS); 4 key
  leader, epochs, rekey; 5 frame encryption wiring (phone, then browser); 6 lock states and the security code screen; 7 tests, break checks, detector M30.
- **G7a:** 1 spike result review; 2 TURN inside `cmd/api`; 3 credentials and restrictions; 4 port 443 sharing; 5 clients pass `ice_servers`; 6 tests.
- **G8:** 1 rehearsal; 2 canary; 3 docs; 4 release.

## 5. Definition of ready (a task may start only if)
- It has a task brief (goal, files, rules, acceptance tests, what not to touch) (`14`).
- Its documents are current and the traceability rows exist.
- The tests that will prove it are named.

## 6. Definition of done (a task is done only if)
- Tests written first, now green; the break check was done.
- `node quality/validate.js` has 0 errors and 0 warnings.
- Evidence is written down: what was run, what was not run, what proves it.
- Documents updated; `quality/MISTAKES.md` updated for any mistake; traceability rows filled.
- A second review pass was done by a different run (`14` section 5).
- No secret in code, logs or the chat.

## 7. Change control
A change to a use case or requirement: edit `MEETING_USE_CASES.md` and `01_PRD.md`, add or change the `AC`, update
`15_TRACEABILITY.md`, and add an ADR if a decision changes. Only then code. A change that grows the plan by more than
2 days is shown to you first with the new total.

## 8. Reports
Each gate ends with `reports/Gx.md` (short): what was built, tests run, numbers measured against the gate, what was not
run, mistakes found, risks that changed, and the commit messages for you.

## 9. Risk register
Likelihood and impact: L low, M medium, H high. "Early signal" is what tells us first.

| Id | Risk | L | I | Mitigation | Early signal |
|---|---|---|---|---|---|
| R-01 | The free server cannot carry 10 people (CPU over 70%) | M | H | silence suppression, gating, last-N, fewer main tiles, lower limit, bigger machine (`03` section 4) | G3 headless numbers, G7 load |
| R-02 | One downlink with 10 slots does not work in Pion or in the clients | M | H | G0 proof first; fallback option A with 6 people | G0 |
| R-03 | `flutter_webrtc` 1.7.0 lacks a needed call (many transceivers, `setParameters`, renderers on weak phones) | M | H | G0 proof; small native patch in the plugin fork if needed; fewer slots as last resort | G0 |
| R-04 | Pion behaviour differs from expectations (answers, SRTP cost, header extensions) | M | M | spikes; read the library source for the version in `go.mod` (do not assume) | G0, G2 |
| R-05 | A weak browser or phone upload collapses (seen on 2026-12-15) | H | M | gating, starved-layer rule (done), `upload estimate` line | any call |
| R-06 | Speaker detection flickers or misses | M | M | parameters in one table, real voice tests, configurable | G3 |
| R-07 | Phone heat and battery with 3 decoders and 3-layer encoding | M | M | gating cuts encoding; measure; if bad, 2 layers on phones | G5 |
| R-08 | Silence suppression changes the voice statistics or cuts speech starts | L | M | stats subtract silent concealment; T-AUD-01; flag to turn it off | G0, G3 |
| R-09 | Scope creep toward "all of Teams" | H | M | PRD non-goals, change control (section 7) | any new request |
| R-10 | The migration damages data | L | H | additive only; T-DATA-01/02; backup before the deploy | G1 |
| R-11 | An old app stops working | L | H | capabilities, T-COMP-01/02/03; flag off | G1, G8 |
| R-12 | App Links do not verify (certificate, domain file) | M | L | pasted-link box; test early on a phone | G6 |
| R-13 | Oracle reclaims or limits the free VM | M | H | repeatable deploy script (exists), database backup routine (add in `13`), runbook | any time |
| R-14 | A defect ships because one person and one AI did everything | M | H | gates, second review pass, tests first, security review, canary | every gate |
| R-15 | Long AI sessions lose context and drift | H | M | documents are the source of truth; task briefs; one milestone per session; gate reports (`14`) | repeated mistakes |
| R-16 | The browser page (Vercel) and the server disagree on origins or paths | M | L | the two new paths are added to `vercel.json` and the Caddyfile in G4; e2e on the real page | G4 |
| R-17 | Calls with strangers via links (abuse) | L | M | host controls, link reset, rate limits, block list | after release |
| R-18 | Phone and browser frame formats do not interoperate | M | H | G0-e before anything else is built; use the plugin's format on the browser side; if no common format, groups ship without E2EE (ADR 6 stays). **Result: the formats match (web and phone half), so the risk is lowered to L; what is left is a second phone model and a release build** | G0-e |
| R-19 | RED or silence suppression break under frame encryption | M | M | G0-e web: silence suppression and audio level are fine; **RED cannot be converted per viewer** (the server cannot read it), so E2EE calls run without RED and rely on NACK (decision E-5); the phone sends no RED anyway and plays Chrome's encrypted RED; silence suppression works on the phone under encryption; revisit on a lossy network | G0-e |
| R-20 | Keys lost or wrong in a rekey race: black tiles | M | M | 10 s overlap, key request retry, T-E2EE-04/05, chaos test with leaves during joins | G6a |
| R-21 | The TCP path hurts quality or the server | M | L | factor 0.6, `MAX_TCP_PEERS`, `path` metric, alert on TCP share | G2a |
| R-22 | Port 443 cannot be shared with Caddy, or the same-machine relay path fails on Oracle | M | M | G0-g; L2 is optional | G0 |
| R-23 | People read the lock as stronger than it is (a lying server) | L | M | the lock comes only from this app's proof; security code; plain words in the privacy text | G6a |
| R-24 | Home-made or wrongly used cryptography | L | H | platform primitives only, shared vectors, security review and your read before G6a passes (`14`) | G6a |
| R-25 | A Chrome publisher ignores a keyframe request that comes soon after the previous one; a server that asks once then waits about 3 s for the viewer's own retry (measured in G0-b) | H | M | the server repeats the request every 300 ms until the keyframe arrives, for up to about 2 s (measured: 0.4 s instead of 3 s); keep the 1.5 s gap only for requests that come from viewers; T-MEDIA-08; check the 1:1 path and the phone | G2, G3 |
| R-26 | Forwarding a publisher's RTP header extensions to a viewer with many lines stops reception after about 2 s (measured in G0-b) | M | H | the forward path clears every publisher extension; T-MEDIA-06 | G2 |
| R-27 | Chrome pads the top layer with packets that have no payload (96% of its packets with synthetic video, 55% with the fake camera); they fake a live layer and waste downlink. The phone's top layer also sent only padding for about 10 s at the start in one run, and sends nothing at all when turned off | M | M | ignore packets without payload in the liveness and rate checks and do not forward them; follow `media.layers`, not the packets, for "off"; T-MEDIA-07, T-MEDIA-09; measure with a real camera | G2, G3 |
| R-28 | A new key reaches a receiver after a sender started using it: frozen picture for the whole delay and at least about 3 s | M | M | make before break: install epoch+1 at once, use it after `KEY_SWITCH_DELAY` (1 s, decision E-6); key request retry; T-E2EE-04/05 measure the longest frame gap | G6a |
| R-29 | A tile built before its stream is attached draws nothing (the plugin's `RTCVideoView` reads `renderVideo` only when built), while every statistic looks fine; found in G0-b phone | M | M | wrap each tile in a `ValueListenableBuilder` on its renderer; T-LAY-04 checks the drawn tile on a device | G5 |
