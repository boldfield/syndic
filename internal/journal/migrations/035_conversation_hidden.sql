-- Hidden conversations (v22 delta section 2): one row per change of whether a
-- conversation is hidden, never updated or deleted. A conversation is hidden
-- when its newest row by seq says so, and is not when it has no row. Newest is
-- by seq, not by set_at. seq is AUTOINCREMENT so it only rises and is never
-- reused, even after the journal is closed and opened again. set_at is
-- RFC3339 UTC.

CREATE TABLE conversation_hidden (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL REFERENCES conversations(id),
	hidden INTEGER NOT NULL CHECK (hidden IN (0, 1)),
	set_at TEXT NOT NULL
);

CREATE INDEX conversation_hidden_by_conversation ON conversation_hidden (conversation_id, seq);

CREATE TRIGGER conversation_hidden_update_prevented BEFORE UPDATE ON conversation_hidden
BEGIN
	SELECT RAISE(ABORT, 'conversation_hidden table is immutable');
END;

CREATE TRIGGER conversation_hidden_delete_prevented BEFORE DELETE ON conversation_hidden
BEGIN
	SELECT RAISE(ABORT, 'conversation_hidden table is immutable');
END;
