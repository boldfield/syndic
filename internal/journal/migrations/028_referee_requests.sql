-- The record of a referee attempt's request (v5 addendum 2 section 4, "The
-- request is stored"). One header row per attempt holds the tool definitions
-- sent: the SHA-256 of their canonical JSON and of the record of their Go
-- values, both in the content store, or NULL in both for a request with no
-- definitions. One row per message, in order, holds its role, its content by
-- hash, the call id a tool message answers, and the number of its tool calls,
-- NULL when it carries none. One row per tool call, in order, holds the
-- provider call id, the type, the name and the argument string by hash. All
-- three tables are append-only. An attempt journaled before this migration has
-- no header row and reads as having no record.

CREATE TABLE referee_requests (
	attempt_id TEXT PRIMARY KEY REFERENCES attempts(id),
	message_count INTEGER NOT NULL CHECK (message_count > 0),
	tools_sha256 TEXT REFERENCES tool_content(sha256),
	tools_values_sha256 TEXT REFERENCES tool_content(sha256),
	recorded_at TEXT NOT NULL,
	CHECK ((tools_sha256 IS NULL) = (tools_values_sha256 IS NULL))
);

CREATE TRIGGER referee_requests_update_prevented BEFORE UPDATE ON referee_requests
BEGIN
	SELECT RAISE(ABORT, 'referee_requests table is immutable');
END;

CREATE TRIGGER referee_requests_delete_prevented BEFORE DELETE ON referee_requests
BEGIN
	SELECT RAISE(ABORT, 'referee_requests table is immutable');
END;

CREATE TABLE referee_request_messages (
	attempt_id TEXT NOT NULL REFERENCES referee_requests(attempt_id),
	position INTEGER NOT NULL CHECK (position >= 0),
	role TEXT NOT NULL,
	content_sha256 TEXT NOT NULL REFERENCES tool_content(sha256),
	tool_call_id TEXT NOT NULL,
	tool_call_count INTEGER CHECK (tool_call_count IS NULL OR tool_call_count >= 0),
	PRIMARY KEY (attempt_id, position)
);

CREATE TRIGGER referee_request_messages_update_prevented BEFORE UPDATE ON referee_request_messages
BEGIN
	SELECT RAISE(ABORT, 'referee_request_messages table is immutable');
END;

CREATE TRIGGER referee_request_messages_delete_prevented BEFORE DELETE ON referee_request_messages
BEGIN
	SELECT RAISE(ABORT, 'referee_request_messages table is immutable');
END;

CREATE TABLE referee_request_tool_calls (
	attempt_id TEXT NOT NULL,
	message_position INTEGER NOT NULL,
	position INTEGER NOT NULL CHECK (position >= 0),
	provider_call_id TEXT NOT NULL,
	type TEXT NOT NULL,
	name TEXT NOT NULL,
	arguments_sha256 TEXT NOT NULL REFERENCES tool_content(sha256),
	PRIMARY KEY (attempt_id, message_position, position),
	FOREIGN KEY (attempt_id, message_position) REFERENCES referee_request_messages(attempt_id, position)
);

CREATE TRIGGER referee_request_tool_calls_update_prevented BEFORE UPDATE ON referee_request_tool_calls
BEGIN
	SELECT RAISE(ABORT, 'referee_request_tool_calls table is immutable');
END;

CREATE TRIGGER referee_request_tool_calls_delete_prevented BEFORE DELETE ON referee_request_tool_calls
BEGIN
	SELECT RAISE(ABORT, 'referee_request_tool_calls table is immutable');
END;
