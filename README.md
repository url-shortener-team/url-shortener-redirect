# URL Shortener — Redirect Service

Публичный сервис переходов по коротким ссылкам: принимает `GET /{short_code}`,
запрашивает разрешение у Link Service, показывает форму пароля для защищённых
ссылок, отвечает `302 Found` и публикует событие перехода в RabbitMQ.

Язык — Go. Часть системы из четырёх сервисов, у каждого свой репозиторий:

| Компонент | Репозиторий |
| --- | --- |
| Frontend (Vue.js) | [url-shortener-frontend](https://github.com/url-shortener-team/url-shortener-frontend) |
| Auth Service (FastAPI) | [url-shortener-auth](https://github.com/url-shortener-team/url-shortener-auth) |
| Link Service (FastAPI) | [url-shortener-link](https://github.com/url-shortener-team/url-shortener-link) |
| Redirect Service (Go) | этот репозиторий |

Доска задач: [URL Shortener Kanban](https://github.com/orgs/url-shortener-team/projects/1/views/1).

## Статус

Работают `GET /{short_code}` (решение Link Service, 302 / 404 / 410, форма
пароля) и `POST /{short_code}/unlock` (проверка пароля, защита от перебора
в Redis), публикация события перехода в RabbitMQ, `/_/health`, `/_/ready`
и метрики Prometheus `/_/metrics`. Дальше (см. доску): сквозные и нагрузочные
тесты с Link Service.

## Запуск с нуля

Нужны только Docker и Docker Compose. [compose.yaml](compose.yaml) собирает
сервис и поднимает для него Redis и RabbitMQ:

```bash
git clone https://github.com/url-shortener-team/url-shortener-redirect.git
cd url-shortener-redirect
docker compose up --build -d --wait

curl http://localhost:8080/_/health    # {"status":"ok"}
curl http://localhost:8080/_/ready     # {"status":"ok","checks":{"rabbitmq":"ok","redis":"ok"}}
curl http://localhost:8080/_/metrics   # метрики Prometheus
```

Link Service в compose не входит. По умолчанию сервис ищет его на порту 8000
хоста; другой адрес и токен задаются при запуске:

```bash
LINK_SERVICE_URL=http://link.example:8000 INTERNAL_SERVICE_TOKEN=... docker compose up -d --wait
curl -i http://localhost:8080/<short_code>   # 302, форма пароля, 404 или 410
```

Готовый образ публикуется в GHCR при каждом релизе:
`ghcr.io/url-shortener-team/url-shortener-redirect:<версия>`
([versioning.md](docs/versioning.md)).

Без Link Service переходы отвечают 503, остальное работает. Панель RabbitMQ —
http://localhost:15672 (dev / dev). Остановка: `docker compose down`.

Запуск без Docker (Go 1.27+) и проверки перед коммитом —
[docs/development.md](docs/development.md); все переменные окружения —
[docs/configuration.md](docs/configuration.md) и [.env.example](.env.example).

## Проверки

```bash
gofmt -l .
go vet ./...
go test -race ./...   # тесты на Redis и RabbitMQ — с REDIS_TEST_ADDR и RABBITMQ_TEST_URL
```

Полный набор (golangci-lint, govulncheck, gitleaks, сборка образа) выполняет CI —
[docs/ci.md](docs/ci.md).

## Документация

| Документ | Содержание |
| --- | --- |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Ветки, коммиты, PR, версии, CI |
| [docs/README.md](docs/README.md) | Оглавление подробной документации |
| [docs/requirements.md](docs/requirements.md) | Требования ТЗ v2.1 к Redirect Service |
| [docs/decisions.md](docs/decisions.md) | Решения по пробелам и противоречиям ТЗ |
| [docs/configuration.md](docs/configuration.md) | Переменные окружения, логи, служебные endpoints, метрики |
| [docs/development.md](docs/development.md) | Структура, запуск, проверки, Docker |
| [docs/ci.md](docs/ci.md) | CI и обязательные проверки |
| [docs/versioning.md](docs/versioning.md) | Версии, теги и образ в GHCR |
| [docs/design.md](docs/design.md) | Поведение, служебные пути, логи и метрики |
| [docs/openapi.yaml](docs/openapi.yaml) | OpenAPI-спецификация endpoints |
| [docs/contracts/link-authorize.md](docs/contracts/link-authorize.md) | Контракт Redirect ↔ Link (согласован) |
| [docs/contracts/visit-event.md](docs/contracts/visit-event.md) | Формат события RabbitMQ (согласован) |

## Лицензия

[MIT](LICENSE)
