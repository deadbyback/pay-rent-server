-- +goose Up
-- A reminder can fall on the last day of the month (-1) or the day before it
-- (-2): the app lets the user pick them, since the 29th to the 31st don't
-- exist in every month. 0 stays out.
ALTER TABLE reminders DROP CONSTRAINT reminders_day_of_month_check;
ALTER TABLE reminders ADD CONSTRAINT reminders_day_of_month_check
  CHECK (day_of_month BETWEEN -2 AND 28 AND day_of_month <> 0);

-- +goose Down
UPDATE reminders SET day_of_month = 28 WHERE day_of_month < 0;
ALTER TABLE reminders DROP CONSTRAINT reminders_day_of_month_check;
ALTER TABLE reminders ADD CONSTRAINT reminders_day_of_month_check
  CHECK (day_of_month BETWEEN 1 AND 28);
