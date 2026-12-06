-- Health rows (v10 delta section 4): one row per {endpoint_name, model}; model
-- '*' is the endpoint row. Rows are created when first needed and never
-- deleted, so a generation is never reused. generation comes from the single
-- health_counter, which only rises; every change of state takes a new value.
-- since, next_check are RFC3339 UTC ('' when unset); last_result is JSON.

CREATE TABLE health_counter (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last INTEGER NOT NULL
);

INSERT INTO health_counter (id, last) VALUES (1, 0);

CREATE TABLE member_health (
	endpoint_name TEXT NOT NULL,
	model TEXT NOT NULL,
	state TEXT NOT NULL DEFAULT 'healthy' CHECK (state IN ('healthy', 'suspended', 'trial')),
	cause TEXT NOT NULL DEFAULT '',
	streak INTEGER NOT NULL DEFAULT 0,
	since TEXT NOT NULL DEFAULT '',
	check_interval INTEGER NOT NULL DEFAULT 0,
	next_check TEXT NOT NULL DEFAULT '',
	generation INTEGER NOT NULL,
	trial_owner TEXT NOT NULL DEFAULT '',
	last_result TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (endpoint_name, model)
);
