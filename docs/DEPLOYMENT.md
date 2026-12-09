# Установка и управление сервером

## Требования

- VPS с Debian или Ubuntu на AMD64 или ARM64, публичным IPv4 и доступом к `/dev/net/tun`.
- SSH с ключом или паролем и учётной записью с правами `root` или `sudo`.
- Открытые входящие порты SSH и `443/UDP` для VPN. Если `443/UDP` занят, откройте другой UDP-порт в правилах провайдера и межсетевом экране VPS и задайте его через `-port`. VPS должен иметь доступ к репозиториям пакетов и `ghcr.io`.

## SSH-алиас и VPS по умолчанию

В Windows настройте файл `$HOME\.ssh\config`, в Linux — `~/.ssh/config`. Подставьте адрес, пользователя и SSH-порт своего VPS. Если SSH использует ключ вне стандартных путей, добавьте `IdentityFile` с путём к нему.

```sshconfig
Host avp-vps
    HostName vpn.example.org
    User admin
    Port 2222
```

Проверьте вход командой `ssh avp-vps`. При первом входе сверьте отпечаток ключа хоста по данным провайдера.

В `avp-admin` v0.1.6 сохраните алиас один раз из обычного терминала Windows или Linux. Для этой настройки достаточно обновить `avp-admin`.

```sh
avp-admin target set avp-vps
avp-admin target show
avp-admin status
```

Чтобы сменить VPS по умолчанию, снова выполните `target set`. Команда `avp-admin target clear` очищает настройку. Имя сохраняется для текущего пользователя в `%APPDATA%\adaptivevpn\admin-target` на Windows и в `${XDG_CONFIG_HOME:-$HOME/.config}/adaptivevpn/admin-target` на Linux.

Явно указанный SSH-алиас или адрес применяется только к текущей команде. `-ssh-port` также переопределяет порт для одного вызова.

```sh
avp-admin status avp-test
avp-admin status -ssh-port 2223 avp-test
avp-admin policy add-app avp-test com.example.app
```

В v0.1.5 передавайте SSH-алиас явно. Для `policy add-app`, `policy remove-app` и `policy refresh-ru` с датой алиас идёт перед именем пакета или датой. Например, `avp-admin status avp-vps` или `avp-admin policy add-app avp-vps com.example.app`.

## Установка

[Установите инструменты Linux](../README.md#установка-инструментов-в-linux) и настройте [VPS по умолчанию](#ssh-алиас-и-vps-по-умолчанию). Релизный `avp-admin` уже содержит digest своего образа.

```sh
profile_dir="${XDG_CONFIG_HOME:-$HOME/.config}/adaptivevpn/owner-profiles/vps"
avp-admin setup -output "$profile_dir"
avp-admin status
```

При первом входе сверьте отпечаток ключа хоста с данными провайдера. Установщик настраивает Docker Engine и Compose при необходимости, скачивает образ и проверяет VPN-рукопожатие. Если проверка связи не прошла, проверьте доступность UDP-порта и повторите ту же команду с исходным каталогом профиля.

| Параметр | Назначение |
| --- | --- |
| `-ssh-port` | Порт SSH |
| `-port` | UDP-порт VPN, по умолчанию `443` |
| `-vpn-host` | Публичное имя или IPv4 VPN, если отличается от SSH-адреса |
| `-dns` | IPv4-резолвер через VPN, по умолчанию `9.9.9.9` |
| `-output` | Каталог профиля, по умолчанию `avp-profile/` |
| `-identity`, `-known-hosts` | Пути к ключу SSH и файлу известных хостов |

Из WSL для Windows OpenSSH укажите `-ssh ssh.exe` или `AVP_SSH=ssh.exe`. В этом режиме используются конфигурация и ключи Windows, а пути для SSH-флагов задаются в формате Windows. Для автоматизации `-batch` требует заранее проверенный ключ хоста, вход без пароля и `root` либо `sudo` без пароля.

Если собрали `avp-admin` из исходников, поместите бинарник в `~/.local/bin` и задайте `-image` с конкретным тегом или digest. Для проверки ещё не выпущенных возможностей используйте образ из соответствующей сборки.

```sh
avp-admin setup -image ghcr.io/artemov-dev/avp-server:0.1.15
```

Профиль сохраняется на управляющем компьютере. Закрытый ключ устройства создаётся локально, по SSH передаётся запрос на сертификат. [Как подключить устройство](CLIENTS.md)

### Установка через PowerShell

Установите [клиент в Windows](CLIENTS.md#установка-в-windows) и настройте [VPS по умолчанию](#ssh-алиас-и-vps-по-умолчанию) в обычном PowerShell.

Проверьте наличие OpenSSH командой `Get-Command ssh.exe`. Если клиента нет, установите компонент из PowerShell от имени администратора, затем вернитесь к обычному PowerShell. [Установка OpenSSH в Windows](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)

```powershell
Add-WindowsCapability -Online -Name OpenSSH.Client~~~~0.0.1.0
```

Проверьте SSH-вход. При первом подключении сверьте отпечаток ключа хоста по данным провайдера.

```powershell
ssh.exe avp-vps
```

В SSH-сеансе проверьте `/dev/net/tun` командой `ls -l /dev/net/tun`. Если вошли под обычным пользователем, проверьте права через `sudo -v`. Выйдите из SSH командой `exit`.

```powershell
$vpnPort = 443
$profileDir = "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps"
avp-admin setup -port $vpnPort -output $profileDir
if ($LASTEXITCODE -eq 0) {
    avp-admin policy refresh-ru
}
```

Если ключ лежит вне стандартных путей OpenSSH, задайте его в SSH-алиасе или передайте `-identity` с путём к ключу при запуске. Если публичный адрес VPN отличается от хоста из SSH-конфигурации, укажите его через `-vpn-host`.

После `Setup complete` установщик выводит путь к `client.json`. Храните каталог профиля вместе с ключом устройства и используйте тот же каталог при повторе установки на этот VPS. Для другого VPS задайте отдельный каталог через `-output`. [Подключение клиента](CLIENTS.md#подключение-в-windows)

При ошибке `the profile directory belongs to another VPN endpoint` посмотрите сохранённый адрес и порт.

```powershell
Get-Content -LiteralPath "$profileDir\.endpoint"
```

Для прежнего VPS используйте прежний адрес и UDP-порт. Если сервер уже работает, подключитесь с сохранённым `client.json`. Для нового VPS задайте другой `$profileDir`, например `"$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps-2"`, и повторите `setup`.

### Мастер установки в Windows

Выполните [команду установки клиента в Windows](CLIENTS.md#установка-в-windows), затем запустите мастер из PowerShell под той же учётной записью:

```powershell
avp-setup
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
avp-admin status
avp-admin logs
avp-admin restart
```

Также доступны `stop` и `start`. `status` показывает версию и состояние контейнера. `logs` выводит последние 80 строк.

Выберите целевую опубликованную версию сервера. Пример обновления до v0.1.15.

```sh
avp-admin update -version 0.1.15
```

`update` использует реестр текущей установки, фиксирует digest новой версии и сохраняет порт и данные. На время пересоздания контейнера активные сессии прерываются. Если новый контейнер не запускается, команда возвращает прежний образ. После обновления проверьте `status` и подключитесь существующим профилем.

### Удаление сервера

Для команды нужен `avp-admin` v0.1.6 или новее. Для стандартной установки из `avp-admin setup` выполните команду с управляющего компьютера. Используйте [VPS по умолчанию](#ssh-алиас-и-vps-по-умолчанию) или укажите алиас в команде.

```sh
avp-admin uninstall
```

Команда через SSH останавливает сеансы, удаляет контейнер, сеть Compose и используемый проектом образ, а также отключает таймер обновления списка RU, если он был настроен. Она переносит настройки, ключи, данные регистрации и файлы таймера в закрытый каталог `/var/lib/adaptivevpn-backup.*` на VPS и выводит его точный путь. Храните эту копию как закрытый ключ. Для новой установки с новой идентичностью создайте новый каталог профиля через `setup -output`.

## Политика маршрутизации на VPS

Требуется выпуск v0.1.3 или новее. Инициализируйте политику до первого подключения Windows или Android.

```sh
avp-admin policy refresh-ru
avp-admin policy show
avp-admin policy list-apps
avp-admin policy add-app com.example.app
avp-admin policy remove-app com.example.app
```

`refresh-ru` загружает актуальный снимок RIPEstat. Для выбора снимка используйте `avp-admin policy refresh-ru -date YYYY-MM-DD`. Прежний синтаксис с явным алиасом и датой также доступен. Список описывает регистрацию IP-ресурсов по стране. При сбое источника VPS продолжает выдавать сохранённые правила. Одинаковое содержимое сохраняет номер версии.

Подставьте имя пакета приложения вместо `com.example.app`. Исключения действуют для Android-клиентов этого VPS. Для `list-apps` нужны `avp-admin` и сервер версии v0.1.6 или новее. Команда выводит по одному пакету на строку. Пустой вывод означает, что исключений пока нет. В v0.1.5 выполните `avp-admin policy show avp-vps` и посмотрите поле `android_excluded_packages`.

После первого импорта `avp-admin policy enable-refresh` включает ежедневный таймер systemd. `refresh-status` показывает текущее состояние таймера, а `disable-refresh` его отключает. Снимок хранится в `/var/lib/adaptivevpn/data/server/policy/current.json` и сохраняется при пересоздании контейнера. Клиенты Windows и Android из v0.1.3 применяют новые правила при следующем подключении. С v0.1.4 они применяют правила во время активного сеанса. [Обновление правил на клиентах](CLIENTS.md#обновление-правил-в-windows-и-android)

VPS отдаёт полный список `RU`. Чтобы включить режим совместимости на телефоне, достаточно версии Android-клиента с разделом «Прямые маршруты RU». Режим выбирается отдельно на каждом устройстве. [Настройка Android](CLIENTS.md#режим-совместимости-для-маршрутов-ru)

Чтобы проверить выдачу политики, запустите CLI с профилем и отдельным файлом кэша для диагностики.

```sh
avp-client -config "$profile_dir/client.json" -policy-cache "$profile_dir/diagnostic-policy.json"
```

## Приглашения для устройств

Для приглашений и отзыва используйте сервер и `avp-admin` версии v0.1.4 или новее. Для импорта приглашений в Linux нужен `avp-client` v0.1.6 или новее. Сначала проверьте новый серверный образ с существующим профилем.

На сервере v0.1.3 команда `invite create` выводит `Usage of avp-server`. Сохраните данные сервера и [обновите сервер](#обслуживание-и-обновление) перед выдачей приглашения. Если версия поддерживает приглашения и выводит `enrollment is disabled`, включите регистрацию один раз.

### Включение регистрации через avp-admin

В `avp-admin` v0.1.5 или новее включите регистрацию с компьютера владельца через OpenSSH. На VPS нужен работающий сервер v0.1.4 или новее, стандартное подключение каталога `data/server` в Compose и Python 3. При необходимости установите пакет `python3-minimal` на VPS. Для v0.1.5 укажите алиас VPS явно.

```sh
avp-admin invite enable
```

По умолчанию команда использует `10.73.1.0/29` и DNS `9.9.9.9`. При необходимости передайте `-pool` и `-dns` перед SSH-адресом. Команда проверяет пересечения с маршрутами и адресами устройств, сохраняет `config.json` и `compose.yaml` в закрытом каталоге `/var/lib/adaptivevpn/enrollment-backup-*` и перезапускает контейнер. На время перезапуска активные сеансы прерываются. При ошибке запуска команда восстанавливает прежние файлы и перезапускает сервер с прежними настройками. Повторный запуск с уже включённой регистрацией сохраняет действующий пул и ключи.

### Ручное включение регистрации

Эти шаги подходят для выпущенного `avp-admin` v0.1.4. Выполните настройку на VPS от `root`. Сохраните `.env`, `compose.yaml` и `data/server/config.json`. Для отката понадобится путь, который выведет команда.

```sh
cd /var/lib/adaptivevpn
backup=$(mktemp -d /root/adaptivevpn-before-enrollment.XXXXXX)
cp -p .env compose.yaml data/server/config.json "$backup/"
printf '%s\n' "$backup"
```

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

Проверьте Compose-конфигурацию и пересоздайте контейнер. Активные сессии прервутся на время пересоздания.

```sh
docker compose --env-file .env -f compose.yaml config -q &&
    docker compose --env-file .env -f compose.yaml up -d --force-recreate --wait
```

Если контейнер не запускается, подставьте ранее сохранённый путь и выполните откат.

```sh
cd /var/lib/adaptivevpn
backup=/root/adaptivevpn-before-enrollment.XXXXXX
cp -p "$backup/.env" "$backup/compose.yaml" .
cp -p "$backup/config.json" data/server/config.json
docker compose --env-file .env -f compose.yaml up -d --force-recreate --pull never --wait
```

Храните `data/enrollment` вместе с резервной копией установки. После включения управляйте этой установкой через `status`, `restart` и `update`. Повторный `setup` устанавливает стандартный Compose-файл, поэтому для смены версии используйте `update`.

### Выдача приглашения

Выпускайте ссылку с компьютера владельца через тот же SSH-алиас, который используете для управления VPS.

```sh
avp-admin invite create -name 'Домашний Android' -ttl 30m
```

Команда печатает ссылку в терминал. Чтобы получить QR-код для телефона, добавьте `-qr` и путь к новому PNG за пределами репозитория.

```sh
avp-admin invite create -name 'Домашний Android' -ttl 30m -qr "$HOME/avp-invite.png"
```

Передавайте ссылку или PNG получателю по доверенному каналу. Любой, кто получил приглашение до его погашения, может зарегистрировать своё устройство. Сервер сохраняет хеш токена в `data/enrollment/enrollment.json` вместе с выданными сертификатами и адресами. [Формат ссылки и API](PROTOCOL.md#регистрация-по-приглашению)

Для импорта ссылки и QR-кода передайте получателю [инструкцию для клиента](CLIENTS.md).

### Список и отзыв устройств

Список показывает устройства, зарегистрированные по приглашениям. Для каждого видны имя, туннельный IPv4, состояние регистрации и время отзыва в UTC. ID — полный SHA‑256 сертификата. Скопируйте его из нужной строки для отзыва.

```sh
avp-admin device list
avp-admin device revoke -id DEVICE_ID
```

После записи отзыва новые запросы туннеля и политики с этим сертификатом получают HTTP `403`. Работающий сервер обнаруживает запись при следующей проверке реестра с интервалом 500 мс и закрывает туннель этого устройства. Повтор команды сохраняет исходное время отзыва. Для повторной регистрации выдайте новое приглашение. Профилями из `devices`, включая первоначальный профиль владельца, по-прежнему управляют через `config.json`.

Отозванные записи продолжают занимать свои IPv4-адреса в пуле. Это исключает передачу другому устройству пакетов, предназначенных прежнему адресу. Храните актуальный `data/enrollment/enrollment.json` при обновлении или откате сервера. Восстановление старого снимка реестра отменяет отзывы, записанные после создания снимка. [Протокол отзыва](PROTOCOL.md#отзыв-приглашённых-устройств)

## Откат после включения приглашений

Сохраните актуальный `data/enrollment` и файлы промежуточного центра из `data/server`. Для планового возврата к v0.1.3 восстановите сохранённые `.env`, `compose.yaml` и `data/server/config.json` версии v0.1.3. В `.env` должен быть закреплён digest работающего образа v0.1.3. Убедитесь, что этот образ есть на VPS, и выполните из `/var/lib/adaptivevpn`:

```sh
docker compose --env-file .env -f compose.yaml up -d --force-recreate --pull never --wait
```

На v0.1.3 можно подключиться сохранённым профилем владельца. Профили, выданные через приглашения, возобновят работу после возврата на совместимую версию. При возврате установите совместимый образ через `avp-admin update`, восстановите конфигурацию с `enrollment` и её Compose-файл, затем пересоздайте контейнер. Используйте актуальный реестр, чтобы сохранить сделанные отзывы.
