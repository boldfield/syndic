-- Cooldowns (v10 delta section 3): the time before which nothing is sent to a
-- rate-limit scope. One row for each distinct (scope_key, identity, model);
-- model is '*' for a whole-scope record. Rows are combined only when read.
-- not_before is RFC3339 UTC; for an unbounded row it is the observation time
-- and unbounded = 1 makes it outlast every bounded one.

CREATE TABLE cooldowns (
	scope_key TEXT NOT NULL,
	identity TEXT NOT NULL,
	model TEXT NOT NULL,
	not_before TEXT NOT NULL,
	unbounded BOOLEAN NOT NULL DEFAULT 0,
	cause TEXT NOT NULL DEFAULT '',
	observed_at TEXT NOT NULL,
	PRIMARY KEY (scope_key, identity, model)
);

CREATE INDEX cooldowns_identity ON cooldowns(identity);
