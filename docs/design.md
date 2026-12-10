# Проектирование Redirect Service

**Статус:** реализованы `GET /_/health` и `GET /{short_code}` (кроме публикации
события — issue #6); остальное — план. Настройки — [configuration.md](configuration.md).

## Публичные endpoints

### `GET /{short_code}` — реализовано

1. Проверить формат `short_code` (`[A-Za-z0-9]{3,32}`); неверный → 404,
   Link Service не вызывается.
2. Вызвать `authorize` без пароля ([контракт](contracts/link-authorize.md)),
   передав `X-Request-ID`.
3. По ответу:
   - 200 → `302 Found`, `Location: <original_url>`, без тела;
     опубликовать [событие](contracts/visit-event.md) (**план, issue #6**);
   - `password_required` → 200, HTML-форма пароля с `action="/{short_code}/unlock"`;
   - 404 `link_not_found` → 404 HTML; любой 410 → 410 HTML (причина посетителю не раскрывается);
   - сбой, таймаут, неверный сервисный токен, некорректный ответ Link → 503 HTML,
     подробности — в лог с `request_id`.

`HEAD /{short_code}` → 405 с `Allow: GET`: ответить на HEAD можно только через
`authorize`, а он списывает использование. Остальные методы и пути → 404 HTML.

До реализации issue #5 форма отправляет POST на ещё не существующий
`/{short_code}/unlock` и получает 404.

### `POST /{short_code}/unlock` — план, issue #5

- Тело `application/x-www-form-urlencoded`, поле `password`; размер тела ограничен.
- Проверить rate limit по `short_code` + IP; превышен → 429 HTML с `Retry-After`.
- Вызвать `authorize` с паролем:
  - 200 → 302, как в GET;
  - `password_invalid` → 401, форма с сообщением; счётчик неудачных попыток +1;
  - 404/410/503 — как в GET.
- Пустой пароль → 401 с формой, Link Service не вызывается.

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
| `GET /_/ready` | Readiness: есть соединение с RabbitMQ и Redis | 200 или 503 `{"code":"service_unavailable",...}` |
| `GET /_/metrics` | Метрики в формате Prometheus | text |

Link Service в readiness не проверяется, чтобы его сбой не каскадировал
перезапуском Redirect; сбой Link виден в метриках и логах.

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
| `RABBITMQ_HOST`, `RABBITMQ_PORT`, `RABBITMQ_USER`, `RABBITMQ_PASSWORD` | Брокер | `rabbitmq`, `5672` |
| `RABBITMQ_PUBLISH_TIMEOUT` | Таймаут публикации с подтверждением | `500ms` |
| `REDIS_HOST`, `REDIS_PORT` | Счётчики rate limiting | `redis`, `6379` |
| `UNLOCK_MAX_ATTEMPTS`, `UNLOCK_WINDOW`, `UNLOCK_BLOCK` | Параметры rate limiting | `5`, `15m`, `15m` |
| `TRUSTED_PROXIES` | CIDR прокси, которым доверяем `X-Forwarded-For` | пусто |
| `LOG_LEVEL` | Уровень логов | `info` |

Итоговый список фиксируется в `.env.example` вместе с кодом.
