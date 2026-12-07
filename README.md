# call-app: 1:1 video call through a Pion SFU

Two people, camera and microphone each way, through one Go server that forwards media without decoding it. The sender publishes three simulcast layers (small, medium, full); the server picks one layer per viewer from that viewer's measured network and switches only on a keyframe.

This folder was split out of `..\sfu-lab` on 2026-12-02. The code of the packages copied here is unchanged (module path `sfu-lab` became `call-app`); `..\sfu-lab` is kept as it was and still holds the older lab endpoints and the 4K research tools.

| Read this | For |
|---|---|
| [RUNBOOK.md](RUNBOOK.md) | build, run a call, tokens, logs, tests, troubleshooting |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | what each package does, the exact execution flow, diagrams, what is implemented and what is not |

Quick start on one PC (open mode, no secret):

```
cd D:\webrtc-call-app
go run ./cmd/sfu
```
then open `http://localhost:8090/simulcast.html` (Start) and `http://localhost:8090/simulcast-grid.html`.
For phones, use `deploy\tailnet.ps1` as described in the runbook.
