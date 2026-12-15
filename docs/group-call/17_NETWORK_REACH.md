# 17 Network reach: TCP fallback and TURN

Decision: ADR 23. Question from you: "can we implement TURN, as we now use Oracle?" Short answer: **yes, in two steps**. The
first step is not TURN but a TCP path on the media server itself, and it is the one to build first.

## 1. What is true today (checked in the repo, 2026-12-15)
- The server offers only UDP over IPv4: `SetNetworkTypes(UDP4)` in `internal/rtc/api.go`; media ports are UDP 50000 to 50100.
- Neither app has any ICE server: the phone calls `createPeerConnection({'sdpSemantics': 'unified-plan'})` and the browser
  `new RTCPeerConnection()`.
- The VM firewall rules (`deploy/cloud/setup.sh`) open TCP 80, TCP 443 and UDP 50000 to 50100 only.
- So a network that blocks outgoing UDP (some company, school, hotel and guest Wi-Fi networks, a few mobile carriers) cannot join.
  Home Wi-Fi and normal mobile data work.

## 2. Why "TURN" is not the first thing to build
TURN was made for two phones that cannot reach each other because of NAT. Here every call goes through **our own server, which
already has a public address**, so NAT is not the problem. The problem is only a network that **blocks UDP**. That has two cures:

| Level | What | Works when the network... | Cost | Plan |
|---|---|---|---|---|
| L0 | UDP to the server (today) | allows outgoing UDP | 0 | exists |
| **L1** | **ICE-TCP**: the media server also listens on one TCP port; the app connects to it over TCP | blocks UDP but allows outgoing TCP to a high port | about 3 to 4 days, no new server program | **gate G2a** |
| **L2** | **TURN over TLS on port 443**: looks like HTTPS, passes almost every firewall | allows only HTTPS (443) | about 6 to 8 days, plus the hard part in 4.2 | **gate G7a, optional, decided after real tests** |
| L3 | a separate `coturn` server | same as L2 | a second program to run and secure | not planned (more parts than L2 on the same VM) |

Built in this order because L1 reuses what we have, and the real tests (section 6) tell whether L2 is needed at all.

## 3. L1: a TCP path on the media server (gate G2a)

### 3.1 Server
- `SetNetworkTypes(UDP4, TCP4)`, and `SetICETCPMux(webrtc.NewICETCPMux(nil, "tcp4", listener))` on one port
  (`TCP_MEDIA_PORT`, default 7881; `0` switches it off). One port serves all viewers, so the 100-port limit does not apply.
- The public address already set for UDP (`SetNAT1To1IPs`) must also apply to the TCP candidate: proven in G0-f.
- Firewall: `iptables` rule in `setup.sh`, **and the same port in the Oracle network security list (the cloud-side firewall)**.
  The second one you must add in the Oracle console; my scripts cannot (and must not) reach it.

### 3.2 Clients
No new code is expected for the first connection: libwebrtc on the phone and in Chrome gather TCP candidates and use them when
UDP checks fail. G0-f proves it for both. The apps add a small piece: a **connection path** reading (`udp`, `tcp`) from
the stats, shown in the stats panel and, for TCP, the banner "Limited network: pictures are smaller".

### 3.3 Fairness and protection (TCP is worse than UDP for live video)
- TCP waits for lost packets (head-of-line blocking), so delay grows on a bad line. The allocator treats a TCP viewer's
  estimate with factor 0.6 and prefers `q` for all tiles; voice keeps priority.
- At most `MAX_TCP_PEERS` (default 10) TCP connections at once; more are refused at ICE time (the client shows "Network too
  restricted to join right now").
- A TCP-only join may take longer: ICE tries UDP first. Target: joined within 8 s (NFR-33).
- No change to the call rules or the data model.

### 3.4 Proof (T-NET-01 to T-NET-03)
- A headless Go client with **only** TCP candidates joins and sends and receives media (no UDP at all).
- On this PC: Windows Defender Firewall rule blocking outgoing UDP for the browser, then a call from that browser: the
  stats line must say `path: tcp` and `chrome://webrtc-internals` must show a TCP candidate pair.

## 4. L2: TURN over TLS on 443 (gate G7a, optional)

### 4.1 Why it exists
Some networks allow only web traffic. TURN over TLS on port 443 is indistinguishable from HTTPS to a simple firewall. It also
helps where only an HTTP proxy path is available (not guaranteed).

### 4.2 The hard part: port 443 is already Caddy's
Two programs cannot listen on the same port. Options, to be settled by spike G0-g:
| Option | How | Risk |
|---|---|---|
| a | Caddy with the `layer4` plugin routes by TLS name: the web name goes to Caddy, a second DuckDNS name goes to the TURN listener | needs a custom Caddy build; the TURN listener needs its own certificate |
| b | a second public IP on the VM for TURN | needs a secondary address on the Oracle network card; free-tier limits not verified |
| c | TURN on 5349 or 8443 | many strict networks block it; then L2 gives nothing over L1 |
So the plan does not promise L2; it promises the **spike and a clear yes or no**.

### 4.3 Design if it goes ahead
- The TURN server is **inside `cmd/api`** using the Pion TURN library (`pion/turn/v5`, already a dependency of the Pion ICE
  library in `go.mod`, so no new licence or supplier). One program, as in ADR 9.
- **Not an open relay:** it only allows relaying to the media server's own address and port range (UDP 50000 to 50100 and the
  TCP port). Any other destination is refused. This is the main defence against abuse.
- **Credentials:** short-lived (5 minutes, like the media ticket), made by the call service and sent in the media block:
  `ice_servers: [{urls:[turns:...], username, credential}]`. The username holds the expiry; the password is a keyed hash of it with
  a key **derived from `CALL_JWT_SECRET`** (domain separation, as ADR 18), so there is no new secret.
- Limits: 2 allocations per person, a small bandwidth cap per allocation, rate limit on allocation requests, no credentials in logs.
- **Same-machine path:** the relayed packets go from the TURN listener to the media server on the same VM. Whether sending to
  the VM's own public address works on Oracle ("hairpin") is not known; G0-g tests it. If it does not, the relay is handed to the media
  server inside the process instead of through the network card (more code, so a decision for you).

### 4.4 Clients
`iceServers` from the `ice_servers` field are given to `createPeerConnection` (phone) and `RTCPeerConnection` (browser).
`iceTransportPolicy` stays `all`: the app tries UDP, then TCP, then TURN, in that order.

## 5. What it adds to the plan
| Item | Size | Gate |
|---|---|---|
| Spikes G0-f (ICE-TCP with Pion, Chrome and the phone) and G0-g (443 sharing and hairpin) | about 1 + 1 days | G0 |
| L1 build and tests | 3 to 4 days | G2a |
| L2 build, tests, firewall and Caddy work | 6 to 8 days | G7a (optional) |
| Ops: new ports, flags, metrics (`13`) | included | G2a, G7a |
New flags: `TCP_MEDIA_PORT`, `MAX_TCP_PEERS`, `TURN_ENABLED`. New metric: `media_path_total{udp|tcp|relay}`; an alert when TCP share
passes 20% of joins (it means the networks of your users block UDP, or a mistake).

## 6. How you will know whether L2 is needed (a cheap test before spending 6 to 8 days)
After L1 works:
1. Windows Firewall rule: block outgoing UDP for the browser. Call. Expect `path: tcp`. (If it works, L1 is enough for that kind of network.)
2. Windows Firewall rule: allow outgoing TCP **only to port 443**. Call. If it fails, only L2 can help that network.
3. Ask where you really need it (office? college? a mobile carrier?) and test there with a laptop on that network.
Build L2 only if step 2 or 3 shows a real network you care about.

## 7. Security notes
- A TURN server that anyone can use is a free relay for strangers' traffic; hence the destination restriction, the short
  credentials and the limits above.
- The TCP port is a new open port on the internet: only the media server's own code answers on it (it speaks ICE and DTLS; no other protocol).
- Neither level changes the encryption: DTLS-SRTP hop by hop is the same over TCP, TURN or UDP, and the end-to-end layer
  (`16`) is untouched.
- TURN credentials, like tickets and keys, never appear in logs (T-SEC-06 is extended to cover them).

## 8. Tests
| Id | Test | Gate |
|---|---|---|
| T-NET-01 | a headless client with only TCP candidates joins, sends and receives audio and VP8 | G2a |
| T-NET-02 | the allocator uses factor 0.6 and `q` for a TCP viewer; `MAX_TCP_PEERS` refuses the 11th | G2a |
| T-NET-03 | real browser with UDP blocked by firewall rule reports `path: tcp` and the picture is shown | G2a |
| T-NET-04 | TURN credentials: valid until expiry, wrong secret refused, relay to any address except the media server refused | G7a |
| T-NET-05 | TURN over TLS on 443 beside Caddy: the web page and the relay both work | G7a |
| T-NET-06 | abuse limits: allocations per person, bandwidth cap, rate limit | G7a |
