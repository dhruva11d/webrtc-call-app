-- Group calls (docs/group-call/05_DATA_MODEL.md). Additive only: the previous program version still runs on this schema.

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
