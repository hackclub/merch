-- +goose Up
-- Staff can ask for more of an item than anyone else (Zach, 2026-12-01: staff
-- should be able to request 400 Mini-Magazines, where everyone else gets 200).
-- Set on the admin Items tab; NULL = the same as max_per_request.
ALTER TABLE items ADD COLUMN staff_max_per_request INT
    CHECK (staff_max_per_request IS NULL OR staff_max_per_request >= max_per_request);

-- The starting value; it's data from here on, changed on the admin Items tab.
UPDATE items SET staff_max_per_request = 400
WHERE sku = 'Pri/Bok/Mini25/1st' AND max_per_request <= 400;

-- +goose Down
ALTER TABLE items DROP COLUMN staff_max_per_request;
