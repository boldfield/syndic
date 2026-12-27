-- The allowance figure of a completed author tool account (v18 delta, change
-- C6): 'exhausted' when the author was limited by allowance in the loop that
-- produced the candidate, 'not-exhausted' otherwise. Rows written before this
-- migration are null: the figure was not recorded for them and this migration
-- does not backfill it. No other column, table or row is touched, and the
-- table's UPDATE and DELETE triggers stay in force.

ALTER TABLE author_tool_figures ADD COLUMN allowance TEXT CHECK (allowance IS NULL OR allowance IN ('exhausted', 'not-exhausted'));
