-- A phone that sends call.start and gets no reply will send it again. The id of the request is kept so
-- the second attempt returns the first call instead of failing as "you are already in a call".
-- Rows are kept for 24 hours (see calls.Store.PurgeRequests).
CREATE TABLE start_requests (
    user_id    uuid        NOT NULL REFERENCES users ON DELETE CASCADE,
    request_id text        NOT NULL CHECK (char_length(request_id) BETWEEN 1 AND 64),
    call_id    uuid        NOT NULL REFERENCES calls ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, request_id)
);
CREATE INDEX start_requests_by_age ON start_requests (created_at);
