# pay-rent-server

Сервер приложения [Apparens](https://github.com/deadbyback/pay-rent): аккаунты, синхронизация данных между устройствами, фото-доказательства, права на функции. Приложение работает и без него (local-first), сервер — реплика и транспорт.

Проект и решения: [BACKEND.md](https://github.com/deadbyback/pay-rent/blob/main/docs/BACKEND.md) в репозитории приложения, серверные ADR — в [docs/adr](docs/adr/).

## Состояние

Готово: каркас (HTTP, конфигурация, логи, Sentry, миграции, локальный стек, CI) и вход — email с одноразовым кодом и Google, сессии устройств, JWT access (15 минут) и ротируемый refresh (90 дней) с защитой от повторного использования. Синхронизация строк (push/pull, API 0.3.0) — см. [docs/SYNC.md](docs/SYNC.md). Удаление аккаунта (`DELETE /v1/me`, API 0.4.0) — [docs/ACCOUNT-DELETION.md](docs/ACCOUNT-DELETION.md). Фото — следующий шаг (BACKEND.md §15).

### Как устроен вход

| Эндпоинт | Что делает |
|---|---|
| `POST /v1/auth/email/start` | шлёт 6-значный код (10 минут, 5 попыток); всегда 204, чтобы нельзя было проверить, есть ли аккаунт |
| `POST /v1/auth/email/verify` | вход по коду, первый вход создаёт аккаунт (`is_new_user`) |
| `POST /v1/auth/google` | вход по ID-токену из Credential Manager; аккаунт с тем же email получает привязку Google |
| `POST /v1/auth/refresh` | новая пара токенов; старый refresh позже 60 секунд после ротации = утечка, сессия отзывается |
| `POST /v1/auth/logout`, `GET/PATCH /v1/me`, `GET /v1/me/sessions`, `DELETE /v1/me/sessions/{id}` | выход, профиль, устройства |

### Синхронизация

| Эндпоинт | Что делает |
|---|---|
| `POST /v1/sync/push` | до 500 строк и 1 МиБ; на каждую строку ответ `applied`, `stale`, `duplicate`, `invalid` или `forbidden` |
| `GET /v1/sync/pull` | изменения после курсора по всем жилищам пользователя, `revoked` для потерянного доступа |

Оба требуют `X-Schema-Version` (сейчас не ниже 10, иначе `426 upgrade_required`).

Локально письма не отправляются: при `PAYRENT_MAILER=log` код пишется в лог API (`docker compose logs api`). В проде лог-почта запрещена конфигурацией.

## Стек

Go 1.27 · chi · PostgreSQL 18 (pgx, sqlc, goose) · SeaweedFS (S3 API) · OpenAPI 3.1 + oapi-codegen · JWT (EdDSA) · Docker.

## Запуск локально

Нужны Go 1.27+ (более старый Go сам скачает нужную версию) и Docker.

```sh
# всё в Docker: PostgreSQL, SeaweedFS, миграции, API на http://localhost:8080
docker compose up --build

# или только зависимости в Docker, API через go run
docker compose up -d postgres seaweedfs
export PAYRENT_DATABASE_URL="postgres://payrent:payrent@localhost:5432/payrent?sslmode=disable"
go run ./cmd/api migrate up
go run ./cmd/api serve
```

В PowerShell вместо `export`: `$env:PAYRENT_DATABASE_URL = "postgres://..."`. На Linux/macOS то же самое делают `make deps` и `make run`.

Проверка: `curl localhost:8080/healthz`, `curl localhost:8080/readyz`. S3-шлюз SeaweedFS — `localhost:8333`.

## Команды бинарника

| Команда | Что делает |
|---|---|
| `api serve` | HTTP API |
| `api migrate up` | применить миграции (перед выкладкой новой версии) |
| `api migrate status` | список миграций и их состояние |
| `api version` | версия сборки |
| `api keygen` | новый ключ для `PAYRENT_JWT_SIGNING_KEY` |

## Настройки

Только переменные окружения, пример — [.env.example](.env.example). Секреты в репозиторий не попадают. Где взять ключи для прода (Brevo, Google OAuth, домен) — [docs/PRODUCTION-KEYS.md](docs/PRODUCTION-KEYS.md).

| Переменная | По умолчанию | |
|---|---|---|
| `PAYRENT_ENV` | `local` | `local` или `prod` |
| `PAYRENT_HTTP_ADDR` | `:8080` | |
| `PAYRENT_DATABASE_URL` | — | обязательно |
| `PAYRENT_SENTRY_DSN` | — | ошибки в Sentry (EU), без персональных данных |
| `PAYRENT_SHUTDOWN_TIMEOUT` | `15s` | |
| `PAYRENT_TRUST_PROXY_HEADERS` | `false` | `true` за Caddy: IP клиента из `X-Forwarded-For` (для лимитов) |
| `PAYRENT_JWT_SIGNING_KEY` | временный | ключ подписи access-токенов, 32 байта base64; сгенерировать: `api keygen`. Обязателен в prod |
| `PAYRENT_CODE_SECRET` | dev-значение | секрет HMAC для кодов из писем, от 32 символов в prod |
| `PAYRENT_GOOGLE_CLIENT_IDS` | — | OAuth client ID (web/server), через запятую; пусто — вход через Google выключен |
| `PAYRENT_MAILER` | `log` | `log` (только локально, код в логе) или `brevo` |
| `PAYRENT_MAIL_DAILY_LIMIT` | `250` | потолок писем с кодами в сутки на весь сервер; ставь чуть ниже квоты тарифа почтового провайдера (у бесплатного Brevo 300) |
| `PAYRENT_BREVO_API_KEY`, `PAYRENT_MAIL_FROM`, `PAYRENT_MAIL_FROM_NAME` | —, —, `Apparens` | отправка писем через Brevo |

## Тесты и линт

```sh
go test ./...
# тесты миграций на отдельной базе
docker compose exec postgres createdb -U payrent payrent_test
PAYRENT_TEST_DATABASE_URL="postgres://payrent:payrent@localhost:5432/payrent_test?sslmode=disable" go test ./internal/db/
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
```

## Кодогенерация

- Контракт → сервер: `go generate ./internal/httpapi/gen` (oapi-codegen, strict server).
- SQL → Go: `go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate` (запросы в `internal/store/queries`, схема из `migrations`).

CI падает, если сгенерированный код устарел.

## Правила

- Контракт API — [api/openapi.yaml](api/openapi.yaml), версии — теги `api-vX.Y.Z` (текущая 0.2.0, тег ставится после мержа). Изменение схемы данных: сначала PR сюда (миграция + контракт + тег), потом в приложение.
- Миграции только расширяющие; колонку удаляем через два релиза после того, как код перестал её использовать.
- Коммиты — [Conventional Commits](https://www.conventionalcommits.org/ru/v1.0.0-beta.4/).
- В логах и Sentry нет тел запросов, email и других персональных данных, только id пользователя.

## Лицензия

Apache 2.0, см. [LICENSE](LICENSE).
