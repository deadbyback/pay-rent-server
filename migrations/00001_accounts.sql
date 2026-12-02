-- +goose Up
-- Accounts, sign-in identities, one-time email codes and device sessions.
-- See docs/schema-draft.sql and pay-rent docs/BACKEND.md §5–6.

CREATE TABLE users (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  email        text NOT NULL,
  locale       text NOT NULL DEFAULT 'en' CHECK (locale IN ('en', 'uk', 'ru')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  deleted_at   timestamptz,
  purge_after  timestamptz
);
CREATE UNIQUE INDEX users_email ON users (lower(email)) WHERE deleted_at IS NULL;

CREATE TABLE auth_identities (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id     uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  provider    text NOT NULL CHECK (provider IN ('email', 'google', 'apple')),
  subject     text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, subject)
);
CREATE INDEX auth_identities_user ON auth_identities (user_id);

CREATE TABLE email_codes (
  email       text PRIMARY KEY,
  code_hash   bytea NOT NULL,
  expires_at  timestamptz NOT NULL,
  attempts    smallint NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id             uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  refresh_hash        bytea NOT NULL UNIQUE,
  prev_refresh_hash   bytea,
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

-- +goose Down
DROP TABLE sessions;
DROP TABLE email_codes;
DROP TABLE auth_identities;
DROP TABLE users;
