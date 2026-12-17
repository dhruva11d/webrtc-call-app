# 03 Non-functional requirements and capacity model

Every target here is a **hypothesis until a test proves it** (`11_TEST_PLAN.md`). Numbers from this project are
marked *measured*; everything else is a stated assumption or an estimate with its formula.

## 1. Non-functional requirements

### Speed and delay
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-01 | From accepting to the first remote picture | under 3 s p95, good line | T-E2E-01 |
| NFR-02 | Camera to remote screen delay | under 400 ms p95 at 50 ms round trip | T-LOAD-03 |
| NFR-03 | A person starts speaking to the border on every screen | under 1 s p95 | T-SPK-02 |
| NFR-04 | Delay added by the server when forwarding | under 30 ms p95 at 10 people | T-LOAD-02 |
| NFR-05 | Removal by the host to the person's media stopped | under 1 s | T-HOST-02 |

### Picture and voice quality
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-06 | Voice guessed by the receiver (the `voice ... guessed` line) | under 1% at 5% loss, under 5% at 15% (the audio plan targets) | T-AUD-01 |
| NFR-07 | A main tile stays frozen no longer than | 3 s on a normal line | T-LAY-03 |
| NFR-08 | Main tile picture | at least 360p and 25 fps when the estimate is 2 Mbps or more | T-E2E-04 |
| NFR-09 | A person's tile changes between video and initials | within 1 s | T-E2E-05 |

### Capacity
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-10 | People in one call | 10 | T-LOAD-01 |
| NFR-11 | People on the whole server at once | a configured cap, first 30 | T-LOAD-04 |
| NFR-12 | Server CPU for a 10-person call, 10 minutes | under 70% of the machine | T-LOAD-01 |
| NFR-13 | Server memory for the whole call program | under 350 MB | T-LOAD-01 |
| NFR-14 | Server traffic at 10 people | under 60 Mbps in plus out | T-LOAD-01 |

### Recovery
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-15 | After a server restart everyone is back | under 20 s | T-CHAOS-01 |
| NFR-16 | After a phone switches network (Wi-Fi to mobile) | back under 10 s | T-CHAOS-02 |
| NFR-17 | A server deploy | under 10 s of silence | T-OPS-01 |

### Safety
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-18 | A host action by a non-host | refused 100% of tries | T-SEC-01 |
| NFR-19 | Link strength | 128 random bits, no table of live links | T-SEC-03 |
| NFR-20 | Secrets (tokens, link, keys) in logs | none | `validate.js` and T-SEC-06 |
| NFR-21 | Abuse limits on rings, joins and invites | per person and per address | T-SEC-04 |

### Compatibility and use
| NFR | Requirement | Target | Proof |
|---|---|---|---|
| NFR-22 | An old APK makes and receives 1:1 calls | unchanged | T-COMP-01 |
| NFR-23 | Phone | Android 10 or newer | device matrix |
| NFR-24 | Browser | current Chrome and Edge | device matrix |
| NFR-25 | Phone battery in a group call, screen on | under 25% per hour (to be measured on an unplugged phone; no battery number exists yet). CPU is measured (G0-b, release build, Motorola edge 60 pro): **108% of one core with 3 tiles (13% of the 8 cores), 192% with 9**, about 15% of a core per tile; second phone (Redmi Note 8): 65% at 3 tiles, 132 to 144% at 9, with dropped pictures in one run | T-DEV-02 |
| NFR-26 | Mobile data | shown to the user: about 0.9 GB per hour download at 3 tiles (section 3) | T-DEV-03 |
| NFR-27 | Screen reader names on every button | 100% | T-A11Y-01 |

### Privacy and reach
| NFR | Requirement | Target |
|---|---|---|
| NFR-31 | Key delivery to a person joining an encrypted call | under 1 s typical, under 3 s at the 95th percentile (T-E2EE-05) |
| NFR-32 | Extra bytes from encryption | exactly 30 bytes per frame (about +12 kbps per talking person); measured in G0-e (web) and written into the model in section 7 |
| NFR-33 | Join over the TCP path | within 8 s (T-NET-03) |
| NFR-34 | People on the TCP path at once | at most `MAX_TCP_PEERS`, 10 by default (T-NET-02) |

### Operations
| NFR | Requirement | Target |
|---|---|---|
| NFR-28 | Metrics for calls, people, seats, traffic, layers and speaker changes | listed in `13_RELEASE_OPS.md` section 4 |
| NFR-29 | Every change passes `node quality/validate.js` | always (`CLAUDE.md` rule 1) |
| NFR-30 | Every mistake found goes into `quality/MISTAKES.md` | always (`CLAUDE.md` rule 2) |

## 2. What we measured so far (inputs to the model)

| Fact | Value | Where it came from |
|---|---|---|
| One 1:1 call on the server | about 10% of the CPU, about 7 Mbps through, about 900 packets per second | `top` reading on 2026-12-15, one call; packet rate is my estimate from the rates below |
| Voice bit rate sent | about 50 kbps with redundant audio (was 24 without) | audio lab, `AUDIO_PLAN.md` |
| Layer rates sent by a phone | `q` 133 to 154, `h` 450 to 526, `f` 710 to 1391 kbps | phone stats screenshots |
| Round trip phone to server | 42 to 73 ms | phone stats |
| Server idle margin | 90% to 96% idle, 0 to 1% stolen CPU during a 1:1 call | `top`, `vmstat` |
| Server memory | 952 MB total, the call program uses 41 MB at 1:1 | `top` |
| Viewer ports | 100 (50001 to 50100) | `cmd/api` flags |

## 3. The model (formulas, so you can change an input and redo it)

Let N be the people. Rates in kbps. `a` is voice, about 42 kbps while talking (it is far less when the sender uses
silence suppression, section 4).

**Into the server (uplink).** Today each phone sends all three layers: `q + h + f` is about 2,100 kbps. With
**layer gating** (ADR 16, `04` section 6) a person sends only the layers someone needs. Typical call: everyone
needs `q` and `h`, one or two people also need `f`:
- without gating: `N x 2,100` kbps; at N = 10: **21 Mbps**
- with gating: `N x (150 + 500) + 2 x 1,500` kbps; at N = 10: **9.5 Mbps**

**Out of the server (downlink).** A viewer receives 3 main tiles at `h` (500 kbps) and voices:
- per viewer `3 x 500 + talkers x 42 + others x 4` kbps. With 3 talkers and 6 silent senders (silence suppression):
  `1,500 + 126 + 24` is about **1.65 Mbps**; without suppression `1,500 + 9 x 42` is about **1.9 Mbps**
- at N = 10: **16.5 to 19 Mbps**
- All people screen: 6 small videos at 150 adds about 0.9 Mbps for that viewer

**Total at N = 10:** gated 9.5 + 17.5 = about **27 Mbps**; ungated 21 + 19 = **40 Mbps**.

**Packets per second (the thing that really costs CPU).** A video layer of 500 kbps is about 50 packets per second;
a voice is 50 per second while sending. At N = 10:
- voice out, no suppression: `10 viewers x 9 voices x 50` = **4,500 pps** (this is more than all the video)
- voice out, with silence suppression and 3 talkers: `10 x (3 x 50 + 6 x 4)` = about **1,700 pps**
- video out: `10 x 3 x 50` = **1,500 pps**
- in: `10 x (17 + 50 + 50)` = about **1,200 pps** (more with `f`)
- total: **about 8,000 pps without suppression, about 4,400 pps with it**
- *Measured in G0-d and re-measured in G0-e (Chrome, 12 s of silence): a silent sender makes 4 to 9 packets per second (about 5 on average) with suppression alone,
  and the same with RED on top and with encryption on top. (The first G0-d test had only 2 s of silence between tones and wrongly showed "about 10 with RED": P66.)
  So the total stays about 4,400 pps with RED, and 4 to 9 pps is the figure to use for a silent person.*

**CPU.** Calibrating on the one measurement (900 pps is about 10%): about 110 pps per 1% of the machine.
- 8,000 pps: about **73%** (over the 70% target)
- 4,400 pps: about **40%**

So at 10 people the design only fits the free machine **if** voice silence suppression (or audio last-N, ADR 17) and
layer gating are both on. The load test (`11`, T-LOAD-01) replaces this estimate with a measurement.

**Memory.** 10 uplink plus 10 downlink connections. If each costs about 5 MB (assumption), 100 MB plus the 41 MB base.
Fits in 350 MB.

**Ports.** With one downlink per person (ADR 16) a person uses 1 viewer port, not 9. The 100 ports then allow
**100 people on the server**, which is more than the CPU can carry. The CPU cap (NFR-11) decides, not the ports.

## 4. The levers, in the order to pull them

| # | Lever | Effect | Cost |
|---|---|---|---|
| 1 | Opus silence suppression (DTX) on every sender | voice packets from silent people fall from 50 to about 4 per second | A very short cut at the start of speech on some lines; the receiver's `guessed` number counts the silence, so the stats line must tell them apart |
| 2 | Layer gating: a sender stops layers nobody needs | uplink and server input fall by about 55% | The server must tell the sender which layers to send; a change of need takes about 1 s |
| 3 | Voice last-N: forward only the voices of the 5 most recent speakers | voice out falls to `10 x 5 x 50` = 2,500 pps at worst | A person talking for the first time after a long silence is cut for up to 200 ms; ADR 17 |
| 4 | Hidden people get no video | already in the design | none |
| 5 | Lower `h` to 350 kbps for the second and third tile | out falls by about 20% | softer picture |
| 6 | A bigger machine | solves all | cost (the free A1 Ampere shape if Oracle has room, or paid) |

Levers 1 and 2 are in version 1. Levers 3 to 5 are built only if the load test needs them.

## 5. Mobile data (shown to the user)
Download at 3 main tiles: about 1.7 Mbps, which is about **0.75 GB per hour**. Upload: `q + h` about 0.65 Mbps,
**0.3 GB per hour** (more when someone needs `f`). The app offers audio only and a data saver mode (UC-23).

## 6. Limits that follow (so nothing surprises you)
- One call of 10 on this machine may sit near 70% CPU. Two calls of 10 at once will not fit. The server cap
  (NFR-11, first 30 people) refuses the extra call with `server_busy`, **before** anyone rings.
- If the load test shows over 70% at 10 people, the version 1 limit is lowered (for example to 8) by changing one
  number, and the PRD is updated; nothing else changes.
- The Oracle micro machine has 1 GB of memory: swap (2 GB) exists but must not be used during a call.

## 7. Effect of end-to-end encryption and the TCP path on the model (ADR 22 and 23)
- **Server CPU does not change for encryption:** the server never decrypts, and the packet count stays the same.
- **Bytes change a little:** each frame carries **exactly 30 more bytes** (16 tag + 12 IV + 2; measured in G0-e on audio and video). A talking person's voice
  goes from about 42 to about 54 kbps. Picture: +3.6 kbps per layer at 15 fps (+7.2 at 30 fps), about 11 kbps for a sender with 3 layers; that is a few percent
  of the small layer and under 1% of the large one (the old text said "well under 1%" for all layers, which is not true for the small one). Silence adds about
  1 kbps (4 to 9 packets per second of about 32 bytes). Re-run the formulas in section 3 with 54 in place of 42; the cap in section 4 is only trusted after the load test anyway.
- **TCP viewers cost more per kbps** (acknowledgements, retransmissions, one more thread per connection) and give worse delay,
  so they are limited to `MAX_TCP_PEERS` and get factor 0.6 on their estimate (`17` section 3.3).
- The load tool (`11` section 4) sends random bytes after the unencrypted frame start, so it loads the server exactly as encrypted
  media would.

## 8. Measured in G7 (2026-12-16 and 17, development PC with 8 cores, loopback, synthetic media)

One call of 10 people, 10 minutes, all three layers sent, 3 main tiles per viewer, 3 people talking in turn, no silence
suppression. How it was measured and what it does not show: `reports/G7.md`.

| NFR | Target | Measured |
|---|---|---|
| NFR-04 forwarding delay | under 30 ms p95 | 1 ms p95, 4 ms p99 |
| NFR-10 people in one call | 10 | 10, no video packet lost of 1,294,729 |
| NFR-12 CPU | under 70% of the machine | 10.7% of this PC (86% of one core). **Not measured on the real server** |
| NFR-13 memory | under 350 MB | 242 MB peak (565 MB before the fix of P113) |
| NFR-14 traffic in plus out | under 60 Mbps | 41.5 Mbps (22.2 in, 19.3 out) |
| NFR-15 back after a restart | under 20 s | 5 s, with 5 browsers and encryption on |
| NFR-27 names on controls, web | 100% | 100% on the 8 screens the browser test visits |

NFR-11: a cap of 30 is three full calls, about 700 MB. On a server with 1 GB or less, use 20.
