# 13 Release, operations and rollback

Extends `RUNBOOK.md` and `deploy/cloud/` (the repeatable deploy, `ADR 14`). This file says how group calls get to
real phones **safely**, how we see problems, and how we go back. Nothing here is run until you say so.

## 0. Release notes: group calls, app 1.1.0 (built 2026-12-16, not deployed)
**New:** video calls with up to 10 people on web and Android: start one, add a person to a 1:1 call, three large tiles and "+N", all people, pin, the speaker is marked; the host can remove a person, end the call for everyone and share a join link.
**Not in it:** group calls are **not end-to-end encrypted** (1:1 calls are as before); the TCP path for networks that block UDP is off until you open it (below), and there is no TURN, so some networks will not connect; no statistics panel in a group call on Android; no App Link (a link is pasted into the app).
**Not tested:** no group call has run on a real phone, over a real network, on the server, or in a browser other than Chrome on one PC. There is no load test, so the limit of 30 people on the server at once is a guess.

### Deploy, in this order (you run each step)
1. Back up the database (migrations `0003` and `0004` run when the program starts). The copy holds user data: keep it out of every repository.
   `ssh -i C:\keys\oracle.key ubuntu@<ip> "sudo -u postgres pg_dump -Fc calllab > calllab-before-groups.dump"`
   `scp -i C:\keys\oracle.key ubuntu@<ip>:calllab-before-groups.dump $HOME\`
2. Server, group calls still off (in `D:\webrtc-call-app`):
   `.\deploy\cloud\deploy.ps1 -Server ubuntu@<ip> -Domain dhruva-calls.duckdns.org -Key C:\keys\oracle.key -Arch <amd64|arm64>`
   Use the same `-Arch` as your last deploy (`uname -m` on the server: `x86_64` is `amd64`, `aarch64` is `arm64`). The allowed web addresses are kept; `-WebOrigin` is only for changing them. Then make one 1:1 call with the **old** app and web page: it must behave as before.
3. Web, both places you use: in `D:\web-application`, `vercel deploy --prod` (Vercel) and `.\deploy.ps1 -Server ubuntu@<ip> -Domain dhruva-calls.duckdns.org -Key C:\keys\oracle.key` (the server's own page).
4. Android, in `android-call-app`: `.\build-apk.ps1 -Server https://dhruva-calls.duckdns.org`; install `dist\call-cloud.apk` over the old app on every phone (do not uninstall).
5. Turn group calls on: run step 2 again with `-GroupCalls on`. To turn them off: `-GroupCalls off` (the setting is kept across later deploys).
6. Check with 2 phones and the browser: start a group call, everyone sees and hears everyone, one mutes, one leaves, remove one, join by link, end for all.

### Later, optional: the TCP path for networks that block UDP
1. Oracle console: the VM's subnet, Security List, add an ingress rule: source `0.0.0.0/0`, TCP, destination port `7881`.
2. Run step 2 again with `-TcpMediaPort 7881`. To turn it off: `-TcpMediaPort 0`.
3. Check from a network that blocks UDP: the call connects and the group screen says "Limited network: pictures are smaller".

## 1. Environments
| Environment | What runs | Use |
|---|---|---|
| Local | `cmd/api` on this PC, Docker PostgreSQL (`db\up.ps1`), `cmd/sfu` lab | tests, e2e, load (relative numbers) |
| Cloud VM | the Oracle free VM, Caddy HTTPS, `dhruva-calls.duckdns.org` | real phones, real numbers |
| Web | Vercel `call-web` (rewrites to the cloud VM) | browser users |

There is one cloud server and no staging server: **the safety is the flag** (section 3), the backup (section 5) and
the rollback rehearsal (section 6), not a second machine.

## 2. What changes on deploy
1. New server binary (`cmd/api`) and its migration `0003` (run by the program at start, as migrations are today).
2. Environment file `/etc/call-app.net` gains `GROUP_CALLS`, `ADMISSION_MAX_PEOPLE`, `GROUP_MIN_APP_VERSION`.
3. Caddyfile: the two new media paths `/simulcast-down` and `/simulcast-want` are proxied like the others.
4. `/.well-known/assetlinks.json` is served (static) for App Links.
5. Web app: `vercel.json` gains the two paths; redeploy with `vercel deploy --prod --yes`.
6. Android app: new APK (`build-apk.ps1`); a store is not used (side-loaded).
All of these are additive, so the previous server, web and APK versions keep working against the new server.

## 3. Flags and settings
| Setting | Default | Meaning |
|---|---|---|
| `GROUP_CALLS` | `off` | master switch. Off: `server_caps` is empty, `call.start` with `to_user_ids`, `call.invite` and `call.join` return `unavailable`; 1:1 is exactly as before |
| `ADMISSION_MAX_PEOPLE` | `30` (set from the load test) | the most people (joined + ringing) across all calls |
| `GROUP_MIN_APP_VERSION` | the first APK with groups | people on older apps cannot be invited (`update_required`) |
| `SILENCE_SUPPRESSION` | `on` | Opus DTX on the uplink offer; turn off if it ever cuts speech |
| `LAYER_GATING` | `on` | publishers stop layers nobody needs; turn off if layers do not return |
| `MAX_PEOPLE_PER_CALL` | `10` | lower to 6 if load shows trouble (no code change) |
| `E2EE_CALLS` | `off` | `on`: new calls are end-to-end encrypted when every invited app can (`16`); running calls keep their mode |
| `TCP_MEDIA_PORT` | `0` (off) | the TCP port of the media fallback (7881 suggested); needs the VM firewall rule and the Oracle console entry (`17`) |
| `MAX_TCP_PEERS` | `10` | people on the TCP path at once |
| `TURN_ENABLED` | `off` | only after G7a |

Settings are read at start; a change needs a restart (a 3 s outage; calls recover, ADR 13). The reason for flags rather
than code branches: **a bad group release is turned off in one minute without redeploying**.

## 4. Rollout steps (each step has a stop rule)
| Step | What | Stop and roll back if |
|---|---|---|
| R0 | Backup (section 5). Deploy the new server with `GROUP_CALLS=off`. | 1:1 call fails, migration error, any error in `journalctl` at start |
| R1 | Run `GET /v1/health`, one 1:1 call phone-to-phone and phone-to-browser on the new server. | any difference from before |
| R2 | `GROUP_CALLS=on`, admission cap 10. You and the 2 phones plus the browser: walkthrough steps 1 to 5 (`11` section 6). | any S1 or S2 defect, CPU over 60% with 4 people |
| R3 | Load tool with synthetic people on the VM (only with your go-ahead): up to the planned cap. Measure. Set `ADMISSION_MAX_PEOPLE`. | CPU over 70% or delay p95 over 30 ms below the cap |
| R4 | A real 6 to 10 person call with people you know (cap = measured cap). | freezes over 3 s, a dropped person, host problems |
| R5 | Remove the flag default: `GROUP_CALLS=on` stays. Update `RUNBOOK.md`, `PROTOCOL.md`. | |

A step that fails goes back to `GROUP_CALLS=off` first (one minute), and only then, if the cause is the migration or the
binary, to the previous binary (section 6).

## 5. Backup (add before R0; it does not exist today)
- Before any deploy that includes a migration: `pg_dump` of the call database to a file on the VM and a copy to this PC
  (`scp`; the command is given to you, my SSH is not used).
- The dump never goes to a repository and is deleted after 14 days. It holds user data, so it is not shared or pasted.
- A restore is rehearsed once on this PC (restore into a fresh Docker database, run the test suite against it).

## 6. Rollback
| Case | How | Time |
|---|---|---|
| Group calls misbehave | `GROUP_CALLS=off` and restart | 1 minute |
| Bad binary | redeploy the previous binary (the deploy script is idempotent; keep the previous `call-api` file as `call-api.prev`) | 3 minutes |
| Migration problem | the migration is additive, so the previous binary runs on the new schema: no database rollback is needed. Restoring the dump is the last resort and loses calls made since | 15 minutes |
| Web problem | Vercel: promote the previous deployment (`vercel rollback`) | 2 minutes |
| APK problem | reinstall the previous APK (`adb install -r`); keep the last two APKs in `dist\` | 5 minutes |

**Rollback rehearsal (T-OPS-01):** before R2, deploy the new binary, then redeploy the previous one, and confirm 1:1
works. This proves the "previous binary on the new schema" claim with a real database, not by reading the migration.

## 7. Compatibility matrix (what must work)
| Server | Android app | Web | Expected |
|---|---|---|---|
| old | old | old | as today |
| new, flag off | old | old | as today |
| new, flag on | old | old | 1:1 works; cannot be put in a group (`update_required`) |
| new, flag on | new | old | the new app can group with other new apps; the old web is not invited (`update_required`) |
| old | new | new | 1:1 works; group screens hidden (no `server_caps`) |
| new, flag on | new | new | everything |

The old APK and the old web are tested against the new server in G8 (T-COMP-03).

## 8. Observability: what to measure and show
The server already exposes `GET /metrics`-style counters (see `RUNBOOK.md` section 6). Group calls add:

| Metric | Type | Why |
|---|---|---|
| `group_calls_active` | gauge | how many group calls now |
| `group_people_active` | gauge | people in group calls; compare to the cap |
| `group_participants_per_call` | histogram | typical size |
| `admission_refused_total` | counter | people refused `server_busy` |
| `call_full_total` | counter | people refused `call_full` |
| `speaker_changes_total` | counter | detector activity; a sudden rise means flicker |
| `want_updates_total` | counter | client behaviour |
| `layers_dropped_total{reason}` | counter | starved, bandwidth, gated |
| `downlink_estimate_kbps` | histogram | line quality of viewers |
| `forward_delay_ms` | histogram | server health (target p95 under 30 ms) |
| `rtp_packets_per_second` | gauge | the number that decides CPU at 10 people |
| `participants_dropped_total` | counter | people dropped after 30 s lost |
| `host_handovers_total` | counter | |
| `group_join_by_link_total{result}` | counter | success, invalid, full, removed |
| `process_cpu_percent`, `process_memory_bytes`, `goroutines` | gauge | health and leaks |

Rules: no label holds a user id, call id, name, token or link (high cardinality and privacy); counts only.

## 9. Alerts (you are the on-call; keep it small)
There is no pager. The check is a script you can run (`tools/healthcheck`) and read on the VM:
| Signal | Level | Action |
|---|---|---|
| CPU over 70% for 5 min | warning | lower `ADMISSION_MAX_PEOPLE`; see `03` levers |
| CPU over 85% or forward delay p95 over 60 ms | critical | set `GROUP_CALLS=off` for new calls, or lower the cap |
| `participants_dropped_total` rising fast | warning | check the network of the VM; check logs for restarts |
| memory rising for an hour with no new calls | warning | leak; restart in a quiet moment, file a defect |
| disk over 80% | warning | clean logs and old dumps |
| the process restarted by itself | warning | read `journalctl -u call-api` |

## 10. Runbook additions (to be merged into `RUNBOOK.md` at G8)
1. **A call has frozen pictures:** read the per-slot stats line; if `limit=bandwidth` on one person, it is their upload
   (R-05); if all people, check CPU and the delay metric.
2. **People are refused `server_busy`:** check `group_people_active`; if the cap is too low for the measured CPU, raise it
   by 5 and watch CPU for 10 minutes.
3. **A person is stuck "in a call" after a crash:** the sweeper ends the call within the alone timer; if the call row
   is stuck, `SELECT` it and end it with the admin command (to be added; the existing way is a manual `UPDATE` through
   the store, never by hand-editing `call_participants`).
4. **A bad link was shared:** the host resets or turns off the link; no server action needed.
5. **Deploy while a call is running:** do not; check `group_calls_active` and `calls_active` are 0 first, or accept
   a 3 s to 10 s interruption (calls recover).
6. **Rollback:** section 6.

## 11. Capacity and cost
- Free tier VM: 4 ARM cores or the current amd64 shape; the server cap starts at 30 people and is changed by
  measurement only. Traffic per 10-person call is about 6 to 25 Mbps out of the VM at normal settings (`03`); check the
  monthly traffic allowance of the free tier before long calls.
- Cost today: 0. The plan keeps it 0. If the CPU is the limit, the options are in `03` section 4 (lower quality, fewer
  main tiles, last-N audio), and only last, a paid machine.

## 12. Support and communication
- Release notes (plain English, short) go in `docs/` with the APK name and the date.
- A "known limits" list in the app help: max 10 people, no screen sharing, a network that blocks UDP cannot join,
  the host cannot mute others.
- Reports from phones (the call log upload) are read by you with me; they contain statistics and layout, never media
  or secrets.

## 13. Post-release review
After the first week of real use: read the metrics and the call logs; list defects found by users; update
`quality/MISTAKES.md`, the risk register (`12`) and the parameters in `07` section 9; decide the next scope from
`MEETING_USE_CASES.md` "What I took out".

## 14. Rollout and running of end-to-end encryption and the TCP path (ADR 22 and 23)

| Step | What | Stop and roll back if |
|---|---|---|
| R6 | Add the VM firewall rule and **you** add the Oracle console entry (a rule for TCP on `TCP_MEDIA_PORT`, source anywhere, in the security list of the VM's network; copy the entry you made for UDP 50000 to 50100). Set `TCP_MEDIA_PORT=7881`, restart. Test: block UDP for a browser with a Windows Firewall rule and call (`17` section 3.4) | any change for UDP calls, CPU above the R4 numbers, the port answers anything but ICE |
| R7 | `E2EE_CALLS=on` for new calls. Walkthrough: lock states, add a person, remove a person (they must lose the picture), leave, host change, restart the server, security code equal on all devices | a "Can't decrypt" in a normal call, join time above NFR-31, a lock shown without proof, any key or envelope in a log |
| R8 | (optional, after G7a) `TURN_ENABLED=on` | the web page or the call path at 443 breaks |

**Turning it on** (after the new server, web page and APK are all deployed): run the usual deploy command with `-E2EE on`
added, for example `.\deploy\cloud\deploy.ps1 -Server ubuntu@<ip> -Domain dhruva-calls.duckdns.org -Key C:\keys\oracle.key -Arch <amd64|arm64> -GroupCalls on -E2EE on`.

**Rollback.** `E2EE_CALLS=off` stops new calls from being encrypted; running calls keep their mode. `TCP_MEDIA_PORT=0` closes the
TCP path. Migration `0005` is additive, so the previous program runs on it (rehearsed with T-OPS-01).

**Compatibility.** An app without the `e2ee` capability can make and receive 1:1 and group calls that are **not** encrypted
(when `E2EE_CALLS` is off or it started the call) but is refused encrypted calls (`e2ee_required`). Two new apps with the flag on
always get an encrypted call. The old APK and old web page are tested against the new server in G8 (T-COMP-03).

**Privacy wording for the app help (plain English):** "Calls are end-to-end encrypted when everyone in the call has the latest
app. The server passes picture and sound along but cannot open them. It still knows who is in a call, when, for how long and
when people speak. A call with an older app is encrypted only between each phone and the server, and the server can see it.
The lock icon shows which kind your call is."

**Metrics added** (no ids or names in labels): `e2ee_calls_active`, `key_requests_total`, `key_relay_failed_total`,
`rekeys_total`, `media_path_total{path=udp|tcp|relay}`, `tcp_peers_active`. Alert: TCP share of joins above 20%; rekeys per call above
what leaves and removals explain.

**Runbook additions.** A report of "Can't decrypt": (1) are all apps new enough (`e2ee_required` counts), (2) was there a
rekey burst, (3) read the phone's call log (it holds states and counts, never keys), (4) rejoin: the app asks for the key again.
A report of "joined but no picture on a blocked network": check `path` in the stats and `media_path_total`.

**Backup.** `device_keys` is in the database dump: public keys only, but still user data, so it is handled like the rest of the
dump (`13` section 5). Private keys and call keys are never on the server, so there is nothing to restore.
