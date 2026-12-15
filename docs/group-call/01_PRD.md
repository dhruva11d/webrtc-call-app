# 01 Product requirements: group video call

Status: for your review. Source of use cases: `../MEETING_USE_CASES.md`.

## 1. Why this exists
Today the app makes 1:1 video calls that are clear and smooth after the work on audio and layer choice. You want the
same app to hold a call of up to **10 people**, with the screen logic of a video call: who is speaking, pin, three
tiles and "+N others", and a host who can remove people and end the call. It is **not** a Teams clone: no chat, no
reactions, no recording, no scheduling.

## 2. Goals
| # | Goal | How we know (measure) |
|---|---|---|
| G1 | A call of up to 10 people works on the phone app and the web app | The acceptance tests of every use case pass (`02`, `11`) |
| G2 | The voice stays clear and the picture smooth for everyone while 10 people are in | Gates in `03` (voice guessed under 1% at 5% loss; no frozen tile over 3 s on a normal line) |
| G3 | The screen always shows the right people: the speaker, my pin, then the people who joined first | The layout test vectors pass in both apps (`07`) |
| G4 | The host can remove a person and end the call, and nobody else can | Security tests (`10`) |
| G5 | The free server survives a full call | Load test result in `03`/`11`: CPU and traffic under the limits |
| G6 | The 1:1 call does not get worse | The existing 1:1 tests still pass; the 1:1 stats do not change (`13`) |

## 3. Non-goals (decided)
Chat, reactions, raise hand, scheduling, recurring meetings, meeting ID and passcode, waiting room, roles other than
host, muting others, locking, recording, captions, AI, breakout rooms, whiteboard, polls, background blur,
**screen sharing**, phone dial-in, more than 10 people, more than one device per person.
Each can be asked for later; none is hidden in this design except that screen sharing would need a second uplink
(noted in `04` section 9 so the design does not block it).

## 4. People who use it
| Who | What they want | Notes |
|---|---|---|
| Host (you, or any user who starts a call) | Call several people, see who talks, remove a person, end it | Always signed in |
| Member | Join by ring or link, see the speaker, pin someone, add a person | Phone or computer browser |
| Operator (you) | See load, find why a call was bad, set limits, stop abuse | Reads logs and metrics; edits flags |

Devices: Android phone (the app), and Chrome or Edge on a computer or Android (the web app). iPhone and Safari are
not tested in this version.

## 5. Scope in one table
| Area | In this version |
|---|---|
| People per call | 2 to 10 (the 1:1 call is the same thing with 2) |
| Start | Ring up to 9 connections; add a person later; join by link |
| Screen | 3 tiles and "+N", All people grid, pin, speaker highlight, own picture |
| Controls | Mute, camera, flip, audio route, leave |
| Host | Remove, end for everyone, share and reset the link, hand over when leaving |
| Quality | Picture size by tile, weak-connection handling, reconnect, server-restart recovery |
| Phone | Background sound with a notification, interruptions |
| Server | Limits, one-place-per-person, who is allowed in, operator metrics |
| Privacy | End-to-end encryption of picture and sound, lock states, security code (`16`) |
| Reach | A TCP path for networks that block UDP; TURN over TLS on port 443 as an optional later step (`17`) |

## 6. Functional requirements
Each `FR` is one thing a test can check. The use case holds the detail.

| FR | Requirement | Use case |
|---|---|---|
| FR-01 | The main screen shows at most 3 other people and, when there are more, a "+N others" tile; fewer tiles when fewer people | UC-01, 02, 07 |
| FR-02 | A tile shows video or initials, the name, a muted icon and a speaking border | UC-03 |
| FR-03 | The three tiles are chosen as: my pin, the speaker, then in order of joining; the camera state never changes the order | UC-04 |
| FR-04 | The server names the speaker and the people speaking; a hidden speaker is brought into the three tiles | UC-05 |
| FR-05 | I can pin one person for myself and unpin | UC-06 |
| FR-06 | The "+N" tile opens an All people screen with everyone in equal aligned tiles | UC-07, 08 |
| FR-07 | I see my own picture in a corner, mirrored for me only | UC-09 |
| FR-08 | A line shows when someone joins or leaves | UC-10 |
| FR-09 | I can ring up to 9 connections at once | UC-11 |
| FR-10 | Anyone in a call can add a person; a 1:1 call becomes a group call without a break | UC-12 |
| FR-11 | A ring shows who is calling and how many are in; a full call refuses the accept | UC-13 |
| FR-12 | An invited person can join a running call that they missed | UC-14 |
| FR-13 | I can leave; the call goes on for the others | UC-15 |
| FR-14 | The call ends when the last person leaves, after 60 s alone, after 30 s with nobody joined, or at 8 hours | UC-16 |
| FR-15 | The host can share a join link, switch it off and replace it; a signed-in person with a working link can join | UC-17 |
| FR-16 | Mute stops all sound from being sent | UC-18 |
| FR-17 | Camera on, off and flip; the tile changes between video and initials | UC-19 |
| FR-18 | Speaker, earpiece and headset routing | UC-20 |
| FR-19 | Permissions are asked and a refusal does not block the call | UC-21 |
| FR-20 | Main tiles get a medium or large picture, grid tiles a small one, other people voice only | UC-22 |
| FR-21 | A weak connection lowers pictures first and shows a banner; voice is protected | UC-23 |
| FR-22 | Short breaks are invisible; a server restart puts everyone back | UC-24 |
| FR-23 | A phone call or the app in the background does not drop the call | UC-25 |
| FR-24 | No more than 10 people in a call; the server refuses a call it cannot carry before ringing | UC-26 |
| FR-25 | A person is in one call at a time | UC-27 |
| FR-26 | Only invited or linked, signed-in people are admitted; the server checks every action | UC-28 |
| FR-27 | An account in a call cannot be deleted | UC-29 |
| FR-28 | The operator can see calls, people, load and quality, never the media | UC-30 |
| FR-29 | One host per running call, shown on the tile | UC-31 |
| FR-30 | The host can remove a person, who then cannot come back by link or ring | UC-32 |
| FR-31 | The host can end the call for everyone | UC-33 |
| FR-32 | When the host leaves, the person present longest becomes host | UC-34 |
| FR-33 | 1:1 calls, old apps and old messages keep working unchanged | (new) |
| FR-34 | A person on an app too old for group calls is not rung into one, and the caller is told why | (new) |
| FR-35 | Calls are end-to-end encrypted: the server relays picture and sound it cannot read; keys are made on the devices and handed over device by device; a new key is made when anyone leaves, is removed or is dropped; the lock is shown only when this app has proved it | UC-35 |
| FR-36 | A person whose network blocks UDP can still join over a TCP path on the media server, with smaller pictures and a notice | UC-36 |
| FR-37 | (optional, G7a) A person whose network allows only HTTPS can join through TURN over TLS on port 443 | UC-36 |

## 7. Assumptions
1. One Oracle E2.1.Micro server (1/8 CPU, 1 GB) stays the host for this version. If the load test fails, the
   fallback is a bigger machine (`12`, risk R-01).
2. Everyone has an account; connections are made with invite codes as today.
3. People in the same call are on different networks and in different rooms (two phones in one room always echo).
4. Phones are Android 10 or newer with the app already installed; browsers are current Chrome or Edge.
5. A call lasts minutes to a few hours, not days.
6. Zero budget: no paid service is added.

## 8. Constraints
- Free server, free domain, Firebase free tier.
- WebRTC through our own Pion SFU. Today only UDP works; the TCP path (FR-36) and optional TURN (FR-37) are added by ADR 23.
- Hop-by-hop encryption (DTLS-SRTP) stays; end-to-end encryption is added on top of it (ADR 22), using only platform crypto.
- `flutter_webrtc` 1.7.0 and Pion v4 are the versions in use; their limits are design inputs (R-03, R-04).
- Rules in `CLAUDE.md` apply to every change (validate, mistakes log, evidence).

## 9. Dependencies
Firebase push (exists), Caddy and the domain (exist), the Vercel web page (exists; needs the new server for sockets),
the load-test tool (to be built, `11`), a second test phone and a second browser profile (you have them).

## 10. Success measures after release
| Measure | Target | Where measured |
|---|---|---|
| Calls started that reach 3 or more people | tracked, no target | server metrics |
| Joins refused for a wrong reason (not full, not removed) | 0 in the test period | logs |
| Calls with a tile frozen over 5 s | under 10% in the test period | client stats lines, call log upload |
| Voice guessed over 5% for over 30 s | under 5% of person-minutes | stats lines |
| Server CPU during a 10-person call | under 70% | metrics and `top` |

## 11. Release criteria (all must hold)
1. Every `FR` has passed its tests (`15_TRACEABILITY.md` has no empty cell).
2. Gates G0 to G7 are passed with their reports, including G2a (TCP path) and G6a (end-to-end encryption); G7a only if you choose to build it.
3. A real 10-person test: 2 phones and 8 simulated or browser people for 30 minutes (`11`).
4. 1:1 regression passes; an old APK can still make and receive a 1:1 call on the new server.
5. Rollback is rehearsed once (`13`).

## 12. Open items (small; defaults chosen so work can start)
| # | Item | Default |
|---|---|---|
| O-1 | Server-wide cap on people at once | 30 until the load test sets it |
| O-2 | How long a link stays valid when nobody is in the call | Until the call ends |
| O-3 | Name shown for a person with no display name | The username |
| O-4 | Whether All people can show 9 videos on a phone | Show up to 6 videos at the small size, others as initials, until measured |
| O-5 | Are 1:1 calls end-to-end encrypted too, and is the security code screen in the first release | yes and yes (`16` section 9) |
| O-6 | Build TURN over TLS on port 443 (G7a)? | decided after the real network tests in `17` section 6 |
| O-7 | Which port for the TCP media path | 7881, changeable (`TCP_MEDIA_PORT`) |
