# AdaptiveVPN

VPN для собственного VPS. Windows и Android могут направлять трафик к подсетям из списка RU напрямую. На Android администратор также может исключить из VPN отдельные приложения.

[Выпуск v0.1.5 для Windows и Linux](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.5) · [Android Preview](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4) · [Журнал изменений](CHANGELOG.md)

Команды с сохранённым VPS относятся к готовящемуся выпуску. С v0.1.5 используйте [явный SSH-алиас](docs/DEPLOYMENT.md#ssh-алиас-и-vps-по-умолчанию).

## Быстрый старт в Windows

### Установка инструментов

Выполните в обычном PowerShell.

```powershell
& ([scriptblock]::Create((Invoke-RestMethod -UseBasicParsing 'https://raw.githubusercontent.com/artemov-dev/adaptivevpn/v0.1.5/scripts/Install-AVPClient.ps1')))
```

[Переустановка клиента](docs/CLIENTS.md#обновление-клиента-в-windows) · [Удаление клиента](docs/CLIENTS.md#удаление-клиента-в-windows)

### Параметры VPS

[Настройте SSH-алиас](docs/DEPLOYMENT.md#ssh-алиас-и-vps-по-умолчанию) с адресом, пользователем и портом VPS. Сохраните алиас один раз.

```powershell
avp-admin target set avp-vps
```

Команда `avp-admin status avp-test` использует указанный алиас только для этого вызова.

### Установка и удаление сервера

Для нового VPS откройте входящий `443/UDP` и выполните установку с компьютера владельца. [Требования, SSH и выбор порта](docs/DEPLOYMENT.md#установка-через-powershell)

```powershell
$profileDir = "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps"
avp-admin setup -output $profileDir
```

После установки [обновите список подсетей RU](#подсети-ru-и-исключения-android). Для удаления сервера с сохранением резервной копии на VPS используйте `uninstall`. Команда готовится к следующему выпуску. [Удаление сервера](docs/DEPLOYMENT.md#удаление-сервера)

```powershell
avp-admin uninstall
```

### Приглашение для устройства

Включите регистрацию один раз, затем выдайте отдельную ссылку для каждого устройства. [Требования для регистрации](docs/DEPLOYMENT.md#включение-регистрации-через-avp-admin)

```powershell
avp-admin invite enable
avp-admin invite create -name 'Домашний Android' -ttl 30m
```

### Подключение устройства

**Windows.** Если у вас одноразовая ссылка, выполните команду в обычном PowerShell и вставьте ссылку.

```powershell
avp-client enroll
```

Клиент выведет путь к `client.json`. В PowerShell от имени администратора под той же учётной записью запустите клиент со своим профилем. Пример использует профиль владельца.

```powershell
avp-client -config "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps\client.json"
```

**Android.** В AdaptiveVPN нажмите «Ввести приглашение», вставьте ссылку и нажмите «Подключить». [Установка и подключение на Android](docs/CLIENTS.md#android)

### Отзыв доступа устройства

Найдите устройство в списке и подставьте его полный ID вместо `DEVICE_ID`.

```powershell
avp-admin device list
avp-admin device revoke -id DEVICE_ID
```

### Подсети RU и исключения Android

```powershell
avp-admin policy refresh-ru
avp-admin policy list-apps
avp-admin policy add-app com.example.app
```

Подставьте имя пакета Android вместо `com.example.app`. Для `list-apps` нужны `avp-admin` и сервер новее v0.1.5. В v0.1.5 используйте `avp-admin policy show avp-vps`. [Управление правилами](docs/DEPLOYMENT.md#политика-маршрутизации-на-vps)

## Быстрый старт в Linux

### Установка инструментов в Linux

Выполните блок в терминале. Он скачает архив для вашей архитектуры, проверит SHA-256 и установит команды в `~/.local/bin`.

```sh
(
    set -eu
    case "$(uname -m)" in
        x86_64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) printf '%s\n' 'AdaptiveVPN supports Linux AMD64 and ARM64' >&2; exit 1 ;;
    esac

    release=https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.5
    archive="avp-linux-$arch.tar.gz"
    work=$(mktemp -d)
    trap 'rm -rf -- "$work"' EXIT

    cd "$work"
    curl -fsSL "$release/$archive" -o "$archive"
    curl -fsSL "$release/SHA256SUMS" -o SHA256SUMS
    sha256sum --ignore-missing -c SHA256SUMS
    tar -xzf "$archive" avp-admin avp-client
    install -d "$HOME/.local/bin"
    install -m 0755 avp-admin avp-client "$HOME/.local/bin/"
) && export PATH="$HOME/.local/bin:$PATH"
```

[Переустановка и удаление клиента в Linux](docs/CLIENTS.md#обновление-и-удаление-клиента-в-linux)

### Параметры VPS в Linux

[Настройте SSH-алиас](docs/DEPLOYMENT.md#ssh-алиас-и-vps-по-умолчанию) с адресом, пользователем и портом VPS. Сохраните алиас один раз.

```sh
avp-admin target set avp-vps
```

### Установка и удаление сервера в Linux

Для нового VPS откройте входящий `443/UDP` и выполните установку с компьютера владельца. [Требования, SSH и выбор порта](docs/DEPLOYMENT.md#установка)

```sh
profile_dir="${XDG_CONFIG_HOME:-$HOME/.config}/adaptivevpn/owner-profiles/vps"
avp-admin setup -output "$profile_dir"
```

После установки [обновите список подсетей RU](#подсети-ru-и-исключения-android-в-linux). Для удаления сервера с сохранением резервной копии на VPS используйте `uninstall`. Команда готовится к следующему выпуску. [Удаление сервера](docs/DEPLOYMENT.md#удаление-сервера)

```sh
avp-admin uninstall
```

### Приглашение для устройства в Linux

Включите регистрацию один раз, затем выдайте отдельную ссылку для каждого устройства. [Требования для регистрации](docs/DEPLOYMENT.md#включение-регистрации-через-avp-admin)

```sh
avp-admin invite enable
avp-admin invite create -name 'Домашний Linux' -ttl 30m
```

### Подключение устройства в Linux

Если у вас одноразовая ссылка, выполните команду от своего пользователя и вставьте ссылку. Для импорта приглашений нужен Linux-клиент новее v0.1.5.

```sh
avp-client enroll
```

Клиент выведет путь к `client.json`. Запустите VPN со своим профилем. Пример использует профиль владельца. Для отключения нажмите `Ctrl+C`. [Подключение в Linux и WSL](docs/CLIENTS.md#подключение-в-linux)

```sh
sudo "$HOME/.local/bin/avp-client" -config "${XDG_CONFIG_HOME:-$HOME/.config}/adaptivevpn/owner-profiles/vps/client.json"
```

### Отзыв доступа устройства в Linux

Найдите устройство в списке и подставьте его полный ID вместо `DEVICE_ID`.

```sh
avp-admin device list
avp-admin device revoke -id DEVICE_ID
```

### Подсети RU и исключения Android в Linux

```sh
avp-admin policy refresh-ru
avp-admin policy list-apps
avp-admin policy add-app com.example.app
```

Подставьте имя пакета Android вместо `com.example.app`. Для `list-apps` нужны `avp-admin` и сервер новее v0.1.5. В v0.1.5 используйте `avp-admin policy show avp-vps`. [Управление правилами](docs/DEPLOYMENT.md#политика-маршрутизации-на-vps)

## Справка

- [Сервер, SSH, обновление и диагностика](docs/DEPLOYMENT.md)
- [Клиенты Windows, Linux и Android](docs/CLIENTS.md)
- [Архитектура и сборка](docs/ARCHITECTURE.md) · [Протокол](docs/PROTOCOL.md) · [Модель угроз](docs/THREAT_MODEL.md) · [Дорожная карта](ROADMAP.md)
