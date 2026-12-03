-- The tool room's record (v18 delta section 7). A tool result gains entered,
-- result_limit and limit_source; a command's row gains max_output_bytes_effective.
-- Each column may be null and has no default: a row written before this
-- migration stays null in each and reads back with the member absent. The
-- columns are added in place, so the append-only triggers of tool_results and
-- exec_calls stay and refuse an update or a delete as before.

ALTER TABLE tool_results ADD COLUMN entered INTEGER CHECK (entered IS NULL OR entered IN (0, 1));
ALTER TABLE tool_results ADD COLUMN result_limit INTEGER CHECK (result_limit IS NULL OR result_limit > 0);
ALTER TABLE tool_results ADD COLUMN limit_source TEXT CHECK (limit_source IS NULL OR limit_source IN ('configured', 'allowance'));
ALTER TABLE exec_calls ADD COLUMN max_output_bytes_effective INTEGER CHECK (max_output_bytes_effective IS NULL OR max_output_bytes_effective > 0);
