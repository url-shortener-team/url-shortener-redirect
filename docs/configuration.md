# Конфигурация

Сервис читает настройки только из переменных окружения. Пример —
[.env.example](../.env.example). Все значения проверяются при старте;
при ошибке сервис пишет в stderr JSON-запись `invalid configuration`
со списком всех неверных переменных и завершается с кодом 2.
Пустое значение переменной равносильно её отсутствию.

## Реализованные переменные

| Переменная | По умолчанию | Описание |
| --- | --- | --- |
| `HTTP_ADDR` | `:8080` | Адрес HTTP-сервера: `host:port` или `:port`, порт 1–65535 |
| `LOG_LEVEL` | `info` | Минимальный уровень логов: `debug`, `info`, `warn`, `error` (регистр не важен) |
| `SHUTDOWN_TIMEOUT` | `10s` | Предел корректного завершения в формате Go duration (`500ms`, `10s`, `1m`), больше нуля |
| `LINK_SERVICE_URL` | — (обязательна) | Внутренний адрес Link Service в Docker-сети, `http(s)://host[:port][/path]`; без логина/пароля, query и fragment. Завершающий `/` отбрасывается |
| `INTERNAL_SERVICE_TOKEN` | — (обязательна) | Сервисный токен для `Authorization: Bearer` на внутренних endpoints; должен совпадать с Link Service |
| `LINK_SERVICE_TIMEOUT` | `1s` | Таймаут одного вызова `authorize`, больше нуля. Не уменьшать ниже `1s` — см. ниже |
| `REDIS_HOST` | — (обязательна) | Хост Redis для счётчиков попыток пароля |
| `REDIS_PORT` | `6379` | Порт Redis |
| `REDIS_PASSWORD` | пусто | Пароль Redis, если задан; не выводится в логи |
| `REDIS_TIMEOUT` | `200ms` | Таймаут подключения, чтения и записи одной операции Redis; повторов нет |
| `UNLOCK_MAX_ATTEMPTS` | `5` | Число неверных паролей до блокировки, целое > 0 |
| `UNLOCK_WINDOW` | `15m` | Окно подсчёта неверных паролей |
| `UNLOCK_BLOCK` | `15m` | Длительность блокировки |
| `RABBITMQ_HOST` | — (обязательна) | Хост RabbitMQ для событий переходов |
| `RABBITMQ_PORT` | `5672` | Порт AMQP |
| `RABBITMQ_USER` | — (обязательна) | Пользователь RabbitMQ |
| `RABBITMQ_PASSWORD` | — (обязательна) | Пароль RabbitMQ; не выводится в логи |
| `RABBITMQ_VHOST` | `/` | Virtual host |
| `RABBITMQ_PUBLISH_TIMEOUT` | `500ms` | Сколько публикация ждёт подтверждения брокера; редирект этого не ждёт |
| `TRUSTED_PROXIES` | пусто | Через запятую CIDR или IP прокси, которым разрешено задавать `X-Forwarded-For`. Пусто — клиент = адрес TCP-соединения |

Значение `INTERNAL_SERVICE_TOKEN` нигде не выводится: при печати и в логах
вместо него `[REDACTED]`. Ошибка в `LINK_SERVICE_URL` с логином/паролем
не повторяет само значение.

`LINK_SERVICE_TIMEOUT` связан с бюджетом Link Service: Link отводит на
решение 850 мс и откатывает переход, если не уложился, — в расчёте на
таймаут Redirect 1 с. При меньшем таймауте Redirect может оборвать запрос
раньше, чем Link откажется от него, и тогда использование ссылки
списывается, а посетитель получает 503. При старте это не проверяется:
сервис принимает любое значение больше нуля. Подробности —
[контракт](contracts/link-authorize.md#таймауты).

Если Redis недоступен при старте или в работе, сервис продолжает работать,
но не ограничивает перебор паролей и пишет предупреждения в лог —
см. [design.md](design.md#post-short_codeunlock--реализовано).

## HTTP-сервер

Таймауты заданы в коде и не настраиваются:

| Параметр | Значение |
| --- | --- |
| Чтение заголовков | 5 с |
| Чтение запроса | 10 с |
| Запись ответа | 15 с |
| Keep-alive простоя | 60 с |
| Размер заголовков | 16 КиБ |

По SIGTERM или SIGINT сервер перестаёт принимать соединения и ждёт
завершения текущих запросов не дольше `SHUTDOWN_TIMEOUT`.

## Логи

JSON в stdout, по одной записи на строку. Общие поля: `time` (UTC),
`level`, `msg`, `service` (`redirect`).

Запись о каждом запросе (`msg: "http request"`):

| Поле | Описание |
| --- | --- |
| `request_id` | Из заголовка `X-Request-ID`, если он корректен (до 128 символов `A–Z a–z 0–9 - _ .`), иначе новый 32-символьный hex. Возвращается в ответе в `X-Request-ID` |
| `method` | HTTP-метод |
| `route` | Совпавший шаблон маршрута (например, `GET /_/health`), а не фактический путь |
| `status` | Код ответа |
| `duration_ms` | Время до последней записи ответа. После 302 обработчик ещё публикует событие, но посетитель этого не ждёт, поэтому публикация не учитывается |
| `result` | Итог для публичных путей (на служебных пустой): `redirect`, `form`, `password_invalid`, `rate_limited`, `bad_request`, `not_found`, `gone`, `error`, `method_not_allowed` |

Не логируются: фактический путь и query string (в пути — `short_code`),
заголовки и тела запросов, сервисный токен, `original_url`. Успешные запросы
к `/_/health`, `/_/ready` и `/_/metrics` пишутся на уровне `debug`, неуспешный
`/_/ready` — на уровне `warn`, остальные ответы 5xx — на уровне `error`.

Паника в обработчике перехватывается, клиент получает 500 без деталей,
подробности — в лог. На публичных путях ответ — HTML-страница «Внутренняя
ошибка», на служебных `/_/…` — JSON
`{"code":"internal_error","message":"Internal server error."}`.

## Служебные endpoints

| Путь | Ответ |
| --- | --- |
| `GET /_/health` | 200 `{"status":"ok"}` — процесс принимает HTTP-запросы; используется Docker healthcheck |
| `GET /_/ready` | 200 `{"status":"ok","checks":{...}}` или 503 `{"code":"service_unavailable",...}` — Redis и RabbitMQ доступны |
| `GET /_/metrics` | Метрики в текстовом формате Prometheus |

Все endpoints со статусами и заголовками — в [openapi.yaml](openapi.yaml),
поведение — в [design.md](design.md#публичные-endpoints).

Служебные пути не предназначены для посетителей: публичный прокси должен
пропускать к Redirect только `/{short_code}` и `/{short_code}/unlock`, а
`/_/…` — закрывать. Prometheus обращается к сервису по внутреннему адресу.

## Метрики

Все метрики сервиса имеют префикс `redirect_`. Метки — только из
фиксированных наборов: маршрут — шаблон (`GET /{code}`), а не путь,
`short_code` и URL в метки не попадают.

| Метрика | Тип | Метки | Что считает |
| --- | --- | --- | --- |
| `redirect_http_requests_total` | counter | `route`, `code`, `result` | HTTP-запросы |
| `redirect_http_request_duration_seconds` | histogram | `route` | Время ответа (как `duration_ms` в логе) |
| `redirect_link_authorize_total` | counter | `outcome` | Вызовы `authorize`: `allowed`, `not_found`, `gone`, `password_required`, `password_invalid`, `unauthorized`, `unavailable`, `error`, `canceled` (посетитель ушёл) |
| `redirect_link_authorize_duration_seconds` | histogram | — | Время вызова `authorize` |
| `redirect_dependency_errors_total` | counter | `dependency` | Сбои `link`, `redis`, `rabbitmq` |
| `redirect_visit_events_total` | counter | `outcome` | События: `published` или причина потери — `not_connected`, `not_confirmed`, `blocked`, `busy`, `error` |
| `redirect_visit_events_unroutable_total` | counter | — | События, возвращённые брокером: к `link.events` не привязана очередь |
| `redirect_dependency_up` | gauge | `dependency` | 1, если соединение с RabbitMQ есть сейчас |

Плюс стандартные `go_*` и `process_*`. Границы гистограмм: 5 мс … 5 с,
с частыми корзинами около 300 мс — цели p95 из ТЗ 11.1.

Примеры запросов PromQL:

```text
# p95 времени редиректа за 5 минут
histogram_quantile(0.95, sum by (le) (rate(redirect_http_request_duration_seconds_bucket{route="GET /{code}"}[5m])))
# доля потерянных событий
sum(rate(redirect_visit_events_total{outcome!="published"}[5m])) / sum(rate(redirect_visit_events_total[5m]))
```
Любой неизвестный путь возвращает HTML-страницу 404.
