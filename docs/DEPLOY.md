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
# папка deploy/ из репозитория на сервер (без deploy key), с рабочей машины:
#   git archive origin/main deploy | ssh <сервер> tar -x -C /opt/apparens
cd deploy
cp .env.example .env && chmod 600 .env   # заполнить, см. комментарии в файле
# в .env: PAYRENT_RELEASE=<12 символов sha опубликованного образа>
docker compose pull api
```

Образ берётся из GHCR (`ghcr.io/deadbyback/pay-rent-server:${PAYRENT_RELEASE}`). Если реестр
недоступен, `docker compose build` в `deploy/` собирает тот же тег из исходников
на сервере. Ключ подписи токенов:
`docker compose run --rm --no-deps --entrypoint /api api keygen` (после того как
образ скачан; остальные значения `.env` для этой команды не нужны, кроме
`PAYRENT_RELEASE`, `POSTGRES_PASSWORD`, `API_DOMAIN`, `ACME_EMAIL`). Секреты не печатай в терминал и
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

## Защита хоста и контейнеров

Контейнеры в `compose.yaml`: `no-new-privileges`, `cap_drop: [ALL]` (Caddy:
только `NET_BIND_SERVICE`), `read_only` для API, миграции и Caddy, лимиты памяти
и процессов у API и Caddy. Caddy отдаёт HSTS, `nosniff`, `no-referrer`, не
выдаёт заголовок `Server`, режет медленных клиентов таймаутами и ограничивает
тело запроса. Access-лог идёт в stdout в JSON без заголовков запроса (токены не
попадают в лог); в нём есть IP клиентов, это персональные данные: логи никуда
не отправляем, Docker хранит три файла по 10 МБ.

Хост (настраивается один раз, в репозитории нет конфигов с адресами):

- SSH: `/etc/ssh/sshd_config.d/00-hardening.conf` (`MaxAuthTries 3`,
  `LoginGraceTime 20`, без X11/agent/TCP-forwarding). Файл с префиксом `00-`
  читается первым: sshd берёт первое значение параметра. После правок
  `sshd -t`, `systemctl reload ssh` и проверка нового входа во втором окне.
- `fail2ban` с jail `sshd` (бан на час, растёт при повторах, свой IP в `ignoreip`).
- `sysctl` (`/etc/sysctl.d/98-hardening.conf`): без редиректов и source routing,
  `tcp_syncookies`, `log_martians`.
- Docker: `live-restore` (контейнеры переживают перезапуск демона) и
  `no-new-privileges` по умолчанию в `/etc/docker/daemon.json`.
- Вход по SSH под отдельным пользователем с sudo, `PermitRootLogin no`.
  Группу `docker` не выдаём: она равна root.

## Обновление версии

CI (`.github/workflows/ci.yml`) после зелёных проверок на `main` собирает образ и
публикует его в GHCR: `ghcr.io/deadbyback/pay-rent-server:<12 символов sha>` (и
плавающий тег `main`). Тот же `sha` показывает `/healthz` и `api version`.

Выкладка: workflow **Deploy** (запуск вручную, Actions → Deploy → Run workflow,
поле `sha` пустое = последний коммит ветки). Он заходит на сервер по SSH и
запускает `deploy/deploy.sh <sha>`:

1. прописывает `PAYRENT_RELEASE=<sha>` в `.env`, `docker compose pull`;
2. применяет миграции (`migrate`) **до** запуска новой версии;
3. пересоздаёт `api` и ждёт, пока `/healthz` не вернёт этот `sha`;
4. если не дождался — возвращает прежний `PAYRENT_RELEASE` и перезапускает
   старую версию. Миграции откатом не отменяются: они обязаны быть совместимы
   со старым приложением (`AGENTS.md`).

Один раз нужно настроить:

- Пакет в GHCR после первой публикации сделать публичным (Package settings →
  Change visibility): образ содержит только бинарник, а серверу не нужны
  токены на скачивание. Иначе на сервере понадобится `docker login ghcr.io`.
- На сервере в `/opt/apparens/deploy/` лежат `deploy.sh` (исполняемый), `compose.yaml`,
  `Caddyfile`, а в `.env` задан `API_DOMAIN`. Правки в `deploy/` на сервер
  CI не доставляет: их копируют вручную.
- Отдельный SSH-ключ только для выкладки: публичная часть в
  `/root/.ssh/authorized_keys` с ограничением
  `command="/opt/apparens/deploy/deploy.sh",restrict ssh-ed25519 AAAA…`
  (ключ может запустить только `deploy.sh`, `deploy.sh` проверяет, что
  аргумент это 12 символов hex).
- Секреты окружения `production` в репозитории: `DEPLOY_HOST` (адрес сервера),
  `DEPLOY_SSH_KEY` (приватная часть), `DEPLOY_KNOWN_HOSTS` (строка хоста из
  `ssh-keyscan` или `~/.ssh/known_hosts`, сверенная с сервером). В окружении можно
  включить обязательное подтверждение перед каждой выкладкой.

Без CI (запасной путь): `git archive` нового коммита на сервер, `docker compose build`
в `deploy/` (соберёт тот же тег локально из исходников), затем те же шаги.

## Бэкапы

`backup.sh` делает сжатый `pg_dump` в `/opt/apparens/backups` (права 700),
хранит 7 дней, а если есть `/opt/apparens/restic.env`, ещё и кладёт зашифрованную
копию во внешнее S3-совместимое хранилище через `restic` (хранение: 7 дневных,
4 недельных, 6 месячных копий, затем `restic check`). Таймер systemd запускает
всё раз в сутки:

```sh
apt-get install -y restic
install -m 750 deploy/backup.sh deploy/restic-setup.sh deploy/restore-test.sh /opt/apparens/
install -m 644 deploy/apparens-backup.service deploy/apparens-backup.timer /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now apparens-backup.timer
systemctl start apparens-backup.service    # пробный запуск
```

Внешнее хранилище настраивается один раз: в Cloudflare R2 бакет в юрисдикции ЕС
и API-токен с правом чтения и записи **только на этот бакет**, затем на сервере
`sudo bash /opt/apparens/restic-setup.sh`. Скрипт спрашивает адрес, бакет, ключи и
парольную фразу без эха и пишет их только в `restic.env` (права 600, владелец root),
после чего делает `restic init`. Парольную фразу храни ещё и вне сервера: без неё
копии не прочитать. Ключи и фраза не попадают ни в репозиторий, ни в логи.

Проверка восстановления раз в месяц (поднимает отдельный контейнер PostgreSQL
без сети, прод-базу не трогает):

```sh
sudo bash /opt/apparens/restore-test.sh
```

Ручное восстановление из локального файла:
`gunzip -c файл.sql.gz | docker exec -i apparens-postgres-1 psql -U payrent -d payrent`
в пустую базу.

