# Ключи и аккаунты для запуска сервера

Что нужно получить один раз, чтобы вход по email и через Google заработал в проде, и в какие переменные окружения это кладётся. Порядок важен: домен нужен и для почты, и для экрана согласия Google, поэтому он первый.

Итог — набор переменных для `.env` на сервере (секция «Сводка» в конце). Секреты не коммитим и не пишем в issues: храним в менеджере паролей, на сервере — только в `.env` с правами `600`.

| Что | Сколько стоит | Сколько ждать |
|---|---|---|
| Домен | ~$10–20 в год, зависит от зоны | минуты, DNS до суток |
| Brevo | бесплатно до 300 писем в день | регистрация 10 минут, проверка домена до 48 часов |
| Google OAuth | бесплатно | 15 минут; проверка бренда — от минут до 2–3 рабочих дней, нужна только для публичного запуска |

## 1. Домен

1. Купи домен у регистратора с нормальным DNS-редактором (Cloudflare Registrar, Porkbun, Namecheap и т. п.). В BACKEND.md как пример фигурирует `payrent.app`; подойдёт любой, главное — один на всё: API, политика, почта.
   - Зона `.app` работает только по HTTPS (так устроена зона). Для нас это не мешает: Caddy сам получает сертификат.
2. Запиши, где редактируется DNS (у регистратора или в Cloudflare). Дальше туда добавляются записи для Brevo и, позже, `A`-запись `api.<домен>` на VPS.
3. Позже: перенести сайт с политикой с `deadbyback.github.io/pay-rent` на свой домен (GitHub Pages → Custom domain). Это нужно для проверки бренда в Google (шаг 3.6): главная страница и политика должны быть на твоём домене.

## 2. Brevo — письма с кодом входа

Сервер шлёт письма через HTTP API Brevo (`api.brevo.com/v3/smtp/email`), SMTP не используется.

### 2.1. Аккаунт

1. Зарегистрируйся на [brevo.com](https://www.brevo.com/) (план Free). Brevo попросит заполнить профиль компании: можно указать себя как частное лицо, сайт — свой домен.
2. Подтверди email аккаунта. Иногда Brevo проверяет новый аккаунт вручную перед первой отправкой; если в интерфейсе висит такое сообщение, ответь на их письмо.

### 2.2. Домен отправителя (SPF/DKIM/DMARC)

Без этого коды будут попадать в спам или вовсе не доходить.

1. Меню аккаунта (справа вверху) → **Settings** → **Senders, Domains, IPs** → **Domains** → **Add a domain**, введи свой домен.
2. Выбери способ:
   - **Automatic** — Brevo сам зайдёт к поддерживаемому регистратору (Cloudflare, GoDaddy, OVH и др.) и добавит записи. Самый простой путь.
   - **Manual** — Brevo покажет записи, их нужно скопировать в DNS:

   | Запись | Тип | Зачем |
   |---|---|---|
   | Brevo code | `TXT` | подтверждает, что домен твой |
   | DKIM 1 и DKIM 2 | два `CNAME` (иногда один `TXT`) | подпись писем; лучше вариант с двумя CNAME, он даёт ключ 2048 бит |
   | DMARC | `TXT` на `_dmarc.<домен>` | политика для почтовых серверов; начни с `v=DMARC1; p=none; rua=mailto:rua@dmarc.brevo.com` |

   Имена и значения копируй кнопками из интерфейса Brevo, они уникальны для аккаунта.
3. Если DNS в Cloudflare: у DKIM-записей **выключи прокси** (серое облако), иначе проверка не пройдёт.
4. Если `_dmarc` уже есть — запись должна быть одна. Оставь старую или замени на вариант Brevo, но не добавляй вторую.
5. Нажми **Authenticate this email domain**. DNS обновляется до 48 часов, обычно быстрее; кнопку можно нажимать повторно.

SPF и MX Brevo для проверки домена сейчас не требует (они нужны только с выделенным IP). Если на домене будет и своя почта (например, Google Workspace), у неё будет свой SPF — это не конфликтует.

Через пару недель, когда письма стабильно доходят, DMARC можно ужесточить до `p=quarantine`.

### 2.3. Отправитель

1. **Settings** → **Senders, Domains, IPs** → **Senders** → **Add a sender**.
2. Имя — `Apparens`, адрес — на твоём домене, например `no-reply@<домен>`. Ящик для него заводить не обязательно: домен уже подтверждён, но если Brevo попросит подтвердить адрес письмом — нужен хотя бы переадресующий ящик (у многих регистраторов email forwarding бесплатный).

### 2.4. API-ключ

1. **Settings** → **SMTP & API** → вкладка **API Keys** → **Generate a new API key**, название `pay-rent-server-prod`.
2. Ключ показывается один раз — сразу сохрани в менеджер паролей.
3. Если включён список разрешённых IP (**Security** → **Authorised IPs**), добавь туда IP сервера, иначе API ответит 401.

### 2.5. Переменные

```env
PAYRENT_MAILER=brevo
PAYRENT_BREVO_API_KEY=xkeysib-...
PAYRENT_MAIL_FROM=no-reply@<домен>
PAYRENT_MAIL_FROM_NAME=Apparens   # можно не задавать, это значение по умолчанию
```

Квота Brevo (бесплатный тариф — 300 писем в сутки) общая на всех пользователей, поэтому сервер сам ограничивает письма с кодами: 5 в час на ящик (регистр, `+метки` и точки в Gmail не создают новый ящик), 20 в час и 40 в сутки на клиента (IPv6 считается по /64), 120 в сутки на подсеть (IPv4 /24, IPv6 /48) и потолок на весь сервер `PAYRENT_MAIL_DAILY_LIMIT` (по умолчанию 250, чуть ниже квоты). Другой тариф — поменяй переменную. Если лимиты срабатывают у всех сразу, проверь, что Caddy передаёт `X-Forwarded-For` и `PAYRENT_TRUST_PROXY_HEADERS=true`: запросы без определённого IP делят один общий лимит.

Проверка: локально с этими переменными (и `PAYRENT_ENV=local`) запусти API и вызови `POST /v1/auth/email/start` со своим адресом — письмо должно прийти во «Входящие», не в спам. В Gmail «Показать оригинал» должен показать `DKIM: PASS` и `DMARC: PASS`.

## 3. Google — вход через Google

Как это устроено: приложение получает ID-токен через Credential Manager, передавая **Web client ID** как `serverClientId`. Google выдаёт токен с `aud` = Web client ID, сервер проверяет именно его (`PAYRENT_GOOGLE_CLIENT_IDS`). **Android client ID** в коде нигде не используется: он только сообщает Google, что приложение `app.apparens`, подписанное конкретным ключом, имеет право просить токены для этого проекта. Поэтому Android-клиентов нужно по одному на каждый ключ подписи, которым подписываются сборки.

### 3.1. Проект

1. Открой [console.cloud.google.com](https://console.cloud.google.com/). Если проект для Play Developer API (загрузка из CI, docs/PLAY.md в репозитории приложения) уже создан — используй его. Если нет — **Select a project** → **New project**, имя `Apparens`.
2. Все дальнейшие шаги — в разделе **Google Auth Platform** (в старом интерфейсе назывался «OAuth consent screen»): [console.cloud.google.com/auth](https://console.cloud.google.com/auth/overview).

### 3.2. Экран согласия (Branding и Audience)

1. **Get started** (если раздел открыт впервые):
   - App name: `Apparens`
   - User support email: твой адрес
   - Audience: **External**
   - Contact information: твой адрес
2. **Branding**: логотип пока не загружай (с логотипом нужна проверка бренда сразу). Укажи домашнюю страницу и политику конфиденциальности, когда они будут на своём домене; в **Authorized domains** добавь свой домен.
3. **Data access**: ничего не добавляй. Нам нужны только базовые `openid`, `email`, `profile`, они не требуют проверки.
4. **Audience**: статус публикации сначала **Testing**. В этом режиме войти могут только пользователи из списка **Test users** (до 100), им показывается предупреждение «приложение не проверено». Для закрытого теста этого хватает: добавь туда свой Google-аккаунт и аккаунты тестеров.

### 3.3. Web client — его ID идёт на сервер

1. **Clients** → **Create client** → Application type: **Web application**, имя `Apparens server`.
2. Authorized JavaScript origins и redirect URIs оставь пустыми — веб-входа нет.
3. Скопируй **Client ID** вида `1234567890-abc...apps.googleusercontent.com`. **Client secret не нужен** ни серверу, ни приложению, его можно не сохранять.

### 3.4. SHA-1 ключей подписи

Нужен SHA-1 каждого ключа, которым подписывается приложение. `keytool` лежит в Android Studio: `<папка Android Studio>\jbr\bin\keytool.exe` (как в docs/RELEASE.md приложения).

**Upload-ключ** — им подписаны сборки из GitHub Releases:

```powershell
& "D:\Android Studio\jbr\bin\keytool.exe" -list -v `
  -keystore E:\keys\pay-rent-upload.jks -alias upload
```

Пароль — пароль хранилища (секрет `ANDROID_KEYSTORE_PASSWORD`). В выводе нужна строка `SHA1:`.

**Debug-ключ** — им подписан `flutter run` на эмуляторе и телефоне, без него вход через Google в разработке не заработает:

```powershell
& "D:\Android Studio\jbr\bin\keytool.exe" -list -v `
  -keystore "$env:USERPROFILE\.android\debug.keystore" `
  -alias androiddebugkey -storepass android
```

**Ключ Play App Signing** — когда приложение появится в Google Play. Google переподписывает AAB своим ключом, поэтому у сборок из Play другой SHA-1. Он в Play Console → приложение → **Test and release** → **Setup** → **App integrity** → вкладка **App signing** → «App signing key certificate» → SHA-1. До первой загрузки в Play этого ключа ещё нет — шаг пропускается и делается потом.

### 3.5. Android clients — по одному на ключ

**Clients** → **Create client** → **Android**, для каждого SHA-1:

| Имя | Package name | SHA-1 |
|---|---|---|
| `Apparens Android (upload)` | `app.apparens` | upload-ключ |
| `Apparens Android (debug)` | `app.apparens` | debug-ключ |
| `Apparens Android (Play)` | `app.apparens` | ключ Play App Signing, когда появится |

ID этих клиентов никуда копировать не нужно.

Если Google ругается, что пара «пакет + SHA-1» уже занята в другом проекте (например, остался Firebase-проект) — удали клиента там или создавай всё в том проекте.

### 3.6. Публикация (позже, перед открытым запуском)

Пока статус Testing, войти могут только тестовые пользователи. Чтобы входил кто угодно:

1. Главная страница и политика конфиденциальности — на своём домене, политика упоминает, что приложение получает от Google email и имя (это добавится в PRIVACY.md вместе с облаком).
2. Домен подтверждён в [Google Search Console](https://search.google.com/search-console) тем же Google-аккаунтом, что владеет проектом.
3. **Audience** → **Publish app**. Для базовых областей полная проверка приложения не нужна, но если на экране согласия показывать название и логотип, Google проверяет бренд: **Branding** → **Verify branding**. Автоматическая проверка занимает минуты, ручная — 2–3 рабочих дня.

### 3.7. Переменные

```env
PAYRENT_GOOGLE_CLIENT_IDS=1234567890-abc...apps.googleusercontent.com
```

Только Web client ID. Через запятую можно перечислить несколько (например, когда появится iOS со своим client ID). Пусто — вход через Google выключен, email-вход работает.

Приложению нужен тот же Web client ID (как `serverClientId`) — он не секрет и попадёт в код клиента, когда будет делаться экран входа.

## 4. Собственные секреты сервера

Их не нужно ни у кого получать — генерируются один раз:

```sh
# ключ подписи access-токенов (32 байта, base64)
go run ./cmd/api keygen

# секрет для хеширования кодов из писем, 32+ символа
openssl rand -base64 48
```

В PowerShell без openssl: `[Convert]::ToBase64String((1..48 | % { Get-Random -Max 256 }) -as [byte[]])`.

Смена `PAYRENT_JWT_SIGNING_KEY` сразу делает выданные access-токены недействительными, но refresh-токены от него не зависят: приложение молча получит новую пару, пользователи этого не заметят. Смена `PAYRENT_CODE_SECRET` сделает недействительными только коды, отправленные в последние 10 минут.

## Сводка: `.env` на сервере

```env
PAYRENT_ENV=prod
PAYRENT_DATABASE_URL=postgres://...
PAYRENT_TRUST_PROXY_HEADERS=true

PAYRENT_JWT_SIGNING_KEY=...          # api keygen
PAYRENT_CODE_SECRET=...              # openssl rand -base64 48

PAYRENT_MAILER=brevo
PAYRENT_BREVO_API_KEY=xkeysib-...
PAYRENT_MAIL_FROM=no-reply@<домен>

PAYRENT_GOOGLE_CLIENT_IDS=...apps.googleusercontent.com

# PAYRENT_SENTRY_DSN=...             # отдельный проект в Sentry EU, по желанию
```

Сервер в `prod` не запустится без ключа JWT, секрета кодов от 32 символов и Brevo — и скажет, чего не хватает.

## Чек-лист

- [ ] Домен куплен, доступ к DNS есть
- [ ] Brevo: аккаунт, домен в статусе Authenticated, отправитель `no-reply@<домен>`, API-ключ сохранён
- [ ] Тестовое письмо дошло во «Входящие», DKIM и DMARC — PASS
- [ ] Google Cloud: экран согласия (External, Testing), тестовые пользователи добавлены
- [ ] Web client создан, его ID сохранён
- [ ] Android clients для upload- и debug-ключа созданы
- [ ] Android client для ключа Play App Signing — после первой загрузки в Play
- [ ] `PAYRENT_JWT_SIGNING_KEY` и `PAYRENT_CODE_SECRET` сгенерированы и сохранены
- [ ] Перед открытым запуском: политика на своём домене, Search Console, Publish app
