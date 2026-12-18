-- Conversation sandbox opt-out and a turn's recorded sandbox state (v26 delta,
-- sections 3, 4 and 9): one row per change of whether a conversation has the
-- opt-out, never updated or deleted. A conversation has the opt-out when its
-- newest row by seq says so, and has not when it has no row. Newest is by seq,
-- not by set_at. seq is AUTOINCREMENT so it only rises and is never reused.
-- set_at is RFC3339 UTC.

CREATE TABLE conversation_sandbox (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL REFERENCES conversations(id),
	opt_out INTEGER NOT NULL CHECK (opt_out IN (0, 1)),
	set_at TEXT NOT NULL
);

CREATE INDEX conversation_sandbox_by_conversation ON conversation_sandbox (conversation_id, seq);

CREATE TRIGGER conversation_sandbox_update_prevented BEFORE UPDATE ON conversation_sandbox
BEGIN
	SELECT RAISE(ABORT, 'conversation_sandbox table is immutable');
END;

CREATE TRIGGER conversation_sandbox_delete_prevented BEFORE DELETE ON conversation_sandbox
BEGIN
	SELECT RAISE(ABORT, 'conversation_sandbox table is immutable');
END;

-- turns.sandbox_state is 'required' or 'none' for a turn created from now on
-- and NULL for every existing turn, which this migration does not write.
-- turns.opt_out_not_applied is 1 for a turn admitted with a stored opt-out the
-- roster did not permit, NULL for every existing turn. Both are immutable once
-- the turn exists.

ALTER TABLE turns ADD COLUMN sandbox_state TEXT CHECK (sandbox_state IS NULL OR sandbox_state IN ('required', 'none'));
ALTER TABLE turns ADD COLUMN opt_out_not_applied INTEGER CHECK (opt_out_not_applied IS NULL OR opt_out_not_applied IN (0, 1));

CREATE TRIGGER turns_sandbox_state_immutable BEFORE UPDATE OF sandbox_state ON turns
BEGIN
	SELECT RAISE(ABORT, 'turns.sandbox_state is immutable');
END;

CREATE TRIGGER turns_opt_out_not_applied_immutable BEFORE UPDATE OF opt_out_not_applied ON turns
BEGIN
	SELECT RAISE(ABORT, 'turns.opt_out_not_applied is immutable');
END;
