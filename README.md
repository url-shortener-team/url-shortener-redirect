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
в Redis), публикация события перехода в RabbitMQ, `/_/health` и `/_/ready`.
В работе (см. доску): метрики.

## Быстрый старт

Локально (Go 1.27+):

```bash
export LINK_SERVICE_URL=http://localhost:8000 INTERNAL_SERVICE_TOKEN=dev-token REDIS_HOST=localhost
go run ./cmd/redirect
curl http://localhost:8080/_/health   # {"status":"ok"}
```

В Docker:

```bash
cp .env.example .env
docker build -t url-shortener-redirect:dev .
docker run --rm -p 127.0.0.1:8080:8080 --env-file .env url-shortener-redirect:dev
```

Переменные окружения — [docs/configuration.md](docs/configuration.md),
команды проверок — [docs/development.md](docs/development.md).

## Документация

| Документ | Содержание |
| --- | --- |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Ветки, коммиты, PR, версии, CI |
| [docs/README.md](docs/README.md) | Оглавление подробной документации |
| [docs/requirements.md](docs/requirements.md) | Требования ТЗ v2.1 к Redirect Service |
| [docs/decisions.md](docs/decisions.md) | Решения по пробелам и противоречиям ТЗ |
| [docs/configuration.md](docs/configuration.md) | Переменные окружения, логи, служебные endpoints |
| [docs/development.md](docs/development.md) | Структура, запуск, проверки, Docker |
| [docs/ci.md](docs/ci.md) | CI и обязательные проверки |
| [docs/design.md](docs/design.md) | Черновик поведения, служебных путей и конфигурации |
| [docs/contracts/link-authorize.md](docs/contracts/link-authorize.md) | Контракт Redirect ↔ Link (согласован) |
| [docs/contracts/visit-event.md](docs/contracts/visit-event.md) | Формат события RabbitMQ (согласован) |

## Лицензия

[MIT](LICENSE)
