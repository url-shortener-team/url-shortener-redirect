# Проектирование Redirect Service

**Статус:** реализованы `GET /_/health`, `GET /_/ready`, `GET /{short_code}`,
`POST /{short_code}/unlock` и публикация события перехода; метрики — план (issue #7). Настройки — [configuration.md](configuration.md).

## Публичные endpoints

### `GET /{short_code}` — реализовано

1. Проверить формат `short_code` (`[A-Za-z0-9]{3,32}`); неверный → 404,
   Link Service не вызывается.
2. Вызвать `authorize` без пароля ([контракт](contracts/link-authorize.md)),
   передав `X-Request-ID`.
3. По ответу:
   - 200 → `302 Found`, `Location: <original_url>`, без тела;
     после отправки 302 опубликовать [событие](contracts/visit-event.md);
     сбой брокера ответ не меняет, потерянное событие — предупреждение в логе;
   - `password_required` → 200, HTML-форма пароля с `action="/{short_code}/unlock"`;
   - 404 `link_not_found` → 404 HTML; любой 410 → 410 HTML (причина посетителю не раскрывается);
   - сбой, таймаут, неверный сервисный токен, некорректный ответ Link → 503 HTML,
     подробности — в лог с `request_id`.

`HEAD /{short_code}` → 405 с `Allow: GET`: ответить на HEAD можно только через
`authorize`, а он списывает использование. Остальные методы и пути → 404 HTML.

### `POST /{short_code}/unlock` — реализовано

1. Проверить формат `short_code`; неверный → 404.
2. Прочитать тело `application/x-www-form-urlencoded` (не больше 4 КиБ, иначе 413;
   некорректное → 400). Пароль берётся **только из тела**: `?password=` в URL
   игнорируется.
3. Пустой или отсутствующий пароль → 401, форма «Введите пароль.»;
   Link Service и Redis не вызываются.
4. Ключ лимита — `short_code` + IP клиента. Если ключ заблокирован → 429
   с `Retry-After` (секунды), Link Service не вызывается.
5. Вызвать `authorize` с паролем:
   - 200 → сбросить счётчик неудач, 302 на `original_url`;
   - `password_invalid` → счётчик +1; если лимит достигнут — 429, иначе 401
     с формой «Неверный пароль.» (введённый пароль в форму не возвращается);
   - 404 / 410 / сбой Link → как в GET; неудачной попыткой считается только
     неверный пароль.

Лимит по умолчанию: 5 неверных паролей за 15 минут → блокировка на 15 минут
(`UNLOCK_*`). Счётчики в Redis под ключами
`redirect:unlock:{sha256(short_code|ip)}:fail|block` — код и IP в открытом
виде не хранятся; подсчёт и блокировка выполняются атомарно Lua-скриптом.
Если Redis недоступен, проверка пропускается (fail open), в лог пишется
предупреждение: ссылка остаётся доступной, а защита от перебора временно
не действует.

IP клиента — адрес TCP-соединения. `X-Forwarded-For` учитывается, только если
соединение пришло от адреса из `TRUSTED_PROXIES`; заголовок читается справа
налево до первого недоверенного адреса, поэтому клиент не может подменить IP,
дописав свой `X-Forwarded-For`.

### Ответы

- Публичные ответы — минимальные HTML-страницы (пользователь пришёл из браузера).
  Страницы не содержат исходный URL, пароль и внутренние детали ошибок.
- Все публичные ответы, включая 302: `Cache-Control: no-store`,
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`
  (короткий код не утекает целевому сайту через Referer).
- HTML-страницы дополнительно: `Content-Security-Policy` (`default-src 'none'`,
  только inline-стили и отправка форм на свой origin), `X-Frame-Options: DENY`.
- Тексты страниц на русском, шаблоны — `internal/httpapi/templates/`.
- Редирект всегда 302, не 301: 301 кэшируется браузером и обходит политику ссылки.

## Служебные endpoints

`health` и подобные слова — допустимые `short_code`, поэтому служебные пути
вынесены под префикс `/_/` (символ `_` в `short_code` запрещён):

| Путь | Назначение | Ответ |
| --- | --- | --- |
| `GET /_/health` | Liveness: процесс отвечает (**реализовано**) | 200 `{"status":"ok"}` |
| `GET /_/ready` | Readiness: Redis отвечает и есть соединение с RabbitMQ (**реализовано**) | 200 `{"status":"ok","checks":{...}}` или 503 `{"code":"service_unavailable","message":...,"checks":{...}}` |
| `GET /_/metrics` | Метрики в формате Prometheus | text |

`checks` — состояние каждой зависимости: `ok` или `unavailable`; причина
пишется только в лог. Проверки идут параллельно с общим таймаутом 2 с.
Без Redis и RabbitMQ переходы продолжают работать (fail open), поэтому
readiness — сигнал для мониторинга, а Docker healthcheck проверяет только
`/_/health`. Link Service в readiness не проверяется, чтобы его сбой не
каскадировал на Redirect; сбой Link виден в логах (метрики — #7).
Успешные проверки health/ready логируются на уровне `debug`, неуспешный
ready — `warn`.

## Логи и метрики

- `log/slog`, JSON в stdout: `time` (UTC), `service=redirect`, `level`, `request_id`,
  `method`, `route`, `status`, `duration_ms`, `result`
  (`redirect`, `form`, `not_found`, `gone`, `password_invalid`, `rate_limited`, `error`).
- `request_id` берётся из `X-Request-ID` или генерируется; передаётся в Link Service
  и в событие.
- Не логируются: пароль, тело unlock, сервисный токен, `original_url` целиком.
- Метрики: счётчик запросов по `result`/коду, гистограмма latency, ошибки зависимостей
  (Link, RabbitMQ, Redis), опубликованные и потерянные события.

## Конфигурация (план)

Реализованные переменные описаны в [configuration.md](configuration.md);
ниже — полный планируемый список.

| Переменная | Назначение | Пример |
| --- | --- | --- |
| `HTTP_ADDR` | Адрес HTTP-сервера | `:8080` |
| `LINK_SERVICE_URL` | Базовый URL Link Service во внутренней сети | `http://link-service:8000` |
| `LINK_SERVICE_TIMEOUT` | Таймаут вызова `authorize` | `1s` |
| `INTERNAL_SERVICE_TOKEN` | Межсервисный секрет | — |
| `RABBITMQ_HOST`, `RABBITMQ_PORT`, `RABBITMQ_USER`, `RABBITMQ_PASSWORD`, `RABBITMQ_VHOST` | Брокер | `rabbitmq`, `5672`, `/` |
| `RABBITMQ_PUBLISH_TIMEOUT` | Таймаут публикации с подтверждением | `500ms` |
| `REDIS_HOST`, `REDIS_PORT` | Счётчики rate limiting | `redis`, `6379` |
| `UNLOCK_MAX_ATTEMPTS`, `UNLOCK_WINDOW`, `UNLOCK_BLOCK` | Параметры rate limiting | `5`, `15m`, `15m` |
| `TRUSTED_PROXIES` | CIDR прокси, которым доверяем `X-Forwarded-For` | пусто |
| `LOG_LEVEL` | Уровень логов | `info` |

Итоговый список фиксируется в `.env.example` вместе с кодом.
