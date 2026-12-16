# 05 Data model

Extends `../PRODUCT_DESIGN.md` section 7 and migrations `0001_init.sql`, `0002_start_requests.sql`. The new file is
`internal/db/migrations/0003_group_calls.sql`. It only **adds** (columns, tables, triggers); it never removes or
renames, so the previous program version still runs on the new schema (rollback rule, `13`).

## 1. Decisions
- Groups reuse `calls` and `call_participants` (ADR 15). The busy rule `one_open_call_per_user` stays the single
  place that says "one call per person".
- For **direct** calls the old columns (`role`, `joined_at`, `left_at`) keep their meaning. The new `status` column
  is authoritative only for **group** calls. This keeps the 1:1 code and the old program version untouched.
- Seats (0 to 9) are given to every participant when they join, for both kinds of call.
- The join link has **no table**: its token is derived from the call id and `link_version` (ADR 18).

## 2. Migration 0003 (**applied in the code on 2026-12-15 as `internal/db/migrations/0003_group_calls.sql`; from the first deploy it is never edited**)

```sql
-- calls: what kind, who hosts, how many may be in, the link switch, the snapshot version, the alone timer
ALTER TABLE calls
    ADD COLUMN kind                text     NOT NULL DEFAULT 'direct' CHECK (kind IN ('direct', 'group')),
    ADD COLUMN host_id             uuid     REFERENCES users ON DELETE SET NULL,
    ADD COLUMN max_participants    smallint NOT NULL DEFAULT 2 CHECK (max_participants BETWEEN 2 AND 10),
    ADD COLUMN link_enabled        boolean  NOT NULL DEFAULT false,
    ADD COLUMN link_version        integer  NOT NULL DEFAULT 0,
    ADD COLUMN participants_version bigint  NOT NULL DEFAULT 0,
    ADD COLUMN alone_since         timestamptz;
UPDATE calls SET host_id = initiator_id WHERE host_id IS NULL;
ALTER TABLE calls ADD CONSTRAINT calls_host_until_end CHECK (state = 'ended' OR host_id IS NOT NULL);

-- the previous program version does not know host_id: give it a value on insert (makes rollback safe)
CREATE FUNCTION calls_default_host() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.host_id IS NULL THEN NEW.host_id := NEW.initiator_id; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER calls_default_host BEFORE INSERT ON calls
    FOR EACH ROW EXECUTE FUNCTION calls_default_host();

-- one more way a call can end
ALTER TABLE calls DROP CONSTRAINT calls_end_reason_check;
ALTER TABLE calls ADD CONSTRAINT calls_end_reason_check CHECK (end_reason IN
    ('unavailable','busy','declined','cancelled','missed','failed','dropped','completed','host_ended'));

-- participants: status, seat, my state, who invited me, timers
ALTER TABLE call_participants DROP CONSTRAINT call_participants_role_check;
ALTER TABLE call_participants ADD CONSTRAINT call_participants_role_check
    CHECK (role IN ('caller','callee','host','member'));
ALTER TABLE call_participants
    ADD COLUMN status          text     NOT NULL DEFAULT 'joined' CHECK (status IN
        ('invited','joined','left','declined','missed','cancelled','removed','dropped')),
    ADD COLUMN seat            smallint CHECK (seat BETWEEN 0 AND 9),
    ADD COLUMN muted           boolean  NOT NULL DEFAULT false,
    ADD COLUMN camera_off      boolean  NOT NULL DEFAULT false,
    ADD COLUMN invited_by      uuid     REFERENCES users ON DELETE SET NULL,
    ADD COLUMN invite_deadline timestamptz,
    ADD COLUMN lost_at         timestamptz;
CREATE UNIQUE INDEX seat_in_call ON call_participants (call_id, seat) WHERE left_at IS NULL AND seat IS NOT NULL;
CREATE INDEX invites_due   ON call_participants (invite_deadline) WHERE status = 'invited' AND left_at IS NULL;
CREATE INDEX media_lost    ON call_participants (lost_at) WHERE lost_at IS NOT NULL AND left_at IS NULL;

-- people the host removed: they cannot come back by link, ring or add (the host's Add person lifts it)
CREATE TABLE call_blocks (
    call_id    uuid        NOT NULL REFERENCES calls ON DELETE CASCADE,
    user_id    uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    blocked_by uuid        REFERENCES users ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (call_id, user_id)
);

-- the second line of defence for the limit: no insert can pass max_participants, whoever forgets to count.
-- Taking the call row's lock first makes two inserts at the same moment wait for each other.
CREATE FUNCTION participant_capacity() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE cap smallint; ended boolean; open_count integer;
BEGIN
    SELECT max_participants, state = 'ended' INTO cap, ended FROM calls WHERE id = NEW.call_id FOR UPDATE;
    IF ended OR NEW.left_at IS NOT NULL THEN RETURN NEW; END IF;
    SELECT count(*) INTO open_count FROM call_participants WHERE call_id = NEW.call_id AND left_at IS NULL;
    IF open_count >= cap THEN RAISE EXCEPTION 'call_full' USING ERRCODE = 'P0001'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER participant_capacity BEFORE INSERT ON call_participants
    FOR EACH ROW EXECUTE FUNCTION participant_capacity();
```

Notes for review (the draft was applied unchanged; tests in `internal/db/group_migration_test.go`):
- **Open question for the owner:** `calls.initiator_id` is `ON DELETE CASCADE` (from `0001`). After a host handover the person who started the call may
  delete their account later, and that deletes the whole call row, so **everyone else's history of that group call disappears**. For 1:1 calls this
  was already the rule. Options: keep it (simple, privacy-friendly), or add a later migration that makes it `SET NULL` for group calls. Not changed.
- The capacity trigger refuses with the message `call_full` (SQLSTATE `P0001`); the store must map exactly that to the protocol error.
- `status` default `joined` is harmless for direct calls (not read). New code always writes `status` explicitly.
- Ringing invitees are **open** rows (`left_at IS NULL`), so they count toward the maximum and make the person
  busy, exactly as a ringing callee does today. A declined or missed invite sets `left_at` (the existing way).
- The trigger name sorts before `participant_of_ended_call`; it ignores ended calls itself, so order does not matter.
- Direct calls keep `max_participants = 2`. The upgrade to group (UC-12) sets `kind = 'group'`,
  `max_participants = 10` in the same transaction that inserts the third person.

## 3. Rules that must always hold (invariants) and where each is enforced

| # | Invariant | Enforced by |
|---|---|---|
| I1 | A person has at most one open participant row | unique index `one_open_call_per_user` (exists) |
| I2 | Open rows of a call never exceed `max_participants` | trigger `participant_capacity` |
| I3 | Two open participants of a call never share a seat | unique index `seat_in_call` |
| I4 | An ended call has no open participants and cannot come back | existing triggers |
| I5 | A running call has a host | CHECK `calls_host_until_end` |
| I6 | The host is an open, `joined` participant of the call | application code in one transaction; a test with random joins, leaves, drops (AC-34-3); the sweeper logs a violation |
| I7 | A removed person has a block row | one transaction in `Remove` |
| I8 | `participants_version` rises with every change to who is in, host, muted or camera state | one helper used by every group transaction; a test counts |
| I9 | A direct call has at most 2 open rows and `kind = 'direct'` | I2 with `max_participants = 2` |
| I10 | Seats are given only to `joined` participants | application code and the seat helper; a test |

## 4. The one transaction pattern
Every group action runs the same way (it extends `Store.transition`):
1. `BEGIN`; `SELECT ... FROM calls WHERE id = $1 FOR UPDATE` (the call row is the lock for the whole call).
2. Read the actor's row and the facts needed (host, block, counts).
3. Check the rule (is host, not blocked, not full, state allows). Refuse with a code and `ROLLBACK` if it fails.
4. Change rows; `participants_version = participants_version + 1`; add a `call_events` row.
5. `COMMIT`; then, outside the transaction, send messages (`06`) and call the media server.

Messages are sent **after** the commit so a message never describes a change that was rolled back. If the process
dies between commit and send, the next `hello` snapshot repairs it (ADR 20).

**Events written by the store (kind, actor):** `group_started` (host); `invited` (the inviter; one per invite that rang); `group_upgraded` (the inviter; once, when a running 1:1 call becomes a group call); `accepted`, `declined`, `missed` (the person); `invitee_busy` (the invitee who was not rung; it must not be `busy`, which is how a whole call ends, with the host as actor).
**Insert order:** every action that inserts several `call_participants` rows does it in user-id order, host included, because the 1:1 `Start` takes its two people in id order too; a different order deadlocks (`TestAGroupStartAndACrossingOneToOneCallNeverDeadlock`).
**Every way a group call ends goes through `endGroup`** (`internal/calls/group.go`): it gives each open row an honest status first (a ring still out is `cancelled`, a person inside is `left`), then ends the call, and the database closes the rows. Ending with `endCall` alone leaves a closed row that still says `joined` (found by the random test, P88).
**End of a group call (store):** the last joined person leaves: `completed`; the host leaves a call nobody has joined yet: `cancelled` (every ring stops); the last joined person is dropped: `dropped`; every invitee busy at the start: `busy`. A leave by the host hands the host to the joined person with the smallest `joined_at`, then the smallest seat, in the same transaction, and the version rises once.
**The 1:1 sweeper skips group calls** (`WHERE kind = 'direct'`); they have their own rules (`ExpireGroups`). **Restart recovery (G2):** every running group call gets a new `media_room`, its joined people are `lost` with `lost_at = now()`, and the version rises once. **Media state (G2):** with a media server, `lost_at` starts when a person joins and is cleared when the server hears them, so a person who never sends is dropped like a lost one.

**DECIDED (G1 item 4):** `call_participants` has `PRIMARY KEY (call_id, user_id)`: one row per person per call. A person who declined, missed or left and is invited (or joins) again gets their **row reopened**: `status = 'invited'`, `left_at` NULL, seat, `joined_at`, `lost_at` cleared, media state reset, new `invite_deadline` and `invited_by`. `call_events` keeps the history. Migration `0004_reopen_rules.sql` runs the capacity check and the ended-call rule on a reopen, as on an insert (`TestReopeningARowObeysTheSameRulesAsInserting`). Never use a bare `ON CONFLICT DO NOTHING` on `call_participants`: it also swallows the key clash and reports a person as busy; name the busy-rule index as the conflict target.
**Acceptance AC-13-2 as written cannot happen for invited people:** a ringing invitee already holds a place, so an accept never meets a full call (`TestNineInviteesAcceptingAtOnceAllGetADifferentSeat`). "The call is full" is only for link joins and invites, where the cap is checked.

## 5. Queries that need care

**Lowest free seat** (inside the join transaction):
```sql
SELECT s FROM generate_series(0, $2 - 1) AS s
WHERE NOT EXISTS (SELECT 1 FROM call_participants
                  WHERE call_id = $1 AND seat = s AND left_at IS NULL)
ORDER BY s LIMIT 1;
```
**Next host** when the host leaves:
```sql
SELECT user_id FROM call_participants
WHERE call_id = $1 AND status = 'joined' AND left_at IS NULL AND user_id <> $2
ORDER BY joined_at, seat LIMIT 1;
```
**Sweeper (every second; the existing sweeper gains these):**
- invites past `invite_deadline` -> status `missed`, `left_at = now()`.
- `lost_at < now() - 30 s` -> status `dropped`, `left_at = now()`; if it was the host, hand over.
- a call with exactly one joined participant: set `alone_since` if null; end it (`completed`) when
  `now() - alone_since` exceeds **30 s if no other person ever joined, 60 s otherwise**; and no invitee is still
  `invited`. Clear `alone_since` when a second person joins.
- calls past 8 hours -> ended `completed` (warning sent at 7 h 50 min).

## 6. The participant snapshot (what goes to phones; fixed in `06`)
```json
{ "call_id": "...", "kind": "group", "version": 41, "host_id": "...", "max": 10,
  "participants": [
    {"user_id":"...", "name":"Sam", "seat":0, "status":"joined", "muted":false, "camera_off":false,
     "joined_at":"2026-12-16T10:00:00Z", "media":"connected"} ] }
```
`media` is `connected`, `connecting` or `lost`, from the media server's presence (not from `media_state` text sent by
phones, as today). Names come from `users.display_name`.

## 7. Retention and privacy
- `call_events`: 90 days, then purged by the sweeper (as `start_requests` already are, 24 hours).
- Ended calls and their participant rows: kept as call history until the account is deleted, as for 1:1 calls.
  Deleting an account removes its rows (existing cascade).
- `call_blocks` goes with the call.
- No chat, no media, no link token and no push token is ever stored in these tables.

## 8. Test data and checks (see `11`)
- The existing `dbtest.Migrated` helper runs migrations in a fresh database for each test.
- A migration test applies `0001` and `0002` with rows in them, then `0003`, and checks the old rows still satisfy every
  constraint (the safe-upgrade test, T-DATA-01).
- A "previous program" test inserts a 1:1 call the old way (no host, no status) and checks the defaults work (T-DATA-02).
- A race test: 20 goroutines try to join a call with 1 free seat; exactly one succeeds (T-DATA-03).

## 9. Additions for end-to-end encryption (migration `0005_e2ee.sql`, ADR 22; `0004` is the reopen rules from G1)
A separate migration so the group work (`0003`) does not wait for it. Additive only, like `0003`.
```sql
ALTER TABLE calls ADD COLUMN e2ee boolean NOT NULL DEFAULT false;

-- public halves only; the private halves never leave the device
CREATE TABLE device_keys (
    device_id    uuid        PRIMARY KEY,  -- chosen by the app; no FK: a browser has no row in devices
    user_id      uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    ecdh_public  bytea       NOT NULL CHECK (octet_length(ecdh_public) = 65),
    sign_public  bytea       NOT NULL CHECK (octet_length(sign_public) = 65),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_keys_user ON device_keys (user_id);
```
- `calls.e2ee` is set when the call starts and never changes (a trigger refuses an update), so a call cannot be downgraded.
- Key envelopes and call keys are **not stored**: the server relays envelopes from memory and forgets them.
- A new key for a device replaces the old row (a device that lost its keys registers again); the app then shows "security key
  changed" to people who had pinned the old one (`16` section 4.5).
- `call_events` records only that a key was relayed (call, from device, to device, epoch), never its content.
- Deleting an account deletes its public keys (the cascade above). `devices` holds only Android push registrations, so
  `device_keys` does not reference it.
- Tests: T-E2EE-03 (the server's stored data and logs hold no key), T-DATA-01 repeated with `0005` applied.
