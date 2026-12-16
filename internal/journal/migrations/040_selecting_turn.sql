-- The selecting turn (v11 delta, sections 3 and 4). A turn created by a
-- selected submit begins in the non-terminal state `selecting`, with no
-- preset, and leaves it for a chosen preset or a terminal state.
--
-- began_selecting marks such a turn for good. The turn is selecting while it
-- has begun selecting, has no terminal state and has no selection record; it
-- ended while selecting when it has begun, has no selection record and has a
-- terminal state. selection_candidates is the evaluation of the candidates
-- made at creation, as JSON. Both are NULL/0 for every other turn and
-- immutable.
ALTER TABLE turns ADD COLUMN began_selecting INTEGER NOT NULL DEFAULT 0 CHECK (began_selecting IN (0, 1));
ALTER TABLE turns ADD COLUMN selection_candidates TEXT;

CREATE TRIGGER turns_began_selecting_immutable BEFORE UPDATE OF began_selecting ON turns
WHEN OLD.began_selecting = 1 AND NEW.began_selecting <> 1
BEGIN
	SELECT RAISE(ABORT, 'turns.began_selecting is immutable');
END;

CREATE TRIGGER turns_selection_candidates_immutable BEFORE UPDATE OF selection_candidates ON turns
WHEN OLD.selection_candidates IS NOT NULL AND NEW.selection_candidates IS NOT OLD.selection_candidates
BEGIN
	SELECT RAISE(ABORT, 'turns.selection_candidates is immutable');
END;

-- The selection record: what was chosen, by whom, among what. One row per
-- turn, written in the transaction that takes the turn out of selecting and
-- never changed. reason_sha256 is the content-store reference of the
-- selector's reason; the text is not kept here.
CREATE TABLE turn_selections (
	turn_id TEXT PRIMARY KEY,
	preset TEXT NOT NULL,
	by TEXT NOT NULL CHECK (by IN ('selector', 'only_candidate', 'fallback')),
	cause TEXT,
	offered TEXT NOT NULL,
	excluded TEXT NOT NULL,
	fallback TEXT NOT NULL,
	context TEXT NOT NULL,
	context_sent TEXT NOT NULL,
	attempt_id TEXT,
	reason_sha256 TEXT,
	selected_at TEXT NOT NULL,
	FOREIGN KEY (turn_id) REFERENCES turns(id)
);

CREATE TRIGGER turn_selections_no_update BEFORE UPDATE ON turn_selections
BEGIN
	SELECT RAISE(ABORT, 'turn_selections rows are immutable');
END;

CREATE TRIGGER turn_selections_no_delete BEFORE DELETE ON turn_selections
BEGIN
	SELECT RAISE(ABORT, 'turn_selections rows are immutable');
END;

-- The record is written before any participant attempt of the turn: while a
-- turn that began selecting has no selection record, the only attempts it may
-- have are the selector's.
CREATE TRIGGER attempts_selection_first BEFORE INSERT ON attempts
WHEN NEW.phase <> 'selector' AND NEW.turn_id IS NOT NULL
	AND EXISTS (SELECT 1 FROM turns t WHERE t.id = NEW.turn_id AND t.began_selecting = 1)
	AND NOT EXISTS (SELECT 1 FROM turn_selections s WHERE s.turn_id = NEW.turn_id)
BEGIN
	SELECT RAISE(ABORT, 'no participant attempt before the turn has a selection record');
END;
