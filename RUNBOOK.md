# 1:1 call app runbook

How to build, run, test and debug the 1:1 video call: two people, camera and microphone each way, through the Pion SFU in this folder.
Commands are for **PowerShell on Windows**. Every path is relative to the `call-app` folder, so start each session with:

```
cd D:\webrtc-call-app
```

The examples use the secret `pick-your-own-long-secret-123`. Any text of 16 or more characters without `<` or `>` works, but use the **same** secret in every window of one session.
Never paste tokens, the secret or `monitoring\metrics-token.txt` into chats, issues or screenshots.

What was verified for this folder and what was not is listed in section 9. Read it before relying on a step.

---

## 1. What is in this folder

```
webrtc-call-app/
  go.mod, go.sum        module "call-app" (Go 1.25), copy of the sfu-lab dependencies
  cmd/sfu/              the server: pages, signaling endpoints, media (main.go)
  cmd/roomtoken/        makes tokens from the secret (pub, sub, call, metrics)
  internal/
    simulcast/          signaling handlers, rooms, layer selection, stats, metrics, call log upload
    bwe/                per-viewer UDP socket, Google congestion control estimator, sampling
    adapt/              policy that turns the estimate into a layer choice (bwe policy, loss policy)
    roomauth/           HMAC tokens: roles pub, sub, metrics; call token = pub~sub
    rtc/                WebRTC API for publishers (fixed UDP port, public IP)
    rtprewrite/         per-viewer rewrite of sequence number and timestamp when the layer changes
    sdp/                offer cleanup (RTX removal), answer creation
    codec/ vp8/ h264/   keyframe detection per codec
    netem/              loss and rate limit for experiments (/simulcast-impair)
  web/                  simulcast.html (publish), simulcast-view.html (watch one), simulcast-grid.html (watch all)
  tools/gate/           Node scripts: end-to-end checks, call watcher, estimator lab (see section 7)
  deploy/               calls-tailnet.ps1 (server on this PC, phones over Tailscale); cloud/ (server on an Oracle VM, section 5b)
                        tailnet.ps1, Caddyfile, setup.sh, sfu.service, build.ps1 belong to the old lab server
  monitoring/           Prometheus and Grafana containers
  docs/ARCHITECTURE.md  code map, execution flow, diagrams
```

Not copied here (still in `..\sfu-lab`, which is untouched): the older lab endpoints (`echo`, `relay`, `room` WebSocket group call), their pages, `run4k.mjs` (4K research recorder), `DESIGN.md` and the earlier `RUNBOOK.md`.
The phone app is a separate Flutter project: `C:\Users\HP\StudioProjects\webrtc_android` (tab **Call**).

---

## 2. Prerequisites

| Tool | Why | Check |
|---|---|---|
| Go 1.25 or newer | build and test the server | `go version` |
| Node.js 22 | `tools/gate` scripts and `quality/validate.js` | `node --version` |
| Google Chrome | headless browser for the checks | `C:\Program Files\Google\Chrome\Application\chrome.exe` exists |
| Tailscale (PC and phones) | phones reach the PC without port forwarding | tray icon says Connected |
| Docker Desktop | only for the dashboard | `docker --version`, Desktop running |
| Flutter and the phone app | only for the phone side | `flutter --version` |

One-time install of the script dependencies:

```
cd D:\webrtc-call-app\tools\gate
npm ci
cd D:\webrtc-call-app
```

---

## 3. Environment variables and flags

| Name | Used by | Meaning |
|---|---|---|
| `SFU_ROOM_SECRET` | `sfu`, `roomtoken`, `callwatch`, `fakepub` | the HMAC secret, 16+ characters. **Empty = open mode**: no token needed, anyone who reaches the port can publish and watch |
| `SFU` | every `tools/gate` script | server address. `call-check`, `room-check`, `metrics-check`, `load-check`, `estimator-lab` default to `http://127.0.0.1:8091`, `gate` to `http://127.0.0.1:8090`: set it explicitly |
| `GATE_TOKEN_BIN` | `call-check`, `room-check`, `callwatch`, `fakepub` | token tool; default `bin\roomtoken.exe` of this folder (build it first, section 4) |
| `GATE_CHROME` | browser scripts | Chrome path; default `C:/Program Files/Google/Chrome/Application/chrome.exe` |
| `WATCH_CASE`, `OUT` | `callwatch` | case name for the CSV file name; output folder (default `calllogs\`) |
| `RUN_CAP`, `RUN_SECONDS`, `RUN_LABEL`, `OUT` | `estimator-lab` | link cap in kbps (0 = none), seconds to record, file label, output folder (default `tools\gate\out-lab`) |
| `LOAD_PUBLISHERS`, `LOAD_VIEWERS`, `LOAD_SECONDS` | `load-check` | size of the load test (defaults 10, 3, 60) |
| `RUN_ROOM`, `RUN_USER`, `FAKE_SECONDS` | `fakepub` | room, user and duration of a stand-in publisher |

Server flags (`bin\sfu.exe -help` lists them):

| Flag | Default | Meaning |
|---|---|---|
| `-addr` | `127.0.0.1:8090` | HTTP address. Use `0.0.0.0:8090` so a phone can reach it |
| `-web` | `web` | folder with the pages, relative to where you start the server: **start it from `D:\webrtc-call-app`** |
| `-udp-port` | 0 (random) | one fixed UDP port for all publishers' media |
| `-viewer-udp-ports` | empty (random) | range such as `50001-50100`, one port per viewer |
| `-public-ip` | empty | address browsers should send media to when the server is behind NAT |
| `-log-dir` | `calllogs` | where phone log uploads are written |

Token tool: `bin\roomtoken.exe -role pub|sub|call|metrics -room NAME [-user NAME] [-ttl 24h]`. `pub` and `call` need `-user`. `call` prints one token that allows publishing as that user **and** watching that room.
Room and user names must match `[A-Za-z0-9_-]{1,32}`.

---

## 4. Build

```
go build -o bin\sfu.exe ./cmd/sfu
go build -o bin\roomtoken.exe ./cmd/roomtoken
```

`deploy\tailnet.ps1` does both builds itself.

---

## 4b. Database (product work, phase P0 onwards)

The media server does not use the database yet; calls in section 5 work without it.

Needs Docker Desktop running. Start Postgres and apply the migrations (safe to repeat):
```
cd D:\webrtc-call-app
powershell -ExecutionPolicy Bypass -File db\up.ps1
```
First run: creates `db\.env` with a random password (git-ignored, never share it) and prints `applied 0001_init.sql`. Later runs print `schema is up to date: nothing to apply`.

| Task | Command |
|---|---|
| Open a SQL prompt | `docker exec -it calllab-postgres psql -U calllab -d calllab` |
| Run only the database tests | `go test -count=1 -v ./internal/db/ ./internal/calls/` |
| Stop, keeping data | `docker compose -f db\docker-compose.yml stop` |
| Delete the database and its data | `docker compose -f db\docker-compose.yml down -v` |

It listens only on `127.0.0.1:54329`, so it does not clash with other Postgres containers on 5432.

The tests create a temporary database each and drop it. **If `db\.env` does not exist they are skipped**, and `go test` still says `ok`: check with `-v` for `SKIP`. If `db\.env` exists but Docker is not running, they **fail**, and so does `node quality\validate.js`.

Never edit a migration that has been applied; add `0002_...sql`. The runner refuses an edited file.

## 4c. Account and call server (phases P1 and P2)

A separate program from the media server, for now. Start the database first (4b); that also adds the token signing key to `db\.env`.
```
cd D:\webrtc-call-app
go run ./cmd/api
```
It listens on `http://127.0.0.1:8099` (this PC only). Register from a second PowerShell window, with a made-up password:
```
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8099/v1/register -Body '{"username":"ravi","display_name":"Ravi","password":"a long practice passphrase"}'
```
The reply contains tokens: treat them like passwords. Running it again answers `username_taken`.

Invites and connections use the same server. `POST /v1/invite` (with `Authorization: Bearer ACCESS_TOKEN` from a register or login reply) returns a code once; another signed-in person sends it to `POST /v1/invite/redeem` as `{"code":"..."}`; `GET /v1/connections` then lists each other. Calls between people who are not connected are refused (`not_connected`).

**Someone forgot their password** (there is no email). With the database running, in a PowerShell window:
```
cd D:\webrtc-call-app
powershell -ExecutionPolicy Bypass -File deploy\resetpw.ps1 -User ravi
```
It asks twice for the new password without showing it, sets it, clears any lock and ends all of that person's logins. Give them the temporary password through a private channel and ask them to change it with `POST /v1/me/password`. The interactive prompt itself has not been tried by the assistant, only the same script with the password supplied in `CALL_NEW_PASSWORD`.

**Push registration:** `PUT /v1/devices/current` with `{"push_token":"...","app_version":"1.0.0"}` stores the one device the server will wake for calls (phase P5). Signing out removes it.

**Deleting an account:** `DELETE /v1/me` with `{"password":"..."}` removes the user and everything they own for good. It is refused with `in_call` while they are in a call. The `deleted_at` column in `users` is not used: deletion is real removal.

**Calls (phase P2).** The same server now also serves the WebSocket `ws://127.0.0.1:8099/v1/events` and `GET /v1/calls/{id}`, and runs the sweeper that ends overdue calls once a second (and once at start, so a restart settles everything that expired while it was down). Stop it with Ctrl+C. There is no app yet, so the way to try it is a script that plays two phones: the tests in `internal/events/` do exactly that against a real database. Node 22 also has a built-in `WebSocket`, which is enough to write a quick two-phone script of your own against this server.

**Media for calls.** The call server now contains the media server: `go run ./cmd/api` serves both, on one address, when `db\.env` has `SFU_ROOM_SECRET` (run `db\up.ps1` once to create it). Without that key it serves no media, because a media server without a key lets anyone in. Phones get tickets that point to `-sfu-url` (default: the server's own address; for real phones use the tailnet address, for example `-sfu-url http://100.x.y.z:8099` and `-addr 0.0.0.0:8099` or the tailnet address). It also takes `-udp-port`, `-public-ip` and `-viewer-udp-ports` like the lab media server (mind the Windows reserved ports in section 9). Each room holds two publishers; a call's room is closed when the call ends.

The standalone lab server (`go run ./cmd/sfu`, or `deploy\sfu-dev.ps1` for one with the same key and capacity 2) is still there for the lab pages and checks.

Account, invite and call tests: `go test -count=1 -v ./internal/auth/ ./internal/invites/ ./internal/calls/ ./internal/events/`. Guess speed on this PC: `go test -run XXX -bench . -cpu 1 ./internal/auth/`.

## 5. Run a call

### 5.1 Same PC, two browser tabs, no secret (open mode)
Open mode is only for your own PC.
```
go run ./cmd/sfu
```
Open `http://localhost:8090/simulcast.html` and press **Start** (publisher; use `localhost`, a browser refuses the camera on a plain `http://` address that is not localhost).
Open `http://localhost:8090/simulcast-grid.html` in a second tab: one tile per live publisher.
For one publisher with layer buttons and a chart: `http://localhost:8090/simulcast-view.html?room=default&from=main`.

### 5.2 Two phones over Tailscale (the real call)
1. PC and both phones: Tailscale on, same tailnet (the friend's phone through a Tailscale node share).
2. PowerShell **as Administrator** the first time (it adds firewall rules for TCP 8090 and UDP 50000-50100 from Tailscale addresses only):
   ```
   cd D:\webrtc-call-app
   .\deploy\tailnet.ps1 -Secret "pick-your-own-long-secret-123"
   ```
   Add `-Room demo` and `-CallUsers dhruva,friend` to change the room or the two names (defaults are `demo`, `dhruva`, `friend`).
3. The script builds, prints the PC's Tailscale address, a **call token per name**, and a grid link with a viewer token, then runs the server in that window (leave it open: it is the server log). Check: the last lines show `call-app: open http://0.0.0.0:8090/...` and no `bind` error.
4. Each phone: app tab **Call**, then enter
   - server: `http://100.x.y.z:8090` as printed (colon before 8090, no trailing slash needed)
   - room: `demo`
   - name: exactly the printed name (`dhruva` on one phone, `friend` on the other, lowercase)
   - token: the call token printed for **that** name
   - test case: any short label, for example `first` (names the CSV files)
5. Press join on both phones. Each phone publishes camera and microphone, polls the room every 3 s, and when it sees the other name it subscribes to it. Status reads `in a call with <name>`.
6. Do not publish from a browser with the same name at the same time: the second publisher replaces the first one's layers.
7. End: press Leave in the app, then Ctrl+C in the server window.

A token is bound to its room and name. A name that does not match its token gives `401`; the server window prints `auth denied: ...` with the reason (never the token).

### 5.3 Watch from the PC
Open the printed `Watch on the PC` link (grid of everyone live). One publisher with controls:
`http://127.0.0.1:8090/simulcast-view.html?room=demo&from=dhruva&token=VIEWER_TOKEN` where the viewer token is `bin\roomtoken.exe -role sub -room demo -ttl 24h` (with `SFU_ROOM_SECRET` set in that window).

### 5.4 The call app on two phones (phase P4)
The app is in `C:\Users\HP\StudioProjects\android-call-app`.

**Phone on USB, or emulator (for development):** start the database, run `powershell -ExecutionPolicy Bypass -File D:\webrtc-call-app\deploy\calls-usb.ps1`, then press Run in Android Studio with `lib/main_dev.dart`. The sign-in screen shows the server the build uses; here it is `http://127.0.0.1:8099`. Media still travels over Tailscale or Wi-Fi, not the cable.

**Without a cable (the real test):** PC and both phones with Tailscale on, same tailnet. The APK must be built with the PC's address (step 3); the Run button does not do that.

1. Database (4b): `powershell -ExecutionPolicy Bypass -File D:\webrtc-call-app\db\up.ps1`
2. Server, in PowerShell **as Administrator** the first time. Leave the window open: it is the server log.
```
cd D:\webrtc-call-app
powershell -ExecutionPolicy Bypass -File deploy\calls-tailnet.ps1
```
3. APK, in a second window: `powershell -ExecutionPolicy Bypass -File C:\Users\HP\StudioProjects\android-call-app\build-apk.ps1`
4. Put the APK it names (`dist\call-tailnet.apk`, never the one under `build\`) on both phones: copy the file, or add `-Install` to step 3 with the phones plugged in. On each sign-in screen check the line `Server: http://100.x.y.z:8099`.
5. Phone A: **Create account**, then **Create invite**, and send the code to phone B. Phone B: **Create account**, then **Enter code**.
6. Keep the app open on both (nothing wakes a closed app until phase P5). Press the camera button next to a name, accept on the other phone, and allow camera and microphone.

### 5.5 A call that rings a closed or locked phone (phase P5)
1. The server needs `db\firebase-key.json`; at start it logs `push to closed apps through Firebase project ...`. Without the file it logs that it is off.
2. Install the APK on both phones and sign in. Allow notifications when asked. If the contacts screen says calls cannot open full screen, tap **Allow**. On Xiaomi also turn on **Autostart** and, under the app's **Other permissions**, **Show on Lock screen** and **Display pop-up windows while running in the background**.
3. On phone B swipe the app away and lock the phone. Phone A calls B. Expected: B's screen turns on with the call screen over the lock screen and the ringtone repeats. Accept: both see and hear each other.
4. Again, but A cancels after 5 s: B stops ringing and shows "Missed call".
5. With B unlocked and in another app, the call arrives as a banner that rings; tapping it opens the call screen.
6. If nothing arrives: some makers stop an app swiped from recents and block its pushes until it is opened; check the battery setting for the app first.

### 5.6 A call that survives the screen turning off (phase P5)
1. Start a call between two phones. A "Call in progress" notification appears on each.
2. On phone B press the power button, wait a minute and keep talking. Expected: both still hear each other.
3. On phone B press Home and use another app. Expected: the same; tapping the notification returns to the call.
4. Hang up. Expected: the notification and the camera indicator go away on both.
5. During a call swipe the app away on phone B. Expected: B's camera indicator goes off and A's call ends within about 30 s.
6. Last, leave both phones idle overnight with the app closed and call in the morning. Write down whether it rang, and after how long.

### 5.7 Restarting the server during a call (phase P6)
1. Start a call between two phones. In the server window press Ctrl+C, wait 5 seconds, run `deploy\calls-tailnet.ps1` again.
2. Expected: sound and picture stop, then come back on both phones within about 30 s, without tapping anything. The server logs that 1 call was running when it stopped.
3. Start another call, stop the server, swipe the app away on both phones, then start the server. Expected: about 30 s later you can call again; nobody is shown as busy.
4. While a call is still ringing, restart the server. Expected: it can still be accepted, or it ends as missed after its 45 s.

---

## 5b. Server in the cloud (Oracle Always Free)

Aim: the phones reach the server from any network, with the laptop off and without Tailscale.

**1. Create the VM** at https://cloud.oracle.com/ : Compute, Instances, Create instance ([guide](https://docs.oracle.com/en-us/iaas/Content/Compute/Tasks/launchinginstance.htm)).
- Image: Canonical Ubuntu 24.04. Shape: Ampere `VM.Standard.A1.Flex`, 1 OCPU, 6 GB.
- Networking: create a new VCN and a public subnet, assign a public IPv4 address.
- SSH keys: generate a key pair and **download the private key**; save it as `C:\keys\oracle.key`.
- "Out of capacity": try another availability domain or later, or use `VM.Standard.E2.1.Micro` and add `-Arch amd64` in step 5.

**2. Keep the address**: Networking, Reserved public IPs, reserve one, and give it to the instance's VNIC in place of the temporary one ([guide](https://docs.oracle.com/en-us/iaas/Content/Network/Tasks/reserved-public-ip-create.htm), [public IPs](https://docs.oracle.com/en-us/iaas/Content/Network/Tasks/managingpublicIPs.htm)).

**3. Open the cloud firewall**: instance, its subnet, Default Security List, Add Ingress Rules ([guide](https://docs.oracle.com/en-us/iaas/Content/Network/Concepts/update-securitylist.htm)). Source `0.0.0.0/0`, stateless off:

| Protocol | Destination port | For |
| --- | --- | --- |
| TCP | 80 | certificate check |
| TCP | 443 | accounts, calls, signalling |
| UDP | 50000-50100 | sound and video |

**4. Get a name** at https://www.duckdns.org/ : sign in, add a subdomain, put the reserved IP in "current ip", press update ip.

**5. Install** (PowerShell, in `D:\webrtc-call-app`; replace the capitals):

```powershell
icacls C:\keys\oracle.key /inheritance:r /grant:r "$($env:USERNAME):(R)"
ssh -i C:\keys\oracle.key ubuntu@YOUR_IP "uname -m"
.\deploy\cloud\deploy.ps1 -Server ubuntu@YOUR_IP -Domain YOURNAME.duckdns.org -Key C:\keys\oracle.key
```

Answer `yes` to the first SSH question. `uname -m` prints `aarch64` for Ampere. Expected last line: `Server: https://YOURNAME.duckdns.org`.

**6. Check**: open `https://YOURNAME.duckdns.org/v1/connections` on a phone with mobile data. Expected: a "not signed in" error with a valid padlock.

**7. Build the app** (in the app folder) and install `dist\call-cloud.apk` on both phones:

```powershell
.\build-apk.ps1 -Server https://YOURNAME.duckdns.org
```

**8. Test** with Tailscale **off**, one phone on mobile data and one on Wi-Fi. The cloud database is new: register both people again and share a new invite code.

Later: run step 5 again to ship a new version (secrets and data are kept). Logs: `ssh -i C:\keys\oracle.key ubuntu@YOUR_IP "sudo journalctl -u call-app -n 50 --no-pager"`.

| Problem | Look at |
| --- | --- |
| SSH times out | wrong IP, or the instance has no public address (step 2) |
| Step 6 does not load | ingress rules 80 and 443 (step 3); DuckDNS shows the right IP |
| Certificate error | `sudo journalctl -u caddy -n 50 --no-pager` on the VM |
| Call connects, no picture or sound | the UDP rule (step 3) |

Oracle may reclaim an Always Free VM that stays idle for 7 days ([rule](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm)): a small call server will count as idle. The free Ampere allowance also changed in 2026, so check that page before choosing a bigger shape.

## 6. Logs and metrics

| What | Where |
|---|---|
| Server log | the window running `sfu.exe`. Per publisher layer: packets/s, kbps, keyframes, `lost=`. Per viewer once a second: `bwe: estimate ... sending ... on "h"`, layer switches, `auth denied: ...` |
| Phone log, per call | `calllogs\<time>-<case>-<room>-<user>.csv`, uploaded every 5 s and on Leave (the phone keeps up to 400 rows while offline) |
| Server-side CSV | `calllogs\<time>-<case>-sfu.csv`. Start it in a second window: `$env:SFU_ROOM_SECRET="pick-your-own-long-secret-123"; $env:SFU="http://127.0.0.1:8090"; $env:WATCH_CASE="first"; node tools\gate\callwatch.mjs`, stop with Ctrl+C. Use the same case name as in the app |
| Metrics | `http://127.0.0.1:8090/metrics` (Prometheus text). With a secret it needs a metrics token (`-role metrics`) as `Authorization: Bearer ...` or `?token=` |
| Dashboard | `cd monitoring; .\up.ps1 -Secret "pick-your-own-long-secret-123"` then http://localhost:9090/targets (job `sfu` must be UP) and http://localhost:3000 |
| Is the path direct? | `& "C:\Program Files\Tailscale\tailscale.exe" ping --until-direct=false -c 10 PHONE-NAME`: `via` plus an address is direct, `via DERP(...)` is relayed |

`calllogs\` and `bin\` are git-ignored.

---

## 7. Tests and checks

From `D:\webrtc-call-app` (the repo root). `quality\` is local tooling, copied here from the old `webrtc-lab` repo and ignored by git:

| Command | What it proves |
|---|---|
| `node quality\validate.js --fast` | formatting, detectors; run after every change |
| `node quality\validate.js` | adds `go vet`, all Go tests and `go mod tidy -diff` for every Go module; finish with 0 errors |
| `node quality\validate.js --self-test` | every detector still fires on its bad fixture |

Go only, from the repo root: `go vet ./...` and `go test -count=1 ./...`.

Browser checks (`tools\gate`). **Start a fresh server for each script**: leftovers from the previous run (a publisher that closed less than about 30 s ago, goroutine counts) make the next run fail for reasons that are not bugs.

| Script | Server mode | What it proves |
|---|---|---|
| `call-check.mjs` | with secret | two call tokens: tokens are scoped, audio and video flow, audio is not silence (9 checks) |
| `room-check.mjs` | with secret | 401 without token, role and room binding, room listing, control endpoints, grid tiles, lab endpoints absent (16 checks, about 100 s) |
| `metrics-check.mjs` | open | `/metrics` values are real and move |
| `load-check.mjs` | open | publishers x viewers: tiles play, no goroutine growth, clean teardown |
| `estimator-lab.mjs` | open | one viewer on a capped link: how often the layer changes (CSV in `tools\gate\out-lab`) |
| `gate.mjs` | open | the bwe-versus-loss graph run (`node gate.mjs loss` for the loss policy) |

Example, a secret-mode check on a test port (start the server from `D:\webrtc-call-app` in one window, run the check in another):
```
$env:SFU_ROOM_SECRET="pick-your-own-long-secret-123"
.\bin\sfu.exe -addr 127.0.0.1:8091 -udp-port 50123 -viewer-udp-ports 50201-50230
```
```
cd tools\gate
$env:SFU_ROOM_SECRET="pick-your-own-long-secret-123"
$env:SFU="http://127.0.0.1:8091"
node call-check.mjs
```
Open-mode checks: start the server the same way but in a window where `$env:SFU_ROOM_SECRET` is **empty** (`Remove-Item Env:SFU_ROOM_SECRET`).
Stop a test server: Ctrl+C in its window, or `Get-NetTCPConnection -LocalPort 8091 -State Listen | ForEach-Object { Stop-Process -Id $_.OwningProcess }`.

---

## 8. Ports

| Port | Protocol | Used for |
|---|---|---|
| 8090 | TCP | pages, signaling, `/metrics` |
| 50000 | UDP | every publisher's media (with `-udp-port 50000`) |
| 50001-50100 | UDP | one port per viewer (with `-viewer-udp-ports 50001-50100`) |
| 9090 / 3000 | TCP | Prometheus / Grafana |

Only UDP over IPv4 is offered (`SetNetworkTypes(UDP4)`), and no STUN or TURN server is configured anywhere: a path that needs TCP or a relay will not connect.

---

## 9. Troubleshooting

| Symptom | Likely cause and fix |
|---|---|
| App: `401 ... invalid or expired token` | token made with another secret, older than its ttl, or the name typed differs from the name the token was made for. The server window says why (`auth denied: ...`). Restart `tailnet.ps1` and recopy name and token together |
| App: `301` on join | a trailing `/` in the server field. The app now strips it; older builds do not |
| Browser: camera error, `navigator.mediaDevices` undefined | page opened on an `http://` address that is not `localhost`. Use `http://localhost:8090` |
| `bind: Only one usage of each socket address` | an SFU is already running on that port: use it or stop it (`Get-NetTCPConnection -LocalPort 8090 -State Listen`) |
| `cannot listen on udp port ...: ... forbidden by its access permissions` | Windows has **reserved** that port range, often after a restart (Hyper-V and Docker do this), and nothing is "using" it. List the reserved ranges with `netsh int ipv4 show excludedportrange protocol=udp` and pass `-udp-port` and `-viewer-udp-ports` from outside them, for example `-udp-port 50301 -viewer-udp-ports 50310-50339`. The phone path (`tailnet.ps1`) uses the default 50000-50100, which can also be reserved |
| `Cannot add the firewall rule` | `tailnet.ps1` was not started in an Administrator window (first run only) |
| Phone cannot connect at all | `.` typed instead of `:` before 8090; Tailscale off on the phone or PC |
| Tile appears but stays black, no media | UDP 50000-50100 blocked, or the path needs TCP/relay (not supported). Check the server log for `connection: failed` and rerun `tailnet.ps1` as Administrator |
| Viewer stays on the lowest picture | see the `bwe:` lines in the server log: `estimate` far above `sending` with `usage=normal` is normal; look at `calllogs\*-sfu.csv` columns for layer and loss. The estimator is a signal, not a capacity measurement |
| A publisher or viewer lingers about 30 s after closing | the server only notices when ICE fails; known, not changed |
| `/ws`, `/offer`, `/publish`, `/subscribe` give 404 | the older lab endpoints are not part of `call-app` on purpose; use `..\sfu-lab` for them |
| A check fails once and passes on a fresh server | leftover state from the previous run: start a new server per script |
| Grafana empty | server not running, `up.ps1` not rerun with the server's secret, or the time range is too old |
| `validate.js` warns M18 for `sfu-lab\tools\gate\*.mjs` | the original scripts keep their absolute paths on purpose; `call-app` derives paths from the script location (`tools\gate\paths.mjs`) |

---

## 10. Verified, and not verified

Verified for `call-app` on 2026-12-02 (Windows, headless Chrome with fake camera and microphone, no phone):
- `go build`, `go vet`, gofmt, `go test -count=1 ./...` (all packages; same test counts as `sfu-lab` for every copied package), `go mod tidy -diff`, and `node quality\validate.js` with 0 errors.
- Server started from the repo root serves the three pages, returns 401 for every call endpoint without a token and 404 for the lab endpoints.
- `call-check.mjs` 9/9, `room-check.mjs` 16/16 (3 of 3 fresh-server runs), `metrics-check.mjs` all, `estimator-lab.mjs` ran, `load-check.mjs` (3 publishers, 2 viewers, 20 s) all pass; the same `room-check` and `load-check` runs against the original `sfu-lab` server gave the same results apart from 403 versus 404 for the lab endpoints.
- `deploy\tailnet.ps1 -DryRun` builds both binaries and prints the names, tokens and grid link.

Not verified in `call-app`: the phone app against this server (the earlier phone tests ran against `sfu-lab`, whose code these packages are copies of), a call between **two phones**, mobile data, the Docker dashboard, `deploy\build.ps1`, `Caddyfile`, `setup.sh` and `sfu.service` (never run on a VM).
Not implemented: ICE restart (recovery builds a new connection), TURN or STUN, TCP or IPv6 media, token revocation, audio adaptation, server push of room changes (clients poll). Tokens sit in page URLs and traffic is plain HTTP (inside Tailscale's encrypted tunnel).
