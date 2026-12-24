# Выкладка на VPS

Прод: один VPS в ЕС (ADR-0010), Docker Compose, Caddy выпускает TLS сам. Файлы
стека лежат в [`deploy/`](../deploy). В репозитории нет адресов и секретов:
домен и пароли задаются в `.env` на сервере. Ключи и аккаунты (Brevo, Google)
— [PRODUCTION-KEYS.md](PRODUCTION-KEYS.md).

Стек: `postgres` (18) → одноразовый `migrate up` → `api`; перед ними `caddy`
(80, 443/tcp, 443/udp). Наружу опубликованы только порты Caddy: Docker
обходит `ufw` для опубликованных портов, поэтому у Postgres и API портов
нет, они видны только во внутренней сети.

## Подготовка сервера (один раз)

- Ubuntu 24.04, вход по SSH-ключу, пароль выключен.
- Docker Engine и compose plugin из официального репозитория Docker.
- `ufw`: разрешить 22/tcp, 80/tcp, 443/tcp, 443/udp, остальное входящее закрыть
  (22 разрешить **до** `ufw enable`).
- `unattended-upgrades`, swap 2 ГБ (сборка Go на 4 ГБ RAM идёт без него, но
  запас не мешает).
- DNS: `A`-запись `API_DOMAIN` на IP сервера, без проксирования (сертификат
  выпускает Caddy; через прокси Cloudflare он не выпустится).

## Первый запуск

```sh
mkdir -p /opt/apparens && cd /opt/apparens
# исходники на сервер, без deploy key: с рабочей машины
#   git archive origin/main | ssh <сервер> tar -x -C /opt/apparens
# (папка deploy/ из ветки с этими файлами должна оказаться в /opt/apparens/deploy)
cd deploy
cp .env.example .env && chmod 600 .env   # заполнить, см. комментарии в файле
docker build --build-arg VERSION=<короткий sha> -t apparens-api:<короткий sha> ..
```

В `.env` значение `PAYRENT_RELEASE` должно совпадать с тегом образа
(`apparens-api:${PAYRENT_RELEASE}`). Ключ подписи токенов:
`docker run --rm apparens-api:<sha> keygen`. Секреты не печатай в терминал и
логи.

```sh
docker compose up -d postgres
docker compose run --rm --no-deps migrate
docker compose up -d            # api стартует, когда в .env есть ключ Brevo
curl -sS https://<API_DOMAIN>/healthz    # {"release":"<sha>","status":"ok"}
curl -sS https://<API_DOMAIN>/readyz     # {"status":"ready"}
```

В `prod` сервер не запустится без `PAYRENT_JWT_SIGNING_KEY`,
`PAYRENT_CODE_SECRET` (32+ символа) и Brevo-ключа, и скажет, чего не хватает
(`docker compose logs api`).

## Обновление версии

Пока без CI-образа: выгрузить новый `git archive`, собрать образ с новым тегом,
поменять `PAYRENT_RELEASE` в `.env`, затем `docker compose run --rm --no-deps migrate`
(миграции применяются **перед** выкладкой) и `docker compose up -d api`.
Проверить `/healthz` и `/readyz`, старый образ удалить, когда новый подтверждён.

## Бэкапы

`backup.sh` делает сжатый `pg_dump` в `/opt/apparens/backups` (права 700),
хранит 7 дней. Таймер systemd запускает его раз в сутки:

```sh
install -m 750 deploy/backup.sh /opt/apparens/backup.sh
install -m 644 deploy/apparens-backup.service deploy/apparens-backup.timer /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now apparens-backup.timer
systemctl start apparens-backup.service    # пробный запуск
```

Бэкапы лежат на том же сервере: при потере VPS пропадают вместе с ним.
Выгрузка во внешнее хранилище и проверка восстановления — отдельная задача.
Восстановление: `gunzip -c файл.sql.gz | docker exec -i apparens-postgres-1 psql -U payrent -d payrent`
в пустую базу.
