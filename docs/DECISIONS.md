# Architecture decision records

Each record: what was decided, why, what it costs, and when to look again. The product decisions behind them are in `PRODUCT_DESIGN.md` section 1.

## ADR 1: control plane and media plane are separate, in one process
**Decision.** Accounts, calls and events are new packages; the SFU stays as it is and only enforces tokens. One Go program, clear package boundaries.
**Why.** The two have different needs (correctness versus speed). One process is the cheapest thing to run on a PC.
**Cost.** A crash takes both down.
**Revisit** when a second SFU or a second server is needed.

## ADR 2: the call state lives in Postgres and changes conditionally
**Decision.** Every transition changes a call only if it is still in the expected state (and, where there is a deadline, on the right side of it), in one statement or transaction. The rules that must never break are also enforced by the database: one open call per user (partial unique index), ended is final and ending frees participants (triggers).
**Why.** Two phones, a timer and retries all act at once; memory is lost on restart.
**Cost.** Triggers are logic you do not see when reading the Go code, so they are listed here and tested.
**Evidence.** `internal/calls` tests; removing the deadline condition or the fixed insert order makes them fail.
**Revisit** if the database becomes the bottleneck (very unlikely at this size).

## ADR 3: a small migration runner of our own
**Decision.** Numbered SQL files built into the binary, applied once each, recorded with a checksum, one transaction per file, a lock so two starts cannot collide. No down-migrations.
**Why.** About 70 readable lines, and you learn what migration tools do.
**Cost.** Fewer features than `goose` or `golang-migrate`; cannot run statements that refuse a transaction (for example `CREATE INDEX CONCURRENTLY`).
**Revisit** at the first such statement, or when a team joins: switch to an established tool.

## ADR 4: own accounts with passwords, and invite codes
**Decision.** Username and password (Argon2id, phase P1); people connect by redeeming a personal code. No email.
**Why.** Your choice. Nothing about sign-in leaves the PC.
**Cost.** Password security is our responsibility; no self-service reset.
**Revisit** before any public audience.

## ADR 5: keep the SFU for 1:1 calls
**Decision.** Media goes phone to SFU to phone, not directly between phones.
**Why.** It exists, adapts quality per receiver, gives one place to measure, and is the path to groups.
**Cost.** All media crosses your PC's connection; the PC can see the media; direct peer-to-peer would use none of your bandwidth.
**Revisit** if your upload bandwidth limits call quality.

## ADR 7: access tokens are JWTs that are also checked against the session
**Decision.** (2026-12-03) A 15-minute HS256 JWT carrying a session-family id, verified for algorithm, signature, expiry, issuer and audience, and then checked in the database. Refresh tokens are opaque and rotating. Details: `PROTOCOL.md` section 7.
**Why.** You chose it to learn JWT properly without giving up immediate revocation. HS256 because one program both signs and verifies.
**Cost.** A signing key to protect **and** a database lookup per request. A plain random token would be simpler; a plain JWT would avoid the lookup but stay valid after logout.
**Revisit** if another service must verify tokens (then an asymmetric algorithm), or if the lookup ever matters (then cache it for a few seconds).

## ADR 6: encryption on each hop now, end-to-end later
**Decision.** DTLS-SRTP phone to server. Nothing built for end-to-end, but the SFU must go on needing only the RTP header and the first payload bytes.
**Why.** End-to-end is its own project.
**Cost.** The privacy text must say the server can see media.
**Revisit** before serving anyone who needs privacy from the operator.
