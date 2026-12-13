# AdaptiveVPN

**VPN на вашем VPS для Windows, Android и Linux.** Управляйте подключениями и правилами из окна Windows или через `avp-admin`.

[Скачать Setup для Windows x64](https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.16/AdaptiveVPN-windows-amd64-Setup.exe) · [Setup для Windows ARM64](https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.16/AdaptiveVPN-windows-arm64-Setup.exe) · [Android APK v0.1.15](https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.15/AdaptiveVPN-Android-v0.1.15.apk) · [Linux и все файлы v0.1.16](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.16)

## Преимущества

- **Раздельная маршрутизация.** На Windows и Android можно оставить прямой выход к IPv4-подсетям из списка RU. На Android можно целиком исключить отдельные приложения из VPN. [Как применяются правила](docs/ARCHITECTURE.md#маршрутизация)
- **Доступ для каждого устройства.** Приглашение можно передать ссылкой или QR-кодом. У каждого устройства свой сертификат, поэтому доступ можно отозвать отдельно. [Регистрация и отзыв доступа](docs/DEPLOYMENT.md#включение-регистрации-через-avp-admin)
- **Восстановление после сбоя сети.** Windows и Android автоматически пробуют восстановить туннель. Android может перенести действующее подключение между Wi‑Fi и мобильной сетью, если новый путь доступен. [Как восстанавливается связь](docs/CLIENTS.md#переподключение-в-windows-и-android)
- **Стандартные протоколы.** Туннель использует CONNECT-IP поверх HTTP/3, а клиент и сервер проверяют сертификаты друг друга по TLS 1.3. [Протокол](docs/PROTOCOL.md) · [Модель угроз](docs/THREAT_MODEL.md)

Если AdaptiveVPN пригодился, нажмите **Star** вверху страницы GitHub.

## Как выглядит

<table>
  <thead><tr><th>Windows</th><th>Android</th></tr></thead>
  <tbody><tr>
    <td valign="top"><a href="docs/images/windows-connection.png"><img src="docs/images/windows-connection.png" width="560" alt="Окно AdaptiveVPN для Windows с кнопкой подключения и деталями профиля"></a></td>
    <td valign="top"><a href="docs/images/android-add-connection.png"><img src="docs/images/android-add-connection.png" width="193" alt="Экран добавления подключения в AdaptiveVPN для Android по ссылке, QR-коду или файлу"></a></td>
  </tr></tbody>
</table>

## С чего начать

Для запуска нужен собственный VPS с доступом по SSH и входящим UDP-портом для VPN. Разверните сервер, выдайте приглашение и добавьте его на устройстве. [Быстрый старт в Windows](#быстрый-старт-в-windows) · [Быстрый старт в Linux](#быстрый-старт-в-linux) · [Подключение Android](docs/CLIENTS.md#android)

## Быстрый старт в Windows

### Установка инструментов

Скачайте `Setup.exe` для своей архитектуры и запустите его из учётной записи, которой нужен доступ к VPN. Нажмите «Установить» или «Обновить», подтвердите UAC и откройте **AdaptiveVPN**. Установщик работает без интернета. [Установка, обновление и удаление](docs/CLIENTS.md#установка-в-windows)

Установщики v0.1.16 выпущены без цифровой подписи. Windows может показать предупреждение. Сверьте SHA-256 скачанного файла с контрольными суммами на странице выпуска. [SHA256SUMS](https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.16/SHA256SUMS)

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

После установки [обновите список подсетей RU](#подсети-ru-и-исключения-android). Для удаления сервера с сохранением резервной копии на VPS используйте `uninstall`. [Удаление сервера](docs/DEPLOYMENT.md#удаление-сервера)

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

**Windows.** Если у вас одноразовая ссылка, выполните в обычном PowerShell и вставьте приглашение.

```powershell
avp-client enroll
```

Первое приглашение сохраняет профиль для команды `avp-client connect`. Если у вас готовый профиль, укажите путь при первом подключении.

```powershell
avp-client connect -config "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles\vps\client.json"
```

Управляйте фоновым подключением из обычного PowerShell. После закрытия окна VPN продолжит работать.

| Действие | Команда |
| --- | --- |
| Подключить сохранённый профиль | `avp-client connect` |
| Посмотреть состояние и последнюю ошибку | `avp-client status` |
| Отключить VPN | `avp-client disconnect` |

**Android.** Скопируйте приглашение. В приложении нажмите «Добавить подключение», «Вставить», «Продолжить» и «Подключить». [Установка и подключение на Android](docs/CLIENTS.md#android)

В Android v0.1.15 доступен режим для устройств, на которых Android показывает «Нет подключения к Интернету» при работающем VPN и большом списке маршрутов. [Режим совместимости для маршрутов RU](docs/CLIENTS.md#режим-совместимости-для-маршрутов-ru)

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

Подставьте имя пакета Android вместо `com.example.app`. Для `list-apps` нужен сервер v0.1.6 или новее. [Управление правилами](docs/DEPLOYMENT.md#политика-маршрутизации-на-vps)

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

    release=https://github.com/artemov-dev/adaptivevpn/releases/download/v0.1.16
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

После установки [обновите список подсетей RU](#подсети-ru-и-исключения-android-в-linux). Для удаления сервера с сохранением резервной копии на VPS используйте `uninstall`. [Удаление сервера](docs/DEPLOYMENT.md#удаление-сервера)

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

Если у вас одноразовая ссылка, выполните команду от своего пользователя и вставьте ссылку.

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

Подставьте имя пакета Android вместо `com.example.app`. Для `list-apps` нужен сервер v0.1.6 или новее. [Управление правилами](docs/DEPLOYMENT.md#политика-маршрутизации-на-vps)

## Справка

- [Сервер, SSH, обновление и диагностика](docs/DEPLOYMENT.md)
- [Клиенты Windows, Linux и Android](docs/CLIENTS.md)
- [Архитектура и сборка](docs/ARCHITECTURE.md) · [Протокол](docs/PROTOCOL.md) · [Модель угроз](docs/THREAT_MODEL.md) · [Дорожная карта](ROADMAP.md)
- [Журнал изменений](CHANGELOG.md) · [Ошибки и предложения](https://github.com/artemov-dev/adaptivevpn/issues)
