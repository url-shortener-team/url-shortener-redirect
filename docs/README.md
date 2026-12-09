# Документация Redirect Service

| Документ | Содержание | Статус |
| --- | --- | --- |
| [requirements.md](requirements.md) | Требования ТЗ v2.1 к сервису | Выписка из ТЗ |
| [configuration.md](configuration.md) | Переменные окружения, логи, служебные endpoints | Реализовано |
| [development.md](development.md) | Структура кода, запуск, проверки, Docker | Реализовано |
| [design.md](design.md) | Публичное поведение, служебные пути, конфигурация | Черновик |
| [contracts/link-authorize.md](contracts/link-authorize.md) | Разрешение перехода, межсервисная аутентификация, rate limiting | Черновик, ждёт согласования с Link |
| [contracts/visit-event.md](contracts/visit-event.md) | Формат и топология события RabbitMQ | Черновик, ждёт согласования с Link |

Правило: изменение поведения, API, конфигурации или контракта сопровождается
обновлением соответствующего документа в том же PR. Реализованное поведение
явно отделяется от планов и черновиков.
