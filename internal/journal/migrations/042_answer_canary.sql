-- Answer canary (v27 delta, section 5, "In the journal"): one row for a turn
-- that became terminal file-tainted with an answer the history document
-- carries, written in the transaction that made it terminal, never updated or
-- deleted. runs is a JSON array of [offset, length] pairs in the answer's
-- bytes, [] for an answer with no kept byte; found is a JSON array of the found
-- bytes, each a base64 string, [] where there are none. recorded_at is RFC3339
-- UTC. No existing row is touched: a turn that became terminal before this
-- migration has no row.

CREATE TABLE answer_canary (
	turn_id TEXT PRIMARY KEY REFERENCES turns(id),
	runs TEXT NOT NULL,
	found TEXT NOT NULL,
	recorded_at TEXT NOT NULL
);

CREATE TRIGGER answer_canary_update_prevented BEFORE UPDATE ON answer_canary
BEGIN
	SELECT RAISE(ABORT, 'answer_canary table is immutable');
END;

CREATE TRIGGER answer_canary_delete_prevented BEFORE DELETE ON answer_canary
BEGIN
	SELECT RAISE(ABORT, 'answer_canary table is immutable');
END;
