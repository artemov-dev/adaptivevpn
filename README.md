# AdaptiveVPN

AdaptiveVPN — VPN для собственного VPS. Клиенты подключаются по CONNECT-IP поверх HTTP/3. На Windows и Android правила сервера позволяют направлять выбранные IPv4-подсети напрямую. На Android из VPN также можно исключать отдельные приложения.

**Текущий выпуск — v0.1.4.** Образ сервера доступен в публичном GHCR. Архивы для Linux и Windows на AMD64 и ARM64, включая мастер настройки VPS для Windows, и тестовый APK для Android 13 и новее находятся в GitHub Releases. Для скачивания этих файлов нужен доступ к репозиторию. [Файлы v0.1.4](https://github.com/artemov-dev/adaptivevpn/releases/tag/v0.1.4) · [Что изменилось](CHANGELOG.md)

## Быстрый старт в Windows

1. Выполните [команду установки](docs/CLIENTS.md#установка-в-windows) в обычном PowerShell. Она запросит токен для закрытого выпуска GitHub, скачает клиент и Wintun и подготовит папку `$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient`.
2. Для нового VPS понадобится клиент OpenSSH в Windows и доступ по SSH к серверу. Запустите `avp-setup.exe` из папки клиента, укажите SSH-адрес или алиас и нажмите «Установить». После успешной проверки нажмите «Открыть папку профиля». Если мастер уже закрыт, откройте каталог профилей из PowerShell и найдите `client.json` в подпапке нужного профиля.

   ```powershell
   explorer.exe "$env:LOCALAPPDATA\AdaptiveVPN\OwnerProfiles"
   ```

   Перед первым подключением загрузите список подсетей RU из PowerShell в папке клиента. Замените `admin@vpn.example.org` своим SSH-адресом или алиасом.

   ```powershell
   Set-Location "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
   .\avp-admin.exe policy refresh-ru admin@vpn.example.org
   ```

   Если сервер уже настроен, используйте готовый профиль или [одноразовое приглашение](docs/CLIENTS.md#подключение-в-windows).

3. Откройте PowerShell от имени администратора, перейдите в папку с `avp-client.exe` и укажите полный путь к своему `client.json`.

   ```powershell
   Set-Location "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
   .\avp-client.exe -config "C:\путь\к\профилю\client.json"
   ```

   При успешном подключении появится `AdaptiveVPN tunnel active`. Для отключения нажмите `Ctrl+C`.

[Требования к VPS и настройка мастера Windows](docs/DEPLOYMENT.md#мастер-установки-в-windows) · [Подключение по приглашению](docs/CLIENTS.md#подключение-в-windows)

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
