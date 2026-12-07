# Product requirements: 1:1 video call with rooms

> **Superseded by [PRODUCT_DESIGN.md](PRODUCT_DESIGN.md)** (2026-12-02). This file describes a room-link product; the product you chose is WhatsApp-style calling with accounts and ringing. Kept for its gap analysis of the media side, which still applies.

Goal: a person creates a room, shares a link, one other person joins, and the two talk with video and sound. Works on Android and in a desktop browser, over the internet, on bad networks.

How to read this file
- **Priority** (MoSCoW): **M** must for a first public release, **S** should, **C** could, **W** won't now.
- **Today** is the state of `call-app` as verified in this repo: **Done**, **Partial**, **None**.
- Numeric targets in section 3 are **proposed targets, not measurements**. Each one needs a test that proves it before it is called met.

---

## 0. Scope and honest framing

**Product definition.** Strictly 1:1 (two participants per room). Group calls are out of scope (W), but the architecture must not block them later.

**Users.**
1. *Host*: creates the room, shares the link.
2. *Guest*: opens the link, joins with no account.
3. *Operator* (you): runs the server, sees health, handles abuse.

**An architecture question to settle once, deliberately.** For exactly two people the industry default is peer-to-peer media with a TURN fallback; an SFU is not required. This project chose its own SFU for good reasons: per-viewer layer adaptation, one place to measure and log quality, and a path to group calls and recording. The price is that every call costs server bandwidth (about 2 x the sent rate) and the server becomes a single point of failure. Keep the SFU, but write the reason down as a decision (ADR) so it is a choice, not an accident.

**Biggest gaps today (in order of how much they block a real product):**
1. No TURN and UDP/IPv4 only: calls fail on many corporate, school and carrier networks.
2. No "create a room" capability: tokens are minted by a command-line tool that holds the master secret.
3. Nothing enforces 2 people per room.
4. No browser call client; the browser pages are lab pages.
5. No TLS, no domain, no deployment (camera in a browser needs HTTPS).
6. Signaling is polling every 3 s; a leaving person is noticed after about 30 s.

---

## 1. Functional requirements

### 1.1 Rooms (the core of this request)
| ID | Requirement | Pri | Today |
|---|---|---|---|
| R1 | A host can create a room with one action; the server returns a room id that cannot be guessed (at least 128 bits of randomness) | M | **None** (names are typed; a room exists when someone publishes) |
| R2 | The host gets a shareable join link containing no long-lived secret | M | **None** |
| R3 | Opening the link takes the guest straight to a pre-join screen (camera and microphone preview, name, device choice) | M | **None** |
| R4 | A room holds **at most 2 participants**; a third join is refused with a clear message | M | **None** (the server accepts any number of publishers) |
| R5 | Room states are explicit: `created`, `waiting` (1 inside), `active` (2 inside), `ended`, `expired` | M | **None** |
| R6 | A room expires if nobody joins within a set time (proposed 24 h) and after the call ends it cannot be reused unless the host chooses so | M | **None** |
| R7 | Host can end the room for everyone | S | **None** |
| R8 | Host can lock the room (no more joins) and can remove the guest | S | **None** |
| R9 | A participant who drops can rejoin the same room within a grace period and takes back their slot | M | **Partial** (phone rebuilds its connections; no slot concept) |
| R10 | Optional room password or "knock and wait for host approval" | C | **None** |
| R11 | Scheduled rooms, recurring links, calendar invites | W | none |

### 1.2 Identity and access
| ID | Requirement | Pri | Today |
|---|---|---|---|
| A1 | Guests join without an account, with a display name only | M | **Partial** (name is part of the token) |
| A2 | The server, not a CLI, issues short-lived join tokens bound to room and participant slot (proposed 15 min to first connect, then renewable during the call) | M | **Partial** (tokens exist; they are minted by `roomtoken` with the master secret) |
| A3 | The master secret never leaves the server; clients never see it | M | **Done** (only the server and the token tool hold it) |
| A4 | Optional host accounts (email or social login) so a host keeps a room list and history | S | **None** |
| A5 | Token revocation (kick, end room) | S | **None** (tokens simply expire) |
| A6 | Tokens are not placed in URLs that get logged or shared (use a header or a short-lived exchange) | M | **None** (tokens are in query strings) |
| A7 | Roles inside a room: host and guest, enforced by the server | S | **None** |

### 1.3 The call itself
| ID | Requirement | Pri | Today |
|---|---|---|---|
| C1 | Two-way video and audio between the two participants | M | **Done** (verified with headless browsers; **not yet two phones**) |
| C2 | Mute and unmute microphone, camera on and off | M | **Done** locally in the Android app |
| C3 | The other person **sees** that you are muted or camera-off (a status, not a black frame) | M | **None** (only the local track is disabled) |
| C4 | Switch front and back camera | M | **Done** in the Android app |
| C5 | Speaker and earpiece toggle | S | **Done** in the Android app |
| C6 | Leave the call; the other person is told immediately | M | **Partial** (connections close; the other side learns after about 30 s) |
| C7 | Picture-in-picture self view, full-screen remote view, orientation changes | M | **Partial** (basic layout; not specified or tested) |
| C8 | Network-adaptive quality: lower resolution before freezing; recover when the network does | M | **Partial** (layer choice works; tuning ongoing; sender-side ramp-up after a route change takes about 35 s) |
| C9 | Audio keeps priority over video when bandwidth is scarce | M | **None** (audio has no adaptation; no policy that protects it) |
| C10 | Reconnect automatically after a network change or short outage, and tell the user what is happening ("reconnecting") | M | **Partial** (rebuild after loss exists; UI wording and time limits are not defined) |
| C11 | Call timeout or "other person left" screen with a rejoin option | M | **Partial** |
| C12 | Screen sharing | C | **None** |
| C13 | In-call text chat | C | **None** |
| C14 | Recording | W | none (adds consent, storage and legal duties) |
| C15 | Noise suppression, echo cancellation, auto gain | M | **Done** as capture constraints (effect not measured) |

### 1.4 Signaling and presence
| ID | Requirement | Pri | Today |
|---|---|---|---|
| S1 | Server pushes room events (peer joined, peer left, peer muted, room ended) over a persistent connection (WebSocket or server-sent events) | M | **None** (clients poll every 3 s) |
| S2 | The server detects a vanished peer in seconds, using a leave message plus a heartbeat, not only ICE failure | M | **None** (about 30 s) |
| S3 | "Ringing": the host sees that the guest opened the link | S | **None** |
| S4 | Push notification to a known person's phone ("X is calling") | C | **None** (needs accounts and FCM) |
| S5 | Offer and answer stay HTTP POST or move into the persistent channel; trickle ICE for faster start | S | **Partial** (non-trickle; start waits for ICE gathering, up to 8 s on the phone) |

### 1.5 Clients
| ID | Requirement | Pri | Today |
|---|---|---|---|
| K1 | Android app: create or join by link, pre-join screen, call screen, handles permissions denied, handles app in background and screen lock | M | **Partial** (Call tab exists; it takes room, name and token by hand; no link handling) |
| K2 | Desktop and mobile **web client**: the same flow with no install | M | **None** (only lab pages) |
| K3 | Open the join link from a messaging app on Android and land in the app or the web client | S | **None** (needs app links) |
| K4 | iOS | W | none (decision already taken: Android only) |
| K5 | Device selection (camera, microphone, speaker) on the web client | S | **None** |

### 1.6 Operator and support
| ID | Requirement | Pri | Today |
|---|---|---|---|
| O1 | Metrics, dashboards, per-call CSV logs | S | **Done** (Prometheus text, Grafana, `calllogs/`) |
| O2 | Per-call quality summary stored with a call id (duration, join time, reconnects, average resolution, loss) | S | **Partial** (CSV files exist; no call id, no summary) |
| O3 | Admin view: list rooms and live calls, end a room, block an abusive id | S | **None** |
| O4 | In-app "report a problem" that attaches the call log (no secrets) | C | **None** |

---

## 2. Technical features still to be built (grouped by component)

### 2.1 Backend that owns rooms (new)
This is the missing piece for "create a room". Keep the SFU as the media server and add a small **control API** in front of it (same Go binary at first, a separate package with its own interface so it can be split later).
- `POST /api/rooms` creates a room (id, state, expiry), returns host link and host credential.
- `GET /api/rooms/{id}` returns state (never participant secrets).
- `POST /api/rooms/{id}/join` checks capacity and state, returns a short-lived join token and the SFU address.
- `POST /api/rooms/{id}/end`, `.../lock`, `.../kick`.
- A persistent events channel per participant (S1).
- Storage: start in memory with an interface, then SQLite or Postgres. Rooms must survive a server restart, or the restart behaviour must be documented and the clients must handle "room not found" with a clear message.
- The SFU enforces what the control API decided: it accepts only tokens for a room and slot the control API issued, and refuses a third publisher.
- Rate limits on room creation and join attempts per IP.

### 2.2 SFU changes
- Enforce capacity 2 and slot ownership (R4, R9).
- Leave message and heartbeat, faster dead-peer detection (S2).
- Free the registry of empty rooms (today `rooms.get` never frees them).
- Audio protection under congestion (C9); decide about Opus bitrate and redundancy.
- Optional: ICE restart support so a short outage does not need a new connection (today a new connection is built).
- Surface the participant's mute and camera state to the peer (C3), as signaling events, not media.

### 2.3 Network reach (the quiet deal-breaker)
- **TURN server** (coturn) over UDP, TCP and TLS on 443, with time-limited credentials issued by the control API, and clients configured to use them. Without this, a share of users on restrictive networks simply cannot call.
- STUN servers in the client configuration.
- TCP and IPv6 candidates on the SFU (today `SetNetworkTypes(UDP4)`), or a decision to rely on TURN for those cases.
- A **connectivity test** page or pre-call check ("can I reach media over UDP?") that tells the user the problem instead of a black screen.
- Measure how many of your real users need TURN; it drives cost.

### 2.4 Clients
- Android: pre-join screen, deep links, foreground service so a call survives a locked screen, handling of incoming-permission denial, audio focus and Bluetooth routing, battery and thermal behaviour, crash and log reporting, release signing, Play Store listing (privacy policy required).
- Web: a call page written for end users (not the lab pages): pre-join, device selection, mobile layout, permission error screens, browser support matrix.
- Shared: one definition of the signaling protocol, written down (see 2.7), so both clients and the server agree.

### 2.5 Security
- TLS everywhere (a domain, certificate renewal; the prepared Caddy file is the route).
- No secrets in URLs; tokens in headers; short lifetimes; renewal during the call.
- Authorization on every endpoint, server-side (today true for tokens, to be re-checked once the control API exists).
- Input validation (names today are validated; keep the rule for every new field).
- Abuse controls: rate limits, room-id entropy, join-attempt lockout, size limits (exist for call logs).
- CORS, CSP, secure cookies if accounts are added; dependency scanning; secret scanning in CI.
- Threat model written down: link forwarded to a stranger, token leaked from a log, someone guessing room ids, a malicious client flooding RTCP, the server's CPU or bandwidth used as a relay by an outsider.
- Media is encrypted hop by hop (DTLS-SRTP). The SFU decrypts and re-encrypts, so it can see media; say this plainly in the privacy text. End-to-end encryption is a separate project (W).

### 2.6 Deployment and operations
- A public server: the options already identified were a VM with Caddy; card-free managed options were left as a later fallback. Decide, then automate: one command to deploy, one to roll back.
- Domain, TLS, firewall for the media ports, TURN on the same or a second host.
- Configuration through environment variables with a documented list; secrets in a secret store or an env file with correct permissions.
- Health endpoint, readiness endpoint, graceful shutdown that tells clients to reconnect.
- Backups for whatever the control API stores.
- Cost control: bandwidth is the real bill; alarm on egress.
- Runbooks for: server down, TURN down, certificate expired, disk full, abusive traffic.

### 2.7 Quality engineering
- Written protocol specification: endpoints, messages, error codes, state machine of a room and of a participant.
- Automated tests at three levels: unit (exists), end-to-end with headless browsers (exists for audio, rooms, metrics), and **network-impairment tests** (loss, jitter, capped bandwidth, interface switch, TURN-only) as a repeatable suite; the estimator lab is the seed of this.
- Real-device matrix: at least 3 Android versions and 3 manufacturers, plus Chrome, Firefox, Safari on desktop and mobile for the web client.
- Soak test: a call of 60 minutes with a memory and goroutine check.
- CI that runs `go vet`, tests, `validate.js`, the end-to-end checks on every change.
- Crash and error reporting from the apps.

---

## 3. Non-functional requirements (proposed targets)

| Area | Requirement (target to confirm by test) |
|---|---|
| **Join time** | From pressing Join to first remote frame: under 3 s on good Wi-Fi, under 6 s on 4G. Today the phone waits for ICE gathering (up to 8 s) and the poll interval (up to 3 s), so this is **not met by design** |
| **Latency** | Mouth-to-ear under 400 ms typical, under 800 ms on bad networks; measure with a loopback timing tool, not by feel |
| **Video quality** | 720p at 24 to 30 fps when the downlink allows about 1.5 Mbps; degrade stepwise to 180p before freezing; no frozen frame longer than 2 s without a visible "poor connection" notice |
| **Audio quality** | No dropouts longer than 300 ms on a link with 5 % random loss; audio survives when video is dropped |
| **Recovery** | After a Wi-Fi to mobile switch: audio back in under 5 s and video in under 15 s (the earlier phone runs saw about 4 s and 12 s) |
| **Failure detection** | A participant who leaves is shown as gone to the other side in under 5 s (today about 30 s) |
| **Capacity** | N concurrent calls per server instance where N is **measured** against a CPU and bandwidth budget (the existing load check used 10 publishers by 3 viewers on a PC; that is not a capacity number). State the SFU's forwarding cost per call |
| **Availability** | 99.5 % monthly for the control API and SFU (about 3.6 h down per month) for a first release; no promise beyond what a single server can keep |
| **Scalability path** | State is in memory today. Requirement: calls never need to move between servers (a call is pinned to one SFU), and the control API stores room state outside the SFU process so a second SFU can be added |
| **Security** | TLS 1.2+ on all HTTP, DTLS-SRTP on all media, tokens expire, no secret in logs or URLs, 0 high findings in dependency scanning at release |
| **Privacy** | No recording by default; no media stored; logs hold no tokens, no full ids and no addresses beyond what is needed; retention for call logs defined (proposed 30 days); privacy policy and consent text before store release |
| **Compatibility** | Android 10 and newer (confirm), Chrome and Edge current and current minus 2, Safari 16.4 and newer, Firefox current. H.264 and VP8 both supported (exists) |
| **Resource use on the phone** | A 30-minute call causes no thermal throttling and uses at most a stated battery percentage (measure and set the figure) |
| **Accessibility** | Controls reachable by screen reader and large enough to hit; clear text on state changes ("Reconnecting"); not colour-only status |
| **Internationalisation** | Strings in resource files from the start, even if one language ships |
| **Observability** | Every call has an id carried in client logs, server logs and metrics; alert on join failure rate, ICE failure rate, average reconnects per call, TURN share |
| **Maintainability** | Packages with narrow interfaces (exist); protocol and ADRs written; formatted and vetted code enforced by CI; no file that nobody can explain |
| **Cost** | Monthly cost stated for a given number of call-minutes (bandwidth dominates: about 2 x the sender's rate per call through the SFU, plus TURN relay traffic) |
| **Legal** | Terms, privacy policy, abuse and takedown contact, children's data position, applicable data-protection law for the countries of the users |

---

## 4. What a senior engineer would worry about (risks)

1. **Connectivity is the product.** Most "it doesn't work" reports for video calls are NAT and firewall problems, not code bugs. TURN with TCP 443 and TLS is the fix and the largest operational cost.
2. **Mobile is hostile.** Network switches, doze mode, Bluetooth, audio focus, background kills, thermal throttling. Each needs a defined behaviour and a device-lab test.
3. **Estimator tuning does not generalize.** The layer-choice logic was tuned on one PC lab and a few runs on one phone. Build the impairment suite and collect real-call data before trusting it.
4. **Single process, in-memory state.** A deploy or crash ends every call. Acceptable for a first release only if clients reconnect cleanly and the limit is stated.
5. **Abuse.** An open "create room" API on the internet will be used by others. Rate limits and room expiry are requirements, not extras.
6. **Link is the credential.** Anyone with the link can join. Capacity 2 and optional approval limit the damage; say this in the product copy.
7. **The slow things are not code:** store listing, privacy policy, domain, TURN hosting, device testing.
8. **Untested claims.** Two real phones, mobile data and a TURN path have never been run on this code. Treat them as unknown until measured.

---

## 5. Suggested order of work

**Phase A, make the call real (before any product features)**
1. Two-phone call over Tailscale on `call-app` (a pass/fail run with the CSV logs).
2. Enforce capacity 2 in the SFU; leave message and heartbeat; free empty rooms.
3. Written protocol and room state machine.

**Phase B, rooms**
4. Control API with create, join, end; short-lived tokens; storage behind an interface.
5. Events channel replacing polling.
6. Web client: pre-join and call page.
7. Android: create and join by link; pre-join screen; foreground service.

**Phase C, reach and trust**
8. Public server with TLS and domain.
9. coturn and credentials; connectivity pre-check; TCP/TLS fallback.
10. Rate limits, threat model, dependency and secret scanning in CI.
11. Network-impairment test suite; real-device matrix.

**Phase D, release**
12. Mute and camera status for the peer; audio protection under congestion; reconnect UI.
13. Dashboards and alerts; runbooks; call id and quality summary.
14. Privacy policy, terms, Play Store listing; staged rollout to a few users.

**After release:** accounts and history, notifications, chat, screen sharing, groups.

---

## 6. Decisions you need to make

| Question | Options | Recommendation |
|---|---|---|
| Does a host need an account? | no accounts / optional accounts / required | No accounts for v1; links only |
| Where does it run publicly? | VM with a card-free provider / managed free tier / a home PC behind Tailscale for friends only | Decide by audience: friends only can stay on Tailscale; strangers need a public server and TURN |
| Web client in v1? | Android only / Android and web | Add web: it makes the link work for anyone and makes testing far easier |
| Keep the SFU for 1:1? | SFU / P2P with TURN | Keep, record the reason as an ADR; revisit if cost or reliability suffers |
| Room lifetime | single use / reusable / expiring | Expiring, single call by default |
| Region | one server / several | One until measured need |

## 7. Definition of done for "a complete 1:1 call product"
- A stranger with no account opens a link on a phone or a laptop, allows camera and microphone, and is in a call within 6 s.
- A third person opening the same link is refused.
- The call survives a Wi-Fi to mobile switch and says what it is doing.
- It works from a network that blocks UDP (TURN over TCP 443).
- Ending the call frees everything; the other side learns in under 5 s.
- All of the above is covered by automated tests or a recorded device run, and the numbers in section 3 are measured and written next to their targets.
