-- The by-index mark on a recorded provider-name mapping (v13 delta, "MCP tools
-- by index", T1): by_index is 1 for a tool the participant was offered by
-- index (a deferred tool) and 0 for one offered directly. Rows written before
-- this migration read as not by index, including any written for a deferred
-- tool between the by-index work landing and this migration: the mark was not
-- stored on those rows and this migration does not backfill it. No other
-- column, table or row is touched, and the table's UPDATE and DELETE triggers
-- stay in force.

ALTER TABLE mcp_provider_names ADD COLUMN by_index INTEGER NOT NULL DEFAULT 0 CHECK (by_index IN (0, 1));
