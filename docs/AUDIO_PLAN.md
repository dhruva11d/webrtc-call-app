# Audio quality plan (2026-12-11)

Reported: on a phone call the picture was very clear, but the sound was very poor and background noise
was not removed. Heard as robotic, echoing and noisy. Steps 1 and 2 are built; 3 and 4 are not.

## Aim

A voice that stays clear when the network loses packets, with background noise removed. No network call is
perfect; the targets below are what we measure.

| Target | Value |
|---|---|
| Speech that had to be guessed by the receiver (concealed samples) at 5% packet loss | under 1% |
| Same at 15% loss | under 5% |
| Extra delay added by the receiver's buffer on a good network | under 100 ms |
| Steady noise (fan, traffic) | clearly lower in an A/B recording |

## What the code does today

```
mic -> phone processing -> Opus -> network -> server (copies packets) -> network -> other phone
```

| # | Finding | Where | Effect |
|---|---|---|---|
| 1 | **Lost audio packets are never sent again.** Retransmission is set up for video only, on both legs | Pion `RegisterDefaultInterceptors` (`internal/rtc/api.go`, `internal/bwe/rig.go`) | Lost video is repaired, lost voice is not. Most likely why picture is clear and voice is not |
| 2 | The only protection is Opus in-band FEC, which reacts to loss on the sender's upload only. Loss on the listener's download never reaches the sender's encoder | `useinbandfec=1`; the server answers each side by itself | Download loss is unprotected |
| 3 | On Android 10 and newer the plugin uses the phone's built-in echo and noise removal, which switches WebRTC's own off | `flutter_webrtc` 1.7.0 default `androidUseHardwareAudioProcessing = true`; the app never sets it | Noise removal is only as good as that phone's |
| 4 | Loudspeaker is forced on, with no earpiece or Bluetooth choice | `webrtc_media_engine.dart` | Louder echo, more cutting when both talk |
| 5 | Audio is not measured anywhere | statistics panels show video only | We cannot yet tell loss from echo from noise |

Findings 1 to 4 are read from the code. That finding 1 causes what was heard is **not yet proven**.

## Plan

Each step is measured before and after.

### Step 1: measure (small)

- App and web statistics panels get an audio line: packets lost, **concealed %**, buffer ms, kbps.
- An automated test: two test clients through the server with 5% and 15% loss added, counting missing audio.
  This gives the "before" number.

### Step 2: protect the voice on the network (medium, the main fix)

| Order | Technique | What it does | Cost |
|---|---|---|---|
| 2a | **Opus RED** (RFC 2198) | Every packet also carries the previous one, from sender to listener through the server. A single lost packet costs nothing and needs no round trip | About 32 kbps more |
| 2b | **Audio retransmission** (NACK) | Asks again for what RED could not cover, when the round trip is short enough | Tiny |

RED needs the server to offer `audio/red` and each client to put it first. Pion has no ready-made constant
for it, so the first task is a small trial proving a phone and a browser accept it through our server. If
they do not, 2b comes first.

### Step 3: remove background noise (small, then large only if needed)

| Order | Technique | Good at | Weak at |
|---|---|---|---|
| 3a | WebRTC's own processing on the phone (echo canceller AEC3, noise suppression, gain control): one setting. The browser already has it on | Steady noise | Sudden sounds, other voices |
| 3b | **RNNoise**, a small free neural network, only if 3a is not enough | Keyboard, clatter, traffic | Work: native Android code (the plugin has a hook, `AudioProcessingController`) and a browser audio worklet. Uses some CPU and battery |

Never run two noise removers on top of each other: when 3b is on, 3a's noise removal is off.
Paid products (Krisp and similar) are excluded by the zero budget.

### Step 4: where the sound plays (small)

Speaker, earpiece and Bluetooth buttons in the app.

## Results of steps 1 and 2 (2026-12-11, on one PC)

Real Chrome with the web app's media code, through the server, loss added on the download only, test tone:

| Added loss | Voice guessed before | After |
|---|---|---|
| 0% | 0.59% | 0.01% |
| 5% | 3.9% | 0.04% |
| 15% | 13.95% | 0.64% |

Voice sent went from 24 to 50 kbps. Test clients with 15% loss on **both** legs: 26-32% of frames missing
before, 0.0% after (`internal/simulcast/audio_test.go`).

Limits: the loss was random, not in bursts, and there was no network delay, so resends arrived at once. On
the internet resends help less; redundant audio does not depend on delay. Not yet heard on phones.

## How to test by ear

- The two phones in **different rooms**, or with headphones. Two phones side by side echo and howl whatever
  the code does.
- The same sentence read on each build, with the same noise (a fan) running.

## Not planned

- A higher Opus bit rate: about 32 kbps mono is already good for speech.
- A media server change beyond forwarding: the server never decodes audio, and removing noise there would
  need it to.
