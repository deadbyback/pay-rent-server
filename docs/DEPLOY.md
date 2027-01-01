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

Один раз нужно настроить.

**На сервере** (root-вход отключён, всё через пользователя с sudo):

- В `/opt/apparens/deploy/` лежат `deploy.sh` (root:root, исполняемый), `compose.yaml`,
  `Caddyfile`, а в `.env` задан `API_DOMAIN`. Правки в `deploy/` на сервер
  CI не доставляет: их копируют вручную.
- Отдельный пользователь `deploy`: без пароля, без групп `sudo` и `docker`, `.env` ему
  не читается. В `/etc/sudoers.d/91-deploy` одна строка
  `deploy ALL=(root) NOPASSWD: /opt/apparens/deploy/deploy.sh *`.
- Отдельная пара ключей только для выкладки. В `/home/deploy/.ssh/authorized_keys`
  (владелец root, пользователь `deploy` его не меняет) одна запись:
  `command="sudo /opt/apparens/deploy/deploy.sh \"$SSH_ORIGINAL_COMMAND\"",restrict ssh-ed25519 AAAA… apparens-ci-deploy`.
  Ключ может запустить только `deploy.sh` с одним аргументом (`restrict`: нет
  терминала, проброса портов и агента); `deploy.sh` пропускает только 12 символов
  hex. Проверка: `ssh -i <ключ> deploy@<сервер> ls` печатает `usage: …` и ничего не
  выполняет.

**В GitHub** (репозиторий → Settings):

- Environments → `production`: включить **Required reviewers** (вы сами), тогда
  каждая выкладка ждёт подтверждения. Secrets этого окружения: `DEPLOY_HOST`
  (адрес сервера), `DEPLOY_SSH_KEY` (приватная часть ключа выкладки целиком, с
  строками `BEGIN`/`END`), `DEPLOY_KNOWN_HOSTS` (строка ed25519 сервера из
  `~/.ssh/known_hosts`, отпечаток сверить с сервером).
- Пакет в GHCR должен быть публичным (Packages → pay-rent-server → Package settings →
  Change visibility): образ содержит только бинарник, серверу не нужен токен на
  скачивание. Иначе на сервере понадобится `docker login ghcr.io`.

Откат: запустить Deploy с `sha` предыдущей версии (тег образа остаётся в GHCR)
или на сервере `sudo /opt/apparens/deploy/deploy.sh <sha>`. Если пропал доступ
выкладки: удалить строку из `authorized_keys` и выпустить новый ключ, пользователь
`deploy` и правило sudo остаются.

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

## Мониторинг и оповещения

Три независимых сигнала, чтобы узнавать о проблеме раньше пользователей. В
репозитории нет адресов мониторов и токенов: они лежат в самих сервисах и в
`/opt/apparens/monitoring.env` на сервере.

| Что ловим | Чем | Как работает |
|---|---|---|
| API недоступен | монитор доступности Sentry (проект `pay-rent-server`, «API healthz») | раз в минуту `GET /healthz`; «лежит» после 3 неудач подряд, «ожил» после 2 успехов; письмо участникам организации |
| Бэкап не выполнился | [Healthchecks.io](https://healthchecks.io), проверка «backup» | `backup.sh` шлёт `start`, после всех шагов (дамп, копия в R2, очистка, `restic check`) успех, при любой ошибке `fail`; нет сигнала больше суток + запас — письмо |
| Диск заполнен | Healthchecks.io, проверка «disk» | `disk-check.sh` раз в час: занято ≥ 80 % места или inode — `fail`; нет сигнала больше часа + запас (таймер, сервер или сеть умерли) — письмо |

Ошибки самого приложения идут в Sentry отдельно (DSN в `.env`).

Настройка Healthchecks.io (один раз, делает владелец аккаунта):

1. Создать аккаунт на healthchecks.io, в Integrations проверить, что включена
   почта.
2. Проверка `apparens-backup`: Period 1 day, Grace Time 2 hours.
3. Проверка `apparens-disk`: Period 1 hour, Grace Time 2 hours.
4. Скопировать Ping URL каждой проверки (вид `https://hc-ping.com/<uuid>`) в файл
   на сервере. URL — секрет: кто его знает, может отметить проверку «в порядке».

```sh
sudo install -m 600 /dev/null /opt/apparens/monitoring.env
sudoedit /opt/apparens/monitoring.env   # две строки, без кавычек:
#   HC_BACKUP_URL=https://hc-ping.com/<uuid-backup>
#   HC_DISK_URL=https://hc-ping.com/<uuid-disk>
```

Установка скриптов (после `apt-get install -y curl`, если его нет):

```sh
install -m 750 deploy/backup.sh deploy/hc-ping.sh deploy/disk-check.sh /opt/apparens/
install -m 644 deploy/apparens-disk-check.service deploy/apparens-disk-check.timer /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now apparens-disk-check.timer
```

Без `monitoring.env` скрипты работают как раньше, просто ничего не отправляют.
Сбой самого пинга никогда не ломает бэкап.

Проверка, что оповещения доходят:

- Бэкап, успех: `sudo systemctl start apparens-backup.service` → в Healthchecks
  у «backup» появились `start` и зелёный пинг.
- Бэкап, сбой: `sudo bash -c '. /opt/apparens/monitoring.env; /opt/apparens/hc-ping.sh "$HC_BACKUP_URL" fail test'`
  → проверка красная, пришло письмо; следующий успешный запуск вернёт зелёный.
- Диск: `sudo DISK_THRESHOLD_PCT=1 /opt/apparens/disk-check.sh` → красная проверка
  «disk» и письмо; обычный `sudo /opt/apparens/disk-check.sh` возвращает зелёный.
- API: в Sentry у монитора «API healthz» кнопка проверки; настоящий сбой
  имитировать не нужно. История проверок видна в карточке монитора.
- Сервер целиком молчит: Healthchecks сам пришлёт письмо, когда не придёт
  часовой пинг диска.

Что смотреть при тревоге: `systemctl status apparens-backup.service`,
`journalctl -u apparens-backup -n 50`, `df -h /`, `docker system df`
(старые образы и журналы Docker — первые кандидаты на очистку:
`docker image prune -a`).
