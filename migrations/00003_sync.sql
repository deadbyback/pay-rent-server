-- +goose Up
-- Synchronizable data and access to it. See docs/schema-draft.sql and
-- pay-rent docs/BACKEND.md §6–7, ADR-0012.
--
-- Differences from the draft:
--   * decimals are plain numeric, not numeric(14,4): the app stores decimal
--     strings and a closed statement must come back exactly as it was sent;
--   * photo_objects, invites, consents and the published/confirmed columns
--     of stage 4 come with the features that use them;
--   * the push code checks references itself and reports a bad row instead of
--     failing the batch; the foreign keys are the last line of defence;
--   * no foreign key from statement_lines to readings (a merged reading
--     stays only as a tombstone) and none on meters.replaced_by_id (the
--     replacement may arrive later in the same batch).

CREATE TABLE properties (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL CHECK (property_id = id),
  version         bigint NOT NULL,
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  address         text,
  region_code     text,
  city            text,
  area_m2         numeric,
  residents       int NOT NULL DEFAULT 1 CHECK (residents >= 0),
  currency        char(3) NOT NULL DEFAULT 'UAH',
  -- How the owner relates to the property (own, tenant, landlord). BACKEND.md
  -- §6.3 keeps it out of the server; until members exist (stage 4) it is the
  -- only way a second phone of the same account learns it.
  role            text NOT NULL DEFAULT 'own' CHECK (role IN ('own', 'tenant', 'landlord')),
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX properties_pull ON properties (property_id, version);

-- Who may see and write a property. Stage 3 has only owners.
CREATE TABLE property_members (
  property_id  uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  user_id      uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  role         text NOT NULL CHECK (role IN ('owner', 'family', 'landlord', 'tenant')),
  invited_by   uuid REFERENCES users ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  removed_at   timestamptz,
  PRIMARY KEY (property_id, user_id)
);
CREATE INDEX property_members_user ON property_members (user_id) WHERE removed_at IS NULL;
CREATE UNIQUE INDEX property_members_one_owner ON property_members (property_id)
  WHERE role = 'owner' AND removed_at IS NULL;

-- Version counter of a property (BACKEND.md §7.2).
CREATE TABLE property_clocks (
  property_id  uuid PRIMARY KEY REFERENCES properties ON DELETE CASCADE,
  version      bigint NOT NULL DEFAULT 0
);

CREATE TABLE photos (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  sha256          char(64) NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  taken_at        timestamptz NOT NULL,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX photos_pull ON photos (property_id, version);

CREATE TABLE meters (
  id                  uuid PRIMARY KEY,
  property_id         uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version             bigint NOT NULL,
  type                text NOT NULL CHECK (type IN ('cold_water', 'hot_water', 'electricity', 'gas', 'heat')),
  unit                text NOT NULL,
  serial              text,
  digits              int NOT NULL CHECK (digits BETWEEN 1 AND 12),
  fraction_digits     int NOT NULL DEFAULT 0 CHECK (fraction_digits BETWEEN 0 AND 6),
  installed_at        timestamptz NOT NULL,
  initial_value       numeric NOT NULL,
  initial_value_night numeric,
  initial_photo_id    uuid REFERENCES photos,
  replaced_by_id      uuid,
  supplier_id         text,
  supplier_name       text,
  supplier_account    text,
  supplier_link       text,
  submit_from_day     int,
  submit_to_day       int,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  deleted_at          timestamptz,
  updated_by          uuid,
  updated_session     uuid
);
CREATE INDEX meters_pull ON meters (property_id, version);

CREATE TABLE meter_schemes (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  meter_id        uuid NOT NULL REFERENCES meters,
  scheme          text NOT NULL CHECK (scheme IN ('single', 'day_night')),
  valid_from      timestamptz NOT NULL,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX meter_schemes_pull ON meter_schemes (property_id, version);
CREATE UNIQUE INDEX meter_schemes_natural ON meter_schemes (meter_id, valid_from) WHERE deleted_at IS NULL;

CREATE TABLE readings (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  meter_id        uuid NOT NULL REFERENCES meters,
  taken_at        timestamptz NOT NULL,
  value           numeric NOT NULL,
  value_night     numeric,
  source          text NOT NULL CHECK (source IN ('manual', 'ocr', 'ocr_edited')),
  photo_id        uuid REFERENCES photos,
  note            text,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX readings_pull ON readings (property_id, version);
-- One reading a day per meter; a duplicate from another device is settled by
-- last write wins (BACKEND.md §7.5).
CREATE UNIQUE INDEX readings_natural ON readings (meter_id, taken_at) WHERE deleted_at IS NULL;

CREATE TABLE charges (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  kind            text NOT NULL CHECK (kind IN ('per_unit', 'per_area', 'fixed', 'per_person', 'per_capacity')),
  meter_id        uuid REFERENCES meters,
  zone            text NOT NULL DEFAULT 'any' CHECK (zone IN ('day', 'night', 'any')),
  title           text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
  annual_capacity numeric,
  active_months   int NOT NULL DEFAULT 4095 CHECK (active_months BETWEEN 0 AND 4095),
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX charges_pull ON charges (property_id, version);

CREATE TABLE tariff_rates (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  charge_id       uuid NOT NULL REFERENCES charges,
  price           numeric NOT NULL,
  valid_from      timestamptz NOT NULL,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX tariff_rates_pull ON tariff_rates (property_id, version);
CREATE UNIQUE INDEX tariff_rates_natural ON tariff_rates (charge_id, valid_from) WHERE deleted_at IS NULL;

CREATE TABLE statements (
  id              uuid PRIMARY KEY,          -- UUID v5 of property_id/period, BACKEND.md §7.5
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  period          char(7) NOT NULL CHECK (period ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
  status          text NOT NULL CHECK (status IN ('draft', 'closed')),
  total_minor     bigint,
  closed_at       timestamptz,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid,
  UNIQUE (property_id, period)
);
CREATE INDEX statements_pull ON statements (property_id, version);

CREATE TABLE statement_lines (
  id                uuid PRIMARY KEY,
  property_id       uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version           bigint NOT NULL,
  statement_id      uuid NOT NULL REFERENCES statements,
  charge_id         uuid NOT NULL REFERENCES charges,
  position          int NOT NULL DEFAULT 0,
  title             text NOT NULL,
  kind              text NOT NULL CHECK (kind IN ('per_unit', 'per_area', 'fixed', 'per_person', 'per_capacity')),
  unit              text NOT NULL,
  meter_id          uuid,
  quantity          numeric,
  unit_price        numeric,
  amount_minor      bigint,
  prev_value        numeric,
  curr_value        numeric,
  prev_reading_id   uuid,
  curr_reading_id   uuid,
  adjustment_minor  bigint NOT NULL DEFAULT 0,
  comment           text,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  deleted_at        timestamptz,
  updated_by        uuid,
  updated_session   uuid
);
CREATE INDEX statement_lines_pull ON statement_lines (property_id, version);
CREATE INDEX statement_lines_statement ON statement_lines (statement_id);

CREATE TABLE payments (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  statement_id    uuid NOT NULL REFERENCES statements,
  paid_at         timestamptz NOT NULL,
  amount_minor    bigint NOT NULL CHECK (amount_minor > 0),
  note            text,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX payments_pull ON payments (property_id, version);
CREATE INDEX payments_statement ON payments (statement_id);

CREATE TABLE reminders (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  type            text NOT NULL CHECK (type IN ('readings', 'payment')),
  day_of_month    int NOT NULL CHECK (day_of_month BETWEEN 1 AND 28),
  time_minutes    int NOT NULL CHECK (time_minutes BETWEEN 0 AND 1439),
  enabled         boolean NOT NULL,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX reminders_pull ON reminders (property_id, version);

CREATE TABLE submissions (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  meter_id        uuid NOT NULL REFERENCES meters,
  reading_id      uuid NOT NULL REFERENCES readings,
  submitted_at    timestamptz NOT NULL,
  channel         text,
  confirmation    text,
  photo_id        uuid REFERENCES photos,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX submissions_pull ON submissions (property_id, version);

-- +goose Down
DROP TABLE submissions;
DROP TABLE reminders;
DROP TABLE payments;
DROP TABLE statement_lines;
DROP TABLE statements;
DROP TABLE tariff_rates;
DROP TABLE charges;
DROP TABLE readings;
DROP TABLE meter_schemes;
DROP TABLE meters;
DROP TABLE photos;
DROP TABLE property_clocks;
DROP TABLE property_members;
DROP TABLE properties;
