-- Apparens — черновик схемы PostgreSQL 18 для сервера (этап 3, с заделом под этап 4).
-- Это проект, а не миграция: при реализации разбивается на goose-миграции в репозитории pay-rent-server (migrations/); после этого истина — там.
-- Правила — в pay-rent docs/BACKEND.md §6–7 (https://github.com/deadbyback/pay-rent/blob/main/docs/BACKEND.md).

-- ───────────────────────── Аккаунты ─────────────────────────

CREATE TABLE users (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  email        text NOT NULL,
  locale       text NOT NULL DEFAULT 'en' CHECK (locale IN ('en', 'uk', 'ru')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  deleted_at   timestamptz,                 -- деактивирован пользователем
  purge_after  timestamptz                  -- когда задача удалит всё окончательно
);
CREATE UNIQUE INDEX users_email ON users (lower(email)) WHERE deleted_at IS NULL;

CREATE TABLE auth_identities (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id     uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  provider    text NOT NULL CHECK (provider IN ('email', 'google', 'apple')),
  subject     text NOT NULL,                -- email или sub провайдера
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, subject)
);

CREATE TABLE email_codes (
  email       text PRIMARY KEY,             -- нормализованный; новый код заменяет старый
  code_hash   bytea NOT NULL,               -- HMAC-SHA256(secret, code)
  expires_at  timestamptz NOT NULL,
  attempts    smallint NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id             uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  refresh_hash        bytea NOT NULL UNIQUE,
  prev_refresh_hash   bytea,                -- повтор старого refresh = утечка, сессия отзывается
  device_name         text,
  platform            text NOT NULL CHECK (platform IN ('android', 'ios', 'web')),
  app_version         text,
  schema_version      int,
  created_at          timestamptz NOT NULL DEFAULT now(),
  last_seen_at        timestamptz NOT NULL DEFAULT now(),
  expires_at          timestamptz NOT NULL,
  revoked_at          timestamptz
);
CREATE INDEX sessions_user ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE consents (
  user_id      uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  kind         text NOT NULL CHECK (kind IN ('cloud', 'privacy_policy')),
  text_version text NOT NULL,
  granted_at   timestamptz NOT NULL DEFAULT now(),
  revoked_at   timestamptz,
  PRIMARY KEY (user_id, kind, text_version)
);

-- ───────────────────────── Доступ к жилью ─────────────────────────

CREATE TABLE property_members (
  property_id  uuid NOT NULL,              -- FK на properties ниже
  user_id      uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  role         text NOT NULL CHECK (role IN ('owner', 'family', 'landlord', 'tenant')),
  invited_by   uuid REFERENCES users ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  removed_at   timestamptz,                -- доступ отозван; pull отдаёт жильё в revoked
  PRIMARY KEY (property_id, user_id)
);
CREATE INDEX property_members_user ON property_members (user_id) WHERE removed_at IS NULL;
-- ровно один owner на жильё
CREATE UNIQUE INDEX property_members_one_owner ON property_members (property_id)
  WHERE role = 'owner' AND removed_at IS NULL;

-- Счётчик версий жилья: UPDATE ... RETURNING version в начале каждой push-транзакции.
CREATE TABLE property_clocks (
  property_id  uuid PRIMARY KEY,
  version      bigint NOT NULL DEFAULT 0
);

-- Этап 4.
CREATE TABLE invites (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  property_id  uuid NOT NULL,
  role         text NOT NULL CHECK (role IN ('family', 'landlord', 'tenant')),
  code_hash    bytea NOT NULL UNIQUE,       -- код 8 символов Crockford base32, хранится хешем
  created_by   uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  created_at   timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,        -- 7 дней
  redeemed_by  uuid REFERENCES users ON DELETE SET NULL,
  redeemed_at  timestamptz,
  revoked_at   timestamptz
);

-- ───────────────────────── Синхронизируемые таблицы ─────────────────────────
-- Общие колонки каждой таблицы:
--   id               uuid PK (UUID v7 с клиента)
--   property_id      uuid NOT NULL (денормализовано, заполняет сервер)
--   version          bigint NOT NULL (property_clocks.version транзакции записи)
--   created_at, updated_at, deleted_at  timestamptz (значения клиента)
--   updated_by       uuid, updated_session uuid
-- Индекс (property_id, version) в каждой таблице — для pull.

CREATE TABLE properties (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL GENERATED ALWAYS AS (id) STORED,
  version         bigint NOT NULL,
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  address         text,
  region_code     text,
  city            text,
  area_m2         numeric(10, 2),
  residents       int NOT NULL DEFAULT 1,
  currency        char(3) NOT NULL DEFAULT 'UAH',
  -- role клиента не хранится: отношение пользователя к жилью — в property_members
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX properties_pull ON properties (property_id, version);

ALTER TABLE property_members ADD FOREIGN KEY (property_id) REFERENCES properties ON DELETE CASCADE;
ALTER TABLE property_clocks  ADD FOREIGN KEY (property_id) REFERENCES properties ON DELETE CASCADE;
ALTER TABLE invites          ADD FOREIGN KEY (property_id) REFERENCES properties ON DELETE CASCADE;

CREATE TABLE meters (
  id                  uuid PRIMARY KEY,
  property_id         uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version             bigint NOT NULL,
  type                text NOT NULL CHECK (type IN ('cold_water', 'hot_water', 'electricity', 'gas', 'heat')),
  unit                text NOT NULL,
  serial              text,
  digits              int NOT NULL,
  fraction_digits     int NOT NULL DEFAULT 0,
  installed_at        timestamptz NOT NULL,
  initial_value       numeric(14, 4) NOT NULL,
  initial_value_night numeric(14, 4),
  replaced_by_id      uuid REFERENCES meters,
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

CREATE TABLE photos (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  sha256          char(64) NOT NULL,
  taken_at        timestamptz NOT NULL,
  -- path клиента не хранится: он свой на каждом телефоне
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX photos_pull ON photos (property_id, version);

CREATE TABLE photo_objects (
  photo_id      uuid PRIMARY KEY REFERENCES photos ON DELETE CASCADE,
  object_key    text NOT NULL UNIQUE,       -- photos/{property_id}/{photo_id}.jpg
  size_bytes    bigint,
  state         text NOT NULL CHECK (state IN ('pending', 'uploaded', 'verified', 'mismatch')),
  owner_user_id uuid NOT NULL REFERENCES users, -- чья квота
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE readings (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  meter_id        uuid NOT NULL REFERENCES meters,
  taken_at        timestamptz NOT NULL,      -- день съёмки, нормализованный клиентом до начала дня
  value           numeric(14, 4) NOT NULL,
  value_night     numeric(14, 4),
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
-- одно показание в день на счётчик; дубликат с другого устройства разрешается по LWW (BACKEND.md §7.5)
CREATE UNIQUE INDEX readings_natural ON readings (meter_id, taken_at) WHERE deleted_at IS NULL;

CREATE TABLE charges (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  kind            text NOT NULL CHECK (kind IN ('per_unit', 'per_area', 'fixed', 'per_person', 'per_capacity')),
  meter_id        uuid REFERENCES meters,
  zone            text NOT NULL DEFAULT 'any' CHECK (zone IN ('day', 'night', 'any')),
  title           text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
  annual_capacity numeric(14, 4),
  active_months   int NOT NULL DEFAULT 4095,  -- битовая маска месяцев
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
  price           numeric(14, 4) NOT NULL,   -- до 4 знаков, как Decimal TEXT на клиенте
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
  id              uuid PRIMARY KEY,          -- UUID v5(property_id, period), BACKEND.md §7.5
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  period          char(7) NOT NULL,          -- YYYY-MM
  status          text NOT NULL CHECK (status IN ('draft', 'closed', 'paid')),
  total_minor     bigint,
  closed_at       timestamptz,
  published_at    timestamptz,               -- этап 4: видна арендодателю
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
  kind              text NOT NULL,
  unit              text NOT NULL,
  meter_id          uuid,
  quantity          numeric(14, 4),
  unit_price        numeric(14, 4),
  amount_minor      bigint,
  prev_value        numeric(14, 4),
  curr_value        numeric(14, 4),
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

-- Новая таблица (клиент получает её до синхронизации, BACKEND.md §6.4).
CREATE TABLE payments (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  statement_id    uuid NOT NULL REFERENCES statements,
  paid_at         timestamptz NOT NULL,
  amount_minor    bigint NOT NULL CHECK (amount_minor > 0),
  note            text,
  confirmed_by    uuid REFERENCES users ON DELETE SET NULL,  -- этап 4: арендодатель подтвердил
  confirmed_at    timestamptz,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  deleted_at      timestamptz,
  updated_by      uuid,
  updated_session uuid
);
CREATE INDEX payments_pull ON payments (property_id, version);

CREATE TABLE reminders (
  id              uuid PRIMARY KEY,
  property_id     uuid NOT NULL REFERENCES properties ON DELETE CASCADE,
  version         bigint NOT NULL,
  type            text NOT NULL CHECK (type IN ('readings', 'payment')),
  day_of_month    int NOT NULL CHECK (day_of_month BETWEEN -2 AND 28 AND day_of_month <> 0), -- -1, -2: last day, day before it (migration 00004)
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

-- ───────────────────────── Биллинг ─────────────────────────

CREATE TABLE subscriptions (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id         uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  plan            text NOT NULL CHECK (plan IN ('plus', 'landlord')),
  extra_properties int NOT NULL DEFAULT 0,
  source          text NOT NULL CHECK (source IN ('play', 'mono', 'wayforpay', 'manual')),
  external_id     text NOT NULL,             -- purchase token Play или id у провайдера
  product_id      text,
  state           text NOT NULL CHECK (state IN ('active', 'grace', 'on_hold', 'canceled', 'expired', 'refunded')),
  started_at      timestamptz NOT NULL,
  expires_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (source, external_id)
);
CREATE INDEX subscriptions_user ON subscriptions (user_id);

-- ───────────────────────── Датасет распознавания ─────────────────────────
-- Не связан с users: только случайный contributor_id, который знает телефон.

CREATE TABLE dataset_samples (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  contributor_id  uuid NOT NULL,
  object_key      text NOT NULL UNIQUE,      -- dataset/{id}/digits.jpg + sample.json
  meter_type      text NOT NULL,
  digits          int NOT NULL,
  fraction_digits int NOT NULL,
  confirmed_value numeric(14, 4) NOT NULL,
  source          text NOT NULL,
  consent_version text NOT NULL,
  app_version     text,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX dataset_samples_contributor ON dataset_samples (contributor_id);
