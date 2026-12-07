-- Conversation names (v21 delta section 2): one row per change of a
-- conversation's name, never updated or deleted. name is NULL in a row that
-- removed the name. A conversation's name is the name of its newest row by
-- seq, not by set_at. seq is AUTOINCREMENT so it only rises and is never
-- reused, even after the journal is closed and opened again. set_at is
-- RFC3339 UTC.

CREATE TABLE conversation_names (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	conversation_id TEXT NOT NULL REFERENCES conversations(id),
	name TEXT,
	set_at TEXT NOT NULL
);

CREATE INDEX conversation_names_by_conversation ON conversation_names (conversation_id, seq);

CREATE TRIGGER conversation_names_update_prevented BEFORE UPDATE ON conversation_names
BEGIN
	SELECT RAISE(ABORT, 'conversation_names table is immutable');
END;

CREATE TRIGGER conversation_names_delete_prevented BEFORE DELETE ON conversation_names
BEGIN
	SELECT RAISE(ABORT, 'conversation_names table is immutable');
END;
