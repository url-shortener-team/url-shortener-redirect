# Версии и публикация образа

После слияния PR в `main` CI сам определяет новую версию по заголовку PR,
ставит Git-тег `vX.Y.Z` и публикует Docker-образ в GHCR.

**Статус:** реализовано в [ci.yaml](../.github/workflows/ci.yaml) (jobs
`Release` и `Image`), [publish-image.yaml](../.github/workflows/publish-image.yaml)
и [release.yaml](../.github/workflows/release.yaml). Первая публикация
проверяется после слияния этой автоматизации (см. [первый релиз](#первый-релиз)).

## Источник версии

Версия хранится **только в Git-тегах** `vX.Y.Z` (SemVer). Файла с версией
в репозитории нет, коммитов «bump version» нет: защищённую `main`
([ruleset](../CONTRIBUTING.md#защита-main)) CI не меняет. Тег ставится прямо
на squash-коммит слитого PR.

В бинарник версия попадает при сборке (`-ldflags`, аргументы `VERSION`
и `REVISION` в [Dockerfile](../Dockerfile)):

- `redirect version` печатает `redirect 1.2.0 (<SHA>)`;
- запись `server started` в логе содержит `version` и `revision`;
- метрика `redirect_build_info{version,revision}`;
- OCI-метки образа `org.opencontainers.image.version` и `.revision`.

Локальная сборка без аргументов сообщает `dev (unknown)`.

## Бамп по заголовку PR

Заголовок PR становится сообщением squash-коммита. Формат —
`type(scope)!: description`, его проверяет job `PR title`.

| Условие | Бамп | Пример от `0.3.2` |
| --- | --- | --- |
| `!` после типа/scope или строка `BREAKING CHANGE: описание` в описании PR | MAJOR | `1.0.0` |
| `feat` | MINOR | `0.4.0` |
| `fix`, `perf`, `refactor`, `chore` | PATCH | `0.3.3` |
| `docs`, `test`, `ci`, `build`, `style` | нет | `0.3.2` |

- Несовместимость важнее типа: `docs!: …` тоже даёт MAJOR.
- Поддерживается и `BREAKING-CHANGE:`. Маркер должен начинать строку
  и иметь описание на той же строке; упоминание в тексте не считается.
- Labels GitHub на бамп не влияют.
- Пока версия меньше `1.0.0`, MAJOR всё равно даёт `1.0.0`.

Логика — в [tools/release](../tools/release/release.go) и покрыта тестами;
тест также сверяет правило заголовка с job `PR title`.

## Что происходит после слияния

1. Слияние создаёт push в `main`, CI проверяет этот коммит (все обязательные
   проверки).
2. Job `Release` (только push в `main`, после успеха всех проверок):
   - находит PR, слитый именно этим коммитом (`merge_commit_sha`); если
     такого нет — например, ручной запуск или расписание — релиза нет;
   - берёт последний тег `vX.Y.Z` в истории коммита и считает бамп;
   - ставит аннотированный тег `vX.Y.Z` с сообщением `Release vX.Y.Z (#PR)`
     и отправляет его.
3. Job `Image` собирает образ из того же коммита, проверяет, что бинарник
   сообщает нужную версию и SHA, и публикует его в GHCR.

Данные PR читаются из файлов через `jq`, а не подставляются в shell.

Push-прогоны в `main` не отменяют друг друга, а `Release` выполняется по
одному за раз (`concurrency: release`), поэтому каждый релиз видит тег
предыдущего. GitHub держит в очереди только один ожидающий запуск, поэтому
три слияния подряд за пару минут могут потерять бамп среднего: **следующий
PR лучше сливать после завершения `Release` предыдущего.**

## Образ в GHCR

`ghcr.io/url-shortener-team/url-shortener-redirect`, платформа `linux/amd64`.

| Тег | Пример | Назначение |
| --- | --- | --- |
| `X.Y.Z` | `…/url-shortener-redirect:0.2.0` | Версия сервиса |
| `sha-<полный SHA>` | `…/url-shortener-redirect:sha-38c32a1…` | Коммит, из которого собран образ |

`latest` не публикуется: в compose указывается конкретная версия.
Digest образа — в Summary прогона.

```bash
docker pull ghcr.io/url-shortener-team/url-shortener-redirect:0.2.0
docker run --rm ghcr.io/url-shortener-team/url-shortener-redirect:0.2.0 version
```

Пример для общего compose команды:

```yaml
redirect:
  image: ghcr.io/url-shortener-team/url-shortener-redirect:0.2.0
  env_file: redirect.env
```

## Права

| Job | Права `GITHUB_TOKEN` |
| --- | --- |
| Проверки | `contents: read` |
| `Release` | `contents: write` (тег), `pull-requests: read` (поиск PR) |
| `Image` | `contents: read`, `packages: write` (GHCR) |

Используется встроенный `GITHUB_TOKEN`: PAT, GitHub App и секреты не нужны.
Ruleset `protect-main` защищает только ветку `main`, теги ему не подчиняются.

GitHub при первой публикации создаёт **приватный** пакет. Чтобы образ можно
было скачать без входа в GHCR, его видимость меняют на Public в настройках
пакета (Package settings → Danger Zone). Это настройка организации, а не
workflow.

## Первый релиз

Тегов пока нет. Первый PR с `feat` после слияния этой автоматизации
создаст `v0.1.0`. Чтобы выпустить текущее состояние `main` сразу, тег можно
поставить вручную:

```bash
git switch main && git pull
git tag -a v0.1.0 -m "Release v0.1.0"
git push origin v0.1.0
```

Push тега человеком запускает [release.yaml](../.github/workflows/release.yaml):
он проверяет формат `vX.Y.Z` и то, что коммит есть в `main`, и публикует
образ. Теги, созданные CI через `GITHUB_TOKEN`, по правилам GitHub
workflow не запускают, поэтому образ не публикуется дважды.

## Повтор и ошибки

- **Упал `Image`** (например, нет доступа к GHCR): после исправления —
  Re-run failed jobs. Тег уже есть, образ соберётся из того же коммита.
- **Повтор всего прогона**: `Release` видит, что на коммите уже есть тег,
  и не создаёт второй.
- **Тег уже занят другим коммитом** — job завершается ошибкой, ничего не
  публикуя; разобраться вручную. Теги не переносятся и не удаляются.
- **Ручной тег не в `main` или не `vX.Y.Z`** — `release.yaml` ничего не
  публикует.

GitHub Release и CHANGELOG не создаются автоматически; Release при желании
создаётся вручную на готовом теге.
