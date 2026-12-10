-- A turn's retry_of (v23 delta, section 1 and section 2 "What is recorded"):
-- the id of the turn this turn retries. NULL for every existing turn and for
-- an ordinary turn. Nothing of the source is copied by naming it. The column
-- is immutable once the turn exists.

ALTER TABLE turns ADD COLUMN retry_of TEXT;

CREATE TRIGGER turns_retry_of_immutable BEFORE UPDATE OF retry_of ON turns
BEGIN
	SELECT RAISE(ABORT, 'turns.retry_of is immutable');
END;
