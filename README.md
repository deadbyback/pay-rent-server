# pay-rent-server

Сервер приложения [Pay Rent](https://github.com/deadbyback/pay-rent): аккаунты, синхронизация данных между устройствами, фото-доказательства, права на функции. Приложение работает и без него (local-first), сервер — реплика и транспорт.

Проект и решения: [BACKEND.md](https://github.com/deadbyback/pay-rent/blob/main/docs/BACKEND.md) в репозитории приложения, серверные ADR — в [docs/adr](docs/adr/).

## Состояние

Каркас: HTTP-сервер, конфигурация, логи, Sentry, миграции, `/healthz` и `/readyz`, локальный стек, CI. Вход, синхронизация и фото — следующие шаги (BACKEND.md §15).

## Стек

Go 1.27 · chi · PostgreSQL 18 (pgx, goose; sqlc — с первыми запросами) · SeaweedFS (S3 API) · OpenAPI 3.1 · Docker.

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

## Настройки

Только переменные окружения, пример — [.env.example](.env.example). Секреты в репозиторий не попадают.

| Переменная | По умолчанию | |
|---|---|---|
| `PAYRENT_ENV` | `local` | `local` или `prod` |
| `PAYRENT_HTTP_ADDR` | `:8080` | |
| `PAYRENT_DATABASE_URL` | — | обязательно |
| `PAYRENT_SENTRY_DSN` | — | ошибки в Sentry (EU), без персональных данных |
| `PAYRENT_SHUTDOWN_TIMEOUT` | `15s` | |

## Тесты и линт

```sh
go test ./...
# тесты миграций на отдельной базе
docker compose exec postgres createdb -U payrent payrent_test
PAYRENT_TEST_DATABASE_URL="postgres://payrent:payrent@localhost:5432/payrent_test?sslmode=disable" go test ./internal/db/
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
```

## Правила

- Контракт API — [api/openapi.yaml](api/openapi.yaml), версии — теги `api-vX.Y.Z`. Изменение схемы данных: сначала PR сюда (миграция + контракт + тег), потом в приложение.
- Миграции только расширяющие; колонку удаляем через два релиза после того, как код перестал её использовать.
- Коммиты — [Conventional Commits](https://www.conventionalcommits.org/ru/v1.0.0-beta.4/).
- В логах и Sentry нет тел запросов, email и других персональных данных, только id пользователя.

## Лицензия

Apache 2.0, см. [LICENSE](LICENSE).
