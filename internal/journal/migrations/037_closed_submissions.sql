-- A closed submission_id (v24 delta, section 2 "Closing", "In the journal"):
-- the client asked that the id never be admitted. Rows are never updated or
-- deleted. The migration touches no other table or row.

CREATE TABLE closed_submissions (
	submission_id TEXT PRIMARY KEY,
	closed_at TEXT NOT NULL
);

CREATE TRIGGER closed_submissions_no_update BEFORE UPDATE ON closed_submissions
BEGIN
	SELECT RAISE(ABORT, 'closed_submissions rows are never updated');
END;

CREATE TRIGGER closed_submissions_no_delete BEFORE DELETE ON closed_submissions
BEGIN
	SELECT RAISE(ABORT, 'closed_submissions rows are never deleted');
END;
