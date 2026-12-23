-- The resolved record of a call by index (v13 delta section 5, "Two records of
-- one call"): beside a tool call as the provider made it, what an mcp_call
-- resolved to. One row per resolved call, written once, never updated or
-- deleted. canonical_sha256 is null when the inner arguments have no
-- canonical form. A journal written before this migration has no rows, and
-- reads as having no resolved record for any call. The migration touches no
-- other table or row.

CREATE TABLE tool_call_resolutions (
	tool_call_id TEXT PRIMARY KEY REFERENCES tool_calls(id),
	server TEXT NOT NULL CHECK (server <> ''),
	tool TEXT NOT NULL CHECK (tool <> ''),
	args_sha256 TEXT NOT NULL REFERENCES tool_content(sha256),
	canonical_sha256 TEXT REFERENCES tool_content(sha256),
	by_index INTEGER NOT NULL CHECK (by_index = 1),
	recorded_at TEXT NOT NULL
);

CREATE TRIGGER tool_call_resolutions_update_prevented BEFORE UPDATE ON tool_call_resolutions
BEGIN
	SELECT RAISE(ABORT, 'tool_call_resolutions table is immutable');
END;

CREATE TRIGGER tool_call_resolutions_delete_prevented BEFORE DELETE ON tool_call_resolutions
BEGIN
	SELECT RAISE(ABORT, 'tool_call_resolutions table is immutable');
END;
