-- +goose Up
-- When the refresh token was last rotated: a retired token presented within
-- 60 seconds is a retry after a lost response, later it is a leak.
ALTER TABLE sessions ADD COLUMN rotated_at timestamptz;

-- +goose Down
ALTER TABLE sessions DROP COLUMN rotated_at;
