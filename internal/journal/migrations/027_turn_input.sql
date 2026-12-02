-- A turn's input is stored when the turn is created (v5 addendum 2 section 2,
-- "A gap in the code, recorded"), so a turn that ended before any dispatch
-- still shows its input in later history. NULL means the turn was created
-- before this migration (or with no input) and history falls back to its first
-- user message. The column is immutable once the turn exists.

ALTER TABLE turns ADD COLUMN input TEXT;

CREATE TRIGGER turns_input_immutable BEFORE UPDATE OF input ON turns
BEGIN
	SELECT RAISE(ABORT, 'turns.input is immutable');
END;
