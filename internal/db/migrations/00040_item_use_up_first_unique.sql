-- +goose Up
-- Each item can be used up before at most one newer item, so fallback chains
-- are strictly linear (no forks).
CREATE UNIQUE INDEX items_use_up_first_unique ON items (use_up_first) WHERE use_up_first IS NOT NULL;

-- +goose Down
DROP INDEX items_use_up_first_unique;
