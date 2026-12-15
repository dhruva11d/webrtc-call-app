# 08 Client design: Android app and web app

Both apps keep their present structure and style (Android: Cubits and a service locator, following `evie`
conventions; web: Zustand stores and TanStack Query). The group work **adds** modules and keeps the 1:1 screen
working until the group screen passes its gate (strangler approach, `12`).

## 1. Where things are today
| | Android (`android-call-app/lib`) | Web (`web-application/src`) |
|---|---|---|
| Socket and messages | `core/events/events_client.dart` | `lib/events-client.ts`, `lib/messages.ts` |
| Call data | `core/data_models/call/call_data.dart`, `media_ticket.dart` | `lib/types.ts` |
| Call logic | `ui/call/cubit/call_cubit.dart` | `stores/call-controller.ts` |
| Media | `core/managers/media/` (`webrtc_media_engine.dart`, `media_session.dart`, `sfu_client.dart`, `call_stats.dart`) | `lib/media-engine.ts`, `lib/sfu-client.ts`, `stores/media-controller.ts`, `lib/stats.ts` |
| Screen | `ui/call/ui/pages/call_screen.dart`, `widgets/stats_panel.dart` | `components/call-screen.tsx` |
| Tests | `test/core`, `test/ui`, `test/support/fake_server.dart` | `tests/*.test.ts`, `e2e/call.mjs` |

## 2. New modules

### 2.1 Pure logic (no UI, no network; heavily tested)
| Module | Android file | Web file | What |
|---|---|---|---|
| Layout engine | `core/layout/layout_engine.dart` | `lib/layout-engine.ts` | the function in `07` section 4; state in, state out |
| Layout vectors test | `test/core/layout/layout_vectors_test.dart` | `tests/layout-vectors.test.ts` | both read `testdata/layout_vectors.json` (copied from one source file by a script, and a `validate`-style check compares the copies) |
| Want builder | `core/managers/media/want_builder.dart` | `lib/want-builder.ts` | turns the layout and tile sizes into the `want` list (`full`, `main`, `grid`, `hidden`) |
| Participants model | `core/data_models/call/participants.dart` | `lib/participants.ts` | snapshot with version, "apply only if newer", differences for the "Sam joined" line |
| Speaker tracker | `core/layout/speaker_tracker.dart` | `lib/speaker-tracker.ts` | keeps `lastSpokeAt` per person from `call.speaking` |

### 2.2 State holders
| Android | Web | Holds |
|---|---|---|
| `GroupCallCubit` (new, next to `CallCubit`) | `stores/group-controller.ts` | participants, host, my pin, layout state, "All people" open or closed, lines such as "Sam joined", errors |
| `CallCubit` (extended) | `stores/call-controller.ts` | start, accept, invite, join by link, leave, end for all, remove, link actions; owns the socket requests with `id`s |
| `MediaCubit` (extended) | `stores/media-controller.ts` | uplink and downlink state, my mute and camera, layer gating, connection quality |

Rule: **a widget never computes who is on screen.** It reads `GroupCallState.layout` (visible, overflow, speaker
hidden) and draws it.

### 2.3 Screens and widgets
| Screen or widget | Used for |
|---|---|
| `PreCallScreen` | camera and microphone check, name, join (UC-17, UC-21) |
| `GroupCallScreen` | the main screen: tiles, "+N" tile, own picture, buttons |
| `PersonTile` | video or initials, name, muted icon, speaking border, "Host" label, "Reconnecting..." |
| `OverflowTile` | "+N others", small initials, speaking mark |
| `AllPeopleScreen` | every person in aligned tiles, back button |
| `SelfView` | own picture, draggable, mirrored, hideable |
| `AddPersonSheet` | pick connections to ring |
| `HostMenu` | press and hold on a tile: Pin, and for the host Remove; Share link, End for everyone |
| `JoinLinkScreen` | open a link, show "Sam's call, 4 of 10", Join |
| `NoticeLine` | "Sam joined", "Sam is now the host", "The call is full" |

The existing `StatsPanel` stays and gains a line per slot (see 5).

## 3. Data flow (one direction, no loops)

```
 socket  ->  CallCubit  ->  Participants model --+
 call.speaking  ->  SpeakerTracker --------------+--> LayoutEngine --> GroupCallState.layout --> widgets
 my pin, "All people" open, tile sizes -----------+                              |
                                                                                 v
                                            WantBuilder --(debounce 200 ms)--> POST simulcast-want
 server media.layers --> MediaCubit --> RTCRtpSender.setParameters (layers on/off)
 downlink tracks (slot k) --> SlotRenderers --> the tile of the person in seat k
```

## 4. Media session (replaces "one subscriber per person")

**Uplink** (as today): audio + three video layers `q`, `h`, `f`; plus two changes: silence suppression (`usedtx=1`
in the Opus line, by the same SDP step that asks for audio NACK) and layer gating (turn encodings on and off on
`media.layers`).

**Downlink** (new): created once after `call.accepted`, with 10 audio and 10 video receive-only transceivers, created audio first and then video
(so slot k is audio `mid` k and video `mid` 10+k); the answer comes from `POST /simulcast-down`. When a track arrives its `mid`, and its
stream id `seatK`, give the seat. (Proven on the server (G0-a), in Chrome 158 (G0-b web) and on a phone (G0-b phone, `flutter_webrtc` 1.7.0): the offerer gives the lines `mid` 0 to 19 in creation order before any answer, and the track of audio `mid` k and of video `mid` 10+k carry the stream id `seatK`. Limit each line to the codecs in use: offer 74 KB to 24 KB in Chrome, 39 KB to 21 KB on the phone; answer 46 KB to 14 KB in Chrome, 27 KB to 15 KB on the phone.)
`SlotRenderers` keeps **video renderers only for tiles on the screen** (at most 3 + 6, usually 3 to 4) and attaches
or detaches them as the layout changes; audio tracks of all seats play through the device's audio output.
**Every tile wraps its `RTCVideoView` in a `ValueListenableBuilder<RTCVideoValue>` on the renderer** (or is rebuilt after `srcObject` is set): the plugin's view reads `renderVideo` only when it is built, so a tile
built before its stream was attached draws nothing, and all statistics look fine (found in G0-b phone, P69; test T-LAY-04). On the phone (release build, software decoder) 9 tiles at 15 pictures/s each cost 192% of one core and 3 tiles 108%: **about 15% of a core per tile with a live renderer, mostly drawing
(the 9 renderer threads 50%, Flutter's raster thread 25%) and little decoding (19%), and a smaller layer does not reduce it** (`reports/G0.md` findings 23 and 26). So only visible tiles get a renderer,
the "+N" tile never holds video, and the 9-tile overflow grid exists only while it is open. A second phone (Redmi Note 8, hardware decoder) cost 65, 105 and 132 to 144% at 3, 6 and 9 tiles but dropped pictures in one of three
9-tile runs, so the client must be able to show fewer tiles or a lower rate when `framesDropped` grows (to be designed; `reports/G0.md` finding 28).

**Reconnection.** If either connection fails: ask `call.media` for a new ticket, rebuild that connection only,
rebuild the slot mapping from the latest snapshot. Tickets are renewed at 70% of their life (3.5 minutes) in the
background (AC-24-4).

**Speaker output:** step 4 of the audio plan (`AUDIO_PLAN.md`): earpiece, speaker, headset.

**What must be proven before this design is trusted (gate G0, see `12`):**
1. The Pion server can answer an offer with 20 receive-only m-lines and send a different source to each.
2. `flutter_webrtc` 1.7.0 can create that offer, map tracks by `mid`, and play 3 to 9 videos on a test phone.
3. `RTCRtpSender.setParameters` can switch simulcast encodings on and off on the phone and in Chrome. **Proven (G0-b phone):** off in 4 to 23 ms and on in 51 to 122 ms; an off layer sends **nothing** on the phone (Chrome sends padding); a layer coming on starts with a key frame, 109 to 239 ms later. **Each call must carry the layer's own `scaleResolutionDownBy` and `maxBitrate`** (`q` 4 and 150 kbit/s, `h` 2 and 500, `f` 1 and 1,500): with only `rid` and `active` the plugin sent its default scale 1.0 and `h` came back at full size.
4. Opus silence suppression works with redundant audio (the receiver still reports sensible voice statistics).

If any of these fails, the fallback is `04` section 4 option A with a limit of 6 people.

## 5. Statistics (kept, extended)
- Per slot: frame size, frames per second, kbps, freezes, and the layer the server chose (from `want` replies in logs).
- `voice ... guessed X%`: with silence suppression the receiver also "conceals" quiet gaps. The line must subtract
  silent concealed samples (`silentConcealedSamples`) so a quiet person is not shown as a bad line.
- `upload estimate N kbps` (added on the web; add on the phone) stays.
- The call log upload (exists) includes the layout state and the want list, so a report can be replayed.

## 6. Lifecycle and the phone
- Foreground service "In a call" while in any call (exists; ADR 12) keeps camera and microphone alive; a Mute and
  Leave action are added to the notification (UC-25).
- Interruptions (a normal phone call, another app taking the microphone): pause send, show the state, restore the
  camera and microphone to how they were (AC-25-1).
- The screen stays awake during a call.
- Push `incoming_call` with `kind: group` shows "Call with Sam and 3 others".
- App Link `https://DOMAIN/join#...` opens `JoinLinkScreen`; the same box accepts a pasted link.

## 7. Web specifics
- A `/join` page (static) reads the fragment `#CALLID.TOKEN`, signs in if needed, then runs the same join flow.
- Background tab: the existing tick worker keeps timers alive; the speaker line still updates.
- Permissions follow the browser's rules; a refusal joins with initials.
- Vercel and Caddy need no change: the page uses the same relative paths. The new media endpoints are under
  `/simulcast-*` (already forwarded; the two new paths are added to `vercel.json` and the Caddyfile).

## 8. Mapping errors to words (one table, both apps)
| Code | Words |
|---|---|
| `call_full` | The call is full |
| `server_busy` | The server is busy, try again soon |
| `link_invalid` | This link no longer works |
| `removed` | The host removed you from this call |
| `update_required` | Sam needs to update the app |
| `not_connected` | You are not connected to this person |
| `already_in_call` | You are already in a call |
| `not_host` | Only the host can do that |
| (network) | Reconnecting... |

## 9. Accessibility
Every button has a spoken label; tiles read as "Sam, speaking, muted, camera off"; the speaker is shown by a border
**and** by text for screen readers; touch targets 48 dp; contrast follows the existing theme; the web app works from
the keyboard (tile focus, Enter to pin, Escape to close All people).

## 10. Order of building inside the clients (strangler)
1. Pure modules with tests (layout, participants, speaker tracker, want builder). No UI.
2. Media session with the new downlink, behind a flag, tested on the lab page and the web first.
3. `GroupCallScreen` and friends, behind the `group` capability.
4. 1:1 calls switch to the new media session when the flag is on; the old session stays for a release.
5. Remove the old path only after a full release cycle of use.

## 11. Hooks for end-to-end encryption and network reach (ADR 22 and 23)

**Android** (`lib/core/...`)
| New or changed | What |
|---|---|
| `crypto/identity_keys.dart` | makes and stores the two device key pairs (secure storage, excluded from backup); registers the public halves |
| `crypto/key_envelope.dart` | seal and open a call-key envelope (ECDH, HKDF, AES-GCM, signature) with a vetted package; tested with `testdata/e2ee_vectors.json` |
| `crypto/security_code.dart` | fingerprints and the call's security code |
| `managers/media/e2ee_session.dart` | one `KeyProvider`; one `FrameCryptor` for each sender and receiver; epochs and the 10 s overlap; reports "decrypted from X" for the lock |
| `webrtc_media_engine.dart` | creates a cryptor when a sender or receiver is created, **before** media flows; passes `ice_servers` to `createPeerConnection` |
| `call_stats.dart` | adds `path: udp|tcp|relay` and decrypt-failure counts |
The plugin calls used (present in `flutter_webrtc` 1.7.0): `FrameCryptorFactory.createFrameCryptorForRtpSender/Receiver`,
`createDefaultKeyProvider`, `KeyProvider.setSharedKey / setKey / ratchetKey / exportKey`, `FrameCryptor.setKeyIndex / setEnabled`.
Shared-key mode with a rising key index is the plan. G0-e (web) confirmed the format: one key per index in a ring of 16, 30 bytes per frame; both apps must pass the same
salt and PBKDF2 (`16` section 4.7). The phone's `KeyProvider` options were checked in the G0-e phone half and work: `sharedKey: true`, `ratchetSalt` (no default; the same constant as the web app), `ratchetWindowSize: 0`, `keyRingSize` 16, `discardFrameWhenCryptorNotReady` false, PBKDF2, and **`failureTolerance` 0 or more** (the default -1 never reports `DecryptionFailed`; `16` section 4.7).

**Web** (`src/lib/e2ee/`)
| New or changed | What |
|---|---|
| `identity-keys.ts` | WebCrypto key pairs, non-extractable, in IndexedDB |
| `key-envelope.ts`, `security-code.ts` | the same functions and vectors as the phone |
| `e2ee-worker.ts` | the encoded-frame transform in a Web Worker (AES-GCM; leaves the first bytes of each frame clear; same frame format as the phone) |
| `key-manager.ts` | epochs, requests, rekey, the lock state |
| `vercel.json` | `worker-src 'self' blob:` added to the Content-Security-Policy |
| `media-engine.ts` | attaches the transform to every sender and receiver before media flows; passes `ice_servers` to `RTCPeerConnection` |

**Both:** the lock icon reads only `lock` state from the key manager (`securing`, `encrypted`, `unverified`, `cannot_decrypt`,
`none`); no widget reads the server's `e2ee` flag to draw a lock. Build order: the pure crypto modules and vectors first (no
UI), then the worker and plugin wiring (after G0-e), then the screens (`09` section 14).
