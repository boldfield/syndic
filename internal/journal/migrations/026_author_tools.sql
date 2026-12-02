-- The author's tool account (v5 addendum 1 sections 2, 4 and 6). One row per
-- turn and round holds the author's participant id, the display state and the
-- offered and withheld lists as built at the round's first author request, as
-- JSON arrays. Later withdrawals and the figures of the frozen candidate are
-- rows of their own. All three tables are append-only. A turn journaled
-- before this migration has no row and reads as having no account.

CREATE TABLE author_tool_accounts (
	turn_id TEXT NOT NULL REFERENCES turns(id),
	round INTEGER NOT NULL CHECK (round >= 0),
	participant TEXT NOT NULL CHECK (participant <> ''),
	line TEXT NOT NULL CHECK (line IN ('withheld', 'nothing_withheld', 'none')),
	offered TEXT NOT NULL CHECK (json_valid(offered) AND json_type(offered) = 'array'),
	withheld TEXT NOT NULL CHECK (json_valid(withheld) AND json_type(withheld) = 'array'),
	recorded_at TEXT NOT NULL,
	PRIMARY KEY (turn_id, round)
);

CREATE TRIGGER author_tool_accounts_update_prevented BEFORE UPDATE ON author_tool_accounts
BEGIN
	SELECT RAISE(ABORT, 'author_tool_accounts table is immutable');
END;

CREATE TRIGGER author_tool_accounts_delete_prevented BEFORE DELETE ON author_tool_accounts
BEGIN
	SELECT RAISE(ABORT, 'author_tool_accounts table is immutable');
END;

CREATE TABLE author_tool_withdrawals (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	turn_id TEXT NOT NULL,
	round INTEGER NOT NULL,
	tool_name TEXT NOT NULL CHECK (tool_name <> ''),
	reason TEXT NOT NULL,
	recorded_at TEXT NOT NULL,
	FOREIGN KEY (turn_id, round) REFERENCES author_tool_accounts(turn_id, round),
	UNIQUE (turn_id, round, tool_name)
);

CREATE TRIGGER author_tool_withdrawals_update_prevented BEFORE UPDATE ON author_tool_withdrawals
BEGIN
	SELECT RAISE(ABORT, 'author_tool_withdrawals table is immutable');
END;

CREATE TRIGGER author_tool_withdrawals_delete_prevented BEFORE DELETE ON author_tool_withdrawals
BEGIN
	SELECT RAISE(ABORT, 'author_tool_withdrawals table is immutable');
END;

CREATE TABLE author_tool_figures (
	turn_id TEXT NOT NULL,
	round INTEGER NOT NULL,
	calls INTEGER NOT NULL CHECK (calls >= 0),
	bound INTEGER NOT NULL CHECK (bound >= 0),
	call_limit TEXT NOT NULL CHECK (call_limit IN ('reached', 'not-reached')),
	recorded_at TEXT NOT NULL,
	PRIMARY KEY (turn_id, round),
	FOREIGN KEY (turn_id, round) REFERENCES author_tool_accounts(turn_id, round)
);

CREATE TRIGGER author_tool_figures_update_prevented BEFORE UPDATE ON author_tool_figures
BEGIN
	SELECT RAISE(ABORT, 'author_tool_figures table is immutable');
END;

CREATE TRIGGER author_tool_figures_delete_prevented BEFORE DELETE ON author_tool_figures
BEGIN
	SELECT RAISE(ABORT, 'author_tool_figures table is immutable');
END;
