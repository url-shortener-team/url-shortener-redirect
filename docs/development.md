# Разработка

## Требования

- Go 1.27 или новее.
- Docker — для сборки и запуска образа.

## Структура

| Путь | Содержание |
| --- | --- |
| `cmd/redirect` | Точка входа: запуск сервера, команды `healthcheck` и `version` |
| `internal/config` | Загрузка и проверка переменных окружения |
| `internal/logging` | JSON-логгер `log/slog` |
| `internal/ratelimit` | Лимит неверных паролей в Redis |
| `internal/linkclient` | Клиент `authorize` Link Service по [контракту](contracts/link-authorize.md) |
| `internal/events` | Публикация событий переходов в RabbitMQ по [контракту](contracts/visit-event.md) |
| `internal/metrics` | Метрики Prometheus |
| `tools/release` | Расчёт следующей версии в CI ([versioning.md](versioning.md)); в сервис не входит |
| `internal/httpapi` | Маршруты, middleware, обработчики, HTML-страницы (`templates/`), жизненный цикл сервера |

Внешние Go-зависимости:

| Модуль | Зачем |
| --- | --- |
| `github.com/redis/go-redis/v9` | Счётчики неверных паролей |
| `github.com/rabbitmq/amqp091-go` | Публикация событий (официальный клиент RabbitMQ) |
| `github.com/prometheus/client_golang` | Метрики |
| `github.com/getkin/kin-openapi` | Только в тестах: проверка `docs/openapi.yaml` |

## Запуск в Docker Compose

`compose.yaml` в корне собирает сервис и поднимает Redis и RabbitMQ
(с панелью управления на http://localhost:15672, dev / dev):

```bash
docker compose up --build -d --wait
curl http://localhost:8080/_/ready
docker compose logs -f redirect
docker compose down
```

Link Service в compose не входит: адрес задаётся `LINK_SERVICE_URL`
(по умолчанию порт 8000 хоста), токен — `INTERNAL_SERVICE_TOKEN`
(по умолчанию `dev-token`). Сквозное окружение со всеми сервисами, сквозные,
браузерные и нагрузочные тесты — в репозитории
[url-shortener-deploy](https://github.com/url-shortener-team/url-shortener-deploy),
результаты — [performance.md](performance.md).

## Запуск без Docker

```bash
docker run -d --rm --name redis-dev -p 127.0.0.1:6379:6379 redis:8-alpine
docker run -d --rm --name rabbitmq-dev -p 127.0.0.1:5672:5672 \
  -e RABBITMQ_DEFAULT_USER=dev -e RABBITMQ_DEFAULT_PASS=dev rabbitmq:4-alpine
export LINK_SERVICE_URL=http://localhost:8000 INTERNAL_SERVICE_TOKEN=dev-token REDIS_HOST=localhost \
  RABBITMQ_HOST=localhost RABBITMQ_USER=dev RABBITMQ_PASSWORD=dev
go run ./cmd/redirect
curl -i http://localhost:8080/_/health
curl -i http://localhost:8080/_/ready       # 503, пока Redis или RabbitMQ недоступны
curl -i http://localhost:8080/docs2026     # нужен запущенный Link Service
```

Без Link Service сервис стартует, но переходы отвечают 503. Без RabbitMQ
переходы работают, события теряются (предупреждение в логе), сервис
переподключается в фоне.
С другими настройками: `HTTP_ADDR=:9090 LOG_LEVEL=debug go run ./cmd/redirect`.

В unit-тестах Link Service подменяется: `stubLink` в `internal/httpapi`
и `httptest`-сервер в `internal/linkclient`; публикация событий — `stubEvents`.

## Проверки перед коммитом

```bash
gofmt -l .                  # пустой вывод — код отформатирован
go vet ./...
REDIS_TEST_ADDR=localhost:6379 RABBITMQ_TEST_URL=amqp://dev:dev@localhost:5672/ \
  go test -race -cover ./...
```

Тесты `internal/ratelimit` работают с настоящим Redis по адресу
`REDIS_TEST_ADDR`; без переменной они пропускаются (`SKIP`). В CI Redis
поднимается сервисом, и эти тесты выполняются всегда. Тесты используют
уникальные ключи и не мешают данным в том же Redis.

Тесты `internal/events` так же работают с настоящим RabbitMQ по
`RABBITMQ_TEST_URL` (в CI — сервис `rabbitmq:4-alpine`). Они объявляют
exchange `link.events` и временные очереди с автоудалением. Тест
неотправляемого события пропускается, если к exchange уже привязана чужая
очередь (общий брокер).

`internal/httpapi/openapi_test.go` проверяет [openapi.yaml](openapi.yaml):
документ валиден, реальные запросы и ответы обработчика ему соответствуют,
каждый описанный ответ действительно возникает. Изменили поведение
endpoint — обновите спецификацию, иначе тест упадёт.

Полный набор проверок, включая golangci-lint, govulncheck и gitleaks, выполняется
в CI — см. [ci.md](ci.md).

## Docker

```bash
docker build -t url-shortener-redirect:dev .
# с версией, как в релизе:
docker build --build-arg VERSION=0.1.0 --build-arg REVISION=$(git rev-parse HEAD) -t url-shortener-redirect:0.1.0 .
docker run --rm -p 127.0.0.1:8080:8080 --env-file .env url-shortener-redirect:dev
```

Образ:

- многоэтапная сборка; итоговый образ `gcr.io/distroless/static-debian12:nonroot`
  (около 17 МБ), статический бинарник без CGO;
- процесс работает от пользователя `nonroot`;
- `HEALTHCHECK` вызывает `/redirect healthcheck`: бинарник сам запрашивает
  `GET /_/health` по адресу из `HTTP_ADDR` (в образе нет curl/wget) и
  завершается с кодом 0 при ответе 200, иначе 1.

Состояние контейнера: `docker inspect -f '{{.State.Health.Status}}' <container>`.
