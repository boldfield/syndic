-- Excusals (v10 delta section 5): a reviewer left out of one round of a turn
-- for an operational cause. attempt_id is the attempt the excusal concerns,
-- NULL when none was created. position is the reviewer's place in the
-- roster, which orders the excusals of a round. A row is written once and never changed.

CREATE TABLE turn_excusals (
	turn_id TEXT NOT NULL REFERENCES turns(id),
	round INTEGER NOT NULL,
	participant TEXT NOT NULL,
	cause TEXT NOT NULL,
	attempt_id TEXT REFERENCES attempts(id),
	position INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (turn_id, round, participant)
);

CREATE TRIGGER turn_excusals_update_prevented BEFORE UPDATE ON turn_excusals
BEGIN
	SELECT RAISE(ABORT, 'turn_excusals table is immutable');
END;

CREATE TRIGGER turn_excusals_delete_prevented BEFORE DELETE ON turn_excusals
BEGIN
	SELECT RAISE(ABORT, 'turn_excusals table is immutable');
END;
