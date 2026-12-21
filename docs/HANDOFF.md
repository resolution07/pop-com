# HANDOFF — полная история и технические детали

Документ для агента, который продолжит работу с нуля (после переноса на ноутбук). Здесь всё, что выяснено в первых сессиях: железо, окружение, протокол, эксперименты, текущее состояние и следующие шаги.

Краткая версия и правила — в `AGENTS.md`.

---

## 1. Железо и окружение

- **Адаптер:** AUTO-M3 Ltd. **OP-COM USB V2** (`iSerial OP-COMV2`, внутри **FTDI FT232RL** + **PIC18F458**).
  - В Linux определяется как `0403:6001` (generic FT232R, `bcdDevice 6.00`), `lsusb -t` показывает класс Vendor Specific, драйвер `ftdi_sio`.
  - В `/dev/serial/by-id/` всегда один и тот же symlink:
    `usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0 -> ../../ttyUSB0` (номер `ttyUSB*` может быть 0, 1, …).
  - В `/sys/bus/usb-serial/devices/ttyUSBX/latency_timer` по умолчанию 16; opencom выставляет 2 мс.
- **Машина:** Opel Vectra B (пока к ней НЕ подключались; все эксперименты — на столе, без OBD).
- **Окружение разработки:** Windows + WSL2 Ubuntu 24.04 + Docker Desktop (WSL2 backend). В WSL проброс USB сделан через **usbipd-win** (`/mnt/c/Program Files/usbipd-win/usbipd.exe`).
  - Go на хосте нет; всё в Docker-образе `pop-com-dev` (`golang:1.25-bookworm`), пользователь `dev` uid/gid 1000, группа `dialout`.
  - `docker` в WSL появляется в `/usr/bin/docker` только после запуска Docker Desktop на Windows (симлинк в `/mnt/wsl/docker-desktop/...`). Запуск Docker Desktop из WSL: `cmd.exe /c start "" "C:\Program Files\Docker\Docker\Docker Desktop.exe"`.
  - `usbipd.exe list` показывает шину (`BUSID`, например `1-9`, `1-10`) и состояние (`Shared`/`Not shared`). При каждом физическом переподключении BUSID может меняться! Привязка: `usbipd bind --busid X` (один раз, нужен админ) → `usbipd attach --wsl Ubuntu --busid X` (после каждого подключения/переподключения).
  - После attach в WSL появляется `/dev/ttyUSB0` или `/dev/ttyUSB1`; сам BUSID/Dev N в lsusb меняется при каждом переподключении (Dev 002, 003, 005, 006, 007, 008…).
- **Схема OP-COM:** https://github.com/amnemonic/OP-COM_Clone_Schematic (файлы `OP-COM_p1of4.png` … `p4.png`).
  - Питание: FTDI и PIC питаются от +5В (USB VBUS через диод D3; на OBD pin 16 есть +Vbat 12В, через D1/C1 и, вероятно, LM317 — плата может оставаться под питанием от машины, даже если USB выдернут!). **Проверить гипотезу при подключённом к машине адаптере.**
  - UART-RTS и UART-DTR через транзисторы (R20/R21, NPN) подключены к узлу MCLR/VPP (pin 18 PIC, C7 100n, R19/D3 подтяжка к +5В): чтобы PIC работал, оба сигнала должны быть asserted (`SetRTS(true)`, `SetDTR(true)` → транзисторы закрыты, MCLR высокий). Если хотя бы один deasserted (`false`) — PIC удерживается в сбросе.
  - UART-TX/RX FTDI соединены с UART PIC (RC6/RC7).

---

## 2. Что уже реализовано в проекте

```
.
├── AGENTS.md                     # краткие инструкции агенту
├── README.md                     # описание, быстрый старт, API
├── docs/HANDOFF.md               # этот файл
├── Dockerfile                    # golang:1.25-bookworm + user dev (dialout)
├── compose.yaml                  # сервисы dev (sleep) и web (порт 8080), device by-id -> /dev/ttyUSB0
├── Makefile                      # build/tidy/run/probe/web/web-bg/web-logs/shell/down
├── go.mod / go.sum               # go.bug.st/serial v1.8.0, github.com/gorilla/websocket v1.5.3, golang.org/x/sys
├── cmd/pop-com/main.go           # исходный пример ping (отправляет 4 байта целиком, получает 7F 7F)
├── cmd/popcom-web/main.go        # HTTP-сервер (env POPCOM_ADDR/POPCOM_PORT/POPCOM_BAUD)
├── cmd/probe/main.go             # CLI-диагностика: ID, AA, 74, startup, ECU init/request (побайтно)
├── internal/opcom/frame.go       # Checksum, Encode, ParseFrames, ParseHex + frame_test.go
├── internal/server/server.go     # Service (serial, история), REST API, WebSocket hub
└── internal/server/index.html    # веб-интерфейс (embed), WebSocket live-обновления
```

### Запуск / сборка

```bash
make tidy      # go mod tidy в контейнере
make build     # go build -o bin/pop-com ./cmd/pop-com
make probe     # go run ./cmd/probe (нужен доступ к /dev/ttyUSB0, web должен быть остановлен)
make web-bg    # docker compose up --build -d web -> http://localhost:8080
make web-logs  # логи web
make web       # web в переднем плане
make down      # остановить контейнеры
docker compose run --rm dev go test ./...   # тесты (internal/opcom)
docker compose run --rm dev go vet ./...
```

`compose.yaml` монтирует устройство так (устойчиво к `ttyUSB0/1`):
```yaml
devices:
  - "/dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0:/dev/ttyUSB0"
```
Внутри контейнера порт всегда `/dev/ttyUSB0`.

### Установка latency_timer = 2 мс (как в opencom)

```bash
dev=$(basename "$(readlink -f /dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0)")
docker run --rm --privileged -v /dev/serial/by-id:/dev/serial/by-id:ro -v /sys:/sys:rw alpine:3.20 \
  sh -c "mount -o remount,rw /sys 2>/dev/null || true; echo 2 > /sys/bus/usb-serial/devices/$dev/latency_timer; cat /sys/bus/usb-serial/devices/$dev/latency_timer"
```
(Не обязательно для работы; после каждого переподключения сбрасывается в 16. Нужен только privileged-контейнер; на хосте ничего не ставится.)

---

## 3. Протокол OP-COM (подтверждено на устройстве)

- **Скорость ПК↔адаптер:** 500000 бод, 8N1.
  - Проверяли 9600, 10400, 19200, 38400, 57600, 115200, 230400, 250000, 460800, 500000, 921600, 1M, 1.5M, 2M: чистый ответ только на 500000. На 115200/230400/460800 — искажённые версии того же кадра (`FF FE FE FE`, `FC F8 F8 FC`, `83 80 BF BF 80 81`). 10400 — это скорость K-line к ECU, её обслуживает PIC внутри адаптера.
  - Пробовали 8N2, 8E1, 8O1, 7E1, 7O1, 7N1 на 500000 (когда адаптер ещё отвечал) — рабочий только 8N1.
- **Формат кадра (в обе стороны):**
  ```
  [N] [0x00] [payload: N байт] [checksum]
  checksum = (сумма всех предыдущих байт) & 0xFF
  ```
  - Минимальный кадр 3 байта? (N=0 → `00 00 00`, на практике не использовали).
  - В ответах и запросах может идти несколько кадров подряд.
  - `ParseFrames` в `internal/opcom/frame.go` режет поток на кадры, возвращает `N`, `Payload`, `Checksum`, `HeaderOK`, `ChecksumOK`, `rest` (неполный хвост).
- **Критично: побайтная отправка!**
  - Если отправить весь кадр одним `Write` (одним USB bulk transfer), адаптер отвечает `03 00 7F 7F 00 01` (payload `7F 7F 00`, валидный checksum `01`). Это ошибка приёма кадра (байты летят слишком плотно / без межбайтовой паузы).
  - Если писать по одному байту отдельными `Write` + `Drain` (как в opencom: `port.write_all(&[byte])` + `flush()`), адаптер разбирает кадр и отвечает нормально. В нашем тесте работал даже вариант без `Drain` (отдельные Write), но эталон — `Write([]byte{b})` + `Drain()` на каждый байт.
  - Кадр `01 00 00 01` (ping из исходного `cmd/pop-com`) побайтно вообще не получает ответа (команда `01 00 00` не поддерживается/игнорируется), а целиком — получает `7F 7F`.
  - При отправке побайтно с большими паузами (5–50 мс на байт) в ранних тестах ответа не было; при 100 мс паузах — каждый байт воспринимался как отдельный кадр и получал ошибку. Рабочий вариант: `Write`+`Drain` подряд без искусственных пауз.
- **Чтение ответа:** `SetReadTimeout(20ms)`, читать до `timeout` (300–500 мс), после последнего байта выдерживать `quiet` ~30 мс (таймаут тишины). Не использовать `ReadTimeout` 2–5 мс с частым циклом — перегружает USB/IP.
- **Инициализация линий (как в opencom):** после `serial.Open`: `SetRTS(true)`, `SetDTR(true)`, sleep 100ms, снова `SetRTS(true)`, `SetDTR(true)`, sleep 200ms, `ResetInputBuffer()`.

### Команды адаптера (без машины) — реальные ответы

Формат запроса: payload (hex) → полный кадр `[N][00][payload][cs]`.

| Название | Payload | Полный TX | Полный RX | Разбор RX |
|---|---|---|---|---|
| ID адаптера | `AB` | `01 00 AB AC` | `0E 00 EB 4F 49 31 32 33 34 35 36 2D 31 32 33 34 BD` | N=14, payload `EB` + ASCII `OI123456-1234`, cs=BD |
| AA | `AA` | `01 00 AA AB` | `03 00 EA 01 64 52` | N=3, payload `EA 01 64`, cs=52 |
| 74 | `74` | `01 00 74 75` | `03 00 B4 75 00 2C` | N=3, payload `B4 75 00`, cs=2C |
| Startup | `20 07` | `02 00 20 07 29` | `03 00 60 07 00 6A` | N=3, payload `60 07 00`, cs=6A |
| AC 01 | `AC 01` | `02 00 AC 01 AF` | `03 00 EC 01 00 F0` | ACK |
| 73 01 00 FB | `73 01 00 FB` | `04 00 73 01 00 FB 73` | `03 00 B3 01 00 B7` | ACK |
| 73 02 30 EC | `73 02 30 EC` | `04 00 73 02 30 EC 95` | `03 00 B3 02 00 B8` | ACK |
| 73 04 | `73 04` | `02 00 73 04 79` | `03 00 B3 04 00 BA` | ACK |
| 82 02 | `82 02` | `02 00 82 02 86` | `03 00 C2 02 00 C7` | ACK |
| 73 02 50 E7 | `73 02 50 E7` | `04 00 73 02 50 E7 B0` | `03 00 B3 02 00 B8` | ACK |
| 73 02 00 FB | `73 02 00 FB` | `04 00 73 02 00 FB 74` | `03 00 B3 02 00 B8` | ACK |
| ECU init (KWP StartCommunication) | `02 81 11 F1 81 04` | `06 00 02 81 11 F1 81 04 10` | `03 00 42 81 00 C6` | ACK (без ECU) |
| ECU req 1A 81 1F | `01 82 11 F1 1A 81 1F` | `07 00 01 82 11 F1 1A 81 1F 46` | `03 00 41 82 00 C6` | ACK (без ECU) |
| ECU req 1A 80 1E | `01 82 11 F1 1A 80 1E` | `07 00 01 82 11 F1 1A 80 1E 44` | `03 00 41 82 00 C6` | ACK (без ECU) |
| ECU req 21 01 A6 | `01 82 11 F1 21 01 A6` | `07 00 01 82 11 F1 21 01 A6 54` | `03 00 41 82 00 C6` | ACK (без ECU) |
| Ping | `00` | `01 00 00 01` | (побайтно — тишина; целиком — `03 00 7F 7F 00 01`) | не поддерживается |

**Шаблон ACK** для команд с payload ≥ 2 байт: ответ payload = `[payload[0] | 0x40, payload[1], 0x00]`. Для однобайтных команд (`AA`, `74`, `AB`) — свой payload (`EA 01 64`, `B4 75 00`, `EB` + ASCII).

### Два кадра в 64-байтном примере из opencom

Из README `opencom`:
```
[3,0,65,130,0,198, 55,0,251,178,241,17,97,1,3,5,5,224,1,5,33,84,140,0,105,115,165,127,23,9,10,0,0,0,0,33,0,0,49,40,3,81,81,110,128,18,130,115,0,146,0,0,66,76,128,52,162,0,0,0,1,38,229,252]
```
Это два кадра:
1. `03 00 41 82 00 C6` — ACK адаптера на запрос `07 00 01 82 11 F1 21 01 A6 54` (N=3, payload `41 82 00`, cs=C6).
2. `37 00 FB B2 F1 11 61 01 03 05 05 E0 01 05 21 54 8C 00 69 73 A5 7F 17 09 0A 00 00 00 00 21 00 00 31 28 03 51 51 6E 80 12 82 73 00 92 00 00 42 4C 80 34 A2 00 00 00 01 26 E5 FC` — N=0x37=55, payload 55 байт (начинается `FB B2 … E5`), checksum `FC` (сумма всех предыдущих байт второго кадра = 0xFC). Это уже ответ ECU (Astra G), в opencom из него декодируют: battery_voltage=data[22], coolant=data[26], throttle_voltage=data[35], throttle_pct=data[36], rpm=data[38] (u16*25), injection=data[39], idle_air=data[40], O2_block=data[45], air_fuel=data[49]. **Для Vectra B offsets/команды могут отличаться — проверить на машине.**

### Первоисточник

- **TimKritikos/opencom** — https://github.com/TimKritikos/opencom (Rust, reverse-engineered OP-COM/VauxCom для Astra G 1.4).
  - `src/main.rs`: init, `set_latency_linux(2)`, RTS/DTR (true), sleep 100/200, `clear(Input)`, startup `[0x02,0x00,0x20,0x07,0x29]`, затем `send_command` по байту (`write_all`, `flush`) и чтение.
  - `src/engine_submodule.rs`: init `[0x06,0x00,0x02,0x81,0x11,0xf1,0x81,0x04,0x10]`, запрос `[0x07,0x00,0x01,0x82,0x11,0xf1,0x21,0x01,0xa6,0x54]` (64 байта), декодирование.
  - `src/chassis_submodule.rs`: init `[0x06,0x00,0x02,0x81,0x28,0xf1,0x81,0x1b,0x3e]`, запрос `[0x07,0x00,0x01,0x82,0x28,0xf1,0x21,0x01,0xbd,0x82]`.
  - В истории коммитов был полный список init-команд (см. коммит `d7f7dddf`, diff): `01 00 ab ac`, `01 00 aa ab`, `02 00 ac 01 af`, `01 00 74 75`, `04 00 73 01 00 fb 73`, `04 00 73 02 30 ec 95`, `02 00 73 04 79`, `02 00 82 02 86`, `04 00 73 02 50 e7 b0`, `04 00 73 02 00 fb 74`, `02 00 20 07 29`, `06 00 02 81 11 f1 81 04 10`, `07 00 01 82 11 f1 1a 81 1f 46`, `07 00 01 82 11 f1 1a 80 1e 44`.
  - Их `send_command` ошибочно проверял checksum только по `received[9..len-2]`, потому что считал 64-байтный ответ одним кадром; правильнее парсить поток кадров (как у нас).

---

## 4. Хронология сессий и инцидент с зависанием

1. Первый запуск `cmd/pop-com` (весь кадр `01 00 00 01` одним Write) → `03 00 7F 7F 00 01` стабильно.
2. Проверили разные кадры целиком (`01..`, `02..`, `00 00 00 00`, одиночные байты) — почти на всё один и тот же `7F 7F`, на `00 00 00 00` тишина.
3. Нашли opencom, узнали про побайтную отправку и latency=2.
4. Выставили latency_timer=2 (privileged alpine), отправили opencom-команды **побайтно с Drain** — адаптер ожил, получили ACK, `OI123456-1234`, payload `EA 01 64`, `B4 75 00` и т.д.
5. Запустили скан всех однобайтных payload `01 00 XX CS` (X=0..255) с `ReadTimeout=2ms` и ожиданием до 250 мс на команду. В первом скане: 43 команды ответили (23 «нестандартных» ответа, 20 простых ACK), 213 — без ответа; конец скана (FC..FF) уже был мусором (`02 00 3C FD 3B`, `FE F8 F8 FC`). Вывод начала скана не сохранился (был обрезан `tail`), потерян.
6. После этого адаптер замолчал. В dmesg: `usb 1-1: seqnum max`, `ftdi_sio ttyUSB0: failed to get modem status: -62`, затем `vhci_hcd: connection closed`, `USB disconnect`. Повторный скан (после replug) — 256 пустых ответов.
7. Пытались оживить: `usbipd detach/attach`, USBDEVFS_RESET (ioctl 0x5514, успешно), установка latency=2, перебор baud 9600..2M, форматов 8N2/8E1/8O1/7E1/7O1/7N1, все комбинации DTR/RTS и импульсы, `Break`, полный init opencom — **ответа нет**.
8. Пользователь несколько раз физически переподключал USB (устройство каждый раз получало новый BUSID: 1-9 → 1-10 → 1-9, Dev 005/006/007/008). После самого последнего переподключения (с ожиданием) устройство снова подключено (сейчас `ttyUSB1` на хосте → `/dev/ttyUSB0` в контейнере), порт открывается, `Write`/`Drain` без ошибок, но RX пуст.

### Гипотезы, почему молчит

- **Главная:** PIC не был реально обесточен при переподключении USB, если OP-COM подключён к OBD машины: по схеме +12В с pin 16 может питать +5В-цепь (LM317), и тогда выдёргивание USB не сбрасывает PIC. Нужно отключить **и USB, и OBD-разъём** на 15 секунд. Пользователь ещё не подтвердил, отключал ли OBD-сторону (он сказал «я думал мы работаем без машины» — возможно, адаптер вообще не был подключён к OBD, тогда эта гипотеза мимо).
- Альтернатива: скан перевёл PIC в особый режим (bootloader/ожидание прошивки) или PIC завис без watchdog; тогда поможет только полный сброс питания или перепрошивка (если найдутся прошивка/утилита).
- Менее вероятно: повреждение PIC/FTDI (FTDI перечисляется, открывается, Write/Drain успешны).

### Важные ограничения после инцидента

- 🚨 **ЖЁСТКОЕ ПРАВИЛО (см. `AGENTS.md`):** никогда не запускать перебор/скан неизвестных команд OP-COM (`01 00 XX CS` по всем XX, фаззинг, случайные байты, брутфорс) и не устраивать быстрый опрос порта. Первый адаптер был убит именно сканом 256 однобайтных команд с `ReadTimeout=2ms` и опросом каждые 2 мс. Только заранее известные проверенные команды; новую команду — по одной вручную через UI/API, предварительно найдя документацию/подтверждение.
- **Темп:** `ReadTimeout = 20 мс`, ожидание 300–500 мс, пауза между командами ≥50–100 мс (максимум одна команда в 100 мс). Никаких циклов чаще 100 мс. При аномалии (нет ответа/мусор) — немедленно остановиться и сообщить пользователю.
- Не запускать параллельно несколько контейнеров/процессов на одном `/dev/ttyUSB0`.
- USB/IP в WSL может отвалиться после тысяч URB; `usbipd detach/attach` обычно помогает, но device node в контейнере после этого надо пересоздать (`docker compose up -d --force-recreate web`).

---

## 5. Веб-оболочка, API и WebSocket

- UI: `http://localhost:8080` (порт 8080 публикуется из контейнера `web`, доступен и с Windows через localhost).
- **WebSocket `GET /api/ws`:** при подключении отправляет `{"type":"snapshot","transactions":[…],"last_id":…,"status":{…}}`; далее пушит:
  - `{"type":"transaction","transaction":{…},"status":{…}}` — после каждого `POST /api/send` (включая ошибки открытия порта);
  - `{"type":"status","status":{…}}` — после `reopen`/`lines`;
  - `{"type":"cleared","status":{…}}` — после `clear`.
  UI (index.html) подключается к WS, при обрыве переподключается через 1 с; polling отсутствует.
- REST:
  - `GET /api/status` — `{port, baud, open, dtr, rts, modem:{cts,dsr,ri,dcd}, last_error, transactions, last_id, server_time}`
  - `GET /api/transactions?after=<id>&limit=200` — `{transactions, last_id, status}`
  - `POST /api/send` — body: `payload_hex` ИЛИ `raw_hex`; `source`, `label`, `mode` (`bytewise`/`whole`), `timeout_ms` (400), `quiet_ms` (30). Ответ — объект Transaction (`id, time, time_ms, source, label, mode, tx_hex, tx_frames, rx_hex, rx_frames, rx_rest_hex, rx_first_ms, duration_ms, error`). При ошибке валидации — 400 `{error}`; при ошибке открытия порта — 503 `{error, transaction}` (транзакция сохраняется и пушится в WS).
  - `POST /api/reopen` — переоткрыть порт (с RTS/DTR init).
  - `POST /api/lines` — `{"dtr":true,"rts":true}` (можно одно поле).
  - `POST /api/clear` — очистить историю.
- UI (index.html):
  - тёмная тема, статус порта (DTR/RTS, modem bits), поле payload/raw с превью кадра и checksum, режим побайтно/целиком, timeout/quiet, подпись, быстрые кнопки (ID, Startup, AA, 74, ECU init, ECU request), лента транзакций (TX/RX hex, разобранные кадры, ASCII, checksum OK/✗, задержки, ошибки). Источник `agent` показывается как «АГЕНТ».
  - JS проверен `node --check`; протестирован WS-клиентом (snapshot → transaction → cleared).

---

## 6. Перенос на ноутбук (чек-лист)

> Проброс USB в WSL (usbipd-win, BUSID, ttyUSB, пересоздание контейнера, частые ошибки) подробно описан в отдельном файле: **`docs/WSL_USB.md`**.

1. Клонировать репозиторий:
   ```bash
   git clone git@github.com:resolution07/pop-com.git
   cd pop-com
   ```
2. Убедиться, что Docker работает (`docker version`, `docker compose version`).
3. Подключить OP-COM к ноутбуку:
   - **Windows + WSL2:** `usbipd list` → найти `0403:6001` → (один раз) `usbipd bind --busid <BUSID>` → `usbipd attach --wsl <distro> --busid <BUSID>`. Проверить в WSL: `ls -la /dev/serial/by-id/` (должен быть `usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0`).
   - **Linux:** просто подключить, проверить тот же symlink; при необходимости `sudo usermod -aG dialout $USER` (но контейнер работает от root/uid 1000 с группой dialout, обычно доступ не нужен).
   - Если `by-id` symlink отсутствует или Docker не принимает его в `devices:` — заменить в `compose.yaml` (в обоих сервисах) на `/dev/ttyUSB0:/dev/ttyUSB0` (или актуальный номер).
4. `make web-bg` → открыть `http://localhost:8080`; проверить `curl -s http://localhost:8080/api/status`.
5. В UI нажать быструю команду «ID адаптера» (payload `AB`):
   - Ожидаемый ответ при живом адаптере: `0E 00 EB 4F 49 31 32 33 34 35 36 2D 31 32 33 34 BD` (ASCII `OI123456-1234`).
   - Если ответа нет — см. раздел «зависание»: полный сброс питания (USB + OBD 12В), проверить, что DTR/RTS true, latency timer 2 мс.
6. Для подключения к машине: воткнуть OP-COM в OBD-II Vectra B, включить зажигание (не заводить), в UI отправить:
   - Startup `20 07` → ожидается `60 07 00`;
   - ECU init `02 81 11 F1 81 04` → в машине должен прийти ответ длиннее 6 байт (а не только ACK `42 81 00`);
   - ECU request `01 82 11 F1 21 01 A6` → ожидается ACK `41 82 00` + второй кадр с данными ECU (как 55-байтный во втором кадре примера opencom).
   - Сырые кадры автоматически видны в UI и в истории API; сохранять ответы (можно выгрузить `GET /api/transactions?after=0` в файл для анализа).
7. Если адаптер на ноутбуке оживёт — продолжить по плану ниже.

---

## 7. План дальнейших работ

1. **Восстановить PIC через HV ICSP** (подробно — в `programmer/README.md`): собрать/подключить программатор (Arduino/ESP32 по схеме или PICkit), сначала **считать** текущий дамп (flash/config/EEPROM), затем стереть и залить `FW159.hex` (flash + config), проверить чтением. После полного power cycle проверить `AB`/`20 07` на столе. Если не помогло — искать прошивку/утилиту восстановления или проверить адаптер на другом ПК/софте.
2. **Осторожный скан однобайтных команд** `01 00 XX CS` (X=0x00..0xFF) побайтно, с паузой 20–50 мс, ReadTimeout 20 мс, сохраняя полный вывод. В прошлом скане 43 команды ответили; среди них точно `AB`, `AA`, `74`; остальные интересные ответы потеряны. Цель — найти все команды адаптера (версия прошивки, напряжение, статус, CAN/K-line конфиг).
3. **Расшифровать payload `EA 01 64` (AA) и `B4 75 00` (74)** — менять условия (подключать/отключать OBD 12В, зажигание) и смотреть, какие байты меняются. Возможно, `0x75`/`0x64` — напряжения или версии.
4. **Подключение к Vectra B:** зажигание ON, отправить startup/init/request, собрать реальные ответы ECU (второй кадр). Сохранить дампы в репозиторий/`docs/` (без больших бинарников) или в `logs/` (добавить в `.gitignore` при необходимости).
5. **Определить протокол ECU Vectra B** (KWP2000 по K-line, возможно 10400 бод на стороне машины): команды чтения параметров, DTC; сопоставить с opencom (Astra G) и при необходимости расширить команды/декодеры. Добавить в UI расшифровку кадров/параметров.
6. Поддерживать `docs/HANDOFF.md` в актуальном состоянии после каждой сессии.

---

## 8. Полезные команды

```bash
# usbipd (из WSL)
"/mnt/c/Program Files/usbipd-win/usbipd.exe" list
"/mnt/c/Program Files/usbipd-win/usbipd.exe" attach --wsl Ubuntu --busid <BUSID>

# устройство в WSL
ls -la /dev/serial/by-id/
lsusb -t
dmesg | grep -iE 'ftdi|ttyUSB|vhci' | tail -20

# веб/API
docker compose up -d --force-recreate web
docker compose logs web
curl -s http://localhost:8080/api/status
curl -s -X POST http://localhost:8080/api/send -H 'Content-Type: application/json' -d '{"payload_hex":"ab","source":"agent","label":"ID"}'
curl -s -X POST http://localhost:8080/api/send -H 'Content-Type: application/json' -d '{"payload_hex":"20 07","source":"agent","label":"startup"}'
curl -s -X POST http://localhost:8080/api/reopen
curl -s -X POST http://localhost:8080/api/lines -H 'Content-Type: application/json' -d '{"dtr":true,"rts":true}'
curl -s 'http://localhost:8080/api/transactions?after=0' | python3 -m json.tool | head -100

# тесты
docker compose run --rm dev go test ./...
docker compose run --rm dev go vet ./...
```

---

## 9. Новости с ноутбука (сессия в машине, 2026-12-22)

Пользователь уезжал с ноутбуком и OP-COM, пробовал оживить адаптер в машине. Результаты (подробно — в `programmer/README.md`):

- `OCFlash.exe` из Vaux-Com 2014 дважды сообщил об успешной прошивке, но после перезагрузки адаптер всё равно молчит.
- Проверено, что FTDI реально передаёт данные на 500000 бод (10 КБ ≈ 210 мс), порт открывается; проблема именно на стороне PIC.
- В образе диска Vaux-Com 2014 (`NEW OP COM.iso`, Internet Archive `new-op-com`) найдены и распакованы прошивки: `FW 1.33..1.45 Bootloader.hex`, `FW159.hex`, а также `OCFlash.exe`. На ноутбуке лежат в `C:\Users\user\Desktop\opcom_flash\`.
- `FW159.hex`: `CONFIG4L` (`0x300006`) = `0x81` → `LVP=0` (Low-Voltage Programming отключён) → войти в режим программирования можно только через **HV ICSP** с VPP 9..13.25 В на MCLR/VPP (pin 18 для TQFP-44 / pin 1 для PDIP-40). `CONFIG2H` = `0x0E` → `WDTEN=0` (watchdog отключён — вероятная причина, почему PIC завис после скана и не перезагрузился сам).
- Составлен план DIY ICSP-программатора на Arduino/ESP32 (или PICkit): распиновка ICSP, схема VPP-ключа на PNP+NPN, порядок включения VPP/VDD, чтение дампа → стирание → запись `FW159.hex` → проверка. Чек-лист прогресса — в конце `programmer/README.md` (пока не отмечены пункты «определить корпус PIC и площадки ICSP», «собрать программатор», «сделать скетч/утилиту», «залить FW159.hex», «проверить AB/20 07», «проверить на Vectra B»).

Следующий шаг — ICSP-программатор и прошивка PIC. После оживления адаптера — осторожные проверки (см. раздел 7) и подключение к Vectra B.

---

## 10. Реализация ICSP-программатора (Arduino Uno + picprog)

- Выбран **Arduino Uno** (5 В логика). PIC на плате: `PIC18F458 -1/PT` → TQFP-44.
- Написан скетч `programmer/arduino/icsp_uno/icsp_uno.ino` (проверен компиляцией `avr-g++` с `arduino-core-avr`, без предупреждений; на живом PIC ещё не проверялся):
  - пины Uno: D2=PGC (RB6 pin 16), D3=PGD (RB7 pin 17), D4=VPP-ключ (HIGH = +12В на MCLR/VPP pin 18), D5=MCLR low-side (HIGH = прижать MCLR к GND); общая земля с OP-COM;
  - питание OP-COM остаётся от его USB; `cmd/picprog` открывает OP-COM порт (500000) и управляет DTR/RTS: false/false держит PIC в сбросе (пока подключаем/отключаем провода), true/true отпускает перед ENTER; после EXIT скетч переводит PGC/PGD в high-Z (важно: RB6/RB7 также идут на реле), затем OP-COM снова в сброс;
  - HV ICSP: MCLR low-side → PGC/PGD low output → break-before-make → VPP high (~12В) → задержки; выход из режима: VPP off, PGC/PGD high-Z, импульс сброса;
  - реализованы Table Read (flash построчно `1001`, config/ID/DeviceID побайтно `1000`), EEPROM read `0010`, bulk erase (`E [option]`, 0x80 chip / 0x81 EEPROM), запись flash в single-panel режиме (`3C0006=0`; 3×`1101` + `1111` + NOP с удержанием SCLK P9 2 мс), запись ID (0x200000), config (0x300000..0x30000D, LSB для чётных / MSB для нечётных, GOTO 0x100000), EEPROM (55/AA unlock, задержка 20 мс).
  - Исправления к DS39576C: `WREN` — бит 2 (`0x84A6`), в таблицах 3-2/3-4 опечатка `0x86A6` (это WRERR); EEPROM в HEX по `0xF00000..0xF000FF` (в старом README было 0x0F0000 — исправлено); `P11` для erase/EEPROM — задержка 100/20 мс.
- Написан Go-инструмент `cmd/picprog`: `info`, `dump -out file.hex`, `erase`, `verify -hex file.hex`, `flash -hex FW159.hex -backup backup.hex`. Логика: проверка Device ID (`0x3FFFFE/0x3FFFFF`: ожидается DEVID2=0x08, DEVID1&0xE0=0x60), стирание, запись flash (пропуск FF-чанков), ID, EEPROM (не-FF байты), config, обратное чтение и сверка. `-opcom /dev/ttyUSB0` — удержание/отпускание MCLR через DTR/RTS; `-arduino /dev/ttyACM0` — порт Arduino (115200).
- `internal/ihex` — парсер/писатель Intel HEX (`extended linear address`, checksum, Region/HasNonFF), есть unit-тесты; `internal/picprog` — клиент линейного протокола к Arduino (`<payload>*<XOR>\n`).
- В `compose.yaml` добавлен сервис `prog` (OP-COM by-id → `/dev/ttyUSB0`, Arduino `${ARDUINO_DEVICE:-/dev/ttyACM0}` → `/dev/ttyACM0`), в `Makefile` — `make picprog ARGS="info"` (перед запуском остановить `web`).
- Прошивка `FW159.hex` в репозиторий не коммитится (`programmer/firmware/` в `.gitignore`); пользователь копирует её с ноутбука (`C:\Users\user\Desktop\opcom_flash\Firmwarefiles\FW159.hex`).
- **Следующие шаги:** прозвонить площадки ICSP на плате, собрать VPP-ключ, залить скетч в Arduino, `make picprog ARGS="info"`, затем `dump`, `flash`, `verify`, проверить `AB`/`20 07` на столе.
