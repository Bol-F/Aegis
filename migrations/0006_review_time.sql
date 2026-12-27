-- M4: a review and the use of its approval get their own time.
-- An older binary asks for reviews of five minutes and leaves use_for empty. It
-- can vote on and use the reviews of a newer one, because the database sets the
-- deadline of the approval.
-- aegis:compatible-from 5

ALTER TABLE aegis.approvals
    -- How long an approval can be used. Without it the deadline of the review
    -- goes on, as before.
    ADD COLUMN use_for interval,
    ADD CONSTRAINT approvals_use CHECK (use_for BETWEEN interval '1 minute' AND interval '1 hour');

-- The old bound has no name of its own.
DO $$
DECLARE c text;
BEGIN
    SELECT conname INTO STRICT c FROM pg_constraint
    WHERE conrelid = 'aegis.approvals'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%expires_at > created_at%';
    EXECUTE format('ALTER TABLE aegis.approvals DROP CONSTRAINT %I', c);
END $$;
-- Nine hours are the longest review and the longest use after it. The trigger
-- bounds each of them.
ALTER TABLE aegis.approvals ADD CONSTRAINT approvals_deadline CHECK (expires_at > created_at
    AND expires_at <= created_at + CASE WHEN use_for IS NULL THEN interval '5 minutes' ELSE interval '9 hours' END);

-- expires_at is the deadline that runs now. An approval starts a new one.
CREATE OR REPLACE FUNCTION aegis.check_approval_change() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    moving text[] := ARRAY['state', 'version', 'reviewer_id', 'vote_reason', 'voted_at', 'closed_at'];
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.state <> 'pending' OR NEW.version <> 1 THEN
            RAISE EXCEPTION 'a review starts as pending' USING ERRCODE = 'AE004';
        END IF;
        IF NEW.expires_at > NEW.created_at + interval '8 hours' OR NEW.created_at > clock_timestamp() THEN
            RAISE EXCEPTION 'a review lasts at most eight hours' USING ERRCODE = 'AE004';
        END IF;
        RETURN NEW;
    END IF;
    IF (to_jsonb(NEW) - moving) IS DISTINCT FROM (to_jsonb(OLD) - moving) OR NEW.version <> OLD.version + 1 THEN
        RAISE EXCEPTION 'a review cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    IF NOT (CASE OLD.state
            WHEN 'pending' THEN NEW.state IN ('approved', 'rejected', 'expired', 'invalidated')
            WHEN 'approved' THEN NEW.state IN ('consumed', 'expired', 'invalidated')
            ELSE false END) THEN
        RAISE EXCEPTION 'review transition % to % is not allowed', OLD.state, NEW.state USING ERRCODE = 'AE004';
    END IF;
    IF NEW.state IN ('approved', 'rejected', 'consumed') AND clock_timestamp() >= OLD.expires_at THEN
        RAISE EXCEPTION 'the review deadline has passed' USING ERRCODE = 'AE004';
    END IF;
    IF OLD.state = 'approved' AND (NEW.reviewer_id, NEW.vote_reason, NEW.voted_at) IS DISTINCT FROM (OLD.reviewer_id, OLD.vote_reason, OLD.voted_at) THEN
        RAISE EXCEPTION 'a vote cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    IF NEW.state = 'approved' AND OLD.use_for IS NOT NULL THEN
        NEW.expires_at := clock_timestamp() + OLD.use_for;
    END IF;
    RETURN NEW;
END $$;
