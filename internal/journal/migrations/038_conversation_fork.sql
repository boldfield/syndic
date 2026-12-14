-- A conversation made by a request (v24 delta, section 3 "In the journal"):
-- fork_turn_id is the fork point (null for a root), creation_id the client's
-- id of the creation (null for a conversation made by a submit; unique where
-- not null) and creation_hash the hash of the request's three members. Existing
-- rows have all three null. Nothing is copied: a child's inherited turns are the
-- parent's rows. The three columns are immutable once the row exists.

ALTER TABLE conversations ADD COLUMN fork_turn_id TEXT;
ALTER TABLE conversations ADD COLUMN creation_id TEXT;
ALTER TABLE conversations ADD COLUMN creation_hash TEXT;

CREATE UNIQUE INDEX conversations_creation_id ON conversations(creation_id) WHERE creation_id IS NOT NULL;

CREATE TRIGGER conversations_creation_immutable BEFORE UPDATE OF fork_turn_id, creation_id, creation_hash ON conversations
BEGIN
	SELECT RAISE(ABORT, 'conversations.fork_turn_id, creation_id and creation_hash are immutable');
END;
