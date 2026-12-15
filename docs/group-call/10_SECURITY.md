# 10 Security, privacy and abuse (threat model)

Extends `../PRODUCT_DESIGN.md` section 11 and ADR 6 and 8. Method: list what is worth protecting, draw the trust
boundaries, ask STRIDE (spoofing, tampering, repudiation, information disclosure, denial of service, elevation of
privilege) at each boundary, and write one test for each mitigation.

## 1. What is worth protecting
| Asset | Why |
|---|---|
| Call media (picture and sound) | private; with end-to-end encryption the server cannot read it (ADR 22), without it the server can (ADR 6) |
| Who is in a call and who called whom | private |
| The host's powers | removing people and ending calls must not be available to others |
| Join links | a link is a key to a call |
| Accounts, tokens, secrets (`CALL_JWT_SECRET`, `SFU_ROOM_SECRET`, Firebase key, SSH key) | everything else depends on them |
| The server's capacity | a free machine that one person can exhaust |

## 2. Trust boundaries
1. Phone or browser <-> server (the internet): **untrusted**. Everything a client sends is a request, never a fact.
2. Server process <-> PostgreSQL (loopback): trusted.
3. Server <-> Firebase: trusted, metadata only.
4. Browser page (Vercel) <-> server: the page is a different origin; only the events socket is allowed by origin (done).

## 3. Abuse cases and mitigations
| # | Threat (STRIDE) | Mitigation | Test |
|---|---|---|---|
| S1 | **Spoofing**: someone says they are the host | every host message checks `calls.host_id` against the signed-in user, in the same transaction | T-SEC-01 |
| S2 | Spoofing: using another person's ticket | a ticket names one room and one name, lasts 5 minutes; sharing it only lets another publish as that name (existing limit, ADR 8); the media server also refuses a name that is not a joined participant when removal closes it | T-SEC-02 |
| T1 | **Tampering**: a client sends `to_user_ids` of non-connections | each id is checked as a connection before anything else; same error for unknown ids (`not_connected`) | T-SEC-05 |
| T2 | Tampering: a client claims a seat or a state | seats, status and host come only from the server; `call.me` only changes the sender's own muted and camera fields | T-SEC-01 |
| R1 | **Repudiation**: who removed whom | `call_events` rows with actor ids for every host action | T-SEC-07 |
| I1 | **Information disclosure**: guessing a link | 128-bit keyed token, constant-time check, identical `link_invalid` for wrong, old, off and ended; rate limit 10 per minute per person and 30 per address | T-SEC-03 |
| I2 | Disclosure: a link in logs, history or a referrer | the token is after `#`, so it is sent to no server and no log; `Referrer-Policy: no-referrer` (set); never written by the app to logs | T-SEC-06 |
| I3 | Disclosure: finding out who exists or who is busy | `not_connected` is checked before busy (existing rule), also for invites | T-SEC-05 |
| I4 | Disclosure: snapshots to a person who left or was removed | snapshots go only to joined participants; a removed person gets `call.removed` and nothing more | T-SEC-08 |
| I5 | Disclosure: media of a call to a stranger | tickets only for joined participants; removal closes their connections within 1 s | T-HOST-02 |
| D1 | **Denial of service**: many calls or joins to fill the server | admission cap (`server_busy`), per-person and per-address rate limits, 10 people per call, one open call per person | T-SEC-04 |
| D2 | DoS: a person rings 9 people repeatedly | `call.start` 5 per minute, `call.invite` 10 per minute; a ring to a busy person is free but counted | T-SEC-04 |
| D3 | DoS: a message flood on the socket | existing 60 messages per 10 s limit and 8 KB limit; `simulcast-want` 5 per second | T-SEC-04 |
| D4 | DoS: a removed person returning with new accounts | the block is by user id, so a new account bypasses it; the link can be reset or turned off by the host (accepted limit, documented) | review |
| D5 | DoS: a person who never leaves holds a seat | media lost 30 s -> dropped; alone timer; 8-hour maximum | T-CHAOS-01 |
| E1 | **Elevation**: a member removes the host or ends the call | `not_host` and no change; test with every host-only message from a member | T-SEC-01 |
| E2 | Elevation: a removed person joins by a link they still have | block checked before capacity and busy on every join path; `removed` | T-SEC-08 |
| E3 | Elevation: an old app in a group call | server refuses with `update_required`; no group messages to apps without the capability | T-COMP-02 |
| E4 | Display names with markup | names are drawn as plain text everywhere (no HTML rendering); length is 1 to 50 (existing check) | T-SEC-09 |
| E5 | Link app hijack on Android | App Links are verified by `assetlinks.json` for the domain; the pasted-link box is the fallback | T-SEC-10 |
| K1 | **Spoofing**: the server gives a device a false public key for Sam (man in the middle) | the first key seen is pinned and a change is warned about; the security code is compared by people; link joiners are shown "not verified"; the lock stays "unverified" until then | T-E2EE-07 |
| K2 | **Disclosure**: the server, or someone who broke into it, reads the call key | the key travels only inside envelopes sealed to a device's public key; the server holds no private key and stores no envelope | T-E2EE-03 |
| K3 | Disclosure: a person who left or was removed reads later media | a new key (epoch) on every leave, remove and drop; the old key is dropped after 10 s | T-E2EE-04 |
| K4 | **Tampering**: a forged key envelope | each envelope is signed by the sender device and bound (additional data) to call, epoch, sender and receiver; only envelopes from joined participants are accepted | T-E2EE-02 |
| K5 | **Downgrade**: the server says the call is not encrypted, or hides that someone cannot decrypt | `calls.e2ee` is fixed at start; an app without the capability is refused; the lock is shown only from this app's own proof | T-E2EE-06 |
| K6 | Disclosure: a private key or call key leaks through logs, backup or a crash report | secure or non-extractable storage, excluded from backup; never logged; grep test | T-E2EE-10 |
| K7 | **Tampering**: the server changes packet contents | authenticated encryption: the frame fails to decrypt, the tile shows "Can't decrypt", nothing crashes | T-E2EE-09 |
| N1 | **Abuse**: an open relay (TURN) used by strangers | relay only to the media server's own address and ports; short credentials; limits per person | T-NET-04, T-NET-06 |
| N2 | Disclosure: TURN credentials in logs | never logged; they expire in 5 minutes | T-SEC-06 |
| N3 | **DoS**: many TCP connections fill the server | `MAX_TCP_PEERS`; only the media server's code answers on that port | T-NET-02 |

## 4. Privacy
- With end-to-end encryption on (ADR 22) the server can see who is in which call, when, for how long and when people speak, but
  not picture or sound. Calls without it (older app, flag off) are visible to the server (ADR 6). The privacy text in the app
  must say which is which (`13` section 14 has the wording).
- Stored: call rows, participants, call events (90 days), blocks. Not stored: media, chat (none exists), link tokens, push
  tokens in logs.
- Deleting an account removes its rows (existing cascade); an account in a call cannot be deleted (UC-29).
- Firebase receives the caller's display name and the call id for rings, as today (ADR 10); for groups also the
  count of other people. Nothing else.
- Call logs uploaded by the phones (exist) contain statistics and layout, not media; they must not contain tokens
  or the link (a `validate.js` check is added, M-rule in `11`).

## 5. Secrets and keys (unchanged, restated so they are not forgotten)
- No new secret: the link key is derived from `CALL_JWT_SECRET` (domain separated). Rotating that secret ends all
  logins and all links, which is acceptable.
- `db/.env`, `db/firebase-key.json`, `google-services.json`, `.mcp.json` and keys are never printed, committed or sent
  to an AI tool. See `CLAUDE.md` and `14_AI_PLAYBOOK.md` section 6.

## 6. Security requirements checklist (each must be true before release)
- [ ] Every client message is validated for type, length and range before use.
- [ ] Every host action is checked on the server and logged with the actor.
- [ ] No message about a call goes to a person who is not a participant of it.
- [ ] All new limits (rate, size, count) exist and are tested.
- [ ] No secret in a URL, log line, error text or crash report (grep test).
- [ ] The migration cannot lose or expose existing data (T-DATA-01).
- [ ] The three new endpoints require a valid ticket or login, and fail closed.
- [ ] Dependencies were not changed without a look at their notes (`go.mod`, `pubspec.lock`, `package-lock.json`).
- [ ] No private key, call key, envelope, fingerprint or TURN credential in any log, URL, error text, crash report or prompt.
- [ ] The server holds no private key and no call key; a captured scripted call proves it (T-E2EE-03).
- [ ] The lock appears only after this app's own proof (T-E2EE-06).
- [ ] The TURN relay, if built, can reach only the media server (T-NET-04).
- [ ] `go vet`, tests, `validate.js` pass; the threat table above has a passing test for each row.

## 7. Residual risks accepted
1. The server operator (you) can see who is in which call, when, for how long and when people speak, but not picture or sound (ADR 22). Calls without end-to-end encryption stay readable by the server.
2. A person with a valid link can join; the host must share it with care.
3. A removed person can return with a new account if they have a link or are invited.
4. A server that lies about public keys is caught only by people who compare the security code (`16` section 4.5).
5. A phone with malware, a screen recording, or a member who shares what they see: outside what encryption can protect.
6. A network that allows only an HTTP proxy cannot join even with the TCP path and TURN (`17`); that is reach, not security.
