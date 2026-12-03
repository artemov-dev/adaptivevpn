# Установка и управление сервером

## Требования

- VPS с Debian или Ubuntu на AMD64 или ARM64, публичным IPv4 и доступом к `/dev/net/tun`.
- SSH с ключом или паролем и учётной записью с правами `root` или `sudo`.
- Открытый входящий `443/UDP` или другой порт, заданный через `-port`. VPS должен иметь доступ к репозиториям пакетов и `ghcr.io`.

## Установка

На управляющем компьютере распакуйте архив для Linux из выпуска v0.1.5. Используйте Linux или WSL. Релизный `avp-admin` уже содержит digest своего образа. [Архивы и контрольные суммы](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.5)

```sh
./avp-admin setup admin@vpn.example.org
./avp-admin status admin@vpn.example.org
```

Замените адрес своим. Разрешено использовать SSH-алиас. При первом входе сверьте отпечаток ключа хоста с данными провайдера. Установщик настраивает Docker Engine и Compose при необходимости, скачивает образ и проверяет VPN-рукопожатие. Если проверка связи не прошла, проверьте доступность UDP-порта и повторите ту же команду с исходным каталогом профиля.

| Параметр | Назначение |
| --- | --- |
| `-ssh-port` | Порт SSH |
| `-port` | UDP-порт VPN, по умолчанию `443` |
| `-vpn-host` | Публичное имя или IPv4 VPN, если отличается от SSH-адреса |
| `-dns` | IPv4-резолвер через VPN, по умолчанию `9.9.9.9` |
| `-output` | Каталог профиля, по умолчанию `avp-profile/` |
| `-identity`, `-known-hosts` | Пути к ключу SSH и файлу известных хостов |

Из WSL для Windows OpenSSH укажите `-ssh ssh.exe` или `AVP_SSH=ssh.exe`. В этом режиме используются конфигурация и ключи Windows, а пути для SSH-флагов задаются в формате Windows. Для автоматизации `-batch` требует заранее проверенный ключ хоста, вход без пароля и `root` либо `sudo` без пароля.

При сборке `avp-admin` из исходников задайте `-image` с конкретным тегом или digest. Для проверки ещё не выпущенных возможностей используйте образ из соответствующей сборки.

```sh
./avp-admin setup -image ghcr.io/artemov-dev/avp-server:0.1.5 admin@vpn.example.org
```

Профиль сохраняется на управляющем компьютере. Закрытый ключ устройства создаётся локально, по SSH передаётся запрос на сертификат. [Как подключить устройство](CLIENTS.md)

### Установка через PowerShell

Выполните [команду установки клиента в Windows](CLIENTS.md#установка-в-windows). Откройте обычный PowerShell под своей учётной записью. Замените `admin@vpn.example.org` своим SSH-адресом или алиасом.

```powershell
Set-Location "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
$target = 'admin@vpn.example.org'
$profileDir = "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps"
.\avp-admin.exe setup -output $profileDir $target
if ($LASTEXITCODE -eq 0) {
    .\avp-admin.exe policy refresh-ru $target
}
```

При первом SSH-подключении сверьте отпечаток ключа хоста с данными провайдера. После `Setup complete` установщик выводит путь к `client.json`. Храните весь каталог профиля вместе с ключом устройства и используйте тот же каталог при повторе установки на этот VPS. Для другого VPS укажите отдельный каталог через `-output`. [Подключение клиента](CLIENTS.md#подключение-в-windows)

### Мастер установки в Windows

Выполните [команду установки клиента в Windows](CLIENTS.md#установка-в-windows), затем запустите мастер из PowerShell под той же учётной записью:

```powershell
& "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient\avp-setup.exe"
```

При ручной установке запустите `avp-setup.exe` из выбранной папки клиента. Рядом с ним должен находиться `avp-admin.exe` из того же архива. Для сборки из исходников задайте образ сервера при сборке `avp-admin.exe`. [Команды сборки](ARCHITECTURE.md#windows)

1. Введите существующий SSH-алиас или адрес в формате `user@хост`. Для алиаса можно оставить SSH-порт пустым. UDP-порт VPN по умолчанию равен `443`.
2. Нажмите «Установить». В отдельном окне установленный в Windows OpenSSH использует настроенные ключи и показывает запросы на подтверждение отпечатка хоста, ввод пароля SSH или `sudo`. Отпечаток сверьте по панели провайдера.
3. Дождитесь успешной проверки VPN и нажмите «Открыть папку профиля». Для повторной установки с тем же профилем используйте прежний SSH-адрес или алиас и те же параметры портов.

Если мастер уже закрыт, откройте каталог профилей из PowerShell. Файл `client.json` находится в подпапке нужного профиля.

```powershell
explorer.exe "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles"
```

Права Windows ограничивают доступ к профилю текущей учётной записью, SYSTEM и администраторами. Перед первым подключением Windows-клиента [загрузите список подсетей `RU`](#политика-маршрутизации-на-vps). [Клиент OpenSSH в Windows](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)

## Обслуживание и обновление

Сохраняйте резервные копии `/var/lib/adaptivevpn` на VPS и локального каталога профиля. В `data/pki` хранятся закрытые ключи центров сертификации. Стандартная установка передаёт контейнеру `/dev/net/tun` и `NET_ADMIN` и монтирует `data/server` только для чтения.

```sh
./avp-admin status admin@vpn.example.org
./avp-admin logs admin@vpn.example.org
./avp-admin restart admin@vpn.example.org
```

Также доступны `stop` и `start`. `status` показывает версию и состояние контейнера. `logs` выводит последние 80 строк.

Для обновления существующего VPS до v0.1.5 выполните:

```sh
./avp-admin update -version 0.1.5 admin@vpn.example.org
```

`update` использует реестр текущей установки, фиксирует digest новой версии и сохраняет порт и данные. На время пересоздания контейнера активные сессии прерываются. Если новый контейнер не запускается, команда возвращает прежний образ. После обновления проверьте `status` и подключитесь существующим профилем.

## Политика маршрутизации на VPS

Требуется выпуск v0.1.3 или новее. Инициализируйте политику до первого подключения Windows или Android.

```sh
./avp-admin policy refresh-ru admin@vpn.example.org
./avp-admin policy show admin@vpn.example.org
./avp-admin policy add-app admin@vpn.example.org com.example.app
./avp-admin policy remove-app admin@vpn.example.org com.example.app
```

`refresh-ru` загружает актуальный снимок RIPEstat. Для выбора снимка передайте дату `YYYY-MM-DD` после SSH-адреса. Список описывает регистрацию IP-ресурсов по стране. При сбое источника VPS продолжает выдавать сохранённые правила. Одинаковое содержимое сохраняет номер версии.

После первого импорта `avp-admin policy enable-refresh admin@vpn.example.org` включает ежедневный таймер systemd. `disable-refresh` его отключает. Снимок хранится в `/var/lib/adaptivevpn/data/server/policy/current.json` и сохраняется при пересоздании контейнера. Клиенты Windows и Android из v0.1.3 применяют новые правила при следующем подключении. С v0.1.4 они применяют правила во время активного сеанса. [Обновление правил на клиентах](CLIENTS.md#обновление-правил-в-windows-и-android)

Чтобы проверить выдачу политики, запустите CLI с профилем и отдельным файлом кэша для диагностики.

```sh
./avp-client -config avp-profile/client.json -policy-cache avp-profile/diagnostic-policy.json
```

## Приглашения для устройств

Для приглашений и отзыва используйте сервер, `avp-admin` и клиент версии v0.1.4 или новее. Сначала проверьте новый образ с существующим профилем.

### Включение регистрации через avp-admin

В `avp-admin` v0.1.5 включите регистрацию с компьютера владельца через OpenSSH. На VPS нужен работающий сервер v0.1.4 или новее, стандартное подключение каталога `data/server` в Compose и Python 3. При необходимости установите пакет `python3-minimal` на VPS. В PowerShell используйте `$target` и `$sshPort` из [параметров VPS](../README.md#параметры-vps).

```powershell
.\avp-admin.exe invite enable -ssh-port $sshPort $target
```

По умолчанию команда использует `10.73.1.0/29` и DNS `9.9.9.9`. При необходимости передайте `-pool` и `-dns` перед SSH-адресом. Команда проверяет пересечения с маршрутами и адресами устройств, сохраняет `config.json` и `compose.yaml` в закрытом каталоге `/var/lib/adaptivevpn/enrollment-backup-*` и перезапускает контейнер. На время перезапуска активные сеансы прерываются. При ошибке запуска команда восстанавливает прежние файлы и перезапускает сервер с прежними настройками. Повторный запуск с уже включённой регистрацией сохраняет действующий пул и ключи.

### Ручное включение регистрации

Эти шаги подходят для выпущенного `avp-admin` v0.1.4. Перед включением сохраните `.env`, `compose.yaml`, `data/server/config.json` и digest текущего образа. Выполните настройку на VPS от `root`.

```sh
(
set -e
cd /var/lib/adaptivevpn
umask 077
test ! -e data/server/enrollment.key
test ! -e data/server/enrollment.pem
work=$(mktemp -d)
trap 'rm -- "$work/issuer.csr" "$work/issuer.ext"; rmdir -- "$work"' EXIT
install -d -m 0700 data/enrollment
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out data/server/enrollment.key
openssl req -new -key data/server/enrollment.key -subj '/CN=AdaptiveVPN enrollment issuer' -out "$work/issuer.csr"
cat > "$work/issuer.ext" <<'EOF'
basicConstraints=critical,CA:TRUE,pathlen:0
keyUsage=critical,keyCertSign,cRLSign
extendedKeyUsage=clientAuth
EOF
openssl x509 -req -in "$work/issuer.csr" -extfile "$work/issuer.ext" \
  -CA data/pki/client-ca.pem -CAkey data/pki/client-ca.key \
  -set_serial "0x$(openssl rand -hex 16)" -days 365 -out data/server/enrollment.pem
install -m 0644 data/pki/server-ca.pem data/server/server-ca.pem
)
```

Этот блок предназначен для первого включения. Сервер подписывает сертификаты устройств ключом промежуточного центра. Закрытые ключи корневых центров остаются в `data/pki` на VPS. В `data/server/config.json` добавьте поле `enrollment` верхнего уровня.

```json
"enrollment": {
  "state_dir": "/var/lib/adaptivevpn/enrollment",
  "issuer_cert_file": "enrollment.pem",
  "issuer_key_file": "enrollment.key",
  "server_ca_file": "server-ca.pem",
  "ipv4_pool": "10.73.1.0/29",
  "ipv4_dns_servers": ["9.9.9.9"]
}
```

Выберите свободную частную IPv4-подсеть с длиной префикса от `/24` до `/30` и IPv4-резолвер, доступный через VPS. Пул должен быть отделён от настроенных адресов `devices` и действующих IPv4-маршрутов сервера. Пример `/29` даёт шесть адресов устройств. В `compose.yaml` добавьте строку в `services.avp-server.volumes`.

```yaml
- ./data/enrollment:/var/lib/adaptivevpn/enrollment:rw
```

Пересоздайте контейнер командой `docker compose --env-file .env -f compose.yaml up -d --force-recreate --wait`. Активные сессии прервутся на время пересоздания. Для отката восстановите сохранённые файлы и образ и повторите команду. Храните `data/enrollment` вместе с резервной копией установки. После включения управляйте этой установкой через `status`, `restart` и `update`. Повторный `setup` устанавливает стандартный Compose-файл, поэтому для смены версии используйте `update`.

Выпускайте ссылку с компьютера владельца через тот же SSH-алиас, который используете для управления VPS.

```sh
./avp-admin invite create -name 'Домашний Android' -ttl 30m admin@vpn.example.org
```

Команда печатает ссылку в терминал. Чтобы получить QR-код для телефона, добавьте `-qr` и путь к новому PNG за пределами репозитория.

```sh
./avp-admin invite create -name 'Домашний Android' -ttl 30m -qr "$HOME/avp-invite.png" admin@vpn.example.org
```

Передавайте ссылку или PNG получателю по доверенному каналу. Любой, кто получил приглашение до его погашения, может зарегистрировать своё устройство. Сервер сохраняет хеш токена в `data/enrollment/enrollment.json` вместе с выданными сертификатами и адресами. [Формат ссылки и API](PROTOCOL.md#регистрация-по-приглашению)

Для импорта ссылки и QR-кода передайте получателю [инструкцию для клиента](CLIENTS.md).

### Список и отзыв устройств

Список показывает устройства, зарегистрированные по приглашениям. Для каждого видны имя, туннельный IPv4, состояние регистрации и время отзыва в UTC. ID — полный SHA‑256 сертификата. Скопируйте его из нужной строки для отзыва.

```sh
./avp-admin device list admin@vpn.example.org
./avp-admin device revoke -id DEVICE_ID admin@vpn.example.org
```

После записи отзыва новые запросы туннеля и политики с этим сертификатом получают HTTP `403`. Работающий сервер обнаруживает запись при следующей проверке реестра с интервалом 500 мс и закрывает туннель этого устройства. Повтор команды сохраняет исходное время отзыва. Для повторной регистрации выдайте новое приглашение. Профилями из `devices`, включая первоначальный профиль владельца, по-прежнему управляют через `config.json`.

Отозванные записи продолжают занимать свои IPv4-адреса в пуле. Это исключает передачу другому устройству пакетов, предназначенных прежнему адресу. Храните актуальный `data/enrollment/enrollment.json` при обновлении или откате сервера. Восстановление старого снимка реестра отменяет отзывы, записанные после создания снимка. [Протокол отзыва](PROTOCOL.md#отзыв-приглашённых-устройств)

## Откат после включения приглашений

Сохраните актуальный `data/enrollment` и файлы промежуточного центра из `data/server`. Для планового возврата к v0.1.3 восстановите сохранённые `.env`, `compose.yaml` и `data/server/config.json` версии v0.1.3. В `.env` должен быть закреплён digest работающего образа v0.1.3. Убедитесь, что этот образ есть на VPS, и выполните из `/var/lib/adaptivevpn`:

```sh
docker compose --env-file .env -f compose.yaml up -d --force-recreate --pull never --wait
```

На v0.1.3 можно подключиться сохранённым профилем владельца. Профили, выданные через приглашения, возобновят работу после возврата на совместимую версию. При возврате установите совместимый образ через `avp-admin update`, восстановите конфигурацию с `enrollment` и её Compose-файл, затем пересоздайте контейнер. Используйте актуальный реестр, чтобы сохранить сделанные отзывы.
