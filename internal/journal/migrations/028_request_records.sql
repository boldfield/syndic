-- The record of a referee attempt's request (v5 addendum 2 section 4, "The
-- request is stored"). One row per attempt holds the SHA-256 of the canonical
-- JSON of the tool definitions sent (the bytes are in tool_content), or NULL
-- for a request with no definitions. One row per message holds its role, its
-- content and, for a tool message, the call id it answers; one row per call of
-- an assistant message holds the call in order. Content and argument strings
-- are held by SHA-256 in tool_content. All three tables are append-only. An
-- attempt journaled before this migration has no row and reads as having no
-- record.

CREATE TABLE request_records (
	attempt_id TEXT PRIMARY KEY REFERENCES attempts(id),
	tools_sha256 TEXT REFERENCES tool_content(sha256),
	recorded_at TEXT NOT NULL
);

CREATE TRIGGER request_records_update_prevented BEFORE UPDATE ON request_records
BEGIN
	SELECT RAISE(ABORT, 'request_records table is immutable');
END;

CREATE TRIGGER request_records_delete_prevented BEFORE DELETE ON request_records
BEGIN
	SELECT RAISE(ABORT, 'request_records table is immutable');
END;

CREATE TABLE request_messages (
	attempt_id TEXT NOT NULL REFERENCES request_records(attempt_id),
	position INTEGER NOT NULL CHECK (position >= 0),
	role TEXT NOT NULL,
	content_sha256 TEXT NOT NULL REFERENCES tool_content(sha256),
	tool_call_id TEXT NOT NULL,
	PRIMARY KEY (attempt_id, position)
);

CREATE TRIGGER request_messages_update_prevented BEFORE UPDATE ON request_messages
BEGIN
	SELECT RAISE(ABORT, 'request_messages table is immutable');
END;

CREATE TRIGGER request_messages_delete_prevented BEFORE DELETE ON request_messages
BEGIN
	SELECT RAISE(ABORT, 'request_messages table is immutable');
END;

CREATE TABLE request_message_calls (
	attempt_id TEXT NOT NULL,
	position INTEGER NOT NULL,
	call_index INTEGER NOT NULL CHECK (call_index >= 0),
	call_id TEXT NOT NULL,
	call_type TEXT NOT NULL,
	name TEXT NOT NULL,
	arguments_sha256 TEXT NOT NULL REFERENCES tool_content(sha256),
	PRIMARY KEY (attempt_id, position, call_index),
	FOREIGN KEY (attempt_id, position) REFERENCES request_messages(attempt_id, position)
);

CREATE TRIGGER request_message_calls_update_prevented BEFORE UPDATE ON request_message_calls
BEGIN
	SELECT RAISE(ABORT, 'request_message_calls table is immutable');
END;

CREATE TRIGGER request_message_calls_delete_prevented BEFORE DELETE ON request_message_calls
BEGIN
	SELECT RAISE(ABORT, 'request_message_calls table is immutable');
END;
