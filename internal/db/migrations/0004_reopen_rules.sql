-- A person who declined, missed or left a group call can be invited again to the same call. The key of call_participants
-- is (call_id, user_id), so that is done by reopening their row (left_at back to NULL), not by inserting a second one.
-- A reopen must obey what an insert obeys: the limit (I2), and no open person in an ended call (I4).
CREATE TRIGGER participant_capacity_reopen BEFORE UPDATE OF left_at ON call_participants
    FOR EACH ROW WHEN (OLD.left_at IS NOT NULL AND NEW.left_at IS NULL)
    EXECUTE FUNCTION participant_capacity();
CREATE TRIGGER participant_of_ended_call_reopen BEFORE UPDATE OF left_at ON call_participants
    FOR EACH ROW WHEN (OLD.left_at IS NOT NULL AND NEW.left_at IS NULL)
    EXECUTE FUNCTION participant_of_ended_call();
