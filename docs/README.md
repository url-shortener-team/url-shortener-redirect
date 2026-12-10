# Документация Redirect Service

| Документ | Содержание | Статус |
| --- | --- | --- |
| [requirements.md](requirements.md) | Требования ТЗ v2.1 к сервису | Выписка из ТЗ |
| [configuration.md](configuration.md) | Переменные окружения, логи, служебные endpoints | Реализовано |
| [development.md](development.md) | Структура кода, запуск, проверки, Docker | Реализовано |
| [ci.md](ci.md) | Workflow, jobs, обязательные проверки, версии инструментов | Реализовано |
| [design.md](design.md) | Публичное поведение, служебные пути, конфигурация | GET и unlock реализованы, остальное — план |
| [contracts/link-authorize.md](contracts/link-authorize.md) | Разрешение перехода, межсервисная аутентификация, rate limiting | Согласовано |
| [contracts/visit-event.md](contracts/visit-event.md) | Формат и топология события RabbitMQ | Согласовано |

Правило: изменение поведения, API, конфигурации или контракта сопровождается
обновлением соответствующего документа в том же PR. Реализованное поведение
явно отделяется от планов и черновиков.
