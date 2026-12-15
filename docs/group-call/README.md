# Group video call (up to 10 people): document set

This folder is everything that must exist **before the first line of group-call code is written**, in the order a
senior engineer would produce it. Nothing here is built. The existing 1:1 documents (`PRODUCT_DESIGN.md`,
`PROTOCOL.md`, `ARCHITECTURE.md`, `DECISIONS.md`, `RUNBOOK.md`) stay true for 1:1 calls; these files extend them.

Source of the requirements: `../MEETING_USE_CASES.md` (36 use cases, `UC-01` to `UC-36`, decided with you).

## The SDLC map: which document belongs to which phase

| Phase | Question it answers | Document | Status |
|---|---|---|---|
| 1. Requirements | What are we building, for whom, and how do we know it worked? | `01_PRD.md` | written |
| 1. Requirements | What exactly must each use case do? | `../MEETING_USE_CASES.md`, `02_USER_STORIES_ACCEPTANCE.md` | written |
| 1. Requirements | How fast, how many, how safe? | `03_NFR_CAPACITY.md` | written |
| 2. Design | How is it built, and why this way? | `04_ARCHITECTURE.md` | written |
| 2. Design | What is stored? | `05_DATA_MODEL.md` | written |
| 2. Design | What do the parts say to each other? | `06_PROTOCOL.md` | written |
| 2. Design | Which rules and algorithms decide behaviour? | `07_ALGORITHMS_STATE.md` | written |
| 2. Design | What do the apps contain? | `08_CLIENT_DESIGN.md` | written |
| 2. Design | What does the person see? | `09_UX_SPEC.md` | written |
| 2. Design | What can go wrong on purpose? | `10_SECURITY.md` | written |
| 2. Design | How is picture and sound hidden from the server too? | `16_E2EE_DESIGN.md` | written |
| 2. Design | How does someone on a network that blocks UDP join? | `17_NETWORK_REACH.md` | written |
| 2. Design | Why did we choose X over Y? | `../DECISIONS.md` (new ADR 15 to 23) | written |
| 3. Plan | How do we prove it works? | `11_TEST_PLAN.md` | written |
| 3. Plan | In what order, with what gates, what can fail? | `12_DELIVERY_PLAN.md` (includes the risk register) | written |
| 3. Plan | How does it reach users safely, and how is it run? | `13_RELEASE_OPS.md` | written |
| 3. Plan | How do we use Claude and other AI tools without losing control? | `14_AI_PLAYBOOK.md` | written |
| 4. Control | Is every use case designed, built and tested? | `15_TRACEABILITY.md` | written |

Documents that come **during and after** coding (not written now, because they need the code): the milestone
completion reports (one per gate, `reports/Gx.md`), the updated `RUNBOOK.md` and `PROTOCOL.md` merge, the
release notes, the load-test results, and the post-release review.

## Reading order

1. `01_PRD.md`, then `04_ARCHITECTURE.md` (the big picture, 20 minutes).
2. `07_ALGORITHMS_STATE.md` and `09_UX_SPEC.md` (the behaviour you asked for: 3 tiles, "+N", speaker, pin).
3. `12_DELIVERY_PLAN.md` (what happens in what order).
4. Everything else when you reach that milestone.

## Document rules

- One fact lives in one place. Other files link to it, they do not copy it.
- Every requirement has an id (`FR-`, `NFR-`, `UC-`), every risk an id (`R-`), every test an id (`T-`). The
  traceability matrix must have no empty cell before a milestone is called done.
- A decision that changes a document is recorded in `DECISIONS.md` first.
- Plain words. A number without a unit or a source is a bug in the document.

## The most important decisions (full reasons in `../DECISIONS.md`)

1. Group calls reuse the `calls` and `call_participants` tables, so the "busy" rule stays in one place (ADR 15).
2. Each person has **one uplink** connection and **one downlink** connection with 10 fixed slots, instead of one
   connection per other person (ADR 16). This is the biggest change and has an early proof gate (G0).
3. The server decides who is speaking from the audio it already receives (ADR 17).
4. The join link needs no table: it is a keyed hash of the call id and a version number (ADR 18).
5. Which tiles are shown is decided on the phone by one pure function with shared test vectors, so the phone app and
   the web app agree (ADR 19).
6. The server sends the **whole** participant list on every change, never differences (ADR 20).
7. Old apps keep working: group features are switched by app version and a server flag (ADR 21).
8. Picture and sound are **end-to-end encrypted** on top of the hop-by-hop encryption, so the server cannot read them. Keys are made on
   the devices and handed over in envelopes the server cannot open (ADR 22, `16`).
9. A network that blocks UDP can join over a **TCP path** on the media server. TURN over TLS on port 443 is an optional later step,
   built only if real network tests show a need (ADR 23, `17`).

## Glossary

| Word | Meaning here |
|---|---|
| Call | One row in `calls`. `kind` is `direct` (1:1) or `group` |
| Participant | One row in `call_participants`: a person invited to or inside a call |
| Seat | A number 0 to 9 given to a participant for the life of their stay; it is also their slot number |
| Host | The one participant with the powers in UC-31 to UC-34 |
| Uplink | The connection a person uses to send their camera and microphone to the server |
| Downlink | The one connection a person uses to receive everyone else, with 10 slots |
| Slot | A fixed pair (one audio, one video) on the downlink, belonging to one seat |
| Layer | One of three sizes of a person's picture: `q` small, `h` medium, `f` full |
| Tile | One person's box on the screen |
| Main tiles | The three tiles on the main screen |
| Overflow | The "+N others" tile |
| Dominant speaker | The one person the server says is speaking most clearly now |
| Gate | A milestone exit check with numbers; the next milestone does not start until it is passed |


## Needs your confirmation (before G1 starts)

Two kinds of items: choices I made for you (change them now, cheaply) and facts nobody knows yet (a gate will decide).

| # | Item | What I assumed | Who or what settles it |
|---|---|---|---|
| 1 | Anyone in the call can add a person; only the host shares the link, removes, ends for everyone | as written in `MEETING_USE_CASES.md` | you |
| 2 | The host cannot mute others | you did not ask for it | you |
| 3 | A link joins people straight in, no waiting room; the host can switch it off or replace it | `01` O-2: a link is valid until the call ends | you |
| 4 | When the host leaves, the person present longest becomes host | `07` section 2 | you |
| 5 | Server-wide cap of 30 people at once | `01` O-1; a guess from one 1:1 measurement | the load test (G7) |
| 6 | One downlink with 10 slots is possible with Pion and `flutter_webrtc` | the central design bet (ADR 16) | the G0 proof; if it fails, groups are limited to 6 people. **Proven on the server, in Chrome and on one phone (2026-12-15): 9 pictures at once, `mid` order, layers on and off; a second phone (Redmi Note 8) also passed, with caveats (9 tiles at its limit, layers pad when off: `reports/G0.md` findings 28 to 31); a third phone and battery on an unplugged phone are still open; the release build costs 108 to 192% of one core for 3 to 9 tiles** |
| 7 | All people shows up to 6 videos at the small size | `01` O-4 | measured on a real phone (G5) |
| 8 | A person with no display name is shown by username | `01` O-3 | you |
| 9 | The effort estimate: about 69 to 87 focused days (75 to 95 if TURN on port 443 is built), plus or minus 40%. It was 52 to 66 before end-to-end encryption and the TCP path | `12` section 2 | G0 shrinks the biggest uncertainty |
| 10 | The cloud load test runs only with your go-ahead | `11` section 4, `13` R3 | you |
| 11 | 1:1 calls are end-to-end encrypted too, and the security code screen is in the first release (`16` section 9, E-1 and E-2) | both yes | you |
| 12 | An end-to-end encrypted call may be joined by link, shown "not verified" (E-3); encryption is on for every new call when both apps support it (E-4) | both yes | you |
| 13 | Phone and browser can use one frame format for encryption | the plugin's own format, browser written to match | the G0-e proof; if it fails, groups ship without E2EE for now. **Proven on both sides (2026-12-15): the browser worker and the phone's native encryptor decrypt each other** (one phone, debug build; a second phone model and a release build are still to try) |
| 14 | TCP path on port 7881; TURN over TLS on 443 only after the real tests in `17` section 6 | as written | the G0-f and G0-g proofs, and you |
| 15 | You add the Oracle console entry for the new TCP port (my scripts cannot and must not) | `13` section 14, step R6 | you |

## How to start

1. Read the table above and tell me which of items 1 to 4, 8 you want changed (the rest are measured, not chosen).
2. I add ADRs 15 to 23 to `../DECISIONS.md` (done with this set) and you commit the documents.
3. Start **G0** (six to seven days of throw-away proofs, now including the encryption and TCP proofs). Nothing else is built before its report says go or no-go.
4. G1 (database, rules and messages, no media) can run beside G0.
