-- name: UpsertEmailCode :exec
INSERT INTO email_codes (email, code_hash, expires_at)
VALUES (@email, @code_hash, @expires_at)
ON CONFLICT (email) DO UPDATE
SET code_hash = EXCLUDED.code_hash, expires_at = EXCLUDED.expires_at, attempts = 0, created_at = now();

-- name: GetEmailCodeForUpdate :one
SELECT * FROM email_codes WHERE email = @email FOR UPDATE;

-- name: IncrementEmailCodeAttempts :exec
UPDATE email_codes SET attempts = attempts + 1 WHERE email = @email;

-- name: DeleteEmailCode :exec
DELETE FROM email_codes WHERE email = @email;

-- name: DeleteExpiredEmailCodes :execrows
DELETE FROM email_codes WHERE expires_at < now();

-- name: GetUserByIdentity :one
SELECT u.* FROM auth_identities i
JOIN users u ON u.id = i.user_id
WHERE i.provider = @provider AND i.subject = @subject AND u.deleted_at IS NULL;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE lower(email) = lower(@email) AND deleted_at IS NULL;

-- name: GetUser :one
SELECT * FROM users WHERE id = @id AND deleted_at IS NULL;

-- name: CreateUser :one
INSERT INTO users (email, locale) VALUES (@email, @locale) RETURNING *;

-- name: UpdateUserLocale :one
UPDATE users SET locale = @locale WHERE id = @id AND deleted_at IS NULL RETURNING *;

-- name: CreateIdentity :exec
INSERT INTO auth_identities (user_id, provider, subject)
VALUES (@user_id, @provider, @subject)
ON CONFLICT (provider, subject) DO NOTHING;

-- name: ListUserProviders :many
SELECT DISTINCT provider FROM auth_identities WHERE user_id = @user_id ORDER BY provider;

-- name: CreateSession :one
INSERT INTO sessions (user_id, refresh_hash, device_name, platform, app_version, schema_version, expires_at)
VALUES (@user_id, @refresh_hash, @device_name, @platform, @app_version, @schema_version, @expires_at)
RETURNING *;

-- name: GetSessionByRefreshHashForUpdate :one
SELECT * FROM sessions WHERE refresh_hash = @refresh_hash FOR UPDATE;

-- name: GetSessionByPrevRefreshHash :one
SELECT * FROM sessions WHERE prev_refresh_hash = @refresh_hash;

-- name: RotateSessionRefresh :exec
UPDATE sessions
SET prev_refresh_hash = refresh_hash,
    refresh_hash = @new_refresh_hash,
    rotated_at = now(),
    last_seen_at = now(),
    expires_at = @expires_at
WHERE id = @id;

-- name: GetActiveSession :one
SELECT * FROM sessions
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL AND expires_at > now();

-- name: RevokeSession :execrows
UPDATE sessions SET revoked_at = now()
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL;

-- name: ListActiveSessions :many
SELECT * FROM sessions
WHERE user_id = @user_id AND revoked_at IS NULL AND expires_at > now()
ORDER BY last_seen_at DESC;
