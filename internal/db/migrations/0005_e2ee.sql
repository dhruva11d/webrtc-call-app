ALTER TABLE calls ADD COLUMN e2ee boolean NOT NULL DEFAULT false;

-- A call is encrypted or not from its first moment: it can never be downgraded.
CREATE FUNCTION calls_e2ee_is_fixed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.e2ee IS DISTINCT FROM OLD.e2ee THEN RAISE EXCEPTION 'e2ee_is_fixed' USING ERRCODE = 'P0001'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER calls_e2ee_is_fixed BEFORE UPDATE OF e2ee ON calls
    FOR EACH ROW EXECUTE FUNCTION calls_e2ee_is_fixed();

-- Public halves only; the private halves never leave the device. device_id is chosen by the app: a browser has no
-- row in devices, which holds Android push registrations.
CREATE TABLE device_keys (
    device_id   uuid        PRIMARY KEY,
    user_id     uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    ecdh_public bytea       NOT NULL CHECK (octet_length(ecdh_public) = 65),
    sign_public bytea       NOT NULL CHECK (octet_length(sign_public) = 65),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX device_keys_user ON device_keys (user_id);
