-- Web with file content admission (v6 delta section 4): record when a turn was
-- submitted with both attachments and web exposure for participants. The flag
-- is computed at submit and is immutable for the turn.

ALTER TABLE turns ADD COLUMN web_file_allowed BOOLEAN NOT NULL DEFAULT 0;

CREATE TRIGGER turns_web_file_allowed_immutable BEFORE UPDATE OF web_file_allowed ON turns
BEGIN
	SELECT RAISE(ABORT, 'turns.web_file_allowed is fixed at admission');
END;
