# 04 Architecture (high-level design)

Extends `../ARCHITECTURE.md` and `../PRODUCT_DESIGN.md`. Read those for the 1:1 system. This file only says what
changes for groups and why. Decisions are numbered ADR 15 to 23 in `../DECISIONS.md`.

## 1. What exists today (the starting point)
- One Go program (`cmd/api`): HTTP API, one WebSocket per user (`/v1/events`), the call state machine in PostgreSQL
  (`internal/calls`), push (`internal/push`), and the media server (`internal/simulcast`) in the same process.
- A call has two `call_participants` rows. The partial unique index `one_open_call_per_user` is the "busy" rule.
- Media: every person publishes **three sizes** (`q`, `h`, `f`) on one **uplink** connection. Every viewer opens one
  extra connection **per publisher** to watch them (`/simulcast-sub?from=NAME`), each using its own UDP port from the
  range 50001 to 50100 and its own bandwidth estimator.
- Access: the call service signs a ticket per person (`pub~sub`, 5 minutes, one room, one name). The media server
  refuses a third publisher name (`SetRoomCapacity(2)`).
- Recovery: `RecoverAfterRestart` moves running calls to a new media room; the media server reports who is sending
  (presence), and the call service reacts.

## 2. Design principles (new ones in bold)
1. The server is the only authority on who is in a call, who is host and who is speaking.
2. The state lives in PostgreSQL and changes conditionally; the invariants are also enforced by the database.
3. After any doubt the server sends the **whole current truth**, never differences (ADR 20).
4. **One pure function decides what the screen shows**, with shared test vectors (ADR 19).
5. **The server spends bandwidth only on what a person can see** (picture size by tile, layer gating).
6. **The media server decides nothing about membership**; it only enforces tickets and reports presence.
7. **Nothing breaks for old apps** (ADR 21).

## 3. The parts and what changes in each

```
                      +-------------------- one Go process (cmd/api) --------------------+
 phone / web  --WS--> | events: hub, sockets, messages  <-->  calls: store (PostgreSQL)   |
      |               |        |                                 ^  host, seats, links   |
      |               |   admission (server cap)  <--------------+                       |
      |               |        v                                                         |
      +--HTTP+UDP---> | simulcast (media): UPLINK per person | DOWNLINK per person       |
                      |   presence, audio level -> speaker detector -> events            |
                      |   allocator (per downlink)  <- "want" list from the client       |
                      |   layer gating -> tells senders which layers to send             |
                      +------------------------------------------------------------------+
```

| Package | Change |
|---|---|
| `internal/calls` | Group calls: `kind`, host, seats, statuses, invites, blocks, link version; every group action is one transaction with the call row locked (`05`) |
| `internal/events` | New messages (`06`); broadcast to all participants; participant snapshot with a version; speaker messages; capability handling in `hello` |
| `internal/simulcast` | **Downlink with 10 slots**, audio level reading, dominant speaker detector, per-downlink allocator, layer gating, room capacity 10 |
| `internal/adapt` | `BWEAdapter` becomes the per-tile step logic inside the allocator (same hysteresis rules) |
| `internal/mediatoken` / `roomauth` | Ticket allows publishing as one name and watching all names of the room; unchanged format |
| `internal/calllink` (new) | Make and check the join link token (keyed hash) |
| `internal/admission` (new) | The server-wide people cap and the refusal before ringing |
| `internal/push` | `incoming_call` gains `kind` and `others_count`; `cancel_call` unchanged |
| `internal/httpapi` | New rate limits (invites, link joins) |
| Android app / web app | Group screens, layout engine, slot-based media session (`08`, `09`) |

## 4. The key decision: how a person receives nine others (ADR 16)

| | A. One connection per other person (what exists) | B. One downlink connection with 10 fixed slots (chosen) |
|---|---|---|
| Connections per person at 10 people | 1 up + 9 down = 10 | 1 up + 1 down = 2 |
| UDP ports used on the server | `N x (N - 1)` = 90 | `N` = 10 |
| Bandwidth estimate | 9 independent estimators, each thinks it owns the whole line; nobody controls the sum | **one estimator, one allocator** that shares the line across tiles |
| Phone cost | 9 ICE and DTLS sessions, 9 receivers | 1 of each |
| Code change | none for the media path; clients open many connections | media server and both clients change; one connection setup |
| Risk | the sum of the estimates can exceed the line, causing the freezes you saw | Pion handling many outgoing tracks on one connection must be proven (G0) |
| Server work per packet | same | same |

**Decision:** B, because only B can share a limited line across tiles, and it uses 2 connections per person instead
of 10. **Gate G0** proves it in a throwaway spike before anything else is built. If G0 fails, fall back to A for
the first release with a lower limit (6 people, 30 ports) and keep B as the next step. The rest of the design (data,
protocol, layout, host, link) is the same for A and B; only `04` sections 5 and 6 and `08` section 4 differ.

## 5. The downlink in detail (option B)

**Shape.** The client creates the downlink connection once, when it joins, with a fixed offer of **10 audio and 10
video receive-only transceivers**, named by order: slot 0 to slot 9. The server answers once. There is **no
renegotiation** while the call runs.

**Slot = seat.** Each participant has a `seat` (0 to 9, `05`). Slot *k* always carries the person in seat *k*. Seat
numbers are the same for everyone, so there is no per-person mapping table: my own slot is simply unused.
The client learns who sits where from the participant snapshot (`06`).

**What flows in a slot.** The server keeps, for each downlink and each slot, one `selector` (the existing code that
picks a layer, waits for a keyframe, and rewrites sequence numbers so the stream stays continuous). A layer change
or a person leaving does not change the connection; the selector simply points at another source or at nothing.
When a seat is reused by a new person, the selector starts clean and waits for that person's keyframe.

**Voice.** Every slot's audio track carries that person's voice (redundant Opus, as now). With the last-N lever
(ADR 17) silent seats carry nothing.

**Estimator and allocator.** The downlink has one bandwidth estimator (as each viewer connection has today). Each
time the estimate or the client's "want" list changes, the allocator (`07` section 5) chooses a layer per slot.

**Client control.** The client sends a small "want" list: for each person, `main`, `grid` or `hidden`, plus which one
is pinned. This replaces `/simulcast-select`. It travels on the HTTP media endpoint with the ticket
(`POST /simulcast-want`, `06` section 5).

**Client side.** `MediaSession` keeps one uplink and one downlink. It maps incoming tracks to people by slot
(the track's `mid`, which the client chose) and shows or hides them.

## 6. Layer gating: do not send what nobody sees (ADR 16)
The server computes, for each publisher, the largest layer any viewer wants now (`need`). It tells the publisher
`media.layers {need: ["q","h"]}` (`06`). The publisher switches off the other layers (`RTCRtpSender.setParameters`
`active: false`). It takes about 1 s to follow a change; a keyframe is requested when a layer is switched on again. (Phone, G0-b: `setParameters` returned in under 125 ms, an off layer sent no packet at all, and a layer
switched on sent a key frame by itself 0.1 to 0.25 s later. Chrome pads an off layer instead of going silent, so the server follows its own `media.layers` messages, not the packets: T-MEDIA-09.)
Effects: the browser upload you saw collapse is smaller, and the server input falls by about 55% (`03`).
This is also what makes the "browser sends only the small picture" case a normal, handled state instead of a stall.

## 7. Who is speaking (ADR 17)
A sender puts an audio level on every audio packet if the header extension
`urn:ietf:params:rtp-hdrext:ssrc-audio-level` (RFC 6464) is negotiated. Today the server does not ask for it (no
trace of it in the code), so the work is: register the extension in the media engine, read it in `forwardAudio`,
and feed a small detector (`07` section 3). The detector publishes `call.speaking` (the dominant speaker and the set
of people speaking) only when it changes. Muted people send no audio and are never named.

**G0 findings that change the work (2026-12-15, `reports/G0.md`):**
- The media server answers only the header extensions it has registered, so `urn:ietf:params:rtp-hdrext:ssrc-audio-level` must be added to the media
  engine in `internal/rtc/api.go` and `internal/bwe/rig.go` (G3); until then the answer drops it and no level can be read.
- Chrome sends the level on every audio packet (728 of 728), but its "voice" flag is on for every packet too, even silent ones (478 of 478), unless
  silence suppression is on. The detector must decide from the level value (`07` section 3).
- **The forward path must clear every RTP header extension of the publisher's packet** before it writes to a viewer. With the extensions kept, a Chrome
  viewer with 20 lines received for about 2 s and then nothing, although the connection stayed up and the server kept writing (T-MEDIA-06). The
  1:1 path copies the packet and has no code that clears them (searched `internal/simulcast`, `internal/rtc`, `internal/bwe`); it works today most
  likely because the line numbers happen to match. Which extension does the harm was not isolated.
- A Chrome publisher ignores a keyframe request that comes soon after the previous one (PLI or FIR, all layers together). A server that asks once got the
  keyframe after about 3 s; a server that **repeats the request every 300 ms until the keyframe arrives** got it in 0.35 to 0.4 s (R-25, T-MEDIA-08).
  The 1:1 path asks once per switch and forwards viewer requests at most every 1.5 s (`viewerPLIGap`), so it probably waits the same; not tested.
- Chrome pads its top layer with packets that have no payload (R-27); they must not count as a live layer and must not be forwarded.
- A browser makes 3 simulcast layers only from 960x540; at 640x360 it sent two.
- Limit every downlink line to the codecs in use: offer 74 KB to 24 KB and answer 46 KB to 14 KB for 10 + 10 lines.

## 8. Control flows (all are server-decided; the phones only ask)

**Start a group call.** Host `call.start {to_user_ids}` -> `admission` checks the cap -> one transaction creates the
call (`kind=group`), the host row (`joined`, seat 0) and the invitee rows (`invited`, deadline 45 s, seats assigned at
accept) -> push and socket rings -> `call.accepted` (own ticket) goes to the host at once.

**Accept.** Invitee `call.accept` -> transaction locks the call row, counts open participants against the maximum,
takes the lowest free seat, sets `joined` -> everyone gets the new `call.participants` snapshot; the invitee gets a
ticket. A full call returns `call_full`; the loser of a race gets it.

**Add a person.** Any participant `call.invite {user_id}` -> same transaction rules plus: the person must be a
connection of the inviter, not busy, app version accepted (FR-34). A direct call is turned into `kind=group`
(`max_participants` 10) in the same transaction; the two existing people see no reconnect.

**Join by link.** `call.join {call_id, link_token}` -> `calllink` checks the token, the link switch and the version;
the block list; busy; capacity -> `joined` -> snapshot + ticket.

**Leave / remove / end.** Leave: participant `left`; if host, hand over to the person with the oldest `joined_at`.
Remove (host only): participant `removed`, a block row, `CloseParticipant(room, name)` on the media server, the removed
person's socket gets `call.removed`. End for all (host only): the call becomes `ended` with reason `host_ended`; the
existing trigger frees all participants; the media room is closed.

**Media presence.** The media server reports a person's media as up or down (existing presence). Down for 30 s ->
participant `dropped` (counts as a leave). Alone for 60 s -> the call ends.

**Server restart.** `RecoverAfterRestart` moves every running group call to a new room, marks every participant's
media `lost`, and sets 30 s deadlines. Phones reconnect, ask `call.media` for a ticket, create both connections again.
Those who do not return are dropped; if nobody returns the sweeper ends the call.

## 9. Things that were considered and are not in version 1
- **Screen sharing** would be a second uplink per person and one more slot per seat; the 10-slot design leaves room
  (the slot count is a constant, `SLOTS`).
- **Several devices per person**: the unique open row per user stops it; kept.
- **A second media server**: ADR 9 says one process; the seat and slot design does not forbid splitting later.
- **End-to-end encryption** is **in** the plan (ADR 22, `16`). An earlier version of this line said it was not possible with
  this SFU; that was wrong (mistake P62): the SFU reads only RTP headers and the first bytes of a frame.

## 10. Failure modes (what we expect, and what the design does)
| Failure | Effect | Design response |
|---|---|---|
| Server restart | all connections drop | room moves, 30 s to return, dropped after (`RecoverAfterRestart`) |
| One person's line is poor | that person's uplink falls | only that person's tiles degrade; allocator keeps voices |
| A viewer's line is poor | their downlink estimate falls | allocator lowers that viewer's layers; other viewers unaffected |
| A sender sends a trickle of a big layer | frozen tile | the starved-layer rule already built (P61) moves viewers to a layer that flows |
| Two people accept for the last seat | race | call row locked, count, one wins |
| Host's phone dies | nobody can remove or end | 30 s then hand over |
| Database unreachable | no new calls or joins | existing media goes on; new actions refused `internal` |
| Server CPU too high | late packets for everyone | admission cap; the allocator also lowers layers when forwarding delay rises (`07` section 5) |
| Duplicate messages | double join or leave | every request has an `id`, repeats return the same result |
| An old app is rung into a group | unusable call | `update_required` (FR-34) |

## 11. Deployment view
Unchanged: one VM, Caddy for HTTPS, PostgreSQL, the Go program, UDP 50000 for uplinks and 50001 to 50100 for
downlinks. Two new settings: `GROUP_CALLS=on|off` and `ADMISSION_MAX_PEOPLE` (`13`).

## 12. Two layers of protection and four ways to reach the server (ADR 22 and 23)

```
 phone / browser                                           server
 +-----------------+                                  +------------------+
 | camera, mic     |                                  |                  |
 |  encode frame   |                                  |  reads headers,  |
 |  END-TO-END     |==== packets the server cannot ===|  forwards, never |
 |  encrypt frame  |      open (key only on devices)  |  decrypts        |
 |  cut to packets |                                  |                  |
 |  HOP-BY-HOP     |--- DTLS-SRTP (server can open) --|  (this layer)    |
 +-----------------+                                  +------------------+
```
- The end-to-end layer sits **under** the hop-by-hop layer: the server removes the outer layer and finds frames it cannot read.
- Keys are made on devices and relayed by the server in envelopes it cannot open (`16`).
- The ways a client reaches the media server, tried in order: UDP (today), TCP on one port (G2a), TURN over TLS on 443 (G7a,
  optional) (`17`). They change only the road, not the rules, and the encryption is the same on all of them.
