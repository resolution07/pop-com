# Проброс OP-COM (USB) в WSL — шпаргалка

Инструкция для ноутбука с **Windows + WSL2** (как на основной машине): как пробросить USB-адаптер OP-COM внутрь WSL и Docker.

- Железо: OP-COM USB V2, внутри FTDI FT232RL. В Windows виден как `USB Serial Converter`, VID:PID **`0403:6001`** (AUTO-M3 Ltd. OP-COM USB V2).
- В WSL напрямую USB-устройства не видны — их пробрасывает утилита **usbipd-win**.
- В репозитории уже настроено: `compose.yaml` монтирует устройство по стабильному symlink из `/dev/serial/by-id/` в `/dev/ttyUSB0` контейнера.

---

## 0. Один раз: usbipd-win

Установлен на Windows (проверка в PowerShell):

```powershell
usbipd --version
# usbipd-win 5.3.x
```

Если нет:

```powershell
winget install --interactive --exact dorssel.usbipd-win
```

Из WSL бинарь доступен по пути:

```bash
USBIPD="/mnt/c/Program Files/usbipd-win/usbipd.exe"
```

Для `bind` нужны права администратора (PowerShell/CMD «Запуск от имени администратора»).

---

## 1. Подключить адаптер и найти его BUSID

Вставить OP-COM в USB. В PowerShell (или из WSL через `"$USBIPD" list`):

```powershell
usbipd list
```

Ищем строку с `VID:PID = 0403:6001` (у нас Device: `USB Serial Converter`, может писаться как `USB Serial Converter` / `OP-COM`):

```
BUSID  VID:PID    DEVICE                   STATE
1-9    0403:6001  USB Serial Converter     Not shared / Shared
```

**BUSID** (`1-9`, `1-10`, …) — это физический порт/адрес USB. Он **меняется при переподключении в другой USB-порт** (у нас так и было: `1-9` → `1-10` → `1-9`). Всегда смотри `usbipd list` заново, не полагайся на старый BUSID.

Если `usbipd` не видит устройство — проверь диспетчер устройств Windows / другой USB-порт / кабель.

---

## 2. Один раз зафиксировать устройство за usbipd (bind)

Если в `usbipd list` статус `Not shared` — в **администраторской** PowerShell:

```powershell
usbipd bind --busid 1-9
```

Статус станет `Shared`. Привязка сохраняется (Persisted), но BUSID всё равно надо проверять после переподключения. Если уже `Shared` — шаг пропустить.

---

## 3. Подключить (attach) устройство в WSL

Обычная PowerShell (админ не обязателен) или из WSL:

```powershell
usbipd attach --wsl Ubuntu --busid 1-9
```

Вместо `Ubuntu` — имя дистрибутива из `wsl.exe -l -v`. В usbipd-win 5.x можно `--wsl` без имени (выберет дистрибутив по умолчанию), но лучше указывать явно.

Полезно: флаг `--auto-attach` автоматически переподключает устройство после его выдёргивания/переподключения (пока BUSID не изменился):

```powershell
usbipd attach --wsl Ubuntu --busid 1-9 --auto-attach
```

Из WSL та же команда:

```bash
"/mnt/c/Program Files/usbipd-win/usbipd.exe" attach --wsl Ubuntu --busid 1-9
```

После `attach` устройство пропадает из Windows и появляется в WSL — это нормально. Чтобы вернуть в Windows: `usbipd detach --busid 1-9` (или `usbipd detach --all`).

---

## 4. Проверить устройство в WSL

```bash
lsusb -t
# должно быть: vhci_hcd / Port 001: ... Driver=ftdi_sio

ls -la /dev/ttyUSB* /dev/serial/by-id/
# /dev/ttyUSB0 или /dev/ttyUSB1 ... (номер может меняться!)
# /dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0 -> ../../ttyUSB0
```

Ожидаемый симлинк в `/dev/serial/by-id/`:

```
usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0 -> ../../ttyUSB0
```

Именно на него завязан `compose.yaml`:

```yaml
devices:
  - "/dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0:/dev/ttyUSB0"
```

Поэтому номер `ttyUSB0`/`ttyUSB1` на хосте не важен — внутри контейнера всегда `/dev/ttyUSB0`.

---

## 5. Перезапустить контейнер после подключения/переподключения

Docker пробрасывает device node в контейнер в момент создания контейнера. После каждого `attach`, переподключения или смены `ttyUSB*` контейнер надо **пересоздать**, иначе он держит старый/отсутствующий node (симптом: `input/output error` или устройство «не видно» внутри контейнера):

```bash
cd pop-com
docker compose up -d --force-recreate web
docker compose logs -f web     # ждём "port /dev/ttyUSB0 opened at 500000 baud"
```

Если до этого контейнер упал/не создался — тоже `up -d --force-recreate web`.

Затем открыть `http://localhost:8080` (или проверить API):

```bash
curl -s http://localhost:8080/api/status
# "open": true, "port": "/dev/ttyUSB0", "baud": 500000
```

Проверка связи с адаптером (должен прийти ID `OI123456-1234`):

```bash
curl -s -X POST http://localhost:8080/api/send \
  -H 'Content-Type: application/json' \
  -d '{"payload_hex":"ab","source":"agent","label":"ID"}'
```

В UI: кнопка **«ID адаптера»**.

Для CLI-диагностики (`make probe`) сначала остановить web, чтобы не было двух процессов на одном порту:

```bash
docker compose stop web
make probe
```

---

## 6. Частые проблемы и решения

| Симптом | Причина / решение |
|---|---|
| В WSL `lsusb -t` не показывает устройство `ftdi_sio` | Устройство не сделано `attach` (или BUSID изменился). Смотрим `usbipd list` → `attach --wsl Ubuntu --busid <актуальный>`. |
| `usbipd list`: статус `Not shared` | Нужен `usbipd bind --busid <BUSID>` из **администраторской** PowerShell. |
| После переподключения ничего не работает | BUSID и/или номер `ttyUSB*` изменились. Заново: `usbipd list` → `attach` → `docker compose up -d --force-recreate web`. |
| `error gathering device information while adding custom device "/dev/serial/by-id/...": no such file or directory` при `docker compose up` | В WSL нет symlink (устройство не проброшено или ещё не успело появиться). Проверить `ls -la /dev/serial/by-id/`, сделать `attach`. |
| Контейнер видит старое устройство, `open: false`, `last_error: input/output error` | Пересоздать контейнер после reattach: `docker compose up -d --force-recreate web`. |
| В WSL нет `/dev/serial/by-id/...`, хотя `/dev/ttyUSB0` есть | Подождать 1–2 с после attach или переподключить; проверить `dmesg \| grep -i ftdi`, `dmesg \| grep -i ttyUSB`. |
| Docker-команды в WSL не работают (`docker: command not found` / битый symlink `/usr/bin/docker`) | Запустить Docker Desktop на Windows (из WSL: `cmd.exe /c start "" "C:\Program Files\Docker\Docker\Docker Desktop.exe"`), дождаться сокета `/var/run/docker.sock`. |
| В dmesg: `vhci_hcd: urb->status -104`, `usb 1-1: seqnum max`, `failed to get modem status: -62` | Перегрузка USB/IP (слишком частый polling порта). Не опрашивать порт каждые 2 мс. Сделать `usbipd detach` → `attach` → пересоздать контейнер; при необходимости физически переподключить USB. |
| Адаптер перечисляется, но не отвечает | См. `docs/HANDOFF.md`: вероятно, PIC завис/не сбросился по питанию. Если OP-COM подключён к OBD машины, питание +12В может идти с pin 16 — отключить **и USB, и OBD**, подождать 15 с, подключить обратно. |
| Windows-программы не видят OP-COM | Пока устройство `attach` к WSL, Windows его не видит. Сделать `usbipd detach --busid <BUSID>`. |

Полезные команды usbipd:

```powershell
usbipd list                    # список устройств и статусов
usbipd bind --busid 1-9        # (админ) разрешить проброс
usbipd attach --wsl Ubuntu --busid 1-9
usbipd detach --busid 1-9      # вернуть устройство Windows
usbipd state                   # подробное состояние
```

---

## 7. Короткая шпаргалка «каждый раз после переподключения OP-COM»

```powershell
# Windows (PowerShell), при необходимости — от админа для bind:
usbipd list                                  # найти 0403:6001, запомнить BUSID
usbipd bind   --busid <BUSID>                # только если State = Not shared
usbipd attach --wsl Ubuntu --busid <BUSID>
```

```bash
# WSL:
ls -la /dev/serial/by-id/usb-AUTO-M3_Ltd._OP-COM_USB_V2_OP-COMV2-if00-port0
cd ~/projects/pop-com
docker compose up -d --force-recreate web
docker compose logs --tail 5 web             # "port /dev/ttyUSB0 opened at 500000 baud"
curl -s http://localhost:8080/api/status
```

Или всё из WSL одной строкой:

```bash
USBIPD="/mnt/c/Program Files/usbipd-win/usbipd.exe"
"$USBIPD" list | tr -d '\0' | grep -E 'BUSID|0403:6001'
# подставить BUSID из вывода:
"$USBIPD" attach --wsl Ubuntu --busid <BUSID>
sleep 2
ls -la /dev/serial/by-id/
docker compose up -d --force-recreate web
```
