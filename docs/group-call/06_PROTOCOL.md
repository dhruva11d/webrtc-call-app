# 06 Protocol additions (v1, additive)

Extends `../PROTOCOL.md`. Everything there still holds: the envelope `{"v":1,"type":...,"id":...}`, one socket per
user, requests are ideas and answers are the truth, repeats with the same `id` return the same result, unknown
fields are ignored, tokens never in URLs or logs. **No existing message changes meaning.** New messages and new
optional fields are added, so an old app keeps working (ADR 21).

## 1. Capabilities and versions
- `hello` gains an optional `caps` array. This version defines `"group"` (the app can be in a group call) and
  `"slots"` (the app can use the 10-slot downlink). Absent means an old app.
- `hello.ok` gains `server_caps`: `["group","slots"]` when the server flag is on, otherwise `[]`. An app that does not
  see `"group"` hides all group screens.
- The phone also reports `app_version` at device registration (exists). A person whose registered `app_version` is
  below `GROUP_MIN_APP_VERSION` cannot be invited into a group call (FR-34, `update_required`).
- An old app is never sent a group message. The server checks the socket's `caps` before every group send.

## 2. Client to server (new)

| type | fields | who may | meaning |
|---|---|---|---|
| `call.start` | `to_user_ids` (2 to 9 ids) instead of `to_user_id` | anyone, not in a call | start a group call. One id in `to_user_ids` is `bad_request`; use `to_user_id` (direct call, unchanged). Both fields present is `bad_request` |
| `call.invite` | `call_id`, `user_id` | any joined participant | add one person (UC-12). On a direct call it makes it a group call |
| `call.join` | `call_id`, `link_token` | a signed-in person | join by link (UC-17) |
| `call.leave` | `call_id` | a joined participant | leave a group call |
| `call.end_all` | `call_id` | host | end for everyone (UC-33) |
| `call.remove` | `call_id`, `user_id` | host | remove a person (UC-32) |
| `call.link` | `call_id`, `action`: `get`, `reset`, `off`, `on` | host | link control (UC-17) |
| `call.me` | `call_id`, `muted`, `camera_off` | a joined participant | my mute and camera state; stored and sent to all |
| `call.media` | `call_id` | a joined participant | new ticket (exists); for a group the answer carries the group `media` block |

`call.accept`, `call.decline` and `call.received` work as today for an invited person. `call.cancel` by a caller
before anyone answered cancels all rings. On a **group** call, `call.end` is refused `wrong_kind` (use `call.leave`
or `call.end_all`).

## 3. Server to client (new or extended)

| type | fields | to whom |
|---|---|---|
| `call.incoming` | existing fields plus `kind`, `others_count` | invited person |
| `call.accepted` | existing plus, for a group, `media {sfu_url, token, room, publish_as, seat, slots: 10}` | each joined person, own ticket |
| `call.participants` | the snapshot in `05` section 6 | every joined person, on every change; and in `hello.ok` as part of `open_call` |
| `call.speaking` | `call_id`, `seq`, `dominant` (user id or null), `active` (user ids) | every joined person, only on change, at most 5 per second |
| `call.removed` | `call_id` | the removed person, then their socket stays open for the home screen |
| `call.link` | `call_id`, `enabled`, `link` (`CALLID.TOKEN`), `url` (both only while the link is on; `url` only when the server knows the web address) | the host who asked |
| `media.layers` | `call_id`, `need`: array of `q`, `h`, `f` | each publisher; the full current need, repeated when it changes |
| `error` | `reply_to`, `code` (table 5) | the sender |

`call.state` for a group call uses the same states as today: `ringing` (until a second person joins), `active`,
`ended`. `reconnecting` is **not** used for groups: a person's trouble is in `participants[].media`. New
`end_reason`: `host_ended`.

**Ordering.** `call.participants.version` rises with every change. An app applies a snapshot only if its `version` is
higher than the one it has. If an app is unsure (message gap, reconnect), it sends `hello` again or asks
`GET /v1/calls/{id}`. `call.speaking.seq` is a separate counter with the same rule (it cannot be called `v`: that is the protocol version on every message). There is no replay.

## 4. HTTP (new or extended)

| Method and path | Auth | Purpose | Errors |
|---|---|---|---|
| `GET /v1/calls/{call_id}` | yes | now returns the snapshot for a group call, for a participant | `not_found` 404 |
| `POST /v1/calls/{call_id}/preview` | yes | body `{link_token}`; returns `{host_name, count, max, full}` so the join screen can show "Sam's call, 4 of 10" | `link_invalid` 404, `removed` 403, `rate_limited` 429 |

The preview does **not** reserve a seat; the join (`call.join`) is the only thing that admits a person.

## 5. Media plane (HTTP with the ticket, as today)
All use `Authorization: Bearer TICKET`.

| Method and path | Purpose |
|---|---|
| `POST /simulcast?room&user` | uplink offer (exists, unchanged) |
| `POST /simulcast-down?room&user` | **new**: the client's downlink offer with 10 audio and 10 video receive-only lines, all audio first and then all video: slot k is audio line k and video line 10+k (the line's `mid` number, in creation order). The server also names each track's stream `seatK`. Header `X-Sub-Id` |
| `POST /simulcast-want` | **new**: body `{sub, want: [{seat, tier, pinned}]}` where `tier` is `full` (one large tile), `main`, `grid` or `hidden`; the full list replaces the old one; at most 5 per second per downlink; answers 204 |
| `/simulcast-sub`, `/simulcast-select` | unchanged, for old apps and direct calls from old apps |

**Built in G2** as described, with `user` (the caller's own `publish_as`) on `simulcast-down` so that the server knows whose seat to leave empty, `/simulcast-sub` refused in group rooms, and 1:1 rooms still limited to 2 publishers (group rooms are bounded by their seats). `PROTOCOL.md` section 10 says what the server really does.

The ticket's rules are unchanged: one room, one name, 5 minutes, renewed with `call.media`. The media server does not
decide who may join; it checks the ticket and the seats the call server gave it (`SetSeats`). Removing a person closes
their uplink and downlink immediately.

## 6. Join link
- Form: `https://DOMAIN/join#CALLID.TOKEN`. The part after `#` is never sent to a server, so it is in no log
  (rule 5).
- `TOKEN` = first 16 bytes of `HMAC-SHA256(K, "call-link|" + call_id + "|" + link_version)` in base32 (26 characters);
  `K` is `HMAC-SHA256(CALL_JWT_SECRET, "call-link-v1")` (no new secret). Compared in constant time.
- `reset` raises `link_version`; `off` clears `link_enabled`; the call ending makes every link useless.
- The Android app opens the link as an App Link (needs `/.well-known/assetlinks.json` with the app's signing
  certificate); the web app has a `/join` page; the app also has a "Join with link" box for pasting.

## 7. Limits and rate limits (extends the table in `../PROTOCOL.md`)
| Thing | Limit |
|---|---|
| `to_user_ids` | 2 to 9 |
| `call.invite` | 10 per minute per person |
| `call.join` | 10 per minute per person and 30 per minute per address |
| `call.start` (group) | 5 per minute per person |
| `call.link reset` | 6 per minute per call |
| `simulcast-want` | 5 per second per downlink |
| Message size | 8 KB (a snapshot of 10 people is about 2 KB) |

## 8. Error codes (new)
| Code | When | Notes |
|---|---|---|
| `call_full` | the 10th place is taken, or the call has `max_participants` | for the loser of a race too |
| `server_busy` | the server-wide cap would be passed | refused before ringing |
| `not_host` | a host-only message from a non-host | changes nothing |
| `not_in_call` | the sender is not a joined participant | |
| `link_invalid` | wrong, old or switched-off link, or a call that ended | same answer for all of these |
| `removed` | the person was removed from this call | |
| `update_required` | the invitee's app is too old | the call is unaffected |
| `wrong_kind` | `call.end` on a group call, `call.leave` on a direct call | |
| `already_in_call` | the sender is already in a call | like `caller_busy` today |
| `too_many_invitees` | more than 9, or more than free places | |
| `not_connected` | an invitee is not a connection (exists) | checked before busy, so strangers learn nothing |

## 9. Examples
```json
{"v":1,"type":"call.start","id":"7d1c...","to_user_ids":["u2","u3","u4"]}
{"v":1,"type":"call.participants","call_id":"c1","kind":"group","version":3,"host_id":"u1","max":10,
 "participants":[{"user_id":"u1","name":"Dhruva","seat":0,"status":"joined","muted":false,"camera_off":false,"media":"connected"},
                 {"user_id":"u2","name":"Sam","seat":null,"status":"invited","muted":false,"camera_off":false,"media":"idle"}]}
{"v":1,"type":"call.speaking","call_id":"c1","seq":12,"dominant":"u2","active":["u2","u4"]}
{"v":1,"type":"media.layers","call_id":"c1","need":["q","h"]}
```

## 10. Compatibility rules (tested, T-COMP)
1. Replay the recorded message log of a 1:1 call from the previous release against the new server: the replies are the same.
2. An old app (no `caps`) invited into a group call: the inviter gets `update_required`; the old app is not rung.
3. A new app on an old server: `server_caps` is absent, group screens are hidden, 1:1 works.
4. Unknown fields are ignored in both directions (existing rule).
5. Contract tests: the JSON fixtures in `testdata/protocol/` are parsed by the Go server, the Dart app and the
   TypeScript app in their own tests, so the three cannot drift apart.

## 11. Additions for end-to-end encryption and network reach (ADR 22 and 23)

**Capabilities.** `hello.caps` may include `"e2ee"`; `hello.ok.server_caps` includes `"e2ee"` when `E2EE_CALLS=on`. `call.start` gains
`e2ee` (boolean, default true when both sides have the capability). The snapshot (`call.participants`) gains `e2ee` for the call
and `device_id` for each joined participant.

**HTTP**
| Method and path | Auth | Purpose | Errors |
|---|---|---|---|
| `PUT /v1/e2ee/keys` | yes | body `{device_id, ecdh_public, sign_public}` (base64); registers or replaces this device's public keys | `bad_request`, `rate_limited` |
| `GET /v1/e2ee/keys?user_id=` | yes | public keys of that user's devices; allowed for connections and for people in a shared call, otherwise `not_found` (same as unknown) | `not_found`, `rate_limited` |

**Client to server**
| type | fields | who may | meaning |
|---|---|---|---|
| `call.key.request` | `call_id` | a joined participant without the key | ask for the current key; the server tells the key leader, and after 2 s any joined member |
| `call.key.send` | `call_id`, `epoch`, `to`: list of `{device_id, envelope}` (at most 10) | a joined participant | relay these envelopes; each at most 1 KB |

**Server to client**
| type | fields | to whom |
|---|---|---|
| `call.key.needed` | `call_id`, `device_id`, `user_id` | the key leader (and members after 2 s): a device wants the key |
| `call.key` | `call_id`, `epoch`, `from_device`, `envelope` | the addressed device only |

The envelope is opaque to the server: `{ephemeral_public, ciphertext, signature}` as in `16` section 4.3. The server checks only
size, that the sender and the addressee are joined participants of this call, and the rate limits.

**Media block** (in `call.accepted` and `call.media`) gains `ice_servers`: a list of `{urls, username, credential}`; empty until G7a.
The phone and the browser pass it to the peer connection. Credentials expire with the ticket (5 minutes).

**New error codes**
| Code | When |
|---|---|
| `e2ee_required` | an app without the capability tries to join an encrypted call, or is invited into one |
| `key_unavailable` | nobody who holds the key is reachable (the call is otherwise fine; the app shows "Securing..." and retries) |
| `tcp_full` | `MAX_TCP_PEERS` reached on the TCP path (reported by ICE failing; the app shows a message) |

**Limits:** `call.key.request` 6 per minute per person; `call.key.send` 20 per minute per person; `PUT /v1/e2ee/keys` 10 per hour
per device; `GET /v1/e2ee/keys` 60 per minute per person.

**Logs.** Envelopes, keys and `ice_servers` credentials are never logged (T-SEC-06 and T-E2EE-10 grep for them).

**Compatibility.** No existing message changes. An app without `e2ee` is never sent a `call.key*` message and is refused
encrypted calls (`e2ee_required`); both are in the contract fixtures (T-PROTO-01).

## 12. As built in G1 (differences from the text above)
The merged, current text is `../PROTOCOL.md` section 10. Where this file and the code differ, these are the decisions:
- Flag off answers `unavailable` (not `bad_request`), as `13_RELEASE_OPS.md` says.
- `not_in_call` is not used yet: a person who is not in the call, or is only invited, gets `not_found`, the same answer as for a call that does not exist, so nothing leaks.
- `call.invite` is answered with `call.state` (`kind: "group"`, and `busy` when the invitee is in another call), not with a new message type.
- `call.participants` and `open_call` also carry `state`, so a snapshot alone tells whether the call is still ringing.
- A person who is out of a call that goes on (ring ran out, media lost 30 s) gets `call.state` `ended` with `missed` or `dropped`; everyone in a call that ends gets the call's `end_reason`, except people still being rung, who get `cancelled`.
- `call.cancel` on a group call is a leave by the host while the call is `ringing`; after anyone has joined it is `bad_request`.
- `update_required` carries `users`. Only people the asker is connected to are checked.
