# Документация Redirect Service

| Документ | Содержание | Статус |
| --- | --- | --- |
| [requirements.md](requirements.md) | Требования ТЗ v2.1 к сервису | Выписка из ТЗ с отметками выполнения |
| [decisions.md](decisions.md) | Решения по пробелам и противоречиям ТЗ, параметры ТЗ 16 | Актуально |
| [configuration.md](configuration.md) | Переменные окружения, логи, служебные endpoints, метрики | Реализовано |
| [development.md](development.md) | Структура кода, запуск, проверки, Docker | Реализовано |
| [ci.md](ci.md) | Workflow, jobs, обязательные проверки, версии инструментов | Реализовано |
| [versioning.md](versioning.md) | Версии по заголовку PR, теги, образ в GHCR | Реализовано |
| [design.md](design.md) | Публичное поведение, служебные пути, логи и метрики | Реализовано |
| [performance.md](performance.md) | Нагрузочный замер p95, стенд, сквозные проверки с Link Service | Замер 16.12.2026 |
| [openapi.yaml](openapi.yaml) | OpenAPI 3.0 публичных и служебных endpoints | Реализовано, проверяется тестом |
| [contracts/link-authorize.md](contracts/link-authorize.md) | Разрешение перехода, межсервисная аутентификация, rate limiting | Согласовано |
| [contracts/visit-event.md](contracts/visit-event.md) | Формат и топология события RabbitMQ | Согласовано, реализовано |

Правило: изменение поведения, API, конфигурации или контракта сопровождается
обновлением соответствующего документа в том же PR. Реализованное поведение
явно отделяется от планов и черновиков.
