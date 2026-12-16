# Control protocol v1 (draft for your review)

How the app and the backend talk. Built so far: accounts, invites and connections, device registration (section 2), the call state machine (`internal/calls`), and the WebSocket and sweeper (`internal/events`, section 3). Push (section 9) is sent by the server and received by the app (P5). Media signaling (offer and answer to the SFU) stays as it is today.

## 1. Rules for every message
1. The server is the only authority on call state. A client message is a **request**; the answer is the call's **real** state.
2. Every request has an `id` chosen by the client (a UUID). Sending the same `id` again returns the same result and changes nothing.
3. Unknown fields are ignored. An unknown `type` gets `error` with code `unknown_type`. A message without `"v": 1` gets `bad_version` and the socket closes.
4. Times are RFC 3339 UTC strings from the server clock. The phone never uses its own clock to decide that something expired.
5. Tokens never appear in a URL or a log.
6. Limits: HTTP body 16 KB, WebSocket message 8 KB.

## 2. HTTP API
JSON in and out. Authenticated endpoints need `Authorization: Bearer ACCESS_TOKEN`.
Errors: `{"error":"code","message":"text for a developer"}`.

**Built so far** (served by `cmd/api`): register, login, refresh, logout, change password, delete account (`internal/auth`); create and redeem an invite code, list and remove connections (`internal/invites`); register the phone for push (`internal/devices`); `GET /v1/calls/{call_id}` and the WebSocket (`internal/events`). Any endpoint can also answer `bad_request` 400, `internal` 500; register also `invalid_display_name` 400; signed-in endpoints also `unauthorized` 401. The register, login, refresh and password endpoints share one limit of 20 requests per minute per address; the invite endpoints (except the list) share another of 30.

**Forgotten password:** there is no email, so there is no endpoint. The operator runs `deploy\resetpw.ps1` (see `RUNBOOK.md` section 4c). It sets a new password, clears any lock and ends every login of that user.

A refresh token works **once**. If the app loses the reply and sends the old one again, the login is revoked and the user signs in again: the app must save the new token before doing anything else, and must not run two refreshes at once.

| Method and path | Auth | Request | Success | Error codes |
|---|---|---|---|---|
| `POST /v1/register` | no | `username`, `display_name`, `password` | 201 session | `username_taken` 409, `weak_password` 400, `invalid_username` 400, `rate_limited` 429 |
| `POST /v1/session` | no | `username`, `password` | 200 session | `bad_credentials` 401 (also for unknown user and while locked), `rate_limited` 429 |
| `POST /v1/session/refresh` | no | `refresh_token` | 200 session | `invalid_refresh` 401 |
| `DELETE /v1/session` | yes | | 204; also unregisters the user's phone for push, so the next person to sign in on it is not rung for this user's calls | |
| `POST /v1/me/password` | yes | `current_password`, `new_password` | 200 session; all others revoked | `bad_credentials` 401, `weak_password` 400 |
| `DELETE /v1/me` | yes | `password` | 204; the user and everything they own are removed for good (logins, codes, device, connections, call history), and the username is free again | `bad_credentials` 401, `in_call` 409 (end the call first) |
| `POST /v1/invite` | yes | | 201 `{"code"}`, shown once; the old code stops working but existing connections stay | `rate_limited` 429 |
| `POST /v1/invite/redeem` | yes | `code` | 200 `{"user": {id, display_name}, "already_connected": bool}` | `invalid_code` 404 (also revoked, malformed, unknown), `own_code` 400, `rate_limited` 429 |
| `GET /v1/connections` | yes | | 200 `[{id, display_name}]`, `[]` when empty; names only, never usernames | |
| `DELETE /v1/connections/{user_id}` | yes | | 204; new calls are blocked both ways, a call already running is not cut | `not_found` 404 (also if you were never connected), `rate_limited` 429 |

Invite codes: 128 random bits in 26 characters of `A-Z` and `2-7`, shown as `ABCD-EFGH-...` (the last block has 2). When redeeming, case, spaces and hyphens do not matter. The server keeps only a hash, so a lost code cannot be shown again: make a new one. One code serves any number of people until it is replaced. Redeeming a code of someone you are already connected to is not an error: `already_connected` is `true` and nothing changes, so a retry after a lost reply is harmless. Redeeming after a removal connects again. A `link` (deep link) is added when the app can open links (phase P4).
| `PUT /v1/devices/current` | yes | `push_token` (1 to 4096 characters), `app_version` (at most 32) | 204, no body; one device per user, registering again replaces it; a token already held by another account moves to this one | `invalid_device` 400, `rate_limited` 429 |
| `GET /v1/calls/{call_id}` | yes | | 200 call | `not_found` 404 (also if you are not a participant) |

`session` = `{"access_token", "access_expires_at", "refresh_token", "user": {"id","username","display_name"}}`.
`call` = `{"id","state","end_reason","role","peer":{"id","display_name"},"deadline","created_at"}`.

## 3. WebSocket `/v1/events`
The first message must be `hello` within 5 s, otherwise the server closes the socket. The token is sent in that message, never in the URL. A user has one socket: a new one closes the older with code 4001.

**What is built and what is not.** All the messages below work except these, which wait for their phase: `unavailable` for a callee with no device (P5, with push) and `peer_ringing` inside `open_call` (P5). `call.received` is forwarded to the caller as `call.ringing` but is not stored, so a caller who reconnects does not learn that the callee's phone was ringing. There is no separate `peer.left` message: a person leaving is `call.state` `reconnecting` (see section 8).

**Close codes:** 1008 refused (bad first message or version), 4001 replaced by a newer socket, 4401 login ended or token refused (sign in again), 4408 the phone did not read its messages, 1009 message over 8 KB, 1000 normal. Error codes also include `bad_request` (not JSON, or `call.start` without an `id`), `unauthorized` and `internal`.

**Ending of a login.** The access token is checked at `hello` only (it lasts 15 minutes, a call can last longer). After that, **every message** re-checks that the login is still alive, so after a logout, a password change or an account deletion the next message, at the latest the next 15 s ping, gets `unauthorized` and the socket closes with 4401. It is not closed at the instant of the logout.

Client to server:
| type | fields | meaning |
|---|---|---|
| `hello` | `access_token` | authenticate this socket |
| `call.start` | `to_user_id` | ring a connected person |
| `call.received` | `call_id` | my phone is showing the incoming call |
| `call.accept` / `call.decline` | `call_id` | callee only |
| `call.cancel` | `call_id` | caller, before the call is accepted |
| `call.end` | `call_id` | either side, after accept |
| `media.state` | `call_id`, `state`: `connecting`, `connected`, `lost` | what this phone's media connections are doing |
| `call.media` | `call_id` | give me a new media ticket (my first one expired, or I must join again after a network change). Answered with `call.accepted`, or with `call.state` if the call is not being connected or running |
| `peer.state` | `call_id`, `muted`, `camera_off` | forwarded to the other side, not stored |
| `ping` | | every 15 s |

Server to client:
| type | fields |
|---|---|
| `hello.ok` | `open_call` (a `call` object or null) |
| `call.incoming` | `call_id`, `from {id, display_name}`, `expires_at` |
| `call.ringing` | `call_id` |
| `call.accepted` | `call_id`, `media {sfu_url, token, room, publish_as, watch}`: sent to **each** person once, when the callee's accept moves the call to `connecting`, with that person's own ticket. Never before the answer, never after the end, never to anyone who is not in the call |
| `call.state` | `call_id`, `state`, `end_reason` (absent until `ended`); also the reply to a request, then with `reply_to`. The other person gets the same message without `reply_to`, **only if the request really changed the call**: a repeated or refused request tells nobody |
| `peer.state` | `call_id`, `muted`, `camera_off` |
| `error` | `reply_to`, `code`: `not_connected`, `caller_busy`, `not_found`, `rate_limited`, `unknown_type`, `bad_version` |
| `pong` | |

Envelope example: `{"v":1,"type":"call.accept","id":"0f7c...","call_id":"9a1e..."}`

A **busy callee is not an error**: the caller gets `call.state` with `state: "ended"`, `end_reason: "busy"`. A caller who is already in a call gets `error caller_busy` and no call is created. Calling someone you are not connected to (never connected, removed, or an id that does not exist) always gets `error not_connected`, checked **before** busy, so a stranger cannot learn whether a person exists or is in a call.

**Order and late messages.** The socket is registered before the snapshot is read, so nothing between them is lost; but a message can arrive just before `hello.ok`, and in a very rare race a message about a call that has since ended can arrive just after it. Every message carries the whole state, so the phone applies the newest it has seen and, if it is unsure, asks `GET /v1/calls/{id}`. The worst case is a phone ringing for a call that already ended; accepting it is answered with the real end.

## 4. States
`ringing`, `connecting`, `active`, `reconnecting`, `ended`; `end_reason`: `unavailable`, `busy`, `declined`, `cancelled`, `missed`, `failed`, `dropped`, `completed`. Transitions and timers: `PRODUCT_DESIGN.md` section 6. `created` is reserved for the moment before the push is handed over (phase P5); today a call starts in `ringing`.

## 5. Lost connections: send the current truth, no replay
A socket that misses two pings is closed. The server stores no event queue. On reconnect the client sends `hello` and rebuilds from the answer:
- `hello.ok.open_call` is the call the user is in now, or null. The `call` object also carries `peer_ringing` (the callee's phone has confirmed it is ringing), so a caller does not lose that status.
- If the app was showing a call that is **not** in `open_call`, that call ended while it was away: it asks `GET /v1/calls/{id}` to learn why.
- `peer.state` (muted, camera off) is not stored: each phone sends it again when media is restored.
- An incoming call that was missed entirely is covered by the push notification.

Event replay would be added when something exists that a snapshot cannot rebuild, such as chat.

## 6. Decisions on the open questions (2026-12-03)
| # | Question | Decision |
|---|---|---|
| Q1 | Replay missed events, or send the current call? | **Accepted:** current call only (section 5) |
| Q2 | Access token: opaque random value, or JWT? | **Decided:** a JWT that carries a session id which the server also checks (section 7) |
| Q3 | Timers | **Accepted:** ring 45 s, connect 20 s, reconnect 30 s |
| Q4 | Callee with no registered device and no open app | **Accepted:** the call ends at once as `unavailable` |

## 7. Tokens (to be built in phase P1)
**Access token:** a JWT signed with HMAC-SHA256, valid 15 minutes. Claims: `sub` (user id), `sid` (the login's session family, `sessions.family_id`), `iat`, `exp`, `iss`, `aud`.

The server accepts it only if **all** of these hold:
1. The algorithm is exactly `HS256`. The token's own header never chooses how it is verified, so `none` and every other value are refused.
2. The signature matches the key in `CALL_JWT_SECRET` (at least 32 random bytes, never in git or logs).
3. `exp` is in the future; `iss` and `aud` are the expected values.
4. The session family `sid` is still live in the database: not revoked, with an unexpired refresh token.

Step 4 makes logout, password change and theft response immediate. `sid` names the family, not one refresh row, so rotating the refresh token does not cut off a valid access token. When a family is revoked the server also closes its open WebSocket. The payload is readable by whoever holds the token: put nothing private in it.

**Refresh token:** not a JWT. A random value of at least 256 bits, stored only as a hash, replaced on every use; reusing an old one revokes the whole family.

Idempotency (rule 2): `call.start` is the only request that creates something, so it is the only one that keeps its id (table `start_requests`, migration `0002`, kept 24 hours, the key is user plus request id). A repeat returns the same call in whatever state it has reached, even `ended`. Accept, decline, cancel, end and media reports need no table: applying one twice changes nothing, and each answers with the state the call really is in.

## 8. Media tickets (P3)
A ticket is the existing SFU call token (`pub~sub`, HMAC-SHA256, expiry) made by the call service when a call is accepted. It is valid for 5 minutes, for **one** room (`calls.media_room`, never reused) and **one** participant name (the user id without dashes, 32 characters, which says nothing about the person). `watch` lists the other person's name. The ticket is needed to connect and to connect again after a network change; during a long call the phone asks for a fresh one with `call.media`.

Sending it: `Authorization: Bearer TICKET` on the SFU's HTTP endpoints, so it is in no URL and no log (rule 5). The old `?token=` form still works for the lab pages and is used only by them; when a header is present it alone is used.

Two layers keep a third person out. The call service never makes a third ticket. And the SFU, started with `-room-capacity 2` (`deploy\sfu-dev.ps1` does this), refuses a third **publisher name** in a room with `409 room is full`, even if the ticket is valid; a name that has already published may come back. Only publishers are counted: a viewer asking for a name does not use a slot. The SFU does not yet limit viewers.

### Who is sending media, and what "peer left" means (P3)
The media server runs inside the call server, and **it** reports who is sending media; the call service does not take a phone's word for it. A person counts as present while their current connection sends packets (any packet, so a phone with its camera off is still present). They count as gone when:
- their connection closes, which is noticed at once (about 20 ms in the test), or
- nothing arrives for 3 seconds (about 3.4 s in the test), which is how a phone that died without a word is found.

What follows is the normal state machine: both present makes the call `active` (359 ms after both connected in the test); a person gone makes it `reconnecting` for **both** phones, with the 30 s deadline; present again makes it `active` again; still gone at the deadline ends it as `dropped`. So the other phone learns that its peer left in under 5 seconds, as `call.state` `reconnecting`, and the app shows "reconnecting" until the call recovers or ends.

Because the SFU is the witness, a phone's own `media.state` is only answered with the call's real state and changes nothing while the media server is in this process; the message stays for older clients and for a setup without the embedded SFU. When a call ends, however it ends (hang-up, decline, cancel, missed, failed, dropped), its media room is closed: every connection in it is closed and the room is forgotten.

**After a server restart** (P6). The media server is part of the server process, so each answered call that was running comes back with a new media room: `active` and `reconnecting` become `reconnecting` (30 s to come back), `connecting` stays `connecting` with a fresh 20 s. A phone that reconnects asks for a ticket (`call.media`), sees a new room and joins it. A call nobody returns to is ended by the sweeper.

## 9. Push for an incoming call (P5)
Sent by the server to the callee's phone through Firebase when a call starts ringing, once per call. It is a data message, priority HIGH, with a time to live equal to the time left in the ring:

| field | value |
|---|---|
| `type` | `incoming_call` |
| `call_id` | the call |
| `caller_name` | the caller's display name |
| `expires_at` | end of the ring, RFC 3339, UTC |

The phone shows the call only if `expires_at` is still in the future and it does not already show that `call_id`. The push carries no secret and no media ticket; the phone gets its ticket by accepting over the socket as before. A phone that never gets the push is told the truth when it connects (section 5).

When a ring ends without an answer (the caller cancelled, or nobody answered in time) the server sends a second push, priority HIGH, kept for 24 h:

| field | value |
|---|---|
| `type` | `cancel_call` |
| `call_id` | the call |
| `caller_name` | the caller's display name |

The phone removes the ringing notification and shows "missed call". A call the callee declined sends nothing.

## 10. Group calls (draft: server G1 to G3 and G6, web and Android screens; not deployed)
Everything above still holds and no existing message changes meaning (T-COMP-01 replays a recorded 1:1 log against the new server). Design: `group-call/06_PROTOCOL.md`; this section is what the server really does today. A group call is a call with 3 to 10 people; the host is the person who started it.

**Switch and capabilities.** The server flag `GROUP_CALLS=on` (or `-group-calls`) turns group calls on. `hello` may carry `caps`, a list of strings; `"group"` means the app can be in a group call. `hello.ok` gains `server_caps`: `["group"]` when the flag is on, `[]` otherwise (an app that does not see `group` hides its group screens). With the flag off every group request gets `error unavailable`. An app that did not say `group` is **never sent a group message** (`call.participants`, a group `call.incoming`, a group `call.state`) and its own group requests get `bad_request`.

**Client to server (new).**
| type | fields | meaning |
|---|---|---|
| `call.start` | `id`, `to_user_ids` (2 to 9 connected people) | start a group call. One id, or both `to_user_id` and `to_user_ids`, is `bad_request`; over 9 is `too_many_invitees`. 5 a minute per person |
| `call.invite` | `id`, `call_id`, `user_id` | a joined person adds one connection; on a 1:1 call that is `active` it becomes a group call. 10 a minute per person. A repeat, or a person already in, changes nothing |
| `call.leave` | `id`, `call_id` | a joined person leaves a group call; on a 1:1 call it is `wrong_kind` |

`peer.state {call_id, muted, camera_off}` in a group call is stored, and everybody sees it in the next `call.participants` (`participants[].muted`, `camera_off`). `call.accept`, `call.decline` and `call.received` work on group calls too. `call.cancel` on a group call is allowed only for the host while the call is still `ringing` (nobody has answered); it is a leave and ends the call `cancelled`. `call.end` on a group call is `wrong_kind`. Requests about a call the person is not in, or about a person who has only been invited, are `not_found` (the same answer as for a call that does not exist), not `not_in_call`.

**Server to client (new or extended).**
| type | fields | to whom |
|---|---|---|
| `call.state` | as before plus `kind: "group"` and, in the reply to `call.start` or `call.invite`, `busy` (invitees who are in another call and were not rung) | the asker as the reply; a person who is out of the call (ring ran out `missed`, media lost for 30 s `dropped`, ring cancelled `cancelled`, or the call ended) gets `state: "ended"` with their reason |
| `call.incoming` | as before plus `kind: "group"` and `others_count` | each invited person, and again on a retried start (the push only once) |
| `call.participants` | `call_id`, `kind`, `state`, `version`, `host_id`, `max`, `participants[]` of `{user_id, name, seat, status, muted, camera_off, joined_at, media}` | every **joined** person after every change. Apply it only if `version` is higher than the one you have. Invited people are not in it until they are joined; people who left, declined or were missed are not in it |
| `hello.ok.open_call` | for a person in a group call, the same object as `call.participants` | |

The same object is returned by `GET /v1/calls/{call_id}` for a person in a group call (a stranger gets 404).

**Errors (new).** `call_full` (the call has 10 open places, ringing ones included), `server_busy` (`ADMISSION_MAX_PEOPLE` would be passed; refused before anyone is rung), `wrong_kind`, `unavailable` (flag off), `too_many_invitees`, `update_required` with `users` (the ids whose app cannot be in a group call: online without `group`, or registered below `GROUP_MIN_APP_VERSION`; for an invite into a 1:1 call this includes the other person of that call, and the call stays a 1:1 call). `not_connected` is checked before `update_required` and before busy, so a stranger learns nothing: only people the asker is connected to are checked for their app.

**Time rules (the sweeper tells the people).** An invitation that nobody answers for 30 s is `missed` for that person; a person whose media has been lost for 30 s is `dropped`; a host alone for 30 s before anybody joined ends the call `missed`, alone for 60 s afterwards `completed`; 8 hours ends any call `completed`. A phone is told only if its call really changed.

**Fixtures.** `testdata/protocol/direct_call.log.json` is the recorded 1:1 log (made on the G0 release); `testdata/protocol/group/*.json` are the group messages. The Go tests compare the server's real messages to them field by field; the Dart and TypeScript apps will read the same files (G4, G5).

### Host and join link (G6)
| type (client to server) | fields | who | answer |
|---|---|---|---|
| `call.remove` | `id`, `call_id`, `user_id` | host | the person gets `call.removed {call_id}`, their media is closed, and they cannot come back by link; only the host's `call.invite` lets them in again |
| `call.end_all` | `id`, `call_id` | host | everybody gets `call.state` ended, reason `host_ended` |
| `call.link` | `id`, `call_id`, `action` (`get`, `on`, `off`, `reset`) | host | `call.link {reply_to, call_id, enabled, link, url}`; `link` is `CALLID.TOKEN` and `url` is `PUBLIC_WEB_URL/join#...`, left out when that setting is empty. `reset` (6 a minute) stops the old link |
| `call.join` | `id`, `call_id`, `link_token` | any signed-in person with a `group` app (10 a minute) | `call.state`, then `call.participants`, then `call.accepted` with the media block |

Anyone but the host gets `not_host`. A wrong, old or switched-off link, and a link to an ended call, all get `link_invalid`. A removed person gets `removed`; a full call `call_full`. The token is a key to the call: it is never logged, and in the URL it is after `#`, which a browser does not send to any server. Not built: the preview endpoint, and App Links on Android (a link is pasted into the app).

### A network that blocks UDP (G2a)
With `TCP_MEDIA_PORT` set (7881 suggested; 0, the default, is off) every media connection can also be made over that one TCP port; no message changes, and ICE still prefers UDP. At most `MAX_TCP_PEERS` people (default 10) are on it at once: the next one's connection is closed. A group viewer on TCP is sent the small picture only, from 0.6 of its estimate. The apps read the path from their own statistics and say "Limited network: pictures are smaller". `media_path_total{path}` counts connections.

### Media of a group call (G2)
**Ticket.** A joined person gets `call.accepted` with `kind: "group"` and `media: {sfu_url, token, room, publish_as, seat, slots: 10}` (no `watch`): the host right after `call.start`, an invitee after `call.accept`, and **both** people of a 1:1 call at the moment an invite turns it into a group call. `call.media` gives a new one to a joined person; to anyone else it answers with `call.state`. In a group call `media.state` from a phone is only acknowledged with `call.state`: the media server's own observation is what `participants[].media` shows (`connecting`, `connected`, `lost`).

**Uplink.** Unchanged: `POST /simulcast?room&user` with three VP8 layers `q`, `h`, `f`.

**Downlink.** `POST /simulcast-down?room&user=<publish_as>` with the publish part of the ticket. The offer has exactly 10 audio and then 10 video lines, all `recvonly` (anything else is 400). Slot *k* is audio line `mid` *k* and video line `mid` 10+*k*, stream `seatK`, and always carries the person in seat *k*; your own slot stays empty. One offer and one answer for the whole call: joining and leaving never renegotiate. The response header `X-Sub-Id` names the downlink. A newer downlink of the same person closes the older one. Video starts on a keyframe, after the connection is up.

**Want.** `POST /simulcast-want` with `{"sub": "<X-Sub-Id>", "want": [{"seat": 0, "tier": "full|main|grid|hidden", "pinned": false}]}`, same ticket; 204. The list replaces the previous one; a seat that is not listed is not shown (its voice is still sent). Before the first list every seat is `grid`. `grid` is layer `q`, `main` is `h`, `full` is `f`; a layer that is not being sent is replaced by the nearest smaller one that is. At most 5 lists a second (429). `pinned` is accepted and not yet used (G3).

**Who is let in.** The call server tells the media server who sits where (`SetSeats`, versioned, so a change told late does nothing). In a group room: publishing and downlink need a seat; `/simulcast-sub` is refused (403), because that ticket does not name who is asking; a person who leaves or is dropped loses uplink and downlink at once; after the call ends the room stays shut for 10 minutes. A 1:1 room still takes two publishers.

**After a server restart** every running group call gets a new media room and everyone in it is `lost`: the app asks for a new ticket with `call.media` and publishes and opens its downlink again. Whoever has not come back in 30 s is `dropped`. The same 30 s applies to a person who accepts and never sends.

### Speaker and layers (G3)
The server reads the audio level (RFC 6464, `urn:ietf:params:rtp-hdrext:ssrc-audio-level`) on each voice packet; a publisher must offer that extension, which browsers and `flutter_webrtc` do by default.

`call.speaking {call_id, seq, dominant, active}` goes to every joined person when it changes, at most 5 a second. `dominant` is a user id or `null`, `active` the user ids speaking now. `seq` rises with every message (it is a clock reading): ignore one that is not newer than the last.

`media.layers {call_id, need}` goes to each publisher: the layers to send, any of `q`, `h`, `f`, always the smallest ones first; `[]` means send no video. It is sent when it changes and again every 10 s. It follows what viewers **ask for** (`grid` q, `main` h, `full` f, a layer is dropped 5 s after nobody wants it), not what their lines can carry. An app switches encodings with `setParameters` (`active`), and asks for nothing else.

**What a downlink is sent.** The want list gives the wish; the server fits it into the viewer's estimated line: everybody visible gets the small picture first, then upgrades by pinned, speaker, main, grid. A step down needs four readings in a row and is not undone for 10 s.

## 11. End-to-end encryption (G6a, off unless the server runs with `E2EE_CALLS=on`)

The messages, routes, limits and error codes are in `group-call/06_PROTOCOL.md` section 11; the key scheme and the frame
format are in `group-call/16_E2EE_DESIGN.md`. In short: an app announces `e2ee` and its `device_id` in `hello`, registers its
two public keys with `PUT /v1/e2ee/keys`, and gets the call key from the host in a `call.key` message that the server relays
and does not store.
