# CI

Проверки выполняет GitHub Actions. Workflow:

- [ci.yaml](../.github/workflows/ci.yaml) — проверки кода;
- [pr-title.yaml](../.github/workflows/pr-title.yaml) — проверка заголовка PR.

## Когда запускается

| Событие | ci.yaml | pr-title.yaml |
| --- | --- | --- |
| Открытие PR, новый push в PR, повторное открытие | да | да |
| Редактирование заголовка/описания PR | нет | да |
| Push в `main` (после слияния) | да | нет |
| Еженедельно, понедельник 06:23 UTC | да | нет |
| Вручную (`workflow_dispatch`) | да | нет |

Проверка заголовка вынесена в отдельный workflow: правка заголовка не должна
отменять или пропускать уже идущий прогон тестов. Новый push в тот же PR
отменяет устаревший прогон (`concurrency`).

## Jobs

| Job | Что проверяет |
| --- | --- |
| `Lint` | `go mod tidy -diff`, `go vet`, golangci-lint по [.golangci.yml](../.golangci.yml) |
| `Unit tests` | `go test -race` с покрытием, включая тесты на Redis и RabbitMQ (сервис-контейнеры `redis:8-alpine` и `rabbitmq:4-alpine`, `REDIS_TEST_ADDR`, `RABBITMQ_TEST_URL`); сводка покрытия — в Summary прогона |
| `Vulnerability check` | govulncheck: известные уязвимости в зависимостях и стандартной библиотеке (Go берётся последний патч) |
| `Secrets scan` | gitleaks по всей истории Git; найденные значения в логе скрыты |
| `Docker build` | Сборка образа и запуск контейнера до статуса `healthy` |
| `PR title` | Заголовок соответствует `type(scope)!: description` |

Еженедельный запуск нужен для govulncheck: новые уязвимости публикуются
и без изменений в коде.

## Линтеры

Набор `standard` (errcheck, govet, ineffassign, staticcheck, unused) и
дополнительно: bodyclose, errorlint, gosec, misspell, noctx, revive,
unconvert, usestdlibvars. Форматирование — gofmt и goimports.
В тестах отключены gosec и noctx.

## Обязательные проверки

Все jobs выше обязательны в ruleset `protect-main`: PR нельзя слить,
пока любая из них не пройдена. Имена проверок в ruleset совпадают с полем
`name` jobs — при переименовании job нужно обновить ruleset.

## Версии

Actions закреплены по SHA коммита (с комментарием версии), инструменты —
по точной версии; архив gitleaks проверяется по SHA-256. Версии задаются
в блоке `env` ci.yaml. `GITHUB_TOKEN` имеет только `contents: read`
(в pr-title.yaml — без прав).

## Проверить локально

```bash
gofmt -l . && go vet ./... && go test -race ./...
golangci-lint run ./...                                     # если установлен
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
```
