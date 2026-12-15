# 07 State machines and algorithms

This file holds the rules that decide behaviour. Each rule has parameters in one table (section 9) and test
vectors, so it can be built test-first. Behaviour words come from `../MEETING_USE_CASES.md`.

## 1. Participant states (group calls)

```
            +-> declined (invitee said no)            +-> left     (leave, or end for everyone)
 invited ---+-> missed   (45 s passed)      joined ---+-> removed  (host removed; block row)
   |        +-> cancelled (caller cancelled)  ^        +-> dropped  (media lost 30 s)
   +--accept/link-join--------------------->  |
                                               +-- media lost <-> media back (stays joined, shown "reconnecting")
```
| From | To | Caused by | Side effects (one transaction) |
|---|---|---|---|
| (none) | `invited` | `call.start`, `call.invite` | row open (busy), `invite_deadline = now + 45 s`, ring, push |
| (none) | `joined` | host at start; `call.join` by link | seat taken, `joined_at = now`, ticket |
| `invited` | `joined` | `call.accept` | seat taken, `joined_at`, version up, ticket |
| `invited` | `declined` / `cancelled` / `missed` | decline / cancel / sweeper | `left_at = now`, version up |
| `joined` | `left` | `call.leave`, `call.end_all` | `left_at`, seat freed, host handover if host |
| `joined` | `removed` | `call.remove` | `left_at`, block row, media closed, `call.removed` |
| `joined` | `dropped` | sweeper: `lost_at` older than 30 s | `left_at`, seat freed, host handover if host |

Final states never change. A person who left may join again by link or invite (the same row is reopened with a new seat, see `05`) unless blocked.

**Call states for a group call:** `ringing` (host inside, nobody else joined yet; deadline = last invite deadline),
`active` (two or more joined at some time), `ended`. A call goes `ringing -> active` when a second person joins.
`reconnecting` and `connecting` are not used (a person's trouble is on their row). Ending: last person leaves or is
dropped; alone timer (section 8); host ends for all (`host_ended`); 8 hours; sweeper.

**Direct calls** keep the 1:1 machine unchanged. The upgrade `invite` on a direct call sets `kind = 'group'`, only while the 1:1 call is `active` (a ringing or connecting call has no group state to map to; the invite is refused `bad_request`), and only if the invitee is really rung: a busy answer leaves the call a 1:1 call.

## 2. Host rules
1. The host is the person who made the first call (`initiator_id`).
2. Powers: `call.remove`, `call.end_all`, `call.link`. Checked on the server against `calls.host_id`.
3. **Handover** (host leaves, or is dropped): the new host is the joined person with the smallest `joined_at`, then
   the smallest seat. `host_id` changes in the same transaction as the leave. If nobody is left, the call ends.
4. A host whose connection merely drops (media `lost`) stays host for the 30 s before `dropped`.
5. Exactly one host while the call is running (I5, I6).

## 3. Who is speaking: the detector (server)

**Input.** For each voice packet from a person who is not muted: the audio level `L` in dBov from the RFC 6464
header extension (0 is loudest, 127 is silence) and the voice-activity flag `V`. Muted people send nothing.

**Per person, state:** a ring of the last 25 frames (500 ms) of `(L, V)`, and `lastActiveAt`.

**Every 100 ms (tick), for each person:**
```
frames = frames received in the last 500 ms
voiced = share of frames with V = 1 and L <= L_ON          # loud enough and voiced
active = voiced >= VOICED_SHARE_ON                          # start talking
        or (was_active and voiced >= VOICED_SHARE_OFF)      # keep talking (hysteresis)
if active: lastActiveAt = now
level  = mean over the last 2 s of (127 - L) for voiced frames, else 0
```
**G0-c and G0-d (Chrome):** `V` is 1 on every packet, silent ones too, unless silence suppression is on, so `L <= L_ON` is what decides; `V` only helps when
suppression is on. With suppression a silent person sends 4 to 9 packets per second (the same with RED or encryption on top; re-measured in G0-e), so the window counts **no packets as
silence**; it does not take a share of the packets that happened to arrive. The level is read from the RTP header, so frame encryption does not change this (G0-e: read on 1,061 of 1,062 packets).
**Dominant speaker:**
```
candidate = person with active = true and the highest level (ties: the current dominant, then the smaller seat)
if candidate == dominant: candidate_since = null
else if candidate != null and candidate_since == null: candidate_since = now
if dominant == null and candidate != null and now - candidate_since >= ENTER:   dominant = candidate; dominant_since = now
if dominant != null and candidate != dominant and candidate != null
      and now - candidate_since >= ENTER and now - dominant_since >= HOLD:       dominant = candidate; dominant_since = now
if dominant != null and not active(dominant) and now - lastActiveAt(dominant) >= RELEASE:  dominant = null
```
**Output:** when `dominant` or the set of `active` people changes, publish `call.speaking`. At most 5 per second
(coalesce changes inside 200 ms). The result is computed once per call on the server, so everyone sees the same.

**Why these numbers:** a cough or a click is under 0.5 s, so `ENTER` removes it (AC-05-1). `HOLD` of 2 s stops two
people talking over each other from making the screen flicker (AC-05-2). `RELEASE` of 1.5 s keeps the border through
a short breath. Parameters are in section 9; they are the first thing to tune with real voices.

**Test vectors (synthetic level sequences, T-SPK):**
| # | Input | Expect |
|---|---|---|
| S1 | A voiced for 0.3 s, then silence | no dominant, A in `active` briefly or never |
| S2 | A voiced for 5 s | dominant = A after 0.5 s, `active = [A]`; after 1.5 s of silence dominant = null |
| S3 | A talks 5 s; B louder from t=3 to t=4 | no switch (B held under `ENTER`+`HOLD`); at t=4.5 if B still louder, dominant = B |
| S4 | A and B both voiced and equal for 10 s | dominant stays with whoever was first; `active = [A, B]` |
| S5 | A muted while talking | A is never in `active` or dominant |
| S6 | Packets with V = 0 and L = 120 (background noise) | nobody active |
| S7 | 10 people, 3 talking in turns of 4 s | dominant follows each turn within 1 s of the turn start |

## 4. Which tiles are shown: the layout engine (phones and web, one pure function)

**Why a pure function.** The phone app (Dart) and the web app (TypeScript) must show the same tiles for the same
facts. The function has no clock and no randomness inside: time is an input. Both apps run the same test vectors
from `testdata/layout_vectors.json` (ADR 19, AC-04-4).

**Input**
- `others`: every other person in the call who is `joined`, each with `id`, `joinedAt`, `seat`, `lastSpokeAt`
  (updated by the app while the person is in `active`).
- `pinned`: an id or none (set by me).
- `dominant`: from `call.speaking`, an id or none.
- `state`: what the function returned last time: `visible` (up to 3 ids in tile order) and `lastPromoteAt`.
- `now`.

**Output**: `visible` (ordered, at most 3), `overflow` (the others, in joining order), `speakerHidden` (the id of a
speaking person in `overflow`, for the "+N" tile), and the new `state`.

**Rules**
```
others_present = others sorted by (joinedAt, seat)
if len(others_present) <= 3:
    visible = others_present, with the pinned person (if any) moved to the first place; overflow = []
    return                                              # nobody is hidden, so nothing needs promoting

vis = [id for id in state.visible if id in others_present]      # keep order, drop people who left
fill:  while len(vis) < 3: append the first person in others_present who is not in vis
pin:   if pinned in others_present:
           if pinned not in vis: replace victim(vis) with pinned        # victim defined below
           move pinned to vis[0]  (swap with the person now at vis[0])
speak: if dominant exists, dominant not in vis, dominant != pinned,
       and now - state.lastPromoteAt >= PROMOTE_GAP:
           v = victim(vis excluding pinned)
           if v exists: put dominant in v's place; state.lastPromoteAt = now
overflow = others_present not in vis (joining order)
speakerHidden = the dominant, or else any active person, who is in overflow
```
```
victim(list): among people with now - lastSpokeAt >= SPOKE_KEEP (never spoke counts as long ago),
              the one with the oldest lastSpokeAt; ties: the later joinedAt. None if nobody qualifies.
```
**Properties that must hold (property tests):** `len(visible) <= 3`; no duplicates; `visible` and `overflow` together
are exactly `others_present`; the pinned person (if present) is `visible[0]`; a tile that did not need to change does
not move; a person who spoke less than 3 s ago is never replaced; the camera state does not appear in the inputs.

**Test vectors (T-LAY; the first nine are also the file):**
| # | Others (join order) | pinned | dominant | previous visible | now / lastSpokeAt | Expected visible |
|---|---|---|---|---|---|---|
| L1 | A B | none | none | - | - | A B |
| L2 | A B C | C | none | - | - | C A B |
| L3 | A B C D E | none | none | - | - | A B C ; overflow D E |
| L4 | A B C D E | none | D | A B C | A spoke 10 s ago, B 20 s ago, C 5 s ago; promote gap ok | A D C (B replaced) |
| L5 | same as L4 | none | D | A B C | all three spoke 1 s ago | A B C (nobody replaceable); speakerHidden = D |
| L6 | A B C D E | E | D | A B C | any | E first; the victim is the one who spoke longest ago; D not promoted if it would replace E |
| L7 | A B C D E, then A leaves | none | none | A B C | - | B C D (D fills; order of B, C kept) |
| L8 | A B C D, B turns camera off | none | none | A B C | - | A B C (no change) |
| L9 | A B C D E, dominant D then E within 3 s | none | E | A D C | lastPromoteAt = now - 1 s | A D C (gap not over); E waits |
| L10 | A B C (I am a fourth person, N = 4) | none | C | - | - | A B C; overflow empty (the speaker is already visible) |

Counting rule: N people in the call means N - 1 others. With N = 4 there are 3 others, so all are visible and no "+N"
tile is shown (AC-01-3). With N = 5 there are 4 others: 3 tiles and "+1".

## 5. Layers: the allocator (server, one per downlink)

**Input per downlink:** the estimate `E` in kbps (smoothed, from the existing estimator); the client's want list:
for each seat a `tier` of `full` (one large tile: a 1:1 call or a pinned person filling the screen), `main`,
`grid` or `hidden`, plus the pinned seat; for each publisher the measured rate of each layer, whether it is
`starved` (rule P61), and when its last packet came.

**Costs** (existing constants in `adapt/bandwidth.go`): the cost of a layer is the larger of its measured rate and its
floor `q` 150, `h` 500, `f` 1500 kbps. Voice costs 42 kbps per talking person and 4 per silent one.

**Preferred layer by tier:** `full` -> `f`; `main` -> `h`; `grid` -> `q`; `hidden` -> none. A layer that is `starved`
or silent is not available; use the next smaller one that is.

**Algorithm**
```
budget = 0.85 * E - voice_cost(all forwarded voices)
if forward_delay_p95 > 30 ms for 5 s: budget = budget * 0.8
for every non-hidden tile: assign the smallest available layer (q)        # everyone visible gets something
if the minimums do not fit: drop tiles to "none" in this order until they fit:
      grid tiles (largest seat last), then main tiles that are neither pinned nor dominant, then the rest
upgrade in priority order, while the budget allows:
      priority = pinned/full, dominant, main tiles in tile order, grid tiles
      raise a tile one step at a time (q -> h -> f) toward its preferred layer; stop when the next step does not fit
```
**Steadiness (no flapping):** each seat keeps a small adapter with the existing `BWEAdapter` rules: a step **down**
needs 8 quiet readings (2 if the viewer reports loss), a step **up** needs 5 readings and waits the "up wait" with the
10 s settle time. A change of the want list (for example a new speaker) is applied at once, because it is the
person's intention, not a reading.

**Voice is never dropped** while any picture is still being sent (AC-22-3). If the estimate is below the cost of all
voices, the client's own statistics show a poor line and the app shows the banner (UC-23); there is no extra message.

**Layer gating (uplink).** For each publisher, `need` = the largest layer assigned to them across all downlinks, plus
`q` while anyone shows them at all; empty when everyone has them `hidden`. A layer leaves `need` only after it has
been unneeded for 5 s. The server sends `media.layers` when `need` changes. The publisher switches layers off or on;
switching one on requests a keyframe. Direct-call viewers using the old endpoints count as needing `q`, `h` and `f`
(unchanged behaviour).

**Test vectors (T-ALLOC).** One viewer, 6 other people, voices cost 150 kbps in total, tiles `main x3` and `grid x3`.
| Estimate | Budget (0.85 x E - voices) | Result for main1 main2 main3 grid1 grid2 grid3 |
|---|---|---|
| 3,000 kbps | 2,400 | `h h h q q q` (1,500 + 450 = 1,950 fits) |
| 800 kbps | 530 | `q q q none none none` (grid dropped first; one more step to `h` costs 350, does not fit) |
| 200 kbps | 20 | all `none`: voices only, the app shows the poor connection banner |
| 3,000 kbps, `h` of main2 is starved | 2,400 | `h q h q q q` (main2 uses `q`; the others keep `h`) |
| 3,000 kbps, a pinned person on a `full` tile and 2 main tiles | 2,400 | pinned `h`, mains `h h` (the pinned person would need `f`: 1,500 + 500 + 500 = 2,500 does not fit; with 3,200 kbps it would) |

## 6. Seats
- A seat is given when a person becomes `joined`: the lowest free number from 0 to `max_participants - 1`.
- A seat is free as soon as the person's row has `left_at`. The media server clears that slot's selector at once and
  the next person in that seat starts clean (waits for a keyframe).
- Seat numbers are not meaningful to people. Only the slot mapping uses them.

## 7. Admission control (server-wide, ADR 21)
Before a call starts, an invite, an accept or a link join adds people, the server checks
`people_now + people_added <= ADMISSION_MAX_PEOPLE` under one advisory lock, where `people_now` counts joined and
invited (ringing) participants of all calls. Direct calls count 2. A refusal is `server_busy`. The cap starts at 30
and is set from the load test (`03`).

## 8. Alone timer
Counted by the sweeper (`05` section 5): 30 s if no other person ever joined, 60 s otherwise; not counted while an
invitee is still ringing. It is cleared when a second person joins.

## 9. All parameters in one table (change here, then in code)
| Name | Value | Meaning |
|---|---|---|
| `L_ON` | 60 dBov (level number 60 or lower) | loud enough to count as speech |
| `VOICED_SHARE_ON` / `_OFF` | 0.4 / 0.2 | share of the last 500 ms that must be voiced to start / keep |
| `ENTER` | 500 ms | speak this long to become dominant |
| `HOLD` | 2 s | a dominant speaker cannot be replaced sooner |
| `RELEASE` | 1.5 s | silence before dominant is cleared |
| Speaking message rate | at most 5 per second | coalesced |
| `PROMOTE_GAP` | 3 s | minimum time between two promotions into the main tiles |
| `SPOKE_KEEP` | 3 s | a visible person who spoke this recently is not replaced |
| Invite ring | 45 s | existing ring timer |
| Media lost to dropped | 30 s | existing reconnect timer |
| Alone | 30 s or 60 s | section 8 |
| Call maximum | 8 hours, warning 10 minutes before | |
| Layer silent | 1 s | existing rule (`layerSilent`) |
| Starved: window / recover | 1 s / 3 s; share 0.4 of the best layer; best at least 15 fps | existing rule |
| Gating: drop delay | 5 s | a layer must be unneeded this long |
| Want updates | at most 5 per second | |
| Link joins | rate limits in `06` | |
| Joined/left line | 2 s | UI |
| Key overlap after a rekey | 10 s | old key still accepted for frames in flight (`16`) |
| Key request fallback | 2 s | then any joined member answers |
| "Can't decrypt" shown after | 2 s | a frame that fails to decrypt for this long |
| TCP viewer factor | 0.6 | multiplies the estimate of a TCP viewer (`17`) |
| `MAX_TCP_PEERS` | 10 | people on the TCP path at once |
| TURN credential life | 5 min | same as the media ticket |
