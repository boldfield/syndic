-- Whether web and file content were combined on the turn (v6 delta section 4,
-- "Taint and egress"): the turn was admitted with an attachment and its preset
-- gave a participant web. It is the admission-time fact, so a later change of
-- the roster or preset does not alter an earlier turn. A turn created before
-- this migration reads 0. It is set in the turn's INSERT and never rewritten.
ALTER TABLE turns ADD COLUMN web_file_allowed INTEGER NOT NULL DEFAULT 0 CHECK (web_file_allowed IN (0, 1));

CREATE TRIGGER turns_web_file_allowed_immutable BEFORE UPDATE OF web_file_allowed ON turns
WHEN OLD.web_file_allowed IS NOT NEW.web_file_allowed
BEGIN
	SELECT RAISE(ABORT, 'turns.web_file_allowed is fixed at admission');
END;
