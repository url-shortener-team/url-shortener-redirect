# Контракт Redirect ↔ Link: разрешение перехода

**Статус: согласовано** с ответственным за Link Service 10.12.2026.
Изменения — только по согласованию обеих сторон.

Основание в ТЗ: 4.3, 5.4, 5.5, 7, 8.2 (`POST /internal/links/{short_code}/authorize`), 10.

## Почему одна операция

ТЗ определяет только `authorize`, и она атомарно учитывает использование.
При этом GET защищённой ссылки должен вернуть 404/410 раньше формы пароля
и не расходовать лимит. Поэтому `authorize` сама различает «пароль не передан»
и в этом случае использование не списывает.

Следствия:

- Redirect не читает Redis/PostgreSQL Link Service, а значит, нет риска
  разрешить переход по устаревшему кэшу.
- Источник истины — всегда Link Service; Redirect не дублирует логику политик.

## Запрос

```
POST /internal/links/{short_code}/authorize
Authorization: Bearer <INTERNAL_SERVICE_TOKEN>
X-Request-ID: <request id из публичного запроса>
Content-Type: application/json
```

```json
{ "password": "secret" }
```

- Тело `{}` — пароль не передан (GET).
- `password` передаётся только при `POST /{short_code}/unlock`.
- Redirect валидирует формат `short_code` (`[A-Za-z0-9]{3,32}`) до вызова;
  при неверном формате сразу отвечает 404, Link Service не вызывается.

## Порядок проверок в Link Service

1. Код не найден → 404 `link_not_found`.
2. Отозвана → 410 `link_revoked`; истекла → 410 `link_expired`;
   лимит исчерпан → 410 `link_limit_reached`.
3. Пароль задан, но не передан → 401 `password_required`. **Использование не списывается.**
4. Пароль неверный → 401 `password_invalid`. **Использование не списывается.**
5. Атомарно увеличить `use_count` с условием `max_uses IS NULL OR use_count < max_uses`
   (`UPDATE ... WHERE ... RETURNING`). Если обновление не прошло
   из-за гонки → 410 `link_limit_reached`.
6. Успех → 200.

## Ответы

Ошибки — в едином формате команды `{"code": "...", "message": "..."}`.

| HTTP | `code` | Тело / смысл | Что делает Redirect |
| --- | --- | --- | --- |
| 200 | — | `{"link_id": "<uuid>", "original_url": "https://..."}`; использование учтено | 302 на `original_url`, публикует событие |
| 401 | `password_required` | Пароль нужен; лимит не тронут | 200 + HTML-форма |
| 401 | `password_invalid` | Неверный пароль; лимит не тронут | 401 + форма с сообщением |
| 401 | `unauthorized` | Неверный или отсутствующий сервисный токен | 503, ошибка в лог |
| 404 | `link_not_found` | — | 404 HTML |
| 410 | `link_revoked`, `link_expired`, `link_limit_reached` | — | 410 HTML |
| 422 | `validation_error` | Некорректное тело | 503, ошибка в лог |
| 5xx / таймаут | — | Сбой Link Service | 503 HTML, ошибка в лог |

Redirect принимает решение по паре HTTP-статус + `code`. Дополнительно:

- 404 без `code: link_not_found` (например, неверный `LINK_SERVICE_URL`)
  считается сбоем, а не отсутствием ссылки → 503.
- Любой 410 означает, что переход запрещён; неизвестный `code` при 410
  тоже даёт 410.
- 200 без корректного `link_id` (UUID) или с `original_url` не абсолютным
  HTTP/HTTPS считается сбоем → 503. Redirect никогда не отправляет
  пользователя на другие схемы (`javascript:`, `data:` и т. п.).
- Перенаправления от Link Service не выполняются.

## Межсервисная аутентификация и доступ

- `Authorization: Bearer <INTERNAL_SERVICE_TOKEN>` — та же схема, что у Auth Service
  для `/internal/api-keys/verify`. Сравнение в постоянном времени.
- Неверный или отсутствующий токен → 401 `unauthorized`. Пустой
  `INTERNAL_SERVICE_TOKEN` в Link Service — отказ, а не пропуск.
- Через публичный прокси публикуется только API Link Service для Frontend.
  Redirect вызывает `authorize` напрямую по внутреннему адресу Link Service
  во внутренней Docker-сети (`LINK_SERVICE_URL`). Токен проверяется и на этом
  внутреннем вызове.
- Токен и пароль не логируются ни одной стороной.

## Таймауты

- Redirect → Link: общий таймаут запроса 1 с (`LINK_SERVICE_TIMEOUT`).
- Повторов нет: операция не идемпотентна (списывает использование).

## Rate limiting

Выполняет Redirect (публичная точка входа); Link Service отдельного
ограничения не вводит. На стороне Redirect реализовано (issue #5), подробности —
[design.md](../design.md#post-short_codeunlock--реализовано). Значения ниже —
по умолчанию, настраиваются `UNLOCK_*`:

- Ключ — пара `short_code` + IP клиента; учитываются неверные пароли.
- 5 неверных попыток за 15 минут → блокировка на 15 минут, ответ 429
  с `Retry-After`; Link Service в это время не вызывается.
- Счётчики в Redis (сервис stateless, ТЗ 11.3). При недоступности Redis
  unlock продолжает работать без ограничения, предупреждение в лог
  (метрика — issue #7).
- IP клиента: `X-Forwarded-For` учитывается только от доверенных прокси
  (`TRUSTED_PROXIES`), иначе — адрес TCP-соединения.

## История

| Дата | Изменение |
| --- | --- |
| 09.12.2026 | Черновик Redirect Service |
| 10.12.2026 | Согласовано с Link Service: `Authorization: Bearer` вместо `X-Internal-Token`, 401 `unauthorized` для токена, вызов по внутреннему адресу |
