-- The workspace view of a local MCP call (v9 delta section 6, "The workspace
-- copy"). A local server with workspace = "scratch" is served by an instance
-- started on a read-only copy of the workspace; v7's three view values of
-- that copy are recorded on every call the instance serves. They are set
-- together or not at all: a call to any other server has none.

ALTER TABLE mcp_calls ADD COLUMN snapshot_version INTEGER CHECK (snapshot_version IS NULL OR snapshot_version >= 0);
ALTER TABLE mcp_calls ADD COLUMN overlay_sha256 TEXT;
ALTER TABLE mcp_calls ADD COLUMN modes_sha256 TEXT;
