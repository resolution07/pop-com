# AGENTS.md — инструкции для агента (прочитать первым!)

Этот файл — краткая шпаргалка для новой сессии агента. **Сначала прочитай `docs/HANDOFF.md`** — там полная история, протокол, эксперименты и текущее состояние. Ниже — главное.

💌 **Тебе есть письмо из прошлой сессии: `docs/MESSAGE_TO_SELF.md`.** Прочитай, там коротко и по-человечески.

---

## 🚨 ЖЁСТКОЕ ПРАВИЛО (нарушение уже угробило один OP-COM)

**НИКОГДА не делать перебор/скан неизвестных команд OP-COM и не устраивать быстрый опрос порта.** Именно скан 256 однобайтных команд `01 00 XX CS` с опросом каждые 2 мс убил первый адаптер (PIC завис, `WDTEN=0`, после этого не отвечал).

1. **Запрещено:** автоматический перебор команд, фаззинг, брутфорс `00..FF`, «давай проверим все команды», случайные последовательности байт, сканы неизвестных диапазонов.
2. **Можно отправлять только заранее известные, проверенные команды** (из таблицы ниже / `docs/HANDOFF.md` / `opencom`). Если нужна новая команда — сначала найди документацию/подтверждение, затем тестируй **одну** команду вручную через UI/API и смотри ответ.
3. **Только побайтная отправка** (`Write` + `Drain` на каждый байт) — иначе адаптер отвечает `03 00 7F 7F 00 01` (ошибка приёма кадра).
4. **Темп:** `ReadTimeout = 20 мс`, ожидание ответа 300–500 мс, между командами пауза не менее 50–100 мс. Максимум одна команда в 100 мс. **Никаких циклов опроса чаще 100 мс** (никаких 2–5 мс!).
5. **При аномалии** (нет ответа, мусор, странный кадр) — немедленно остановиться, не продолжать цикл, записать что произошло и сообщить пользователю.
6. Перед любыми экспериментами с новым адаптером — сначала `AB` (ID) и `startup`, и только по одной команде.

---

## Цель проекта

Go-программа для общения с USB-адаптером **OP-COM USB V2** (AUTO-M3 Ltd., FTDI FT232RL + PIC18F458), которая затем должна читать диагностику **Opel Vectra B** через OBD-II.

## Жёсткие правила окружения

- На хосте **ничего не ставить** (ни Go, ни Python-пакеты). Всё собирается и запускается в Docker через `make` / `docker compose`.
- Команды:
  - `make tidy` — `go mod tidy`
  - `make build` — собрать `bin/pop-com`
  - `make test` — `go test ./...` в dev-контейнере
  - `make probe` — диагностический CLI (`cmd/probe`)
  - `make picprog ARGS="info"` — ICSP-программатор PIC18F458 через Arduino Uno (`cmd/picprog`, сервис `prog` в compose; пробрасывает OP-COM `/dev/ttyUSB0` и Arduino `${ARDUINO_DEVICE:-/dev/ttyACM0}`). **Перед запуском останови `web`** — оба открывают `/dev/ttyUSB0`.
  - `make web-bg` — поднять веб-оболочку на `http://localhost:8080` (порт проброшен и доступен с Windows)
  - `make web-logs`, `make down`, `make shell`
- Единственный последовательный порт `/dev/ttyUSB0` внутри контейнера. **Не запускай два процесса с портом одновременно** (перед `make probe` останови `web`: `docker compose stop web`).
- Устройство пробрасывается в compose по symlink из `/dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0` → `/dev/ttyUSB0`. На хосте номер `ttyUSB*` и `usbipd` BUSID могут меняться при каждом переподключении.
- В WSL2 (Windows) устройство пробрасывается через usbipd-win. Найти BUSID: `"/mnt/c/Program Files/usbipd-win/usbipd.exe" list` (ищи `0403:6001`), затем `... attach --wsl Ubuntu --busid <BUSID>`. После переподключения устройства контейнер `web` надо пересоздать (`docker compose up -d --force-recreate web`), чтобы он увидел новый device node. Подробная инструкция со всеми проблемами: **`docs/WSL_USB.md`**.

## Критичные особенности протокола (уже проверено)

- Скорость порта ПК↔адаптер: **500000 бод, 8N1**. Не 10400: 10400 — это K-line к ECU внутри адаптера.
- Формат кадра в обе стороны: `[N][0x00][payload N байт][checksum]`, где `checksum = сумма предыдущих байт mod 256`. Несколько кадров могут идти подряд.
- **Отправлять кадр нужно побайтно, каждый байт отдельным `Write` + `Drain`!** Если отправить весь кадр одним `Write`, адаптер отвечает `03 00 7F 7F 00 01` (payload `7F 7F 00` — ошибка приёма кадра).
- Читать с `SetReadTimeout(20ms)`, ждать до `timeout` (обычно 300–500 мс), после последнего байта выдерживать тишину `quiet` (~30 мс). **Не опрашивать порт каждые 2 мс и не слать сотни команд без пауз** — это переполняет USB/IP (`seqnum max` в dmesg) и вешает канал.
- Инициализация линий при открытии порта (как в opencom): `SetRTS(true)`, `SetDTR(true)`, пауза 100 мс, повторить, пауза 200 мс, `ResetInputBuffer()`. По схеме RTS/DTR через транзисторы подключены к MCLR/VPP PIC: оба должны быть asserted (`true`), иначе PIC в сбросе.
- `latency_timer` FTDI в opencom выставляется в 2 мс. Из контейнера это делается только privileged-контейнером (см. `docs/HANDOFF.md`); не обязательно для работы, но ускоряет ответы.

## Известные команды и ответы (без машины)

| Запрос (payload) | Полный кадр TX | Ответ RX (payload) | Смысл |
|---|---|---|---|
| `AB` | `01 00 AB AC` | `0E 00 EB 4F 49 31 32 33 34 35 36 2D 31 32 33 34 BD` (`EB` + ASCII `OI123456-1234`) | ID/серийник адаптера |
| `AA` | `01 00 AA AB` | `03 00 EA 01 64 52` (`EA 01 64`) | неизвестно, расшифровать |
| `74` | `01 00 74 75` | `03 00 B4 75 00 2C` (`B4 75 00`) | неизвестно, расшифровать |
| `20 07` | `02 00 20 07 29` | `03 00 60 07 00 6A` (`60 07 00`) | startup ACK |
| `02 81 11 F1 81 04` | `06 00 02 81 11 F1 81 04 10` | `03 00 42 81 00 C6` (только ACK адаптера) | ECU init (KWP StartCommunication) |
| `01 82 11 F1 21 01 A6` | `07 00 01 82 11 F1 21 01 A6 54` | `03 00 41 82 00 C6` (только ACK, без ECU) | запрос данных двигателя |

- Общий шаблон ACK адаптера на команды с payload ≥2 байт: payload ответа `[payload[0]|0x40, payload[1], 0x00]`, checksum в конце.
- 64-байтный «ответ» из README `opencom` — это **два кадра подряд**: `03 00 41 82 00 C6` (ACK) + `37 00 [55 байт payload] FC` (ответ ECU).
- Репозиторий-источник: https://github.com/TimKritikos/opencom (реверс OP-COM, протокол/команды/декодирование Astra G). В `docs/HANDOFF.md` приведены команды и структура.

## Текущее состояние (важно!)

- **Адаптер не отвечает ни на что** после того, как в первой сессии мы прогнали быстрый скан 256 однобайтных команд `01 00 XX CS` (опрос каждые 2 мс → USB/IP `seqnum max`).
- На ноутбуке (в машине) пользователь попробовал `OCFlash.exe` из Vaux-Com 2014: дважды «прошивка успешна», но адаптер после перезагрузки всё равно молчит. FTDI живой (`0403:6001`, передача на 500000 бод проверена), но PIC не выходит на связь.
- Найдены прошивки `FW159.hex` (и 1.33–1.45) из образа Vaux-Com 2014, распакованы на ноутбуке в `C:\Users\user\Desktop\opcom_flash\`. В `FW159.hex` у `CONFIG4L` (`0x300006`) `LVP=0` → нужен **HV ICSP** (VPP 9..13.25 В на MCLR/VPP, pin 18 TQFP-44), `WDTEN=0` (watchdog отключён — вероятно, поэтому PIC завис и сам не вышел из состояния).
- Полный сброс питания USB (и проверка на заведённой машине) не помогли. Предыдущая гипотеза про питание от OBD не подтвердилась как причина.
- **План восстановления — ICSP-программатор + прошивка `FW159.hex`.** Выбран **Arduino Uno** (5 В логика): D2=PGC, D3=PGD, D4=VPP-ключ, D5=MCLR-low-side. PIC на плате: `PIC18F458 -1/PT` (TQFP-44): MCLR/VPP pin 18, PGC pin 16, PGD pin 17, PGM pin 15, VDD pins 7/28, VSS pins 6/29. Подробности, схема VPP-ключа и чек-лист: **`programmer/README.md`**.
- **Инструменты ICSP уже написаны, но на реальном железе ещё не проверялись:**
  - `programmer/arduino/icsp_uno/icsp_uno.ino` — скетч Arduino Uno (компилируется через `avr-g++`/`arduino-core-avr`, без предупреждений); команды `PING/ENTER/EXIT/R/W/C/I/P/E`, XOR-checksum, прямые PORTD-операции.
  - `cmd/picprog` — Go-утилита: `info`, `dump -out backup.hex`, `erase`, `flash -hex FW159.hex -backup backup.hex`, `verify -hex FW159.hex`. Сама открывает OP-COM-порт и управляет DTR/RTS (false = PIC в сбросе, true = отпущен перед ENTER), проверяет Device ID PIC18F458.
  - `internal/ihex` — Intel HEX парсер/писатель (+ тесты), `internal/picprog` — протокол к Arduino.
  - `compose.yaml` сервис `prog`, `Makefile` цель `picprog`: `make picprog ARGS="info"` (перед этим `docker compose stop web`, Arduino должен быть в WSL как `/dev/ttyACM0` или задать `ARDUINO_DEVICE`).
- Важные находки/исправления спецификации DS39576C: `BSF EECON1, WREN` = `0x84A6` (бит 2; в таблицах 3-2/3-4 опечатка `0x86A6` = WRERR); EEPROM в HEX по адресу `0xF00000..0xF000FF` (не `0x0F0000`); чтение config/ID — через `setTBLPTR` на каждый байт + Table Read без инкремента; flash — `TBLRD *+` после установки указателя.
- Веб-оболочка, API и WebSocket работают; при молчащем адаптере транзакции просто имеют пустой RX.

## Карта кода

```
cmd/pop-com/main.go        # исходный ping-пример (не основной)
cmd/popcom-web/main.go     # HTTP-сервер: env POPCOM_ADDR/POPCOM_PORT/POPCOM_BAUD
cmd/probe/main.go          # диагностический CLI (ID, AA, 74, startup, ECU init/request)
cmd/picprog/main.go        # ICSP-программатор PIC18F458 через Arduino (info/dump/erase/flash/verify)
internal/opcom/frame.go    # Checksum, Encode, ParseFrames, ParseHex (+ тесты в frame_test.go)
internal/server/server.go  # Service (порт, DTR/RTS, обмен, история), REST API, WebSocket hub
internal/server/index.html # веб-интерфейс (go:embed), обновляется по /api/ws
internal/ihex/             # Intel HEX парсер/писатель (+ тесты)
internal/picprog/          # клиент протокола Arduino ICSP (строки с XOR-checksum)
docs/HANDOFF.md            # полная история и детали
docs/WSL_USB.md            # проброс USB в WSL через usbipd-win
docs/MESSAGE_TO_SELF.md    # шуточное письмо будущему себе
programmer/README.md       # восстановление PIC18F458: ICSP, прошивки FW159.hex, схема программатора
programmer/arduino/icsp_uno/icsp_uno.ino  # скетч Arduino Uno (HV ICSP)
```

## API (для агента и UI)

- `GET /api/status`
- `GET /api/transactions?after=<id>&limit=200`
- `GET /api/ws` — WebSocket: `snapshot` при подключении, затем `transaction`, `status`, `cleared`.
- `POST /api/send` — JSON: `payload_hex` ИЛИ `raw_hex`; опционально `source` (`ui`/`api`/`agent`), `label`, `mode` (`bytewise` по умолчанию / `whole` для диагностики), `timeout_ms` (400), `quiet_ms` (30).
- `POST /api/reopen`, `POST /api/lines` (`{"dtr":true,"rts":true}`), `POST /api/clear`.

Примеры:
```bash
curl -s -X POST http://localhost:8080/api/send -H 'Content-Type: application/json' \
  -d '{"payload_hex":"ab","source":"agent","label":"ID"}'
curl -s -X POST http://localhost:8080/api/send -H 'Content-Type: application/json' \
  -d '{"payload_hex":"20 07","source":"agent","label":"startup"}'
```
В UI источник `agent` показывается как «АГЕНТ», `ui` — «UI».

## Что делать дальше (план)

1. **Восстановить PIC через HV ICSP** (подробно — в `programmer/README.md`):
   - подключить Arduino Uno по схеме (D2=PGC pin16, D3=PGD pin17 через 220–330 Ом; D4=VPP-ключ на MCLR/VPP pin18; D5=MCLR-low-side; GND общий; питание платы — её USB);
   - загрузить `programmer/arduino/icsp_uno/icsp_uno.ino`, скопировать `FW159.hex` в `programmer/firmware/`, остановить `web`;
   - `make picprog ARGS="info"` → ожидается `PIC18F458 detected` (DEVID2=0x08, DEVID1=011x xxxx); если FF/00 — проверить VPP 9..13.25 В, PGC/PGD, GND, питание;
   - `make picprog ARGS="dump -out backup.hex"` → сохранить текущий дамп;
   - `make picprog ARGS="flash -hex programmer/firmware/FW159.hex -backup backup_before_flash.hex"` → стереть/записать/проверить;
   - отключить программатор, проверить `AB`/`20 07` на столе через `make web-bg`.
2. Если адаптер ожил — **аккуратно** (пауза 20–50 мс между командами, read timeout 20 мс) просканировать однобайтные команды `01 00 XX CS`, сохраняя полный вывод в файл; найти все команды адаптера и расшифровать payload `EA 01 64`, `B4 75 00` (возможно, версия/напряжение/статус).
3. Подключить адаптер к OBD-II Vectra B (зажигание включено), в UI/через API отправить startup → ECU init (`02 81 11 F1 81 04`) → запросы данных (`01 82 11 F1 21 01 A6`), смотреть реальные ответы ECU (кадры длиннее 6 байт, как 64-байтный пример) и логировать их.
4. По мере накопления дампов добавить декодирование параметров Vectra B (в opencom есть пример для Astra G: RPM, ОЖ, напряжение и т.д.).
5. Добавить тесты на новые кадры/парсеры, обновлять `docs/HANDOFF.md` по мере находок.

## Git

- Remote: `origin` = `git@github.com:resolution07/pop-com.git`, ветка `master`.
- При изменениях: `git add -A && git commit -m "..." && git push`.
- Не коммитить `bin/`, `*.exe` (см. `.gitignore`).
