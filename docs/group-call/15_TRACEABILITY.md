# 15 Traceability matrix

One row per use case. It answers four questions: **Is every use case designed? Is it built in a named milestone? Is it
tested? Is anything missing?** If a row has an empty cell, the feature is not ready to build.

Legend. Design = section of the document that decides it. Tests = ids from `11`. Gate = milestone in `12`
(G4 = web, G5 = phone; "G4/G5" means built in both).

## 1. Use case to requirement to proof

| UC | Name | FR | Acceptance (`02`) | Design | Tests (`11`) | Gate |
|---|---|---|---|---|---|---|
| UC-01 | Main screen: 3 people then "+N" | FR-01 | AC-01-1 to 01-6 | `07` s4, `09` s2, `08` s2.1 | T-LAY-01, T-LAY-02, T-E2E-02 | G4/G5 |
| UC-02 | Tile layout by number of people | FR-01 | AC-01-1 to 01-4 | `09` s2 | T-E2E-02, T-DEV-01 | G4/G5 |
| UC-03 | What a tile shows | FR-02 | AC-03-1 to 03-4 | `09` s3 | T-E2E-05, T-SEC-09, T-A11Y-01 | G4/G5 |
| UC-04 | Who is placed first | FR-03 | AC-04-1 to 04-4 | `07` s4 | T-LAY-01, T-LAY-02, T-E2E-05 | G4/G5 |
| UC-05 | Who is speaking now | FR-04 | AC-05-1 to 05-6 | `07` s3, `04` s6 | T-SPK-01, T-SPK-02, T-SPK-03, T-E2E-03 | G3, G4/G5 |
| UC-06 | Pin a person | FR-05 | AC-06-1, 06-2 | `07` s4, `09` s8 | T-LAY-02, T-E2E-04 | G4/G5 |
| UC-07 | The "+N" tile | FR-01, FR-06 | AC-01-4, AC-05-5 | `09` s4 | T-E2E-02, T-E2E-03 | G4/G5 |
| UC-08 | All people | FR-06 | AC-08-1 to 08-3 | `09` s5, `08` s4 | T-E2E-02, T-MEDIA-03 | G4/G5 |
| UC-09 | My own picture | FR-07 | AC-09-1, AC-01-6 | `09` s6 | T-DEV-01 | G4/G5 |
| UC-10 | Someone joins or leaves | FR-08 | AC-10-1 | `09` s9, `06` s3 | T-E2E-01, T-STORE-10 | G4/G5 |
| UC-11 | Start a group call | FR-09 | AC-11-1 to 11-5 | `05` s2, `06` s2, `07` s1 | T-STORE-01, T-STORE-03, T-SEC-05, T-E2E-01 | G1, G4/G5 |
| UC-12 | Add a person to a running call | FR-10 | AC-12-1 to 12-4 | `05` s2, `06` s2 | T-STORE-02, T-STORE-05, T-E2E-06 | G1, G4/G5 |
| UC-13 | Being rung, and the full call | FR-11 | AC-13-1 to 13-3 | `05` s2 (capacity trigger), `06` s3 | T-DATA-03, T-STORE-01 | G1, G5 |
| UC-14 | Join a call already running | FR-12 | AC-14-1 | `06` s3 (`open_call`) | T-STORE-01, T-E2E-01 | G1, G4/G5 |
| UC-15 | Leave the call | FR-13 | AC-15-1 | `07` s1 | T-STORE-04, T-E2E-08 | G1 |
| UC-16 | The call ends | FR-14 | AC-16-1, 16-2 | `05` s5, `07` s8 | T-STORE-07 | G1 |
| UC-17 | Join from a link | FR-15 | AC-17-1 to 17-6 | `06` s6, `10` s3 (I1, I2, E2) | T-LINK-01, T-SEC-03, T-SEC-06, T-SEC-10, T-E2E-07 | G6 |
| UC-18 | Mute and unmute | FR-16 | AC-18-1 | `06` s2 (`call.me`), `07` s3 | T-SPK-03, T-DEV-01 | G4/G5 |
| UC-19 | Camera on, off, flip | FR-17 | AC-19-1, 19-2 | `06` s2, `09` s3 | T-E2E-05, T-DEV-01 | G4/G5 |
| UC-20 | Speaker, earpiece, headset | FR-18 | AC-20-1 | `08` s4, `AUDIO_PLAN` step 4 | T-DEV-01 | G5 |
| UC-21 | Permissions | FR-19 | AC-21-1 | `09` s7 | T-DEV-01 | G4/G5 |
| UC-22 | Picture quality follows the tile | FR-20 | AC-22-1 to 22-4 | `07` s5, `04` s5 | T-ALLOC-01, T-ALLOC-02, T-ALLOC-03, T-MEDIA-03, T-MEDIA-08 | G3 |
| UC-23 | Weak connection | FR-21 | AC-23-1 | `07` s5, `09` s9 | T-ALLOC-01, T-CHAOS-03 | G3, G7 |
| UC-24 | Reconnect and server restart | FR-22 | AC-24-1 to 24-4 | `04` s8, `05` s5, `08` s4 | T-STORE-08, T-CHAOS-01, T-CHAOS-02 | G2, G7 |
| UC-25 | Interruptions and background | FR-23 | AC-25-1, 25-2 | `08` s6 | T-DEV-01 | G5 |
| UC-26 | The limit of 10 and the server limit | FR-24 | AC-26-1, 26-2 | `05` s2 (trigger), `07` s7 | T-DATA-03, T-STORE-09, T-LOAD-04 | G1, G7 |
| UC-27 | One place per person | FR-25 | AC-27-1 | `05` s3 (I1) | T-STORE-03 | G1 |
| UC-28 | Who is allowed in | FR-26 | AC-28-1, 28-2 | `10` s3 | T-SEC-01, T-SEC-02, T-SEC-08 | G1, G2, G6 |
| UC-29 | Deleting an account | FR-27 | AC-29-1 | `10` s4 | T-STORE-11 | G1 |
| UC-30 | What the operator can see | FR-28 | AC-30-1 | `13` s8, `10` s4 | T-OPS-02, T-SEC-06 | G7 |
| UC-31 | The host | FR-29 | AC-31-1 | `07` s2 | T-STORE-04, T-SEC-01 | G1, G6 |
| UC-32 | Remove a person | FR-30 | AC-32-1 | `05` s2 (blocks), `06` s2 | T-STORE-05, T-MEDIA-04, T-HOST-02, T-E2E-08 | G6 |
| UC-33 | End the call for everyone | FR-31 | AC-33-1 | `06` s2 (`call.end_all`) | T-SEC-01, T-E2E-08 | G6 |
| UC-34 | The host leaves | FR-32 | AC-34-1 to 34-3 | `07` s2 | T-STORE-04, T-STORE-07, T-E2E-08 | G1, G6 |
| (new) | 1:1 and old apps unchanged | FR-33 | AC-C-1 | `06` s1 and s10, `13` s7 | T-COMP-01, T-COMP-03, T-COMP-04 | G1, G8 |
| (new) | Old app not rung into a group | FR-34 | AC-C-2 | `06` s1 and s8 | T-COMP-02 | G1 |
| UC-35 | End-to-end encryption | FR-35 | AC-35-1 to 35-8 | `16`, `06` s11, `05` s9, `10` K1 to K7 | T-E2EE-01, T-E2EE-02, T-E2EE-03, T-E2EE-04, T-E2EE-05, T-E2EE-06, T-E2EE-07, T-E2EE-08, T-E2EE-09, T-E2EE-10 | G0-e, G6a |
| UC-36 | Join from a network that blocks UDP | FR-36, FR-37 | AC-36-1 to 36-3 | `17`, `06` s11, `10` N1 to N3 | T-NET-01, T-NET-02, T-NET-03, T-NET-04, T-NET-05, T-NET-06 | G2a (FR-36), G7a (FR-37, optional) |

### 1b. Foundation tests (they support many use cases, so they sit outside table 1)
| Test | What it protects | Supports |
|---|---|---|
| T-DATA-01, T-DATA-02 | the migration keeps old rows valid and old program inserts working | FR-33, all of UC-11 to UC-16 |
| T-STORE-06 | seats are the lowest free number and never shared | UC-15, UC-26, slot mapping in UC-08 |
| T-PROTO-01 | Go, Dart and TypeScript read the same message fixtures | every message in `06` |
| T-MEDIA-01, T-MEDIA-02 | the 10-slot downlink works and a reused seat starts clean | UC-05, UC-08, UC-15, UC-22 |
| T-MEDIA-06, T-MEDIA-07 | the forward path clears publisher extensions and drops padding | UC-08, UC-22 |
| T-SEC-04 | every rate limit fires and recovers | UC-11, UC-12, UC-17, UC-26 |
| T-SEC-07 | every host action leaves an audit row with the actor | UC-32, UC-33, UC-34 |
| T-LAY-03 | a frozen main tile is reported by the stats reader | UC-22, UC-23 |
| T-E2E-09 | 10 people for 10 minutes with no freeze over 3 s | UC-22, UC-26 |

## 2. Quality requirements to proof (`03`)
| Group of requirements | Proof | Gate |
|---|---|---|
| Capacity, CPU, memory, traffic (NFR-01 to NFR-08) | T-LOAD-01, T-LOAD-04, T-LOAD-05, T-LOAD-06 | G7 |
| Delay and smoothness (join time, forwarding delay, camera to screen) | T-LOAD-02, T-LOAD-03, T-E2E-01 | G7 |
| Speaker detection time and agreement | T-SPK-02, T-E2E-03 | G3 |
| Voice quality under loss | T-MEDIA-05, T-AUD-01 | G2, G7 |
| Recovery (restart, network switch) | T-CHAOS-01, T-CHAOS-02 | G7 |
| Compatibility | T-COMP-01 to T-COMP-04 | G1, G8 |
| Security and privacy | T-SEC-01 to T-SEC-10 | G1, G6, G7 |
| Mobile (battery, data, heat) | T-DEV-02, T-DEV-03 | G7 |
| Accessibility | T-A11Y-01 | G7 |
| Operations (deploy, rollback, backup) | T-OPS-01, T-OPS-02 | G8 |
| End-to-end encryption and network reach (NFR-31 to NFR-34) | T-E2EE-05, T-NET-02, T-NET-03 | G2a, G6a |
(`03` has the exact numbers per NFR id; each NFR there already names its proof test.)

## 3. Decisions to the documents they shape
| ADR (to add to `DECISIONS.md`) | Decision | Shapes |
|---|---|---|
| 15 | Group calls reuse `calls` and `call_participants` | `05`, `06`, `07` s1 |
| 16 | One uplink and one downlink with 10 slots; fallback per-publisher connections (limit 6) | `04` s4, `08` s4, `12` G0 and G2, `11` T-MEDIA |
| 17 | Server-side speaker detection from the audio level extension | `07` s3, `06` `call.speaking`, `11` T-SPK |
| 18 | Stateless join link, key derived from the existing secret | `06` s6, `10` I1 and I2, `05` (no table) |
| 19 | Layout is a pure function with shared vectors | `07` s4, `08` s2.1, `11` T-LAY |
| 20 | The server sends the whole snapshot with a version, never differences | `05` s6, `06` s3 |
| 21 | Old-app protection by capabilities, version gate and server flags | `06` s1, `13` s3 and s7, `11` T-COMP |
| 22 | End-to-end encryption on top of hop-by-hop encryption | `16`, `10` K1 to K7, `06` s11, `05` s9, `12` G0-e and G6a |
| 23 | A TCP path first, TURN over TLS on 443 only if tests show a need | `17`, `12` G2a and G7a, `13` s14 |

## 4. Coverage check (done when this file was written, 2026-12-15)
- All 36 use cases (UC-01 to UC-36) appear in table 1, and all 37 requirements FR-01 to FR-37 are named (FR-33 and FR-34 have no use
  case, so they have their own two rows: 36 + 2 = 38 rows).
- Every use case has at least one acceptance line, one design reference, one test id and one gate. UC-29 and UC-30 had
  no test or acceptance line before this check: `T-STORE-11`, `T-OPS-02` and `AC-30-1` were added for them.
- Cross-document ids used in other files were looked up: AC-01-3, AC-04-4, AC-05-1, AC-05-2, AC-22-3, AC-24-4,
  AC-25-1, AC-34-3 exist in `02`.
- **Known gaps (honest list):**
  1. The test ids are *names*; no test exists yet. The matrix proves the plan covers each use case, not that the
     software does.
  2. UC-20 (audio routing) and UC-25 (interruptions) can only be proven on real phones (manual walkthrough T-DEV-01).
  3. The numbers in `03` come from one `top` reading of a 1:1 call; the load tool in G7 replaces them.
  4. Parameters in `07` s9 are first guesses and will change after G3 and G7.
  5. Some use-case defaults were my choice (listed in `MEETING_USE_CASES.md`, "Defaults I chose"); they need your
     confirmation (see `README.md`, "Needs your confirmation").

## 5. Keeping it true
- When a use case, requirement or test id is added, renamed or removed, change this file in the same edit.
- Detector **M29** (`11` s3) makes `validate.js` fail if an `FR-`, `AC-` or `T-` id exists in the documents but not
  here, or here but not in the documents. Build it with G1 (fixture: a copy of this file with one row removed).
- At each gate the report (`reports/Gx.md`) lists the rows that changed state: *planned, tests written, built, proven*.
  A row is **proven** only when its test ids are green and the gate evidence is written.

## 6. State of the rows (update at each gate)
| State | Meaning | Rows now |
|---|---|---|
| planned | design and tests are named | all 38 |
| tests written | red tests exist | none |
| built | code passes its tests | none |
| proven | evidence in a gate report | none |
