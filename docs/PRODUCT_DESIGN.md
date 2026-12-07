# Product design: WhatsApp-style video calling (Android), built properly

This document replaces `PRODUCT_REQUIREMENTS.md` as the plan. That earlier file described a "room link" product; this one describes the product you chose. It is built from your answers, from what the code in this repo does today (checked in this session), and from stated assumptions that you can veto (section 1.2).

Status words: **Done** (in the code and verified as stated in `RUNBOOK.md`), **Partial**, **None**. Numbers marked *target* are proposals, not measurements.

---

## 1. Decisions

### 1.1 Your decisions (final unless you change them)

| # | Decision | Consequence |
|---|---|---|
| D1 | Reference product: **WhatsApp / FaceTime style** | Accounts, ringing a specific person, an incoming-call screen. Not meeting links, not channels |
| D2 | **Calls only**: no webinar, no thousands of viewers | One media design: the SFU for small calls. No relay tree, no livestream path |
| D3 | Purpose: **learn deeply, build properly**, small real audience | Production-grade structure and tests, but scope is kept small and every layer is explained |
| D4 | Budget: **zero**, free tiers and the home PC, no credit card | No cloud VM, no paid SMS, no TURN service. Everything below was checked against this |
| D5 | Group size: **1:1 first**, groups in a later phase | Data model and media path are made group-ready, but only two people are supported in v1 |
| D6 | Hosting: **everything on your PC** | Backend, database, SFU and push sender run on the PC. Ringing and calls work **only while the PC is on and online** |
| D7 | Encryption: **hop-by-hop now, designed so end-to-end can be added** | Standard DTLS-SRTP phone to server. The server can technically see media; the privacy text must say so |
| D8 | Features beyond calls: **none** | No contact list, presence, call history list, chat, screen share, effects. Accounts and ringing only |
| D9 | Audience: **friends and testers through Tailscale only** | No public exposure, no strangers, no TURN needed (Tailscale provides the network path) |
| D10 | Database: **PostgreSQL in Docker** from the start | Real migrations, connection handling, backups |
| D11 | App: **keep Flutter, add native Kotlin where Android requires it** | Current Call tab is reused; the incoming-call pieces are Kotlin |
| D12 | Identity: **own accounts with a username and password** (changed 2026-12-02 from "email or Google"; Firebase is now used for push only) | You store password hashes and own registration, login, lockout and reset. Nothing about sign-in leaves your PC |
| D14 | Finding people: **personal invite link or code** (changed 2026-12-02 from "exact username") | A call needs a prior connection made by redeeming a code. This creates a minimal "people you can call" relation, see section 7 |
| D13 | Ringing: **full incoming-call screen even when the app is closed** | Firebase Cloud Messaging (free) plus a full-screen notification and foreground-service logic |

Earlier decisions that still hold: 720p target, Android only, own SFU, friend joins through a Tailscale node share, a phone must run Tailscale to reach the PC.

### 1.2 Assumptions I made (say if you want any changed)

| # | Assumption | Why |
|---|---|---|
| A1 | Backend is **Go**, one process made of clearly separated packages (a *modular monolith*): auth, users, devices, calls, signaling hub, push, media tokens, SFU, metrics | You already have Go and a working SFU; one process is the cheapest to run on a PC; package boundaries keep a later split possible |
| A2 | *(Replaced by D12.)* Accounts are **username plus password**, hashed with **Argon2id** (new dependency `golang.org/x/crypto`). **No email**, so there is no email verification and **no self-service password reset in v1**: as operator you reset a password with a command-line tool on the PC | Zero budget means no email sending. For a friends-only audience an operator reset is acceptable. Say if you want something else |
| A3 | *(Replaced by D14.)* Each user has one **personal invite code** (also shown as a link). Redeeming someone's code, while signed in, creates a **mutual connection**. You can call only connected people. The owner can regenerate the code, which invalidates the old one | Replaces open lookup by a consent step: nobody can ring a stranger, which also limits spam. Costs a small connections table and a short "people you can call" list, which is the minimum needed to choose whom to dial and is **not** the full contact feature D8 excluded |
| A11 | Passwords: at least 10 characters, checked against a short list of common ones; login attempts rate-limited per username and per address with temporary lockout; a new password invalidates all sessions | Standard minimum for password accounts |
| A4 | **One active device per user** in v1 (the most recently registered device rings) | Multi-device ringing is a real project of its own |
| A5 | **One active call per user**; a second incoming call is answered "busy" | Matches phone behaviour; simplest correct rule |
| A6 | A call rings for **45 s**, then becomes "missed" | Common default; configurable |
| A7 | **No TURN** in v1. The connection path is Tailscale (direct or relayed by Tailscale's own DERP). The code keeps an ICE-server list so TURN can be added | D9 and D4 remove the need; D9 also means this will **not** work for strangers |
| A8 | A "missed call" is shown as a **notification only**; there is no history list | D8 |
| A9 | The SFU runs **natively on Windows**, not in Docker; Postgres and the API may run in Docker | UDP media through Docker Desktop on Windows is fragile; Postgres is the part that benefits from Docker |
| A10 | Call metadata is kept **30 days** for diagnostics, not shown in the app | Needed to debug failures; not a feature |

### 1.3 Limits that follow from your decisions (so nothing surprises you)
1. PC off, asleep or offline: nobody can sign in, ring or call.
2. Every user, including the callee, needs **Tailscale connected** on their phone and access to your tailnet. Strangers cannot use it.
3. Push delivery is best-effort. A phone in deep sleep, a phone with aggressive battery saving, or a missing Google Play service can ring late or not at all.
4. A sideloaded APK is not installed by Google Play, so the full-screen incoming screen may need the user to switch on a permission by hand (section 8.3).
5. Hop-by-hop encryption means the SFU process on your PC can see the media.
6. A forgotten password cannot be reset by the user (no email). You reset it by hand.
7. You store password hashes, so a bug in registration or login is your security problem, not a provider's.

---

## 2. Scope

**In scope (v1):** register with a username and password; sign in; register the phone for push; share your invite code or link and redeem someone else's; call a connected person; incoming-call screen when the app is closed, locked or open; accept, decline, cancel; two-way video and audio at up to 720p, adapting to the network; mute, camera off, camera switch, speaker; end the call; reconnect after a network change; "missed call" notification; sign out; delete account.

**Out of scope (v1):** contacts, presence, history list, chat, screen share, effects, groups, recording, web client, iOS, TURN, end-to-end encryption, public internet access.

**Designed for later (hooks exist, nothing built):** groups of 4 then 8, E2EE, multi-device, web client, TURN.

---

## 3. Functional requirements

IDs are new in this document. "Today" refers to `call-app` as it is.

### 3.1 Account and identity
| ID | Requirement | Today |
|---|---|---|
| F1 | Register with a unique username (3 to 24 characters, `[a-z0-9_]`), a display name and a password (A11) | None |
| F2 | Log in with username and password; wrong attempts are rate-limited and locked out temporarily without revealing whether the username exists | None |
| F3 | Login issues a short-lived access token plus a rotating refresh token | None |
| F4 | Sign out on one device revokes that device's session and push token; changing the password revokes all sessions | None |
| F5 | Delete account removes the user, connections, devices, sessions and call metadata | None |
| F6 | Each user has one personal invite code and link; the owner can regenerate it (the old one stops working) | None |
| F7 | Redeeming a valid code while signed in creates a mutual connection; redeeming your own code, a stale code or an existing connection gives a clear message | None |
| F8 | The user can see the list of people they are connected to (name only) and remove a connection; removing it blocks calls both ways | None |
| F9 | Operator tool resets a password and revokes sessions (A2) | None |

### 3.2 Calling
| ID | Requirement | Today |
|---|---|---|
| F10 | Start a call by choosing a connected person; calling someone you are not connected to is refused by the server | None |
| F11 | The caller sees "calling" until the callee's phone confirms it is ringing, then "ringing" | None |
| F12 | The callee sees an incoming-call screen with caller name, Accept and Decline, also over the lock screen and with the app closed | None |
| F13 | Caller can cancel before answer; callee can decline; unanswered after 45 s becomes missed | None |
| F14 | Callee busy in another call: the caller is told "busy" immediately | None |
| F15 | Callee unreachable (no device, push rejected): the caller is told "unavailable" | None |
| F16 | After accept, both phones join the media path and the call becomes active when media flows both ways | Partial (media path works; no call object) |
| F17 | Either side can end the call; the other side learns within 5 s *target* | Partial (about 30 s today) |
| F18 | Exactly two participants per call; a third attempt to join the call's media is refused | None |
| F19 | The call survives a network change and reports "reconnecting"; gives up after a set time with a reason | Partial |
| F20 | Controls during the call: mute, camera off, switch camera, speaker | Done (local) |
| F21 | The other side sees that you are muted or the camera is off | None |

### 3.3 Notifications and device
| ID | Requirement | Today |
|---|---|---|
| F30 | Register and refresh the phone's push token; remove it on sign-out | None |
| F31 | High-priority push for an incoming call; a cancel push when the caller hangs up before answer | None |
| F32 | Missed-call notification | None |
| F33 | Ask for and handle permissions: camera, microphone, notifications, full-screen intents, battery-optimisation guidance | None |
| F34 | Audio routing: earpiece, speaker, Bluetooth; audio focus; ringtone and vibration | Partial (speaker toggle only) |

### 3.4 Operator
| ID | Requirement | Today |
|---|---|---|
| F40 | Per-call id carried in client logs, server logs and metrics | None |
| F41 | Metrics and dashboard for calls and media | Done for media, none for calls |
| F42 | Call-quality CSV uploads | Done |

---

## 4. Non-functional requirements (*targets*, each to be proven by a test)

| Area | Target |
|---|---|
| Call setup | Tap Call to callee phone ringing: under 3 s when the callee's phone has network, 95th percentile (push path is best-effort and cannot be promised) |
| Answer to media | Tap Accept to first remote frame: under 4 s on Wi-Fi through Tailscale |
| End detection | Other side shown "ended" within 5 s of a hang-up or a dropped connection |
| Recovery | After a Wi-Fi to mobile switch: audio back under 5 s, video under 15 s (earlier phone runs saw about 4 s and 12 s) |
| Media quality | 720p at about 24 fps when the link allows; steps down to 180p before freezing; audio never blocked by video |
| Correctness | A call never ends in an undefined state: every call reaches exactly one terminal state with a reason, also after a server restart (verified by a state-machine test) |
| Security | All API traffic authenticated except register and login; no secret in a URL or a log; tokens short-lived; passwords hashed with Argon2id; rate limits on login and invite redeem; media encrypted with DTLS-SRTP |
| Privacy | Stored data listed and minimised (email, username, push token, call metadata 30 days); no media stored; account deletion works; the "SFU can see media" fact is stated |
| Reliability | State is in Postgres, not memory; a backend restart ends active calls cleanly (clients are told) and never leaves a ghost call |
| Efficiency | A 30-minute call causes no thermal throttle on the test phone; battery use measured and written down |
| Compatibility | Android versions you test on; the document lists them as tested, never "all" |
| Observability | Join failure, ringing failure, reconnect count and media quality visible per call |
| Maintainability | Packages with narrow interfaces; protocol written down; migrations versioned; tests run in CI; `validate.js` clean |
| Cost | 0 currency units per month: only free tiers and your PC |

---

## 5. Architecture

### 5.1 Planes
- **Control plane** (new): accounts, calls, signaling events, push. Small messages, needs correctness and persistence.
- **Media plane** (exists): the SFU. Large traffic, needs speed and adaptation. It trusts only tokens that the control plane issued.

Keeping them apart is the central design rule. The control plane decides who may be in which call; the media plane only enforces it.

```mermaid
flowchart LR
  subgraph PHONE["Android phone (Tailscale on)"]
    UI["Flutter UI<br/>sign-in, dial, in-call"]
    KT["Kotlin native layer<br/>push receiver, incoming-call screen,<br/>foreground service, audio routing"]
    RTC["flutter_webrtc<br/>capture, encode, decode"]
  end
  subgraph FB["Firebase (free tier, push only)"]
    FCM["Cloud Messaging<br/>high-priority push"]
  end
  subgraph PC["Your PC (Tailscale on)"]
    subgraph GO["Go backend process"]
      API["REST API<br/>register, login, invites, devices"]
      HUB["Signaling hub<br/>WebSocket events"]
      CALLS["Call service<br/>state machine"]
      PUSH["Push sender<br/>FCM HTTP v1"]
      MT["Media token issuer<br/>roomauth"]
      SFU["SFU<br/>simulcast, per-viewer adaptation"]
    end
    PG[("PostgreSQL<br/>Docker")]
  end
  UI -- "HTTP over Tailscale" --> API
  UI <-- "WebSocket" --> HUB
  HUB --> CALLS
  API --> CALLS
  CALLS --> PG
  CALLS --> PUSH
  PUSH --> FCM
  FCM -- "push" --> KT
  KT --> UI
  CALLS --> MT
  UI -- "offer and answer, media token" --> SFU
  RTC == "SRTP over UDP" ==> SFU
```

Only the push sender calls out to Google. Sign-in never leaves your PC: the API checks the password hash in Postgres and issues its own tokens. Plain HTTP over Tailscale is acceptable for friends-only because Tailscale encrypts the tunnel; TLS on the API would be added if you ever leave Tailscale.

### 5.2 Backend modules
| Module | Responsibility | New or existing |
|---|---|---|
| `auth` | Register, hash and verify passwords (Argon2id), lockout, create sessions, rotate refresh tokens, authorise every request | New |
| `users` | Username rules, profile, account deletion | New |
| `invites` | Personal invite code, redeem, mutual connection, remove connection | New |
| `devices` | Push tokens per user, one active device (A4) | New |
| `calls` | The call state machine, timers, busy rule, persistence, audit events | New |
| `hub` | WebSocket connections, event delivery, current-call snapshot on reconnect | New |
| `push` | Send high-priority and cancel messages, handle invalid-token replies | New |
| `mediatoken` | Mint the existing `roomauth` call tokens, bound to one call and one participant | Existing code, new caller |
| `sfu` (`simulcast`, `bwe`, `adapt`, ...) | Media forwarding and adaptation | Existing |
| `metrics` | Prometheus text, call-id labels | Existing, extended |

Rule: `calls` talks to `hub`, `push`, `mediatoken` only through interfaces, so each can be replaced by a fake in tests.

### 5.3 Why a state machine owns the call
A call involves two phones, a server and a push service, all of which can fail or be slow, and messages can arrive late, twice or never. One authoritative object with a defined set of states and legal transitions, stored in the database, is what keeps both phones consistent. Clients never decide the state; they send **requests** (accept, decline) and the server answers with the new state.

---

## 6. Call state machine

```mermaid
stateDiagram-v2
  [*] --> Created: caller sends call.start
  Created --> Ringing: callee device reached, push sent
  Created --> Ended_unavailable: no device or push rejected
  Created --> Ended_busy: callee already in a call
  Ringing --> Connecting: callee accepts
  Ringing --> Ended_declined: callee declines
  Ringing --> Ended_cancelled: caller cancels
  Ringing --> Ended_missed: 45 s timer expires
  Connecting --> Active: both media connections up
  Connecting --> Ended_failed: media not up within 20 s
  Connecting --> Ended_cancelled: caller ends
  Active --> Reconnecting: a side loses media
  Reconnecting --> Active: media restored
  Reconnecting --> Ended_dropped: 30 s without recovery
  Active --> Ended_completed: either side ends
  Ended_unavailable --> [*]
  Ended_busy --> [*]
  Ended_declined --> [*]
  Ended_cancelled --> [*]
  Ended_missed --> [*]
  Ended_failed --> [*]
  Ended_dropped --> [*]
  Ended_completed --> [*]
```

Rules that make it correct:
- A transition is applied in **one database transaction** that checks the current state **and the deadline** ("accept only if Ringing and `state_deadline` is still in the future, by the database clock"). So an Accept that arrives after the deadline loses even if the sweeper has not run yet.
- Every request carries an **idempotency key** (the request id); repeating it returns the same result. This handles a client that retries after a timeout.
- Timers (45 s ring, 20 s connect, 30 s reconnect) are **stored as deadlines** in the call row, and a sweeper re-arms them at startup, so a server restart does not lose them.
- Terminal states are final. A late "accept" after "missed" is answered with the terminal state, not applied.
- Each transition writes a row to `call_events` (who, what, when). This is the debugging trail and the test oracle.

---

## 7. Data model

```mermaid
erDiagram
  USERS ||--o{ DEVICES : owns
  USERS ||--o{ SESSIONS : has
  USERS ||--o{ CALL_PARTICIPANTS : takes_part
  USERS ||--o{ INVITES : owns
  USERS ||--o{ CONNECTIONS : first_side
  USERS ||--o{ CONNECTIONS : second_side
  CALLS ||--|{ CALL_PARTICIPANTS : has
  CALLS ||--o{ CALL_EVENTS : records
  USERS {
    uuid id PK
    text username UK
    text display_name
    text password_hash
    int failed_logins
    timestamptz locked_until
    timestamptz created_at
    timestamptz deleted_at
  }
  INVITES {
    uuid id PK
    uuid owner_id FK
    text code_hash UK
    timestamptz created_at
    timestamptz revoked_at
  }
  CONNECTIONS {
    uuid user_low FK
    uuid user_high FK
    timestamptz created_at
    timestamptz removed_at
  }
  DEVICES {
    uuid id PK
    uuid user_id FK
    text push_token
    text platform
    text app_version
    timestamptz last_seen_at
  }
  SESSIONS {
    uuid id PK
    uuid user_id FK
    uuid device_id FK
    uuid family_id
    bytea refresh_hash UK
    timestamptz expires_at
    timestamptz rotated_at
    timestamptz revoked_at
  }
  CALLS {
    uuid id PK
    uuid initiator_id FK
    text state
    text end_reason
    timestamptz created_at
    timestamptz answered_at
    timestamptz ended_at
    timestamptz state_deadline
    text media_room
  }
  CALL_PARTICIPANTS {
    uuid call_id FK
    uuid user_id FK
    text role
    text media_state
    timestamptz joined_at
    timestamptz left_at
  }
  CALL_EVENTS {
    bigint id PK
    uuid call_id FK
    timestamptz at
    text kind
    uuid actor_id
    text detail
  }
```

Design points a senior engineer would defend:
- **`CALL_PARTICIPANTS` exists from day one**, with exactly two rows per call in v1. Groups later add rows, not a new schema.
- Only a **hash** of the refresh token, of each invite code and of each password is stored (a database leak does not leak sessions, codes or passwords). Invite codes need at least 128 bits of randomness because the hash alone then cannot be brute-forced. Consequence: the server cannot show a code again, so the code is shown **once** when generated and the app keeps it locally; if lost, the owner regenerates.
- `CONNECTIONS` stores each pair once with the smaller user id first (`user_low < user_high`, enforced by a check constraint and a unique key), so "A connected to B" and "B connected to A" cannot both exist or disagree.
- A unique partial index guarantees **one active call per user** at the database level, not only in code (A5): `UNIQUE (user_id) WHERE left_at IS NULL` on `CALL_PARTICIPANTS`. It must sit on that table's own columns (an index cannot look at `CALLS.state`), so the transaction that ends a call **must also set `left_at`** for every participant. A second call to a busy user fails on this index and is ended as `busy`, with its participant rows written already closed.
- `deleted_at` plus a purge job implements F5 and the 30-day retention (A10).
- Migrations are versioned files applied by a tool; the schema is never edited by hand. The built schema is `internal/db/migrations/0001_init.sql` (phase P0): it also makes ended calls final and frees participants with triggers (ADR 2). Where it and this diagram differ, the SQL is right.

---

## 8. Protocols

### 8.1 REST (control API)
| Endpoint | Purpose |
|---|---|
| `POST /v1/register` | Username, display name, password; returns a session |
| `POST /v1/session` | Log in with username and password; returns `access_token` (15 min) and `refresh_token`; rate-limited and locked out after repeated failures |
| `POST /v1/session/refresh` | Rotate the refresh token (a reused old one revokes the family) |
| `DELETE /v1/session` | Sign out this device |
| `POST /v1/me/password` | Change password; revokes all sessions |
| `POST /v1/invite` | Generate or regenerate my invite code (shown once) |
| `POST /v1/invite/redeem` | Redeem someone's code; creates the mutual connection |
| `GET /v1/connections`, `DELETE /v1/connections/{user_id}` | List people I can call (id and display name); remove one |
| `PUT /v1/devices/current` | Register or refresh the push token |
| `GET /v1/calls/{id}` | Current state, for resync after a reconnect |
| `DELETE /v1/me` | Delete the account |

Errors use one shape: `{ "error": "code", "message": "..." }` with stable codes the app can switch on.

### 8.2 Signaling over WebSocket
One WebSocket per signed-in app, authenticated by the access token in the first message (never in the URL). All messages are JSON with a version.

```
client -> server
  call.start    { id, to_user_id }        // must be a connected person
  call.accept   { id, call_id }
  call.decline  { id, call_id }
  call.cancel   { id, call_id }
  call.end      { id, call_id }
  call.received { id, call_id }          // push or hub delivered it: caller can show "ringing"
  media.state   { id, call_id, state }   // connecting | connected | lost | restored
  peer.state    { id, call_id, muted, camera_off }
  ping          { }

server -> client
  call.incoming { call_id, caller, expires_at }
  call.ringing  { call_id }
  call.accepted { call_id, media: { sfu_url, token, room, publish_as, watch } }
  call.state    { call_id, state, reason }            // authoritative, also the answer to every request
  peer.state    { call_id, muted, camera_off }
  pong          { }
```

The exact messages are in `PROTOCOL.md`.

How it stays correct:
- **No event replay** (decided 2026-12-03). On reconnect the server sends the user's current call in `hello.ok`; if the app was showing a call that is not there, it asks `GET /v1/calls/{id}` why it ended. State is in the database, so nothing depends on a message arriving.
- A heartbeat (`ping` every 15 s *target*, close after 2 missed) detects dead sockets in seconds, not in 30 s.
- The push message is only a **wake-up** with the call id; the truth always comes from the server after the app connects.

### 8.3 Push (FCM) for incoming calls
- The server sends a **high-priority data message** `{type: incoming_call, call_id, caller, expires_at}`. FCM is documented to try immediate delivery of high-priority messages, even in Doze; a normal-priority message can be delayed. The system may downgrade a high-priority message if the app does not use it for time-sensitive user-visible content, so the app must check the priority on arrival and the design must handle a late push (the `expires_at` check).
- A `cancel_call` message removes the ringing screen when the caller hangs up or the call times out.
- Android 12 and newer forbid starting a foreground service from the background, but a high-priority FCM message is one of the documented exceptions. Camera and microphone access, however, cannot be started from the background that way. **Design consequence:** the incoming-call screen runs without camera or microphone; capture and the media foreground service start **only after the user taps Accept** and the activity is in the foreground.
- The full-screen incoming-call UI uses the `USE_FULL_SCREEN_INTENT` permission. On Android 14 and newer it is a special-access permission that Play grants by default only for apps that declare calling or alarm as core functions; users can revoke it, and the app must check `NotificationManager.canUseFullScreenIntent()` and, if denied, fall back to a high-priority heads-up notification and guide the user to the setting. A sideloaded APK is not installed through Play, so assume the permission must be enabled by hand until a device test shows otherwise.
- Android Doze and manufacturer battery savers can still delay delivery. The app screen explains how to exempt it, and the test plan includes a locked, idle, overnight device.

### 8.4 Authentication flow

```mermaid
sequenceDiagram
  participant U as App
  participant B as Backend
  participant D as Postgres
  U->>B: POST /v1/session with username and password
  B->>D: load user, check lockout
  B->>B: Argon2id verify, same time for unknown users
  alt wrong password
    B->>D: count the failure, lock after repeated failures
    B-->>U: 401 same message for unknown user and wrong password
  else correct
    B->>D: create session, store refresh hash
    B-->>U: access token 15 min, refresh token
  end
  Note over U,B: later requests use the access token as a bearer header
  U->>B: POST /v1/session/refresh with refresh token
  B->>D: rotate refresh hash, revoke family if an old one is reused
  B-->>U: new access and refresh tokens
```

The access token is a JWT that the server also checks against the session in the database, so logout takes effect at once (decided 2026-12-03; `PROTOCOL.md` section 7).

### 8.5 Media tokens
The existing `roomauth` call token (`pub~sub`, HMAC, expiry) is reused, but is now issued **only by the call service**, bound to one call's media room and one participant name, with a lifetime of minutes (it is needed only to connect; renewal during the call is a later question). The master secret stays in the backend. A third participant cannot get a token because the call service never issues one (F18), and the SFU is changed to refuse a third publisher in that room as a second line of defence.

---

## 9. Key flows

### 9.1 Outgoing call, callee's app closed
```mermaid
sequenceDiagram
  participant A as Caller app
  participant S as Backend
  participant P as FCM
  participant B as Callee phone
  A->>S: call.start (to_user_id)
  S->>S: checks: connected to callee, callee not busy, device registered
  S->>S: create call state Created then Ringing, deadline now+45 s
  S->>P: high-priority data message incoming_call
  S-->>A: call.state Ringing (calling)
  P-->>B: push wakes the phone
  B->>B: native receiver shows full-screen incoming call, ringtone
  B->>S: app connects WebSocket, sends call.received
  S-->>A: call.ringing (now shows ringing)
  B->>B: user taps Accept, activity in foreground
  B->>B: start camera and microphone, media foreground service
  B->>S: call.accept
  S->>S: state Connecting, mint media tokens for both
  S-->>A: call.accepted with media info
  S-->>B: call.accepted with media info
  A->>S: offer to SFU (publish), then offer to watch B
  B->>S: offer to SFU (publish), then offer to watch A
  A->>S: media.state connected
  B->>S: media.state connected
  S->>S: both connected: state Active
  S-->>A: call.state Active
  S-->>B: call.state Active
```

### 9.2 Not answered, declined, cancelled
```mermaid
sequenceDiagram
  participant A as Caller
  participant S as Backend
  participant P as FCM
  participant B as Callee
  A->>S: call.start
  S->>P: incoming_call push
  S-->>A: Ringing
  alt callee declines
    B->>S: call.decline
    S-->>A: call.state Ended declined
  else caller cancels
    A->>S: call.cancel
    S->>P: cancel_call push
    S-->>A: call.state Ended cancelled
  else nobody answers in 45 s
    S->>S: deadline sweeper fires
    S->>P: cancel_call push and missed-call notification
    S-->>A: call.state Ended missed
  end
```

### 9.3 Reconnect and resync after a connection loss
```mermaid
sequenceDiagram
  participant A as App
  participant S as Backend
  Note over A,S: WebSocket drops, or the phone changes network
  A->>A: detect loss, back off and retry
  A->>S: connect, hello
  S-->>A: hello.ok with the current call or none
  opt the call the app was showing is not there
    A->>S: GET /v1/calls/ID
    S-->>A: how it ended
  end
  alt call still Active
    A->>A: rebuild media connections (new offer to the SFU)
    A->>S: media.state restored
  else call already ended
    A->>A: show the end reason
  end
```

---

## 10. Android client design

```mermaid
flowchart TB
  subgraph FL["Flutter layer (Dart)"]
    SCR["Screens: register, login, invite and connections, dial, in-call"]
    SM["Call controller<br/>mirrors server state"]
    NET["Backend client<br/>REST and WebSocket"]
    MED["Media session<br/>existing publish and watch code"]
  end
  subgraph KO["Kotlin native layer"]
    FMS["FirebaseMessagingService<br/>receives high-priority push"]
    NOTI["Incoming-call notification<br/>full-screen intent, ringtone"]
    ACT["IncomingCallActivity<br/>over the lock screen"]
    FGS["Call foreground service<br/>camera and microphone types"]
    AUD["Audio manager<br/>focus, route, Bluetooth"]
  end
  FMS --> NOTI --> ACT
  ACT -- "Accept" --> FGS
  ACT -- "Accept or Decline" --> NET
  FGS --> MED
  AUD --> MED
  SCR --> SM --> NET
  SM --> MED
  NET <-- "method channel" --> KO
```

Points:
- The Flutter side holds **no authority**: it shows the server's state and sends requests.
- The Kotlin side exists because only native code can run when the app process is not alive, show over the lock screen, and own the foreground service lifetime.
- Camera and microphone start only after Accept (section 8.3).
- The existing `call_page.dart` publish, watch, stats and log-upload code is kept; it is wrapped by the call controller, and the 3-second room polling is **removed** because the call already says who to watch.

---

## 11. Security and privacy

**Threats to design against** (each needs a test or a stated limit): a stolen access token; a replayed refresh token; password guessing and credential stuffing; username enumeration through login or register timing and messages; invite-code guessing; call spam to one user; a user guessing call ids; a third party joining the media room; a malicious client sending oversized or malformed messages; secrets in logs or URLs; a leaked push token; the PC exposed beyond Tailscale.

**Controls:** short access tokens; refresh rotation with reuse detection; Argon2id password hashing with a per-password salt and an equal-time path for unknown users; login and invite-redeem rate limits; every endpoint authenticated except register and login; authorisation checks that the caller is a participant of the call and is connected to the callee; per-user call-start rate limit and a global cap; message size limits on WebSocket and REST; no tokens in URLs or logs (existing `noleak_test.go` pattern extended); the server listens only on the Tailscale address, and Tailscale ACLs limit who can reach the PC; secrets in environment variables or an ignored file, never in git.

**Privacy statement the product must make:** what is stored (email, username, push token, call metadata 30 days), that media is encrypted on each hop but visible to the SFU process, how to delete an account.

**E2EE-ready hooks (nothing built):** the SFU must keep working on media whose payload is encrypted. It reads only the RTP header and the first payload bytes (keyframe detection for VP8 and H264 today). A future frame-encryption scheme must leave those bytes readable; per-call keys would travel over the signaling channel between the phones. This constraint is recorded so later work does not require rewriting the SFU's keyframe logic blind.

---

## 12. Reliability and operations

- **Restart behaviour (decided now):** the process is stateless apart from sockets; call state, deadlines and sessions are in Postgres. On start it loads open calls: Ringing calls resume their timers, Active calls are marked Reconnecting and given the reconnect window, so phones that reconnect continue. The SFU's in-memory media state is lost, so phones rebuild media (existing behaviour).
- **Graceful shutdown:** tell clients to reconnect, finish in-flight transitions.
- **PC as a server:** stop sleep and hibernation; run as a service or a startup task; document how to start and stop everything; Windows firewall rules limited to Tailscale addresses (exists in `deploy/tailnet.ps1`).
- **Backups:** `pg_dump` on a schedule to a second location; restore is tested once, not assumed.
- **Health:** `/healthz` (process up) and `/readyz` (database reachable, push configured).
- **Alerts for yourself:** push send failures, WebSocket count, active calls, call failure reasons by count, reconnects per call, SFU CPU.

---

## 13. Test strategy

| Level | What | Where it comes from |
|---|---|---|
| Unit | token verification, state transitions, username rules, rewriters | extends the existing Go tests |
| State-machine tests | every transition and every illegal one; timers; restart in the middle | new; the table in section 6 is the oracle |
| Protocol tests | scripted fake clients speak the WebSocket protocol: normal call, busy, decline, cancel, missed, reconnect and resync, duplicate requests | new |
| Database tests | real Postgres in Docker, migrations applied from scratch and upgraded | new |
| End-to-end, headless | two headless Chrome clients speaking the same protocol and media (replaces the manual phone for most checks) | extends `call-check.mjs` |
| Push | server side with the FCM `validate_only` mode; on the device by hand | new, partly manual |
| Device | locked phone, idle for hours, Doze, battery saver, Bluetooth, Wi-Fi to mobile switch, app killed, Tailscale off | manual script with a result table |
| Network impairment | loss, jitter, capped bandwidth | extends the estimator lab |
| Soak | 60-minute call: memory and goroutines flat | extends `load-check.mjs` |

Every change runs `node quality/validate.js`; every mistake goes into `quality/MISTAKES.md` with a detector where code can reveal it (project rule).

---

## 14. Current implementation versus target

| Area | Today (`call-app`) | Target | Work |
|---|---|---|---|
| Media forwarding, simulcast, adaptation | Done, tested on PC; phone tested against the earlier copy | Same | Reuse as it is; add capacity 2 and leave |
| Media tokens | HMAC `roomauth`, minted by a CLI | Minted by the call service per call | Reuse the package; new caller |
| Rooms | Implicit, any number of publishers | One media room per call, two participants | Enforce in SFU and in the issuer |
| Who to watch | Phone polls `/simulcast-room` every 3 s | Server tells the phone in `call.accepted` | Remove polling |
| Leave detection | About 30 s (ICE failure) | Within 5 s | Leave message and heartbeat |
| Accounts, sessions, invites | None | Own accounts with passwords, own sessions, invite codes and connections | New `auth`, `users`, `invites` |
| Database | None | Postgres | New, with migrations |
| Calls and ringing | None | State machine, WebSocket hub, FCM | New `calls`, `hub`, `push` |
| Android | Call tab, manual room, name and token | Sign-in, dial, incoming call over lock screen | New Flutter screens and Kotlin layer |
| Observability | Media metrics, CSV | Plus call id and call outcomes | Extend |
| Deployment | Script that runs the SFU | Compose for Postgres and API, SFU native, startup task | New |
| Connectivity beyond Tailscale | UDP over IPv4, no STUN or TURN | Same for v1 | Documented limit |

---

## 15. The pathway (phases, each ends with a gate)

Each phase follows your loop: **predict** what will happen, **build** it, **observe** it with a test or a log, **break** it on purpose, then explain what you saw. I will not mark a phase done until its gate passes and the result is shown.

```mermaid
flowchart LR
  P0["P0 Foundations<br/>ADRs, protocol, schema, CI"] --> P1["P1 Accounts<br/>verify token, sessions, username"]
  P1 --> P2["P2 Call state machine<br/>hub, no media, fake clients"]
  P2 --> P3["P3 Media binding<br/>call-bound rooms, capacity 2, leave"]
  P3 --> P4["P4 Android calling<br/>sign-in, dial, in-call, app open"]
  P4 --> P5["P5 Ringing<br/>FCM, Kotlin, lock screen"]
  P5 --> P6["P6 Reliability<br/>reconnect, restart, network switch"]
  P6 --> P7["P7 Hardening<br/>rate limits, threat model, scans"]
  P7 --> P8["P8 Release to friends<br/>APK, onboarding, runbook"]
```

| Phase | Build | Concepts you will learn | Gate (must pass) |
|---|---|---|---|
| **P0** | Architecture decision records, the protocol document, schema and migrations, Postgres in Docker, test and CI wiring | Writing a protocol before code; migrations; idempotency; why a modular monolith | Schema applies from empty; protocol reviewed by you with no open questions |
| **P1** | Register and login with Argon2id, lockout, sessions with rotating refresh, device registration, invite codes and connections, operator password-reset tool | Password hashing and why it must be slow, salts, token rotation and reuse detection, enumeration and timing, rate limits, capability codes | Tests for wrong password, lockout, unknown user timing, replayed refresh, invite redeem (own, stale, repeated); you explain why passwords and refresh tokens are stored hashed and why invite codes need 128 bits |
| **P2** | Call service, deadlines and sweeper, WebSocket hub with resync on reconnect, busy rule | State machines, transactions, idempotent retries, snapshot versus replay, timers that survive restarts | Scripted clients cover normal, busy, decline, cancel, missed, reconnect and duplicate requests; kill the server mid-ring and the call still ends correctly |
| **P3** | Media tokens per call, third participant refused, leave message and heartbeat, empty-room cleanup | Capacity enforcement at two layers, failure detection, resource cleanup | Headless two-client call through the new flow; third join refused; peer-left shown in under 5 s |
| **P4** | Flutter register and login, invite and connection screens, dial, in-call controller wrapping existing media code | Flutter and platform channels; keeping the client non-authoritative | Two phones with the app open call each other over Tailscale (the test that has never run) |
| **P5** | FCM sender and receiver, incoming-call notification and activity, foreground service types, audio focus | Android background limits, Doze, full-screen intents, foreground service rules, push priority | Locked phone rings and answers; killed app rings; idle overnight result recorded; denied full-screen permission handled |
| **P6** | Reconnect on network switch, backend restart recovery, optional ICE restart evaluation | ICE, DTLS, consent, why rebuild versus restart, failure domains | Wi-Fi to mobile mid-call recovers within target; restart the backend mid-call and mid-ring and no ghost call remains |
| **P7** | Rate limits, authorisation tests, log leak tests, dependency scans, Tailscale ACL guidance | Threat modelling, least privilege, defence in depth | Threat table with a test or accepted risk per row |
| **P8** | Signed APK, install and Tailscale onboarding guide, runbook, backup and restore test | Release engineering, operating a service you own | A friend who has never seen it installs and calls you from the guide alone |

Later phases (designed, not scheduled): groups of 4 then 8 (participants table, SFU subscription management, active-speaker selection, per-phone decode limits); end-to-end encryption; multi-device; web client.

---

## 16. Risks

1. **The PC is the whole production environment.** Sleep, updates, power loss or a changed network all take the service down. Mitigation: documented startup, no-sleep settings, honest expectation.
2. **Push on Android is the least predictable part** (Doze, manufacturer battery rules, permission changes). It needs real-device testing time; plan for surprises.
3. **Firebase is a dependency for push only.** If the free plan or the project is closed, ringing stops but calls to a phone with the app open still work. Mitigation: keep push behind an interface.
3b. **Owning passwords** makes registration, login, lockout and reset your security surface. Mitigation: Argon2id, rate limits, tests for each threat in section 11, a small audited code path.
4. **Estimator tuning rests on little data** (one PC lab, a few phone runs). Keep collecting call logs; the impairment suite makes it repeatable.
5. **Two-phone calls have never been run** on this code. The first P4 gate may reveal media-side problems.
6. **Scope creep:** every feature you excluded (contacts, chat, history) will feel natural to add. Each is a subsystem; they are out until v1 is done.
7. **Legal and policy:** even for friends, store the minimum, state what is stored, and support deletion.

---

## 17. What I need from you (not decisions I can make)

- A **Firebase project** created with your Google account (free Spark plan, no card), used **for push only**: Android app registered with the package name, `google-services.json` for the app, and a **service account key** for the server to send push. These stay out of git. I will give exact steps when we reach P5.
- Confirmation or changes of the remaining assumptions: A1, A4, A5 (confirmed), A6 to A11.
- Acceptance that friends need Tailscale and that availability equals your PC's availability.
