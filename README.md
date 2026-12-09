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

Код сервиса ещё не написан. В репозитории есть правила работы и черновики
межсервисных контрактов. Инструкции по запуску появятся вместе с кодом.

## Документация

| Документ | Содержание |
| --- | --- |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Ветки, коммиты, PR, версии, CI |
| [docs/README.md](docs/README.md) | Оглавление подробной документации |
| [docs/requirements.md](docs/requirements.md) | Требования ТЗ v2.1 к Redirect Service |
| [docs/design.md](docs/design.md) | Черновик поведения, служебных путей и конфигурации |
| [docs/contracts/link-authorize.md](docs/contracts/link-authorize.md) | Черновик контракта Redirect ↔ Link |
| [docs/contracts/visit-event.md](docs/contracts/visit-event.md) | Черновик формата события RabbitMQ |

## Лицензия

[MIT](LICENSE)
