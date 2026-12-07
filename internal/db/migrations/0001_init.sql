CREATE TABLE users (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    username      text        NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9_]{3,24}$'),
    display_name  text        NOT NULL CHECK (char_length(display_name) BETWEEN 1 AND 50),
    password_hash text        NOT NULL,
    failed_logins integer     NOT NULL DEFAULT 0,
    locked_until  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz
);

-- One device per user in v1: registering again replaces the row.
CREATE TABLE devices (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid        NOT NULL UNIQUE REFERENCES users ON DELETE CASCADE,
    push_token   text        NOT NULL UNIQUE,
    platform     text        NOT NULL DEFAULT 'android',
    app_version  text        NOT NULL DEFAULT '',
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- family_id groups the refresh tokens born from one login, so reuse of an old one can revoke them all.
CREATE TABLE sessions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    device_id    uuid        REFERENCES devices ON DELETE SET NULL,
    family_id    uuid        NOT NULL,
    refresh_hash bytea       NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    rotated_at   timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX sessions_by_family ON sessions (family_id);
CREATE INDEX sessions_by_user ON sessions (user_id);

CREATE TABLE invites (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    code_hash  bytea       NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE UNIQUE INDEX one_live_invite_per_user ON invites (owner_id) WHERE revoked_at IS NULL;

-- Each pair is stored once, smaller id first, so the two directions cannot disagree.
CREATE TABLE connections (
    user_low   uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    user_high  uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    removed_at timestamptz,
    PRIMARY KEY (user_low, user_high),
    CHECK (user_low < user_high)
);

CREATE TABLE calls (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    initiator_id   uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    state          text        NOT NULL CHECK (state IN ('created', 'ringing', 'connecting', 'active', 'reconnecting', 'ended')),
    end_reason     text        CHECK (end_reason IN ('unavailable', 'busy', 'declined', 'cancelled', 'missed', 'failed', 'dropped', 'completed')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    answered_at    timestamptz,
    ended_at       timestamptz,
    state_deadline timestamptz,
    media_room     text        NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text, '-', ''),
    CHECK ((state = 'ended') = (end_reason IS NOT NULL)),
    CHECK ((state = 'ended') = (ended_at IS NOT NULL)),
    CHECK (state NOT IN ('ringing', 'connecting', 'reconnecting') OR state_deadline IS NOT NULL)
);
CREATE INDEX calls_with_deadline ON calls (state_deadline) WHERE state <> 'ended';

CREATE TABLE call_participants (
    call_id     uuid        NOT NULL REFERENCES calls ON DELETE CASCADE,
    user_id     uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    role        text        NOT NULL CHECK (role IN ('caller', 'callee')),
    media_state text        NOT NULL DEFAULT 'idle' CHECK (media_state IN ('idle', 'connecting', 'connected', 'lost')),
    joined_at   timestamptz,
    left_at     timestamptz,
    PRIMARY KEY (call_id, user_id)
);
-- The "busy" rule: a user has at most one open row.
CREATE UNIQUE INDEX one_open_call_per_user ON call_participants (user_id) WHERE left_at IS NULL;

CREATE TABLE call_events (
    id       bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    call_id  uuid        NOT NULL REFERENCES calls ON DELETE CASCADE,
    at       timestamptz NOT NULL DEFAULT now(),
    kind     text        NOT NULL,
    actor_id uuid,
    detail   text        NOT NULL DEFAULT ''
);
CREATE INDEX call_events_by_call ON call_events (call_id, id);

-- Ended is final. Enforced here so that no code path can bring a call back.
CREATE FUNCTION calls_ended_is_final() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state = 'ended' AND (NEW.state <> 'ended' OR NEW.end_reason IS DISTINCT FROM OLD.end_reason) THEN
        RAISE EXCEPTION 'call % has ended and cannot change', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER calls_ended_is_final BEFORE UPDATE ON calls
    FOR EACH ROW EXECUTE FUNCTION calls_ended_is_final();

-- Ending a call frees its participants. A forgotten left_at would leave both users busy forever.
CREATE FUNCTION calls_free_participants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE call_participants SET left_at = now() WHERE call_id = NEW.id AND left_at IS NULL;
    RETURN NULL;
END $$;
CREATE TRIGGER calls_free_participants AFTER UPDATE OF state ON calls
    FOR EACH ROW WHEN (NEW.state = 'ended') EXECUTE FUNCTION calls_free_participants();

-- A participant added to a call that is already over (the busy case) is never "open".
CREATE FUNCTION participant_of_ended_call() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM calls WHERE id = NEW.call_id AND state = 'ended') THEN
        NEW.left_at := coalesce(NEW.left_at, now());
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER participant_of_ended_call BEFORE INSERT ON call_participants
    FOR EACH ROW EXECUTE FUNCTION participant_of_ended_call();
