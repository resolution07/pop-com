# pop-com

Утилита на Go для общения с USB-адаптером **OP-COM** (AUTO-M3 Ltd. OP-COM USB V2, FTDI FT232RL + PIC18F458) и последующего чтения диагностики Opel Vectra B.

Компиляция и запуск идут внутри Docker-контейнера, на хост ставится только Docker.

## Структура

```
.
├── cmd/
│   ├── pop-com/          # простой ping-пример (исходный код)
│   ├── popcom-web/       # веб-сервер: API + веб-интерфейс
│   └── probe/            # временные диагностические пробы
├── internal/
│   ├── opcom/            # протокол: сборка/разбор кадров, checksum, hex
│   └── server/           # HTTP API, менеджер порта, index.html (go:embed)
├── Dockerfile            # golang:1.25-bookworm + пользователь dev (dialout)
├── compose.yaml          # сервисы dev (компилятор) и web (оболочка)
├── Makefile
├── go.mod, go.sum
└── README.md
```

## Требования

- Запущенный Docker Desktop с WSL-интеграцией (или Docker на Linux).
- OP-COM, проброшенный в WSL как `/dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0` (usbipd-win + `usbipd attach --wsl Ubuntu --busid <BUSID>`). В контейнере он всегда виден как `/dev/ttyUSB0`.

## Быстрый старт на ноутбуке

```bash
git clone git@github.com:resolution07/pop-com.git
cd pop-com

# Windows + WSL2: найти BUSID устройства 0403:6001 и подключить в WSL
"/mnt/c/Program Files/usbipd-win/usbipd.exe" list
"/mnt/c/Program Files/usbipd-win/usbipd.exe" attach --wsl Ubuntu --busid <BUSID>
ls -la /dev/serial/by-id/

# запустить веб-оболочку
make web-bg
# открыть http://localhost:8080, нажать «ID адаптера» (payload AB)
```

- Windows + WSL2: см. подробную инструкцию [`docs/WSL_USB.md`](docs/WSL_USB.md) — `usbipd list` → `usbipd attach --wsl Ubuntu --busid <BUSID>`.
- Если OP-COM отвечает, на `AB` придёт `0E 00 EB 4F 49 31 32 33 34 35 36 2D 31 32 33 34 BD` (ASCII `OI123456-1234`).
- Если ответа нет — см. `docs/HANDOFF.md` (раздел про зависание и полный сброс питания USB + OBD).
- Перед `make probe` останови `web` (`docker compose stop web`): порт может быть открыт только одним процессом.
- **Агенту:** перед началом работы прочитать `AGENTS.md` и `docs/HANDOFF.md`.

## Веб-оболочка

```bash
make web-bg     # собрать и запустить в фоне (порт 8080)
make web-logs   # смотреть логи
make web        # запустить в переднем плане (Ctrl+C)
make down       # остановить контейнеры
```

Открыть в браузере: **http://localhost:8080**

На странице видно:
- статус порта (открыт/закрыт, DTR/RTS, CTS/DSR/RI/DCD);
- поле ввода payload (hex) с автоматическим расчётом кадра `[N][00][payload][checksum]` или ввод сырого кадра;
- режим отправки: побайтно + Drain (рабочий) или целиком (диагностика);
- таймаут ответа и окно тишины;
- быстрые команды (ID адаптера, startup, AA, 74, ECU init/request);
- ленту транзакций: TX/RX байты, разобранные кадры, checksum, ASCII, задержки, ошибки.

## HTTP API

Сервер слушает `http://localhost:8080`, проксируется из WSL на Windows.

- `GET /api/status` — состояние порта и модемных линий.
- `GET /api/transactions?after=<id>&limit=200` — история транзакций с `id > after`, `last_id` и `status`.
- `GET /api/ws` — WebSocket: push-события для веб-интерфейса (`snapshot`, `transaction`, `status`, `cleared`).
- `POST /api/send` — отправить кадр и получить ответ.
- `POST /api/reopen` — закрыть и заново открыть порт (инициализация линий как в opencom).
- `POST /api/lines` — управлять DTR/RTS: `{"dtr": true, "rts": true}`.
- `POST /api/clear` — очистить историю транзакций.

Примеры:

```bash
# ID адаптера (payload AB, checksum добавится сам)
curl -s -X POST http://localhost:8080/api/send \
  -H 'Content-Type: application/json' \
  -d '{"payload_hex":"ab","source":"agent","label":"ID адаптера"}'

# сырой кадр целиком (диагностика: адаптер ответит 03 00 7F 7F 00 01)
curl -s -X POST http://localhost:8080/api/send \
  -H 'Content-Type: application/json' \
  -d '{"raw_hex":"01 00 00 01","mode":"whole","source":"agent"}'

# история
curl -s 'http://localhost:8080/api/transactions?after=0'
```

Поля `POST /api/send`:
- `payload_hex` **или** `raw_hex` (ровно одно);
- `source` — `ui` / `api` / `agent` (отображается в ленте);
- `label` — подпись транзакции;
- `mode` — `bytewise` (по умолчанию, побайтно с `Drain`) или `whole` (всё одним `Write`);
- `timeout_ms` (по умолчанию 400), `quiet_ms` (по умолчанию 30).

## ⚠️ Жёсткое правило безопасности

**Никогда не устраивать перебор/скан неизвестных команд OP-COM и быстрый опрос порта.** Скан 256 однобайтных команд `01 00 XX CS` с опросом каждые 2 мс убил первый адаптер (PIC завис, watchdog отключён). Отправлять только заранее известные проверенные команды, **побайтно с `Drain`**, с паузой 50–100 мс между командами и `ReadTimeout = 20 мс`; при аномалии — немедленно остановиться. Подробности — в `AGENTS.md` и `docs/HANDOFF.md`.

## Протокол OP-COM (что уже выяснено)

- Скорость линии ПК ↔ адаптер: **500000 бод, 8N1**. K-line к ECU (10400/9600) обслуживает сам адаптер.
- Кадр в обе стороны: `[N][0x00][payload N байт][checksum]`, где `checksum = сумма предыдущих байт mod 256`.
- Несколько кадров могут идти подряд (например, 64-байтный ответ из opencom — это ACK `03 00 41 82 00 C6` + 55-байтный кадр ECU).
- Кадры нужно отправлять **побайтно с `Drain`**; при отправке целиком одним `Write` адаптер отвечает `03 00 7F 7F 00 01` (ошибка приёма кадра).
- Команды адаптера (без машины):
  - `01 00 AB AC` → `0E 00 EB 4F 49 31 32 33 34 35 36 2D 31 32 33 34 BD`, payload `EB` + ASCII `OI123456-1234`;
  - `01 00 AA AB` → `03 00 EA 01 64 52`, payload `EA 01 64`;
  - `01 00 74 75` → `03 00 B4 75 00 2C`, payload `B4 75 00`;
  - `02 00 20 07 29` (startup) → `03 00 60 07 00 6A`, payload `60 07 00`.
- Команды к ECU без машины получают только ACK адаптера (`03 00 42 81 00 C6`, `03 00 41 82 00 C6`).

## Тесты

```bash
docker compose run --rm dev go test ./...
```
