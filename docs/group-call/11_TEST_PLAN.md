# 11 Test strategy and plan

Extends `../PRODUCT_DESIGN.md` section 13 and the checks in `RUNBOOK.md` section 7. Rule from `CLAUDE.md`: say plainly
what was run and what was not, and give the check that proves it. Rule from your learning loop: every new rule gets a
**break it** check (change the rule, watch the test fail).

## 1. Strategy
| Level | What it proves | Tools (already in the project unless marked new) | Share of effort |
|---|---|---|---|
| Unit and property | pure rules: layout, speaker, allocator, link, seats | Go `testing`, Dart `flutter_test`, `vitest`; **new** property helpers | 35% |
| Store and invariants | transactions, races, triggers, migration | Go + real PostgreSQL (`dbtest`, Docker) | 20% |
| Protocol contract | all three programs agree on messages | JSON fixtures in `testdata/protocol/` (**new**) | 5% |
| Media integration | the downlink, slots, allocator, gating, speaker from real RTP | headless Pion clients in Go tests (as `audio_test.go`) | 15% |
| Browser end to end | whole flows with several real browsers | `e2e/call.mjs` pattern with 3 to 4 contexts (**extended**) | 10% |
| Load and chaos | capacity, recovery, bad networks | **new** `tools/groupload`, netem shaper (exists), restart script | 10% |
| Device and manual | real phones, real lines | scripted walkthroughs (section 6) | 5% |

Principles: test the rule, not the code; the database and the real Pion are used, not mocks, wherever they are the
thing being proven; each AC in `02` has at least one automated test or a named manual script; nothing is "done"
while `node quality/validate.js` shows an error (`CLAUDE.md` rule 1).

## 2. The tests (id, what, level, milestone)

### Data and store (`internal/calls`)
| Id | Test | Level | Gate |
|---|---|---|---|
| T-DATA-01 | Apply `0001`, `0002` with rows, then `0003`; old rows still satisfy every constraint | store | G1 (**green**: `TestOldRowsSurviveTheGroupMigration`) |
| T-DATA-02 | A call inserted "the old way" (no host, no status) gets the defaults | store | G1 (**green**: `TestTheOldWayOfInsertingStillWorks`) |
| T-DATA-03 | 20 goroutines join a call with 1 free seat: exactly one wins, the rest get `call_full` | store | G1 (**green**: `TestTwentyPeopleForOnePlaceOneWins`; break check `TestTheRaceTestFailsWithoutTheLock`: without the lock 20 of 20 got in) |
| T-STORE-01 | start group, accept, decline, miss, cancel: the participant state table in `07` section 1, every row | store | G1 (**start, accept, decline and late-answer rows green** in `group_start_test.go` and `group_answer_test.go`; miss by the sweeper and cancel come with item 8) |
| T-STORE-02 | invite on a direct call turns it into a group without touching the first two people | store | G1 (**green** in `group_invite_test.go`; the media half is G2) |
| T-STORE-03 | busy: a person in a call cannot be invited, joined or rung (all paths) | store | G1 (**start and invite paths green**: busy invitee reported and not rung, invite of a busy person, re-invite of a person busy elsewhere, two calls inviting one person, all busy ends as busy, busy host refused, two hosts racing for one person ring it once, a crossing 1:1 call never deadlocks) |
| T-STORE-04 | host leave and drop: handover to the oldest joined; random sequence of 1,000 joins, leaves, drops keeps I1 to I10 | property | G1 (**green**: `TestRandomGroupLifeKeepsEveryRule`, 3 seeds x 340 steps = 1,020; leave and handover tests in `group_leave_test.go`) |
| T-STORE-05 | remove: block row, left_at, no return by link, invite, or add; add by host lifts the block | store | G6 |
| T-STORE-06 | seat: lowest free, reused after leave, never two people in a seat | property | G1 (**green**: `TestEverySeatGivenIsTheLowestFreeOneAgainstAModel` against a model, seats unique in the random test) |
| T-STORE-07 | sweeper: invite timeout, 30 s media lost, alone 30 s and 60 s, 8 hours | store with a fake clock | G1 (**green** in `group_sweep_test.go`; time is moved by changing the stored timestamps, and each action re-checks its rule under the call lock) |
| T-STORE-08 | `RecoverAfterRestart` for a group: all media lost, deadlines set, return and drop paths | store | G2 (**green**: `TestAfterARestartAGroupCallWaitsForItsPeopleInANewRoom`) |
| T-STORE-09 | admission: cap respected across calls under concurrent starts | store | G1 (**green** in `group_admission_test.go`: start, 1:1 start and invite; 8 hosts at once never pass the cap) |
| T-STORE-10 | `participants_version` rises exactly once per change | store | G1 (**start, accept, decline, late answer, invite, upgrade, leave and drop green**, and checked on every step of the random test; the rest come with items 7 and 8) |
| T-STORE-11 | deleting an account that is in a call is refused `in_call`; after the call it works | store | G1 (**green**: `TestAnAccountInAGroupCallCannotBeDeletedUntilThePersonIsOut` in `internal/auth`) |

### Algorithms
| Id | Test | Level | Gate |
|---|---|---|---|
| T-SPK-01 | speaker vectors S1 to S7 (`07` section 3) with synthetic levels | unit | G3 (**green**: `TestWhoIsSpeaking`, the main vectors only) |
| T-SPK-02 | audio level extension read from real RTP through the media server; delay to `call.speaking` under 1 s | media | G3 (**green**: `TestTheServerHearsWhoIsSpeakingAndSaysWhatToSend`, 0.8 s) |
| T-SPK-03 | muted people never named; 10 people, 3 in turn | unit | G3 |
| T-LAY-01 | layout vectors L1 to L10, in Go-free form: Dart and TypeScript read the same JSON | unit x2 | G4, G5 |
| T-LAY-02 | property tests: at most 3 visible; no duplicates; visible plus overflow equals everybody; pinned first; no needless moves; recent speaker never replaced; the camera is not an input | property x2 | G4, G5 |
| T-LAY-03 | a main tile frozen over 3 s on a normal line is reported by the stats reader | unit | G7 |
| T-LAY-04 | widget test: a tile built before its stream was attached draws the video after `srcObject` is set (the plugin's view reads `renderVideo` only when built; G0-b phone, P69); a screenshot of 3 tiles on a device shows 3 different people | widget, device | G5 |
| T-ALLOC-01 | the allocator table in `07` section 5 | unit | G3 (**green**: `TestAllocate`) |
| T-ALLOC-02 | no flapping: a noisy estimate does not change layers more than once per 10 s | unit | G3 (**green**: `TestANoisyEstimateDoesNotFlap`) |
| T-ALLOC-03 | gating: `need` follows the largest layer wanted; drop delay 5 s; direct-call viewers count as needing all | unit | G3 (**green**: the same test as T-SPK-02) |
| T-LINK-01 | token round trip; wrong version, wrong call, off, ended all give `link_invalid`; constant-time compare | unit | G6 |

### Protocol and compatibility
| Id | Test | Level | Gate |
|---|---|---|---|
| T-PROTO-01 | fixtures in `testdata/protocol/` parse in Go, Dart and TypeScript | contract | G1 (**green**: Go side, `TestTheGroupFixturesAreWhatTheServerReallySends`; the Dart and TypeScript sides come with G4 and G5) |
| T-COMP-01 | the recorded message log of a 1:1 call from the previous release gets identical replies | contract | G1 (**green**: `TestTheRecordedOneToOneLogGetsIdenticalRepliesWhetherGroupsAreOffOrOnAndWithOrWithoutCaps`; the log was recorded on the G0 release, `49e07e7`; a changed 1:1 reply fails it) |
| T-COMP-02 | no `caps` in `hello`: no group message is ever sent; invite of such a person gives `update_required` | integration | G1 (**green**: `TestAnOldAppIsNeverRungForAGroupAndTheInviterIsToldToUpdate`, `TestAnOldAppStaysSilentEvenIfAGroupMessageIsAimedAtIt`, `TestAnAppRegisteredBelowTheMinimumVersionCannotBeInvitedWhileOffline`) |
| T-COMP-03 | an old APK makes and receives a 1:1 call on the new server (real phone, `13` step) | device | G8 |
| T-COMP-04 | a new app on an old server hides group screens | integration | G4 |

### Media (headless Pion clients)
| Id | Test | Level | Gate |
|---|---|---|---|
| T-MEDIA-01 | downlink: offer with 10 + 10 m-lines is answered; each slot carries the right person | media | G0, G2 (**green**: `TestEachSlotCarriesThePersonInThatSeatAndMyOwnStaysEmpty`) |
| T-MEDIA-02 | a person leaves and a new one takes the seat: the slot starts clean and waits for a keyframe | media | G2 (**green**: `TestASeatPassesToANewPersonCleanlyAndTheOldOneIsCutOff`) |
| T-MEDIA-03 | `want` changes layer within 1 s; a starved layer is replaced (existing P61 rule inside slots) | media | G3 |
| T-MEDIA-04 | removal closes the removed person's media in under 1 s | media | G6 |
| T-MEDIA-05 | 10 publishers, 10 downlinks, 5% loss: voice guessed under 1% (RED and NACK) | media | G2 (**green**: `TestTenPeopleSeeAndHearEachOtherWithFivePercentLoss`; 60 s run: 15 of 269,345 voice frames missing, 0.006%; without redundant audio and resends 4.9%. Loss on the way to viewers only) |
| T-MEDIA-06 | a forwarded packet carries none of the publisher's RTP header extensions; a viewer with 20 lines keeps receiving for 60 s | media | G2 (**green**: header check in the slot test; the 60 s run is `G2_SOAK=60s` on the ten person test) |
| T-MEDIA-07 | a packet without payload (padding) is neither forwarded nor counted as a live layer | media | G2, G3 (**G2 part green**: `TestPaddingIsNotForwardedAndLeavesNoGap`, `TestPaddingAloneDoesNotMakeALayerLive`; 1:1 viewers are still sent padding, as before) |
| T-MEDIA-08 | a seat or layer change shows the new picture within 1 s even right after the previous keyframe request: the server repeats the request every 300 ms until it arrives (G0-b: 0.4 s; asking once took 3 s); the stats line shows the wait | media | G3 |
| T-MEDIA-09 | a layer the server asked to turn off may send nothing (phone) or only padding (Chrome) and is neither a fault nor live; the same silence on a layer that should be on is a fault; a layer switched on shows a picture within 1 s | media | G3 |
| T-AUD-01 | silence suppression with redundant audio: sensible stats, no cut speech in a 30 s recording test | media | G0, G7 |

### Security
| Id | Test | Gate |
|---|---|---|
| T-SEC-01 | every host-only message from a member: `not_host`, nothing changes (table-driven over all messages) | G6 |
| T-SEC-02 | a ticket cannot publish as another name or join another room | G2 (**green**: `TestOnlyASeatedPersonWithTheirOwnTicketGetsIn`, `TestAnOldTicketOpensNothingAfterTheGroupCallEnds`) |
| T-SEC-03 | link strength and constant-time check; 128-bit | G6 |
| T-SEC-04 | all rate limits trigger at their number and recover | G6 |
| T-SEC-05 | `not_connected` before busy for invites; identical answers for unknown and unconnected | G1 (**start and invite paths green**) |
| T-SEC-06 | no token, link or push token in any log line during a full scripted call (grep the captured log) | G7 |
| T-SEC-07 | every host action leaves a `call_events` row with the actor | G6 |
| T-SEC-08 | no message about a call goes to a non-participant, a left person or a removed person | G6 |
| T-SEC-09 | names with markup, emoji, 50 characters, right-to-left render as text | G4, G5 |
| T-SEC-10 | the Android App Link verifies; a wrong certificate does not open the app | G6 |

### Browser end to end (extends `e2e/call.mjs`; local server only, as now)
| Id | Test | Gate |
|---|---|---|
| T-E2E-01 | 3 browsers: start, accept, see each other, join time under 3 s | G4 |
| T-E2E-02 | 5 browsers: the main screen shows 3 tiles and "+1"; All people shows 4 | G4 |
| T-E2E-03 | the speaker (fake microphone with tone) is promoted from hidden and shows the border | G4 |
| T-E2E-04 | pin, unpin; pin survives others speaking; pinned leaves | G4 |
| T-E2E-05 | camera off and on: tile content changes, no tile moves | G4 |
| T-E2E-06 | add person to a 1:1 call: no reconnect for the first two (frame counter continues) | G4 |
| T-E2E-07 | join by link; full; removed; link reset | G6 |
| T-E2E-08 | host remove, host leave handover, end for everyone | G6 |
| T-E2E-09 | 10 browser contexts or 3 real plus synthetic: 10 minutes, no freeze over 3 s | G7 |
| T-HOST-02 | removal to media stopped under 1 s | G6 |

### Load, chaos and operations
| Id | Test | Pass line |
|---|---|---|
| T-LOAD-01 | N = 10 steady, 10 minutes, speakers in turn (section 4) | CPU under 70%, memory under 350 MB, traffic under 60 Mbps, no server-caused loss |
| T-LOAD-02 | forwarding delay with timestamps | p95 under 30 ms |
| T-LOAD-03 | camera to screen delay at 50 ms round trip | p95 under 400 ms |
| T-LOAD-04 | admission cap: the 31st person is refused `server_busy` | exact |
| T-LOAD-05 | churn: a join or leave every 10 s for 10 minutes | no leak: memory and goroutines return to base |
| T-LOAD-06 | soak: N = 6, 60 minutes | no drift in memory, no dropped person |
| T-CHAOS-01 | restart the server during a 10-person call | everyone back under 20 s |
| T-CHAOS-02 | a phone switches Wi-Fi to mobile | back under 10 s |
| T-CHAOS-03 | 10% loss and 100 ms jitter on one person | only that person's tiles degrade |
| T-OPS-01 | deploy during idle: under 10 s of silence; rollback rehearsal | exact |
| T-OPS-02 | the metrics in `13` section 8 exist, carry no ids, names or tokens, and a captured scrape and log of a scripted call contain no media, token or link | exact |
| T-DEV-01 | the walkthrough in section 6 on 2 phones and 1 browser | all steps pass |
| T-DEV-02 | battery: 30 minutes, 4 tiles, screen on | number recorded, target under 25% per hour |
| T-DEV-03 | data used in 10 minutes | number recorded and shown in the app help |
| T-A11Y-01 | screen reader names and keyboard on the web | all controls |

## 3. New detectors for `quality/validate.js` (CLAUDE.md rule 2)
Mistakes this feature could make that code can reveal; each gets a fixture under `quality/fixtures/bad/`:
| Rule | Detects |
|---|---|
| M24 | a handler for a host-only message (`call.remove`, `call.end_all`, `call.link`) that does not check the host |
| M25 | a message sent to participants **before** the transaction that caused it commits |
| M26 | `link_token`, `token` or a join URL passed to a log call |
| M27 | a group action that changes participants without raising `participants_version` |
| M28 | a layout or want module importing the clock (`DateTime.now`, `Date.now`) instead of taking time as input |
| M29 | a requirement (`FR-`), acceptance id (`AC-`) or test id (`T-`) in these documents that is missing from `15_TRACEABILITY.md`, or a traceability row that names an id that does not exist |

## 4. The load tool (`tools/groupload`, new)
- Go program. Makes N headless participants with Pion: each publishes a synthetic voice (Opus frames with the audio
  level extension, silence suppression) and three video layers of generated VP8 frames at the real bit rates, and
  opens a downlink with 10 slots, sets `want` like a phone, and counts packets, loss, delay (send time in an RTP
  header extension) and layer changes.
- Speaks in turns: 1 to 3 people at a time, 4-second turns, so it exercises the speaker detector.
- Scenarios: steady, churn, two calls of 5, cap, impairments (existing netem shaper), restart (script).
- Measures the server from outside: `/proc` CPU and memory of the process on the machine under test, and the
  server's own metrics.
- Runs first on this PC against a local server (relative numbers), then on the cloud VM **only with your go-ahead**
  (it makes test accounts there and removes them after; same rule as for `e2e`).

## 5. Environments
| Environment | Used for |
|---|---|
| Unit | everything pure; no network |
| Local server + Docker PostgreSQL | store, media, e2e, load (relative) |
| Lab pages (`cmd/sfu`) | media spikes (G0) |
| Cloud VM | real load numbers, the real phones, the deploy rehearsal |

The Docker database must be running for store tests (`db\up.ps1`); a test that cannot reach it fails loudly, as now.

## 6. The walkthrough you run on real devices (T-DEV-01)
Needs: Phone A, Phone B, a browser on the PC, 7 synthetic people from the load tool (or 2 more browsers).
1. Phone A rings B and the browser (3 people). Check: 2 tiles, order by joining.
2. Add 4 more (7 people). Check: 3 tiles and "+3"; All people shows 6.
3. Make a synthetic person speak: the tile with a border appears within 1 s; stop; 3 s later it can be replaced.
4. Pin one person on A; others speak; the pin stays. Unpin.
5. Turn B's camera off and on: no tile moves.
6. A (host) removes the browser; the browser cannot return by link; A adds it back.
7. A turns off the link, makes a new one; B joins by the new link.
8. Walk B from Wi-Fi to mobile: back under 10 s.
9. Restart the server (user does it): all back under 20 s.
10. A leaves; B becomes host; B ends for everyone.
Record the stats screenshots of step 2 and 3 for the report.

## 7. Entry and exit rules
- **Entry to a milestone:** the previous gate report exists; the documents it touches are current; the tests of this
  milestone are written first (red) and listed in the task brief (`14`).
- **Exit (gate):** all tests of the milestone green; `node quality/validate.js` shows 0 errors and 0 warnings; the
  gate numbers are measured and written in `reports/Gx.md`; the traceability matrix rows for the milestone are
  filled; the mistakes log is updated; a second review pass was done (`14` section 5).
- **Severity:** S1 data loss or a security hole or a wrong host or a dropped call: stops the gate. S2 a use case
  does not work: stops the gate. S3 cosmetic: logged, fixed before release if cheap.

## 8. Definition of "tested" for a rule
A rule counts as tested only when: the test fails if the rule is removed or changed (the break check), the test name
says the rule in plain words (as the existing tests do), and the AC id is in the test's comment.

## 9. Tests for end-to-end encryption and network reach (ADR 22 and 23)
The Go helper that writes and reads the frame format (test only) exists in first form in `spikes/g0/e2ee_test.go` (G0-e): `sealFrame`, `openFrame`, a vector made with
Node's OpenSSL, and the keyframe test on 4,000 encrypted frames (0 wrong with the clear bytes, 2,005 wrong without). Since G2 the frame format is in `internal/e2eeframe` with the vector in `testdata/e2ee_vectors.json`; the spike stays as the G0 record.
Shared vectors: `testdata/e2ee_vectors.json`, read by the Go, Dart and TypeScript tests; the phone's native encryptor must read the same vector (G0-e phone half read the browser worker's frames and wrote frames the worker read; the vector itself is still to be run on the phone in T-E2EE-08).

| Id | Test | Level | Gate |
|---|---|---|---|
| T-E2EE-01 | the selector gets packets whose payload is random after the first bytes: keyframes are still found, layers still switch, nothing is rejected | unit (Go) | G0-e, G2 (**green**: `TestTheSelectorSwitchesLayersOnEncryptedFramesAndPassesThemOnUnchanged`) |
| T-E2EE-02 | key envelope: round trip; wrong receiver, changed additional data, wrong epoch, bad signature all fail | unit x3 | G6a |
| T-E2EE-03 | a scripted encrypted call: everything the server sent, stored (database dump) and logged holds no call key and no private key | integration | G6a |
| T-E2EE-04 | rekey on leave, remove and drop: a headless client with the old key cannot decrypt frames of the new epoch; the others can; **no remaining person has a gap between frames over 500 ms** (G0-e: a key that arrived late froze the picture for 3 s or more) | media | G6a |
| T-E2EE-05 | join: a new person gets the key within NFR-31 and sees media (3 browsers) | e2e | G6a |
| T-E2EE-06 | no downgrade: an app without the capability is refused `e2ee_required`; the lock shows only after local proof | integration + unit | G6a |
| T-E2EE-07 | key change warning; the security code is the same on every device | e2e | G6a |
| T-E2EE-08 | phone and browser decrypt each other (real devices; repeats the G0-e result on the finished code) | device | G6a |
| T-E2EE-09 | damaged frames or a wrong key: "Can't decrypt" after 2 s, no crash, the server unaffected (fuzz) | media | G6a |
| T-E2EE-10 | a scripted call: no key, envelope, fingerprint or credential in any log, crash report or capture (grep) | integration | G7 |
| T-NET-01 | a headless client with only TCP candidates joins and exchanges audio and VP8 | media | G2a |
| T-NET-02 | a TCP viewer gets factor 0.6 and `q`; the 11th TCP peer is refused | media | G2a |
| T-NET-03 | a browser with outgoing UDP blocked by a firewall rule connects, reports `path: tcp`, shows picture; joins within 8 s | manual + e2e | G2a |
| T-NET-04 | TURN credentials: valid until expiry, wrong secret refused; relay to any address except the media server refused | integration | G7a |
| T-NET-05 | TURN over TLS on 443 beside Caddy: the web page and the relay both work | manual | G7a |
| T-NET-06 | TURN limits: allocations per person, bandwidth cap, rate limit | integration | G7a |

**Break checks (rule 6 of the loop):** remove the rekey on leave: T-E2EE-04 must fail. Show the lock from the server flag:
T-E2EE-06 must fail. Let the relay accept any destination: T-NET-04 must fail. Count TCP peers wrongly: T-NET-02 must fail.

**Detector to add to `validate.js` (rule 2 of `CLAUDE.md`):** M30, a log call that is given a variable named like a key, envelope,
fingerprint, `credential` or `call_key` (fixture under `quality/fixtures/bad/`). Added in G6a.

**T-SEC-06 is extended:** the scripted call also checks the TURN credentials and key material.
