# AdaptiveVPN

AdaptiveVPN — VPN для собственного VPS. Клиенты подключаются по CONNECT-IP поверх HTTP/3. На Windows и Android правила сервера позволяют направлять выбранные IPv4-подсети напрямую. На Android из VPN также можно исключать отдельные приложения.

**Текущий выпуск — v0.1.5.** Образ сервера доступен в GHCR, архивы для Linux и Windows на AMD64 и ARM64 — в GitHub Releases. Для Android 13 и новее доступен тестовый APK v0.1.4. [Скачать v0.1.5](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.5) · [Android Preview](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4) · [Что изменилось](CHANGELOG.md)

## Быстрый старт в Windows

### Установите клиент

Выполните команду в обычном PowerShell. Она скачает AdaptiveVPN v0.1.5 и Wintun для Windows x64 или ARM64, проверит SHA-256 и распакует комплект в `$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient`. Если клиент уже установлен, сначала [сохраните папку предыдущей версии](docs/CLIENTS.md#обновление-клиента-в-windows).

```powershell
& ([scriptblock]::Create((Invoke-RestMethod -UseBasicParsing 'https://raw.githubusercontent.com/artemov-dev/adaptivevpn/v0.1.5/scripts/Install-AVPClient.ps1')))
```

Дождитесь сообщения `AdaptiveVPN is ready`. [Ручная установка и подробности](docs/CLIENTS.md#установка-в-windows)

### Параметры VPS

С готовым профилем или приглашением можно сразу перейти к подключению. Для установки или управления VPS задайте параметры в обычном PowerShell и выполняйте команды для сервера в том же окне.

**Установите `$target`.** Замените `admin@vpn.example.org` своим SSH-адресом или алиасом и выполните строку.

```powershell
$target = 'admin@vpn.example.org'
```

В том же окне перейдите в папку клиента и задайте порты.

```powershell
Set-Location "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
$sshPort = 0
$vpnPort = 443

$sshArgs = @()
if ($sshPort -gt 0) {
    $sshArgs = @('-p', $sshPort)
}
```

`$sshPort = 0` оставляет настройки OpenSSH, включая порт из SSH-алиаса. Для явного порта введите, например, `2222`. `$vpnPort` задаёт входящий UDP-порт при первой установке AdaptiveVPN. Если откроете новое окно для управления VPS, заново выполните оба блока.

| Что у вас есть | Куда перейти |
| --- | --- |
| Новый VPS или сервер без AdaptiveVPN | [Установите сервер и создайте профиль](#новый-vps-или-сервер-без-adaptivevpn) |
| Работающий AdaptiveVPN и профиль `client.json` | [Подключитесь с профилем](#подключение-с-профилем) |
| Работающий AdaptiveVPN и одноразовая ссылка | [Получите профиль по приглашению](#подключение-по-приглашению) |
| Работающий AdaptiveVPN и SSH-доступ, но профиля и ссылки нет | [Выпустите приглашение](#как-выпустить-приглашение) |
| Работающий AdaptiveVPN, без профиля и доступа по SSH | Попросите владельца VPS прислать профиль для вашего устройства или одноразовое приглашение |

### Новый VPS или сервер без AdaptiveVPN

Если VPS ещё нет, создайте его у провайдера. Подойдёт Debian или Ubuntu на AMD64 или ARM64 с публичным IPv4 и доступом к `/dev/net/tun`. Нужны SSH-пользователь с правами `root` или `sudo`, вход по ключу или паролю и доступ сервера к репозиториям пакетов и `ghcr.io`. В правилах провайдера и действующем межсетевом экране VPS разрешите входящий SSH и `443/UDP` для VPN. Если `443/UDP` уже занят, разрешите свободный UDP-порт и укажите его в [параметрах VPS](#параметры-vps).

В PowerShell проверьте наличие `ssh.exe` командой `Get-Command ssh.exe`. Если клиента нет, установите компонент из PowerShell от имени администратора, затем вернитесь к обычному PowerShell. [Установка OpenSSH в Windows](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)

```powershell
Add-WindowsCapability -Online -Name OpenSSH.Client~~~~0.0.1.0
```

Проверьте вход с Windows. При первом входе сверьте отпечаток ключа хоста по данным провайдера.

```powershell
ssh.exe @sshArgs $target
```

В SSH-сеансе проверьте `/dev/net/tun` командой `ls -l /dev/net/tun`. Если вошли под обычным пользователем, проверьте права через `sudo -v`. Выйдите из SSH командой `exit`.

Вернувшись в PowerShell, выполните установку с заданными параметрами. Если ключ хранится вне стандартных путей OpenSSH, настройте его в SSH-алиасе или передайте `-identity` с путём к ключу перед `$target` в командах `avp-admin.exe`. Если публичный адрес VPN отличается от хоста из SSH-конфигурации, укажите его в `setup` через `-vpn-host`.

```powershell
$profileDir = "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps"
.\avp-admin.exe setup -ssh-port $sshPort -port $vpnPort -output $profileDir $target
if ($LASTEXITCODE -eq 0) {
    .\avp-admin.exe policy refresh-ru -ssh-port $sshPort $target
}
```

`setup` установит Docker и Compose при необходимости, запустит сервер и проверит VPN-рукопожатие. После `Setup complete` и успешной загрузки списка RU переходите к подключению с созданным `client.json`. Если setup сохранил профиль, но рукопожатие не прошло, проверьте UDP-порт и повторите те же параметры с тем же каталогом. Для другого VPS выберите отдельный каталог `-output`. [Требования и параметры установки](docs/DEPLOYMENT.md#установка)

Если `setup` сообщает `the profile directory belongs to another VPN endpoint`, посмотрите сохранённый адрес и порт:

```powershell
Get-Content -LiteralPath "$profileDir\.endpoint"
```

Для прежнего VPS используйте прежний адрес VPN и UDP-порт. Если на том же сервере AdaptiveVPN уже работает и есть `client.json`, [подключитесь с профилем](#подключение-с-профилем). Для нового VPS задайте другой `$profileDir`, например `"$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps-2"`, и снова выполните `setup` с ним.

### Подключение с профилем

Если профиль выдан администратором, сохраните `client.json`, сертификаты и ключ устройства в одном каталоге. Если профиль пришёл в ZIP, распакуйте весь архив. Чтобы найти уже сохранённые в каталоге AdaptiveVPN профили, выведите полные пути через PowerShell:

```powershell
Get-ChildItem "$env:LOCALAPPDATA\AdaptiveVPN" -Filter client.json -File -Recurse |
    Select-Object -ExpandProperty FullName
```

Откройте PowerShell от имени администратора под той же учётной записью. Пример использует профиль, созданный в разделе про новый VPS. Для профиля от администратора или по приглашению подставьте полный путь к своему `client.json`.

```powershell
$profile = "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps\client.json"
& "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient\avp-client.exe" -config $profile
```

### Подключение по приглашению

В обычном PowerShell выполните:

```powershell
Set-Location "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
.\avp-client.exe enroll
```

Вставьте полученную одноразовую ссылку и нажмите `Enter`. Ввод скрыт. Клиент создаст ключ устройства и покажет путь `Profile ready: …\client.json`. Возьмите этот путь для [подключения с профилем](#подключение-с-профилем). Если ссылка истекла или уже использована на другом устройстве, запросите новую.

### Как выпустить приглашение

На работающем VPS нужна версия AdaptiveVPN v0.1.4 или новее с включённой регистрацией. Проверьте состояние сервера из окна PowerShell, в котором задали [параметры VPS](#параметры-vps).

```powershell
.\avp-admin.exe status -ssh-port $sshPort $target
```

Если на VPS уже установлена v0.1.4 или новее, установите `avp-admin.exe` v0.1.5 на Windows и переходите к включению регистрации. Повторный `setup` заменяет стандартный Compose-файл и может убрать настройки регистрации. [Обновление клиента Windows](docs/CLIENTS.md#обновление-клиента-в-windows)

Если на VPS версия ниже v0.1.4, сохраните его данные и выполните команды обновления сервера. На v0.1.3 команда `invite create` выводит `Usage of avp-server` и завершается с кодом `2`. [Резервная копия и обновление VPS](docs/DEPLOYMENT.md#обслуживание-и-обновление)

```powershell
.\avp-admin.exe update -version 0.1.5 -ssh-port $sshPort $target
.\avp-admin.exe status -ssh-port $sshPort $target
```

Проверьте RU-политику командой `.\avp-admin.exe policy show -ssh-port $sshPort $target`. Если снимка ещё нет, загрузите его командой `.\avp-admin.exe policy refresh-ru -ssh-port $sshPort $target`.

`update` меняет образ и сохраняет серверную конфигурацию. Если `invite create` или `device list` сообщает `enrollment is disabled`, включите регистрацию перед выдачей ссылки.

В `avp-admin.exe` v0.1.5 включите регистрацию прямо из PowerShell. Команда сохраняет резервную копию и кратковременно прерывает активные сеансы при перезапуске контейнера. [Параметры команды и требования](docs/DEPLOYMENT.md#включение-регистрации-через-avp-admin)

```powershell
.\avp-admin.exe invite enable -ssh-port $sshPort $target
```

<details>
<summary>Ручное включение регистрации с avp-admin v0.1.4</summary>

После первого `setup` профиль владельца работает сразу. Для выдачи приглашений администратор отдельно включает регистрацию. Подключитесь из того же PowerShell командой `ssh.exe @sshArgs $target`. Выполните команды ниже **на VPS** от `root`. Если вошли как обычный пользователь с правами `sudo`, сначала откройте root-оболочку через `sudo -i`. Этот раздел применяется при первом включении. Если `enrollment` уже настроен, переходите к выдаче ссылки.

Сохраните параметры работающего сервера. Для отката понадобится путь, который выведет команда.

```sh
cd /var/lib/adaptivevpn
backup=$(mktemp -d /root/adaptivevpn-before-enrollment.XXXXXX)
cp -p .env compose.yaml data/server/config.json "$backup/"
printf '%s\n' "$backup"
```

Создайте ключ и сертификат промежуточного центра для регистрации.

```sh
(
set -e
cd /var/lib/adaptivevpn
umask 077
test ! -e data/server/enrollment.key
test ! -e data/server/enrollment.pem
work=$(mktemp -d)
trap 'rm -f -- "$work/issuer.csr" "$work/issuer.ext"; rmdir -- "$work"' EXIT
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

Добавьте в `data/server/config.json` поле `enrollment` верхнего уровня. Отделите его запятой от соседних полей JSON. Проверьте маршруты командой `ip -4 route` и выберите свободную частную подсеть с префиксом от `/24` до `/30` вне этих маршрутов и адресов `devices`. DNS-резолвер должен быть доступен через VPS.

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

В `compose.yaml` добавьте строку в список `services.avp-server.volumes` рядом с существующим томом `./data/server`.

```yaml
- ./data/enrollment:/var/lib/adaptivevpn/enrollment:rw
```

Проверьте Compose-конфигурацию и пересоздайте контейнер. На время пересоздания активные сеансы прервутся.

```sh
docker compose --env-file .env -f compose.yaml config -q && \
  docker compose --env-file .env -f compose.yaml up -d --force-recreate --wait
```

Если контейнер не запускается, подставьте в `$backup` ранее сохранённый путь и выполните откат на VPS:

```sh
cd /var/lib/adaptivevpn
backup=/root/adaptivevpn-before-enrollment.XXXXXX
cp -p "$backup/.env" "$backup/compose.yaml" .
cp -p "$backup/config.json" data/server/config.json
docker compose --env-file .env -f compose.yaml up -d --force-recreate --pull never --wait
```

После успешного включения выйдите из root-оболочки и SSH, затем выпустите приглашение с Windows. [Подробности регистрации](docs/DEPLOYMENT.md#приглашения-для-устройств)

</details>

Вернувшись в PowerShell, выпустите приглашение с теми же `$target` и `$sshPort`:

```powershell
.\avp-admin.exe invite create -name 'Windows' -ttl 30m -ssh-port $sshPort $target
```

Скопируйте одноразовую ссылку из вывода. Она действует 30 минут. Передайте её получателю лично или [зарегистрируйте своё устройство](#подключение-по-приглашению).

### Проверка подключения

После запуска клиента дождитесь `AdaptiveVPN tunnel active`. Оставьте это окно открытым. Из другого PowerShell проверьте внешний IPv4, например `curl.exe -4 https://api.ipify.org`. Для запроса, который идёт через туннель, внешний адрес должен совпасть с адресом VPS. Адреса из списка RU идут напрямую. [Проверка внешнего IPv4](https://www.ipify.org/)

Для отключения нажмите `Ctrl+C` в окне клиента и проверьте, что интернет снова работает через обычное подключение. Если клиент не подключается, проверьте `status`, UDP-порт VPS и наличие RU-политики. Флаг `-session-only` вместе с `-config` проверяет сессию без изменения маршрутов Windows. [Диагностика подключения](docs/CLIENTS.md#проверка-подключения)

### Удаление Windows-клиента

Остановите клиент через `Ctrl+C`, если он запущен. Для удаления файлов, распакованных установщиком, выполните в PowerShell:

```powershell
$clientDir = "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
Remove-Item -LiteralPath "$clientDir\avp-client.exe", "$clientDir\avp-admin.exe", "$clientDir\avp-setup.exe", "$clientDir\wintun.dll"
```

Профили владельца хранятся в `$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles`, а профили по приглашениям — в `$env:LOCALAPPDATA\AdaptiveVPN\Profiles`.

## Быстрый старт в Linux и WSL

Понадобится VPS на Debian или Ubuntu с публичным IPv4, доступом по SSH с правами `root` или `sudo` и открытым входящим `443/UDP`. На управляющем компьютере откройте Linux или WSL. Скачайте архив для его архитектуры и файл `SHA256SUMS` из релиза в отдельный каталог. Например, для AMD64 выполните:

```sh
sha256sum --ignore-missing -c SHA256SUMS && tar -xzf avp-linux-amd64.tar.gz
./avp-admin setup admin@vpn.example.org
sudo ./avp-client -config ./avp-profile/client.json
```

Замените `admin@vpn.example.org` своим SSH-пользователем и адресом VPS. Установщик настроит Docker Compose на сервере и сохранит профиль в `avp-profile/`. После подключения ваш внешний IPv4 должен совпасть с адресом VPS. Для отключения нажмите `Ctrl+C`. Храните профиль в закрытом каталоге, поскольку в нём находится ключ устройства. [Требования, установка и обновление](docs/DEPLOYMENT.md)

## Документация

| Задача | Руководство |
| --- | --- |
| Подключить Linux, Windows или Android | [Клиенты](docs/CLIENTS.md) |
| Настроить маршрутизацию, выдать приглашение или обновить сервер | [Управление VPS](docs/DEPLOYMENT.md) |
| Понять назначение компонентов, собрать и проверить проект | [Архитектура и сборка](docs/ARCHITECTURE.md) |
| Подготовить профиль или изучить API | [Протокол и конфигурация](docs/PROTOCOL.md) |
| Проверить гарантии и ограничения | [Модель угроз](docs/THREAT_MODEL.md) |
| Посмотреть планы разработки | [Дорожная карта](ROADMAP.md) |

Туннель передаёт IPv4. Для соединения с VPS требуется доступный UDP-порт. Поддержка альтернативного транспорта запланирована в дорожной карте.
