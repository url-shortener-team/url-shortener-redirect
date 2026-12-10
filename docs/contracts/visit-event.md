# Контракт события перехода (RabbitMQ)

**Статус: согласовано** с ответственным за Link Service (consumer) 10.12.2026.
Реализовано на стороне Redirect в issue #6 (`internal/events`).

Основание в ТЗ: 6.5, 7, 7.2, 11.2, 16.

## Топология

| Объект | Значение | Кто объявляет |
| --- | --- | --- |
| Exchange | `link.events`, тип `topic`, durable | Обе стороны, с одинаковыми параметрами |
| Routing key | `link.visited` | Redirect (producer) |
| Queue | `link-service.visits`, durable, с dead-letter exchange | Link Service (consumer) |
| DLX / DLQ | на усмотрение Link Service | Link Service |

## Сообщение

Свойства AMQP:

- `content_type: application/json`
- `delivery_mode: 2` (persistent)
- `message_id` = `event_id`
- `timestamp` = `visited_at` (секунды)
- заголовок `x-request-id` — request id публичного запроса, для трассировки

Тело:

```json
{
  "schema_version": 1,
  "event_id": "01939f2c-7b1e-7cc4-9a51-3b2f4c8d9e10",
  "link_id": "2f6b7c1e-3d4a-4f5b-8c9d-0e1f2a3b4c5d",
  "visited_at": "2026-12-09T12:34:56.789Z"
}
```

| Поле | Тип | Описание |
| --- | --- | --- |
| `schema_version` | integer | Версия формата; несовместимое изменение — новая версия |
| `event_id` | UUID | Генерирует Redirect (UUIDv7); ключ идемпотентности consumer |
| `link_id` | UUID | Из ответа `authorize` |
| `visited_at` | string, RFC 3339, UTC, миллисекунды | Момент успешного ответа `authorize` в Redirect |

## Поведение producer (Redirect)

- Событие публикуется только после 200 от `authorize`.
- Публикация с publisher confirms и таймаутом 500 мс (`RABBITMQ_PUBLISH_TIMEOUT`).
- Если брокер недоступен или подтверждение не пришло вовремя — редирект всё равно
  выполняется, событие логируется как потерянное и учитывается в метрике.
  Гарантированная доставка при длительном отказе не требуется (ТЗ 7.2).
- Соединение восстанавливается в фоне; запрос пользователя не ждёт переподключения.

Детали реализации Redirect (на consumer не влияют):

- событие публикуется после того, как 302 отправлен посетителю, поэтому
  ожидание подтверждения не задерживает редирект;
- публикация с флагом `mandatory`: если к exchange не привязана ни одна очередь,
  брокер возвращает сообщение и Redirect пишет предупреждение
  `visit event unroutable` с `event_id`;
- при flow control брокера (`connection.blocked`) события не публикуются
  и логируются как потерянные;
- одновременно ждут подтверждения не больше 256 публикаций;
- метрика опубликованных и потерянных событий — issue #7; до этого потери
  видны в логе `visit event lost`.

## Поведение consumer (Link Service), по ТЗ

- Сохраняет событие в `link_visits`; `event_id UNIQUE` исключает двойной учёт.
- ACK после успешной записи; для некорректных сообщений — ограниченные повторы и DLQ.

## История

| Дата | Изменение |
| --- | --- |
| 09.12.2026 | Черновик Redirect Service |
| 10.12.2026 | Согласовано с Link Service без изменений |
