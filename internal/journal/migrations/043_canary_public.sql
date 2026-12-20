-- A web call's result gains canary_public (v27 delta, section 6, "Journal"):
-- 1 when check 1 passed some URL or query of the call by the public set. The
-- column may be null and has no default: every row written before this
-- migration stays null and reads back with the member absent. It is added in
-- place, so the append-only trigger of tool_results stays.

ALTER TABLE tool_results ADD COLUMN canary_public INTEGER CHECK (canary_public IS NULL OR canary_public = 1);
