-- Cache figures beside an attempt's prompt and completion counts (v25 delta,
-- section 5 "Journal"): the cache-read and cache-write tokens of an attempt and
-- of each of its sends. Null when the figure is absent; existing rows are null.

ALTER TABLE attempts ADD COLUMN usage_cache_read INTEGER;
ALTER TABLE attempts ADD COLUMN usage_cache_write INTEGER;
ALTER TABLE attempt_dispatches ADD COLUMN usage_cache_read INTEGER;
ALTER TABLE attempt_dispatches ADD COLUMN usage_cache_write INTEGER;
