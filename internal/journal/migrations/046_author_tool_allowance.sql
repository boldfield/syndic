-- The allowance figure of a completed author tool account (v18 delta, change
-- C6): allowance is 'exhausted' when the author was limited by its allowance
-- in the loop that produced the candidate and 'not-exhausted' otherwise. Rows
-- written before this migration have no value (NULL) and are read as
-- not-exhausted. No other column, table or row is touched, and the table's
-- UPDATE and DELETE triggers stay in force.

ALTER TABLE author_tool_figures ADD COLUMN allowance TEXT CHECK (allowance IS NULL OR allowance IN ('exhausted', 'not-exhausted'));
