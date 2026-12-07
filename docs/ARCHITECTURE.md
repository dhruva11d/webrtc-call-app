# call-app architecture

Everything here was traced in the code of this folder, or observed on the wire (SDP of a real browser offer against this server, 2026-12-02). Where something was **not** observed, it says so. The diagrams are Mermaid: open this file in VS Code's Markdown preview or on GitHub.

**Status words used below**

| Word | Meaning |
|---|---|
| Implemented | in the code, and covered by a test or a run described in the evidence column |
| Partial | exists but with a stated limit |
| Not implemented | absent from the code; listed so nobody assumes it |

---

## 1. Code map

### Entry points
| File | What it does |
|---|---|
| `cmd/sfu/main.go` | Parses flags, reads `SFU_ROOM_SECRET` (`roomauth.New`; empty = open mode), builds the WebRTC API (`rtc.NewAPI`), registers the static page server (`no-store`) and the nine call endpoints, then `http.ListenAndServe`. |
| `cmd/roomtoken/main.go` | Prints a token: `Sign(role, room, user, ttl)`, or `CallToken` (role `call`). Reads the same secret from the environment. |

### Packages (`internal/`)
| Package | Key symbols | Responsibility |
|---|---|---|
| `roomauth` | `New`, `Sign`, `Verify`, `CallToken`, `Check`, `denyReason` | Token = `expiry.HMAC-SHA256(role\|room\|user\|exp)`. Roles `pub`, `sub`, `metrics`. A call token is two tokens joined by `~` (pub for one user, sub for the room). `Check` answers 401 and logs the reason, never the token. |
| `rtc` | `Options`, `Validate`, `NewAPI` | The Pion API used for **publisher** connections: default codecs and default interceptors (NACK, receiver/sender reports, TWCC, stats), optional single UDP port for all publishers, UDP4 only, optional public IP for NAT. |
| `bwe` | `Rig`, `NewRig`, `ListenUDP`, `Estimate`, `Sampler` | One **per viewer**: its own UDP socket (from `-viewer-udp-ports`), its own Pion API with the Google congestion control (GCC) estimator and the TWCC header extension, wrapped in a `netem.ShapedConn` so loss and rate limits can be injected. |
| `simulcast` | see below | Signaling handlers, room registry, layer selector, stats, metrics, call log upload. |
| `adapt` | `BWEAdapter` (`ObserveWithLoss`), `LossAdapter`, `fittingLayer`, `layerOrder q,h,f` | Turns the estimate (or reported loss) into a target layer: needs per layer 150 / 500 / 1500 kbps with 0.85 headroom, steps down only on evidence (loss, or many low readings), steps up after a settle time or when the estimate is pinned by the sender, backs off after a failed step up. |
| `rtprewrite` | `Rewriter` (`BeginSource`, `Rewrite`) | Keeps one continuous sequence number and timestamp line per viewer when the source layer changes (offsets; late packets do not move the reference). |
| `sdp` | `DecodeOffer`, `StripRTX`, `Negotiate` | Removes RTX from the publisher's offer (why: the NACK row in section 9), then creates the answer and waits for ICE gathering to complete. |
| `codec`, `vp8`, `h264` | `codec.Keyframe(mime)`, `vp8.IsKeyframe`, `h264.IsKeyframeStart` | Keyframe detection per codec. For H264 a keyframe start is the SPS NAL, not the IDR. |
| `netem` | `ShapedConn`, `Shaper` | Token-bucket rate limit (200 ms max queue) and random loss on a viewer's socket. Used by `/simulcast-impair` and the estimator lab. |

### The `simulcast` package
| File | Key symbols | Responsibility |
|---|---|---|
| `registry.go` | `simRegistry`, `simLayer`, `roomSet`, `RoomHandler`, `newPublisher`, `dropPublisher`, `dispatch`, `dispatchAudio`, `askKeyframe`, `recordRate` | One registry per `room/user` holding that publisher's layers (`q`,`h`,`f`), its viewers, measured layer rates and keyframe counters. `dispatch` hands each video packet to every viewer (skipping viewers set up for another codec); `dispatchAudio` hands Opus packets to viewers that asked for audio. `RoomHandler` lists live publishers of a room. |
| `publish.go` | `PublishHandler`, `OnTrack` loop | `POST /simulcast`. Validates names, checks the `pub` token, strips RTX, creates the publisher connection, answers. Per received track: Opus goes to `dispatchAudio`; video (VP8/H264 only) runs the loop `seqTracker.accept` then counters then `dispatch`. |
| `subscribe.go` | `SubscribeHandler` | `POST /simulcast-sub`. Checks the `sub` token, builds a `bwe.Rig` and a connection with one video track (publisher's codec, VP8 if none yet) and an Opus track if the offer has audio, creates the `simSub` and its `selector`, starts the RTCP reader (PLI, FIR, receiver reports), answers with `X-Sub-Id`. |
| `selector.go` | `selector.handle`, `setTarget` | Per viewer. Forwards the current layer. When the target differs it waits for a keyframe **of the target layer** (asking for one at most every 500 ms), switches on it, and rewrites sequence and timestamps. |
| `sub.go` | `simSub`, `onEstimate`, `onLoss`, `setAuto` | Viewer state. `onEstimate` (every estimate) feeds `BWEAdapter`; `onLoss` (receiver reports) records loss and feeds `LossAdapter` in loss mode. |
| `control.go` | `SelectHandler`, `ImpairHandler` | `POST /simulcast-select` (layer `q`/`h`/`f`/`auto`, policy `bwe`/`loss`), `POST /simulcast-impair` (loss %, cap kbps). Both need the room's `sub` token. |
| `stats.go` | `StatsHandler`, `SeriesHandler`, `logLoop`, `record` | Per-viewer numbers, a bounded time series, and the one-line-per-second server log. |
| `metrics.go` | `MetricsHandler` | Hand-written Prometheus text. Needs a `metrics` token when a secret is set. |
| `seqtrack.go` | `seqTracker.accept` | Counts received, lost and recovered packets per layer; lets a late packet that fills a gap through once. |
| `calllog.go` | `CallLogHandler` | `POST /call-log`: validated names, 64 KB body, 200 rows, 20 MB per file; one CSV per call. |

### Browser pages (`web/`)
`simulcast.html` publishes (3 encodings, VP8 preferred, `?audio=1`), `simulcast-view.html` watches one publisher with layer buttons and a chart, `simulcast-grid.html` polls `/simulcast-room` every 3 s and shows one auto-adapting tile per publisher.

### Phone app (outside this folder)
`C:\Users\HP\StudioProjects\webrtc_android\lib\call_page.dart`: `_join` (capture, publish, start timers), `_startPublish`, `_republish`, `_poll`, `_watch`, `_unwatch`, `_stats` (also watches for lost network interfaces), `_leave`, log upload `_flush`.

### Endpoints
| Endpoint | Method | Token role | Purpose |
|---|---|---|---|
| `/` pages | GET | none | static files |
| `/simulcast?room=&user=` | POST | `pub` for that room and user | publisher offer, answer |
| `/simulcast-sub?room=&from=&layer=` | POST | `sub` for the room | viewer offer, answer, header `X-Sub-Id` |
| `/simulcast-room?room=` | GET | `sub` | `{"publishers":[...]}` live in the room |
| `/simulcast-select?id=` | POST | `sub` | layer or auto, policy |
| `/simulcast-impair?id=` | POST | `sub` | loss and cap (experiments) |
| `/simulcast-sub-stats?id=`, `/simulcast-sub-series?id=` | GET | `sub` | viewer numbers |
| `/call-log?room=&user=&case=` | POST | `pub` | phone log rows |
| `/metrics` | GET | `metrics` | Prometheus text |

A call token is accepted wherever a `pub` token for its user or a `sub` token for its room is. With no secret every endpoint is open.

---

## 2. Execution flow, in order

1. **Start.** `sfu.exe` reads flags and the secret, sets the viewer UDP port range, creates the publisher API (`rtc.NewAPI`, one UDP port if `-udp-port`), registers the routes, listens.
2. **Token.** `roomtoken -role call -room demo -user dhruva` prints the token the phone types in. Nothing is stored server side; the server recomputes the HMAC on every request.
3. **Publish.** The phone captures camera (720p, falls back to 480p) and microphone, creates a connection, adds audio and a video transceiver with three encodings (`q` 1/4 scale cap 150 kbps, `h` 1/2 cap 500 kbps, `f` full cap 1.5 Mbps), prefers H264 (VP8 if the phone has none), waits for ICE gathering (max 8 s), and POSTs the offer to `/simulcast`. The server checks the token, validates names, removes RTX, creates a connection, answers. The phone applies the answer; ICE and DTLS run; media starts.
4. **Receive on the server.** `OnTrack` fires for the audio track and once per layer. Each video packet: sequence check, counters, `dispatch` to viewers. A PLI is sent to the phone when a layer starts and whenever a keyframe is needed.
5. **Wait for the other person.** The phone polls `GET /simulcast-room` every 3 s. The list shows publishers that have at least one layer.
6. **Watch.** When another name appears, the phone creates a receive-only connection (video and audio), POSTs to `/simulcast-sub?from=NAME&layer=h`, reads `X-Sub-Id`, immediately POSTs `/simulcast-select?id=...&layer=auto&policy=bwe`, and applies the answer.
7. **Adapt.** Once a second the estimate is read, the adapter proposes a layer, the selector waits for a keyframe on that layer and switches.
8. **Observe.** Every 2 s the phone samples its own stats into the log, every 5 s it uploads rows to `/call-log`. The server logs once a second per viewer and exposes `/metrics`.
9. **Leave or fail.** See diagram 8. There is no "leave" request: closing the connections is the only signal.

Error responses: 400 for bad names or layer, 401 for token problems (reason in the server log), 405 for non-POST on control endpoints, 500 for connection setup failures; `/call-log` additionally refuses oversized bodies.

---

## 3. Diagram 1: complete system

Status: implemented, except the parts marked in the legend.

```mermaid
flowchart LR
  subgraph TS["Tailscale network (encrypted tunnel)"]
    PA["Phone A<br/>Flutter app, Call tab<br/>name dhruva"]
    PB["Phone B<br/>Flutter app, Call tab<br/>name friend"]
    BR["PC browser<br/>simulcast-grid.html<br/>viewer token"]
  end
  subgraph PC["PC: call-app process (sfu.exe)"]
    HTTP["HTTP mux :8090<br/>pages and signaling"]
    AUTH["roomauth<br/>HMAC tokens"]
    REG["simulcast registry<br/>room/user -> layers q h f, viewers"]
    PUB["publisher connections<br/>rtc.NewAPI, UDP port 50000"]
    RIG["viewer connections<br/>bwe.Rig each, UDP 50001-50100<br/>GCC estimator, selector"]
    MET["/metrics and /call-log"]
  end
  CW["callwatch.mjs<br/>CSV every 2 s"]
  PG["Prometheus + Grafana<br/>Docker, optional"]
  LOGS[("calllogs/*.csv")]

  PA -- "HTTP POST offer/answer, room poll" --> HTTP
  PB -- "HTTP POST offer/answer, room poll" --> HTTP
  BR -- "HTTP GET page, POST offer" --> HTTP
  HTTP --> AUTH
  HTTP --> REG
  PA == "SRTP media UDP" ==> PUB
  PB == "SRTP media UDP" ==> PUB
  PUB --> REG
  REG --> RIG
  RIG == "SRTP media UDP" ==> PA
  RIG == "SRTP media UDP" ==> PB
  RIG == "SRTP media UDP" ==> BR
  PA -- "log upload" --> MET
  MET --> LOGS
  CW -- "GET /metrics" --> MET
  CW --> LOGS
  PG -- "scrape /metrics" --> MET
```

Not in the picture because it does not exist in `call-app`: a TURN or STUN server, a public HTTPS front (`deploy/Caddyfile` is prepared, never deployed).

---

## 4. Diagram 2: the 1:1 application

Four PeerConnections exist for one call: each phone has one sending and one receiving connection to the SFU. The two phones never connect to each other.

```mermaid
flowchart LR
  subgraph A["Phone A (name dhruva)"]
    AC["camera + mic"]
    AP["sending connection<br/>3 video layers + Opus"]
    AV["receiving connection<br/>1 video + 1 Opus"]
    AR["screen + speaker"]
  end
  subgraph S["SFU"]
    RA["registry room/dhruva<br/>layers q h f"]
    RB["registry room/friend<br/>layers q h f"]
    SA["viewer of friend<br/>selector, estimator"]
    SB["viewer of dhruva<br/>selector, estimator"]
  end
  subgraph B["Phone B (name friend)"]
    BC["camera + mic"]
    BP["sending connection<br/>3 video layers + Opus"]
    BV["receiving connection<br/>1 video + 1 Opus"]
    BR2["screen + speaker"]
  end
  AC --> AP --> RA --> SB --> BV --> BR2
  BC --> BP --> RB --> SA --> AV --> AR
```

Each phone receives **one** video layer of the other at a time, chosen by the SFU for that phone's network. The sender's own layers are all sent to the SFU regardless (about 150 + 500 + 1500 kbps at the caps), so the phone's **uplink** is the limit that no receiver-side choice can lift.

---

## 5. Diagram 3: signaling, who creates the offer

Signaling is two plain HTTP POSTs per connection. There is no WebSocket, no server push and no trickle ICE: the **phone** creates every offer, waits until its own ICE candidates are gathered, and sends them inside the SDP. The SFU never offers.

```mermaid
sequenceDiagram
  participant P as Phone (offerer)
  participant H as SFU HTTP handler
  participant A as roomauth
  participant C as SFU PeerConnection
  Note over P: createOffer, setLocalDescription
  Note over P: wait for ICE gathering complete (max 8 s)
  P->>H: POST /simulcast?room&user&token, body offer SDP
  H->>A: Check(role pub, room, user)
  A-->>H: ok, or 401 and a logged reason
  H->>H: validate names, decode offer, StripRTX
  H->>C: new PeerConnection, setRemoteDescription(offer)
  C->>C: createAnswer, setLocalDescription
  C-->>H: gathering complete (candidates in the SDP)
  H-->>P: 200 JSON answer SDP
  Note over P: setRemoteDescription(answer)
  Note over P,C: ICE checks, DTLS handshake, SRTP keys start here (diagram 5)
```

The receive side is the same sequence on `/simulcast-sub` with role `sub`; the answer additionally carries the header `X-Sub-Id`, which the phone uses for `/simulcast-select`.
Evidence: SDP of a browser offer posted to this server (2026-12-02): offer `a=setup:actpass`, `a=simulcast:send q;h;f`, RTX present; answer `a=setup:active`, `a=simulcast:recv q;h;f`, no RTX, `recvonly`, host candidates in the answer.

---

## 6. Diagram 4: call establishment

Status: implemented. Verified with two headless browsers (`call-check.mjs`, 9 checks). **Not** yet verified with two phones.

```mermaid
sequenceDiagram
  participant A as Phone A (dhruva)
  participant S as SFU
  participant B as Phone B (friend)
  A->>S: POST /simulcast (offer) as dhruva
  S-->>A: answer
  A-)S: media: audio + layers q h f
  Note over S: room now lists dhruva
  loop every 3 s
    A->>S: GET /simulcast-room
    S-->>A: publishers = dhruva only (nobody else yet)
  end
  B->>S: POST /simulcast (offer) as friend
  S-->>B: answer
  B-)S: media: audio + layers q h f
  A->>S: GET /simulcast-room
  S-->>A: publishers = dhruva, friend
  A->>S: POST /simulcast-sub?from=friend&layer=h (offer: recvonly video + audio)
  S-->>A: answer, header X-Sub-Id
  A->>S: POST /simulcast-select layer=auto policy=bwe
  S-->>A: 204
  S-)A: friend's audio and one video layer
  B->>S: GET /simulcast-room
  S-->>B: publishers = dhruva, friend
  B->>S: POST /simulcast-sub?from=dhruva&layer=h
  S-->>B: answer, X-Sub-Id
  B->>S: POST /simulcast-select auto bwe
  S-)B: dhruva's audio and one video layer
```

The phone that joins first finds the other one on its next 3-second poll, so the first picture appears up to 3 s plus the connection setup after the second person joins.

---

## 7. Diagram 5: the WebRTC connection (SDP, ICE, DTLS, SRTP)

Status: implemented, observed in the SDP above. Candidate checks and DTLS packets were **not** captured on the wire; the roles below follow the SDP and Pion's source.

```mermaid
sequenceDiagram
  participant P as Phone (ICE controlling, DTLS server)
  participant S as SFU (ICE controlled, DTLS client)
  Note over P: offer SDP: ice-ufrag, ice-pwd, fingerprint, setup actpass, host candidates only
  P->>S: (inside HTTP POST) offer
  Note over S: answer SDP: own ufrag and pwd, fingerprint, setup active, UDP4 host candidates on port 50000 or the viewer port
  S-->>P: (inside HTTP response) answer
  P->>S: STUN binding request on each candidate pair (connectivity check)
  S->>P: STUN binding request and response
  Note over P,S: a pair succeeds, the controlling side nominates it, state: connected at ICE level
  S->>P: DTLS ClientHello (SFU is the DTLS client)
  P->>S: DTLS ServerHello, certificate
  Note over P,S: handshake checked against the fingerprints from the SDP
  Note over P,S: SRTP keys exported from DTLS (use_srtp), connectionState = connected
  P-)S: SRTP and SRTCP media on the same UDP port
  S-)P: STUN keepalive every 2 s, consent as long as packets arrive
```

Facts behind it:
- Both ends use ICE with host candidates only (`iceServers: []` in the phone app and in all three pages; `SetNetworkTypes(UDP4)` on the server). The candidates in the answer were the PC's Tailscale, Wi-Fi and WSL-adapter addresses, all with the same port. So a call works only if the phone can reach one of those addresses over UDP, which is what Tailscale provides. **Peer-reflexive** candidates appear from the checks themselves.
- The server is a normal (full) ICE agent, not ICE-lite: no `a=ice-lite` in the answer.
- Offerer is controlling, answerer is controlled, per RFC 8445 and Pion's code; DTLS role: the answer chose `setup:active` (checked on the wire), so the SFU is the DTLS client.
- Media and RTCP share one port (`a=rtcp-mux` in the answer), and audio and video share one transport (`a=group:BUNDLE 0 1`), so one ICE and DTLS handshake serves both.

---

## 8. Diagram 6: media flow

Status: implemented. Video: VP8 and H264 only; other codecs are dropped. The server does not decode.

```mermaid
flowchart TB
  subgraph PH["Sending phone"]
    CAP["camera 720p 24 fps<br/>microphone"]
    ENC["video encoder: 3 simulcast layers<br/>q 320x180 cap 150k<br/>h 640x360 cap 500k<br/>f 1280x720 cap 1.5M<br/>Opus audio"]
  end
  subgraph SF["SFU"]
    ONT["OnTrack per layer (rid q h f)"]
    SEQ["seqTracker.accept<br/>count lost and recovered<br/>forward late fill once"]
    DSP["dispatch to each viewer<br/>skip if codec differs"]
    SEL["selector per viewer<br/>only the chosen layer<br/>switch on keyframe"]
    RW["rtprewrite<br/>continuous seq and timestamp"]
    TR["TrackLocalStaticRTP<br/>SRTP encrypt"]
    AUD["dispatchAudio<br/>Opus to viewers that asked"]
  end
  subgraph RX["Receiving phone"]
    DEC["decode (hardware or software)"]
    REN["render and play"]
  end
  CAP --> ENC -->|"RTP over SRTP"| ONT --> SEQ --> DSP --> SEL --> RW --> TR -->|"RTP over SRTP"| DEC --> REN
  ENC -->|"Opus RTP"| ONT
  ONT -->|"audio"| AUD --> TR
```

- Audio takes the same connection but a separate track and **no layer choice**: one Opus stream is copied to every viewer that asked for audio. There is no audio-specific adaptation or redundancy beyond the negotiated Opus parameters `minptime=10;useinbandfec=1`.
- Each viewer's picture is bounded by the layer table above: at most 720p at 1.5 Mbps in the current caps.
- Evidence: `selector_test.go`, `h264_test.go`, `seqtrack_test.go`, `call-check.mjs` (audio and video arrive, audio not silent), `metrics-check.mjs` (per-layer rates move).

---

## 9. Diagram 7: RTCP feedback and adaptation

Status: implemented as shown. All loops run inside Pion interceptors or the files named; on the **phone** side libwebrtc runs its own estimator for the uplink (diagram note below).

```mermaid
flowchart LR
  subgraph UP["Uplink: phone sends, SFU receives"]
    S1["phone sender"]
    R1["SFU receive side"]
    S1 -- "RTP layers q h f" --> R1
    R1 -- "NACK: gap seen by the nack generator" --> S1
    S1 -- "same packet again (original SSRC)" --> R1
    R1 -- "PLI: layer start or keyframe needed" --> S1
    R1 -- "receiver reports, TWCC feedback" --> S1
  end
  subgraph DOWN["Downlink: SFU sends, viewer phone receives"]
    S2["SFU viewer connection"]
    R2["viewer phone"]
    S2 -- "RTP chosen layer, TWCC header extension, sender reports" --> R2
    R2 -- "NACK" --> S2
    S2 -- "retransmit from send buffer" --> R2
    R2 -- "PLI or FIR" --> S2
    R2 -- "receiver report: fraction lost" --> S2
    R2 -- "TWCC feedback" --> S2
  end
  R2 -. "PLI from viewer" .-> PLI["askKeyframe: PLI to the publisher layer<br/>viewer PLIs limited to one per 1.5 s per layer"]
  PLI -.-> R1
  S2 --> EST["GCC estimator (per viewer)"]
  EST -- "estimate each second" --> AD["BWEAdapter: needs 150 / 500 / 1500 kbps, 0.85 headroom"]
  R2 -. "reported loss, valid 4 s" .-> AD
  AD -- "target layer" --> SEL["selector.setTarget"]
  SEL -- "needs keyframe on target" --> PLI
```

What was seen on the wire: the answer advertises `nack`, `nack pli`, `ccm fir`, `transport-cc` and `goog-remb` feedback and the transport-wide-cc header extension for video, and `transport-cc` for audio. The RTCP packets themselves were not captured; their effect shows in the server's per-viewer `bwe:` log lines (the estimate moves with `usage=` states) and in the loss and keyframe counters.

Per feature, what is real:

| Feature | Status | Where, and evidence |
|---|---|---|
| NACK and retransmission, uplink | Implemented | Pion default interceptors (generator sends NACKs, `seqTracker` lets the retransmitted packet through once). RTX is removed from the offer so repairs arrive on the original stream. Phone logs: more than 99.5 % of loss repaired per layer (earlier test, `sfu-lab`) |
| NACK and retransmission, downlink | Implemented | Pion NACK responder interceptor on each viewer connection. Not separately tested here |
| PLI from a viewer | Implemented | RTCP reader in `subscribe.go` calls `askKeyframe`; `TestViewerPLIsAreRateLimitedButLayerSwitchesAreNot` |
| Keyframe on layer switch | Implemented | `selector.handle`; H264 waits for SPS (`TestH264SwitchWaitsForSPSNotIDR`) |
| Loss reports | Implemented | receiver reports to `simSub.onLoss`; the bwe policy uses the last report if younger than 4 s |
| Bandwidth estimation | Implemented, with a limit | Pion GCC per viewer from TWCC. It is a signal: it grows while the sender is the limit and snaps to about 1.5x the sent rate after a step up, so the adapter steps down only with loss or many low readings, and steps up after a settle time (`adapt/bandwidth_test.go`, PC estimator lab: 9 layer changes in 8 s became 1 in 84 s on a 3000 kbps cap) |
| Layer switching | Implemented | `selector`, with continuity (`TestSwitchKeepsOldLayerUntilKeyframeAndStaysContinuous`) |
| REMB | Not implemented | `goog-remb` appears in the negotiated feedback list, but nothing in `call-app` reads REMB; the estimator uses TWCC |
| FEC / audio redundancy | Not implemented | only Opus in-band FEC is negotiated; no control by the SFU |

Phone note (observed, in `sfu-lab` phone tests): after a route change the phone's **own** sender estimator holds about 650 kbps for around 35 s (`qualityLimitationReason=bandwidth`). That limit is in libwebrtc on the phone, not in this server.

---

## 10. Diagram 8: termination and recovery

```mermaid
sequenceDiagram
  participant A as Phone A
  participant S as SFU
  participant B as Phone B
  Note over A: user presses Leave
  A->>A: stop timers, upload final log rows (POST /call-log)
  A->>A: close receiving connection, close sending connection, stop camera and mic
  Note over S: no HTTP leave message exists
  Note over S: no packets from A: ICE disconnected after 5 s (Pion default)
  Note over S: ICE failed 25 s later, about 30 s in total (measured with closed browser pages)
  S->>S: publisher connection Failed: dropPublisher, remove layers, Close
  S->>S: A's viewer connection Failed: stop, remove from registry
  B->>S: GET /simulcast-room (next 3 s poll)
  S-->>B: publishers = friend only
  B->>B: dhruva is gone: unwatch, close receiving connection, status waiting for the other person
```

Recovery cases (all driven by the phone; the server only reacts to connection state):

```mermaid
flowchart TB
  F1["phone sending connection: Disconnected"] -->|"4 s timer"| RP["_republish"]
  F2["phone sending connection: Failed"] --> RP
  F3["phone sees a network interface disappear<br/>(checked every 2 s)"] --> RP
  F3 --> UW["_unwatch"]
  F4["phone receiving connection: Disconnected"] -->|"4 s timer"| UW
  F5["phone receiving connection: Failed or Closed"] --> UW
  F6["other person no longer in the room list"] --> UW
  RP --> RP2["close old sending connection, new offer to /simulcast<br/>(same name), retry every 3 s until it works"]
  RP2 --> SV["server: newPublisher resets that publisher's layers<br/>viewers of this publisher stay registered"]
  UW --> W2["next 3 s poll: _watch creates a new receiving connection<br/>and a new /simulcast-sub"]
```

- **Server side crash of a viewer or publisher connection** (`Failed`/`Closed`): handlers in `publish.go` and `subscribe.go` clean up; tests `TestDropPublisherRemovesOnlyThatConnectionsLayers`, `TestStopLeavesEstimatorToThePeerConnection`, and the teardown checks of `load-check.mjs` (goroutines return to baseline) cover this.
- **Server restart:** all state is in memory. The phones' connections fail, they republish and re-watch; this exact path was measured in `sfu-lab` phone runs (media back about 4 s after a network change, full video about 12 s), not re-run in `call-app`.
- **ICE restart: Not implemented.** Neither the server nor the phone app ever restarts ICE on a live connection; recovery always builds a new connection with a new offer. There is no reconnection of a viewer by the server.
- **Departure detection is slow (about 30 s)** because there is no leave message: 5 s `defaultDisconnectedTimeout` plus 25 s `defaultFailedTimeout` in Pion's ICE agent. Measured: 33 s after headless-Chrome pages were closed (`load-check.mjs`). **Not measured** for the phone's Leave button, which closes its connections cleanly; the shutdown alert it sends may or may not shorten this on the server.
- **Registry growth:** `rooms.get` creates a registry per room/user that is never freed. It is empty after everyone leaves but not removed (known, not changed).

---

## 11. Implemented, partial, not implemented

| Area | Status | Note |
|---|---|---|
| Signaling by HTTP POST, non-trickle | Implemented | no push, polling every 3 s |
| Tokens, roles, rooms, call token | Implemented | HMAC, expiry, no revocation, tokens in URLs |
| Publish 3 simulcast layers (VP8, H264) | Implemented | phone prefers H264 |
| One-layer forwarding with keyframe-gated switching | Implemented | |
| NACK repair, PLI, loss reports | Implemented | |
| Bandwidth-based layer choice | Partial | estimate is a signal, not capacity; tuned on the PC lab and phone logs of `sfu-lab` |
| Audio forwarding | Implemented | no adaptation |
| Rooms with more than two people | Implemented (grid), not the goal | the phone app watches the first other publisher only |
| Departure detection | Partial | about 30 s |
| Reconnection | Partial | rebuild, not ICE restart |
| Metrics, CSV logs, Grafana | Implemented | dashboard never seen with live phone data |
| TURN / STUN / TCP / IPv6 media | Not implemented | UDP over IPv4 host candidates only |
| Public HTTPS deployment | Not implemented | files prepared, never run |
| Two-phone call over Tailscale share | Not tested | planned next |
| Mobile-data and route-change behaviour of this exact folder | Not tested | tested on the phone against `sfu-lab` earlier |
