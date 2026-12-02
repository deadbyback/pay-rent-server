# Архитектурные решения сервера

Продуктовые и клиентские решения (0001–0006, 0008 SeaweedFS, 0011 отдельный репозиторий, 0012 протокол синхронизации) живут в [репозитории приложения](https://github.com/deadbyback/pay-rent/blob/main/docs/adr/README.md). Нумерация общая.

| # | Решение | Статус |
|---|---|---|
| [0007](0007-backend-go-postgres.md) | Go + PostgreSQL, chi, sqlc, goose, OpenAPI | принято |
| [0009](0009-auth-email-code-google.md) | Вход по email-коду и Google, JWT access + ротируемый refresh | предложено |
| [0010](0010-hosting-single-vps-eu.md) | Один VPS в ЕС, Docker Compose, WAL-G + restic | предложено |
