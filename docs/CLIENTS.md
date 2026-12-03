# Подключение устройства

Вам нужен профиль от администратора AdaptiveVPN. Для Windows и Android также подходит одноразовое приглашение от сервера v0.1.4 или новее. [Управление приглашениями](DEPLOYMENT.md#приглашения-для-устройств)

## Linux и WSL

Возьмите `avp-client` для своей архитектуры из [выпуска v0.1.4](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4). Положите `client.json`, сертификаты и ключ в один каталог. При установке собственного VPS этот каталог создаёт `avp-admin setup`. В Linux или WSL2 нужен доступ к `/dev/net/tun`.

```sh
sudo ./avp-client -config ./avp-profile/client.json
```

Команда работает в текущем терминале. Нажмите `Ctrl+C`, чтобы отключить VPN и восстановить маршруты и DNS.

## Windows

### Установка в Windows

Откройте обычный PowerShell, скопируйте весь блок целиком, вставьте его и нажмите `Enter`. Команда сама скачает выпуск для Windows x64 или ARM64 и Wintun, проверит SHA-256 и распакует файлы в `$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient`.

Репозиторий закрытый. При запросе `GitHub token` вставьте fine-grained токен с доступом к `artemov-dev/adaptivevpn` и разрешением **Contents: Read-only**. Ввод скрыт. Если в PowerShell уже задан `GH_TOKEN`, команда использует его. [Как создать токен на GitHub](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens#creating-a-fine-grained-personal-access-token)

```powershell
& {
    $ErrorActionPreference = 'Stop'
    $architecture = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
        'X64' { 'amd64' }
        'Arm64' { 'arm64' }
        default { throw 'AdaptiveVPN requires Windows x64 or ARM64.' }
    }

    $token = $env:GH_TOKEN
    if (-not $token) {
        $secret = Read-Host 'GitHub token (Contents: read)' -AsSecureString
        $token = [PSCredential]::new('github', $secret).GetNetworkCredential().Password
    }
    $api = 'https://api.github.com/repos/artemov-dev/adaptivevpn'
    $headers = @{ Authorization = "Bearer $token" }
    $release = Invoke-RestMethod -Uri "$api/releases/tags/v0.1.4" -Headers $headers
    $package = "avp-windows-$architecture.zip"
    $asset = $release.assets | Where-Object { $_.name -eq $package }
    if (-not $asset -or $asset.digest -notmatch '^sha256:[0-9a-f]{64}$') {
        throw "GitHub did not provide $package with its SHA-256 digest."
    }

    $destination = "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
    $work = "$destination-install-$([guid]::NewGuid())"
    $null = [IO.Directory]::CreateDirectory($work)

    try {
        $avpZip = Join-Path $work $package
        $wintunZip = Join-Path $work 'wintun.zip'

        $headers.Accept = 'application/octet-stream'
        Invoke-WebRequest -UseBasicParsing -Uri "$api/releases/assets/$($asset.id)" -Headers $headers -OutFile $avpZip
        Invoke-WebRequest -UseBasicParsing -Uri 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $wintunZip

        $avpHash = $asset.digest.Substring('sha256:'.Length)
        $wintunHash = '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51'
        if ((Get-FileHash -LiteralPath $avpZip).Hash -ne $avpHash -or
            (Get-FileHash -LiteralPath $wintunZip).Hash -ne $wintunHash) {
            throw 'The downloaded archives failed SHA-256 verification.'
        }

        $client = Join-Path $work 'client'
        Expand-Archive -LiteralPath $avpZip -DestinationPath $client
        Expand-Archive -LiteralPath $wintunZip -DestinationPath (Join-Path $work 'driver')
        Copy-Item -LiteralPath "$work\driver\wintun\bin\$architecture\wintun.dll" -Destination $client

        if (Test-Path -LiteralPath $destination) {
            foreach ($file in Get-ChildItem -LiteralPath $client -File) {
                $current = Join-Path $destination $file.Name
                if (-not (Test-Path -LiteralPath $current -PathType Leaf) -or
                    (Get-FileHash -LiteralPath $current).Hash -ne (Get-FileHash -LiteralPath $file.FullName).Hash) {
                    throw "Different files already exist at $destination. Move the folder before retrying."
                }
            }
        } else {
            [IO.Directory]::Move($client, $destination)
        }
        Write-Output "AdaptiveVPN is ready at $destination"
    } finally {
        Remove-Item -LiteralPath $work -Recurse -Force
    }
}
```

После сообщения `AdaptiveVPN is ready` откройте папку клиента:

```powershell
explorer.exe "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
```

Если в папке уже есть файлы другой версии, переместите эту папку в другое место и повторите установку. Для ручной установки распакуйте [Windows-архив выпуска](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4) и скопируйте `wintun.dll` из `wintun\bin\amd64` для Windows x64 или `wintun\bin\arm64` для Windows ARM64 рядом с `avp-client.exe`. [Официальный архив Wintun](https://www.wintun.net/)

### Подключение в Windows

Для развёртывания собственного сервера воспользуйтесь [мастером «Настроить VPS»](DEPLOYMENT.md#мастер-установки-в-windows).

С готовым профилем откройте PowerShell от имени администратора и перейдите в папку с `avp-client.exe`. Если профиль лежит в подпапке `avp-profile`, выполните команду ниже. Для профиля в другой папке укажите полный путь к его `client.json` в кавычках.

```powershell
.\avp-client.exe -config .\avp-profile\client.json
```

С одноразовым приглашением выполните следующую команду в обычном PowerShell из папки с `avp-client.exe` и вставьте ссылку по запросу. Ввод скрыт.

```powershell
.\avp-client.exe enroll
```

Клиент показывает команду подключения. Выполните её из PowerShell от имени администратора под той же учётной записью. Чтобы открыть каталог профилей, созданных по приглашению, выполните в PowerShell:

```powershell
explorer.exe "$env:LOCALAPPDATA\AdaptiveVPN\Profiles"
```

В терминале появятся назначенный IPv4 и версия политики. Для отключения нажмите `Ctrl+C`.

## Android

Скачайте [тестовый APK v0.1.4](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4) для Android 13 или новее. Установите APK и откройте AdaptiveVPN. Для установки поверх другой сборки ключи подписи должны совпадать. Если потребуется переустановка, используйте исходный архив профиля или запросите новое приглашение.

- **Готовый профиль.** Поместите `client.json`, сертификаты и ключ в ZIP без вложенных каталогов. Передайте архив на устройство и выберите его через «Импортировать профиль».
- **Одноразовое приглашение.** Вставьте ссылку через «Ввести приглашение» либо откройте её в AdaptiveVPN. Через «Открыть QR-код» можно отсканировать код или выбрать сохранённый PNG. Подтвердите регистрацию.

Нажмите «Подключить» и разрешите создание VPN в системном диалоге Android. Приложение покажет версию применённых правил и отметит, если использован кэш. После импорта ZIP храните в закрытом каталоге или удалите, поскольку архив содержит закрытый ключ.

## Проверка подключения

- При ошибке подключения проверьте доступность UDP-порта VPS, адрес сервера и состояние контейнера. В Linux и Windows флаг `-session-only` позволяет проверить профили и CONNECT-IP без изменения маршрутов.
- При активном VPN внешний IPv4 для трафика через туннель должен совпадать с адресом VPS. Адреса из списка `RU` идут напрямую на Windows и Android. На Android системную сеть также используют приложения, исключённые администратором.
- Если импорт приглашения прервался из-за сети, повторите его на том же устройстве до истечения ссылки. После регистрации используйте сохранённый профиль. Для другого устройства понадобится отдельное приглашение.

## Обновление правил в Windows и Android

Клиенты получают политику при подключении и проверяют обновления каждые 5 минут во время работы VPN. В Windows номер версии появляется в терминале, в Android — на главном экране. Если сервер или система отклонили обновление, клиент показывает прежнюю версию и сообщение об ошибке. Если восстановление правил невозможно, сеанс завершается. Уже открытое соединение приложения может прерваться, если его маршрут изменился. [Как применяются правила](ARCHITECTURE.md#обновление-политики-в-активном-сеансе)

## Переподключение в Windows и Android

После потери установленного соединения оставьте клиент запущенным. Windows покажет время до следующей попытки, Android — статус «Переподключение VPN…». Клиент использует сохранённый профиль. Когда попытки исчерпаны или сервер отклонил профиль, клиент сообщит об ошибке и освободит интерфейс туннеля.

Windows блокирует внешний IPv6 и сохраняет локальный `::1`. При пересоздании туннеля Windows временно возвращается к системной IPv4-маршрутизации. Android сохраняет правила IPv6 для приложений под VPN во время переподключения. [Правила восстановления](ARCHITECTURE.md#ipv6-и-восстановление-подключения)
