# Установка AdaptiveVPN на VPS

`avp-admin setup` запускается на компьютере владельца. На VPS нужны Debian или Ubuntu, архитектура AMD64 или ARM64, `/dev/net/tun`, публичный IPv4 и SSH-доступ с правами `root` или `sudo`. Для релизной установки серверу нужен сетевой доступ к репозиториям пакетов и GitHub Container Registry (`ghcr.io`). В файрволе провайдера откройте входящий `443/UDP` или порт, указанный через `-port`. [Docker на Debian](https://docs.docker.com/engine/install/debian/) · [Docker на Ubuntu](https://docs.docker.com/engine/install/ubuntu/)

## Запуск с компьютера владельца

Скачайте архив `avp-linux-amd64.tar.gz` или `avp-linux-arm64.tar.gz` из последнего релиза и распакуйте его. `avp-admin` из архива использует адрес и digest своего серверного образа в GHCR. [Релизы AdaptiveVPN](https://github.com/artemov-dev/adaptivevpn/releases)

```sh
./avp-admin setup admin@vpn.example.org
sudo ./avp-client -config ./avp-profile/client.json
```

При сборке из исходников укажите адрес образа вручную.

```sh
go build -o ./bin/ ./cmd/avp-admin ./cmd/avp-client
./bin/avp-admin setup -image ghcr.io/artemov-dev/avp-server:0.1.2 admin@vpn.example.org
```

Можно использовать SSH-алиас из `~/.ssh/config`. Утилита использует системный OpenSSH. При первом соединении сверяйте отпечаток ключа хоста с отпечатком в панели VPS или консоли провайдера. Опция `-identity` задаёт путь к локальному SSH-ключу. `-ssh-port` переопределяет SSH-порт отдельно от `-port`. При автоматизации `-batch` требует заранее проверенный ключ хоста и беспарольный вход с настроенным `sudo` без пароля либо пользователя `root`. [OpenSSH](https://man.openbsd.org/ssh.1)

Чтобы использовать Windows OpenSSH из WSL, укажите `-ssh ssh.exe` в команде или выполните `export AVP_SSH=ssh.exe` один раз для текущего терминала. В этом режиме действуют Windows SSH-алиасы, ключи и `known_hosts`; пути для `-identity` и `-known-hosts` задаются в формате Windows. Сам профиль VPN создаётся в WSL.

Утилита устанавливает Docker Engine и Compose при необходимости, загружает указанную версию образа, запускает контейнер и проверяет VPN-рукопожатие с компьютера владельца. Если адрес VPN отличается от SSH `HostName`, задайте `-vpn-host`. По умолчанию профиль использует IPv4 DNS `9.9.9.9`. Укажите другой доступный через VPS IPv4-резолвер через `-dns`.

Профиль создаётся в `./avp-profile`. При необходимости задайте свой каталог через `-output`. Ключ устройства создаётся локально. По SSH на VPS передаётся запрос на сертификат, а в ответ возвращаются публичные сертификаты. Для подключения на Linux выполните следующую команду.

```sh
sudo ./bin/avp-client -config ./avp-profile/client.json
```

Если проверка рукопожатия не прошла после установки, проверьте указанный UDP-порт в панели провайдера и повторите ту же команду настройки. Профиль сохраняется локально перед проверкой доступности.

## Сборка и публикация серверного образа

GHCR — единственный источник релизного образа. Отправка тега вида `v0.1.0` запускает автоматический выпуск. GitHub Actions выполняет тесты, публикует `linux/amd64` и `linux/arm64` под одним тегом версии и собирает Linux-команды с digest этого образа. Архивы команд доступны в артефакте `adaptivevpn-v0.1.0-linux` на странице запуска workflow. GitHub создаёт первый пакет приватным. Для установки без `docker login` задайте пакету публичную видимость и проверьте анонимное скачивание. [GitHub Container Registry](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) · [Мультиплатформенные сборки Docker](https://docs.docker.com/build/building/multi-platform/)

```sh
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ghcr.io/artemov-dev/avp-server:0.1.0 --push .
```

Готовый мультиархитектурный архив `artifacts/avp-server-0.1.0.oci.tar` можно загрузить в тот же реестр через Skopeo. [Skopeo copy](https://github.com/podman-container-tools/skopeo/blob/main/docs/skopeo-copy.1.md)

```sh
skopeo copy --all oci-archive:artifacts/avp-server-0.1.0.oci.tar \
  docker://ghcr.io/artemov-dev/avp-server:0.1.0
```

## Конфигурация и управление по SSH

На VPS установка хранится в `/var/lib/adaptivevpn`. В контейнер только для чтения монтируется `data/server`. Закрытые ключи центров сертификации хранятся в `data/pki` на VPS. Сохраните резервную копию каталога установки и локального каталога профиля. Сертификаты сервера и владельца выдаются на 365 дней.

Повторный запуск `avp-admin setup` с тем же каталогом профиля и тем же адресом и портом VPN сохраняет ключи и действующих клиентов. Состояние сервера остаётся в `data` при пересоздании контейнера. Управляйте установленным сервером из WSL или Linux текущей сборкой `avp-admin`. Укажите тот же SSH-алиас или `user@host`, что при установке.

```sh
./bin/avp-admin status avp-vps
./bin/avp-admin logs avp-vps
./bin/avp-admin update -version 0.1.2 avp-vps
./bin/avp-admin restart avp-vps
./bin/avp-admin stop avp-vps
./bin/avp-admin start avp-vps
```

`status` показывает версию образа и состояние контейнера, в том числе после остановки. `logs` выводит последние 80 строк. `start` и `restart` завершаются после проверки готовности контейнера.

`update` скачивает выбранную версию из реестра текущей установки. Для релизных образов это GHCR. Команда фиксирует скачанный digest, использует сохранённый UDP-порт и данные сервера, пересоздаёт контейнер и проверяет его готовность. При ошибке запуска восстанавливает прежний образ. Обновление выполняется с управляющего компьютера по SSH и прерывает активные VPN-сессии на время пересоздания контейнера.

Compose публикует один UDP-порт. Сервер получает доступ к `/dev/net/tun` и привилегию `NET_ADMIN`, а IPv4 forwarding применяется в сетевом пространстве контейнера. [Сервисы Docker Compose](https://docs.docker.com/reference/compose-file/services/)

## Политика маршрутизации на VPS

С версией сервера и `avp-admin`, которая поддерживает политику, владелец запускает из WSL:

```sh
./bin/avp-admin policy refresh-ru avp-vps
./bin/avp-admin policy show avp-vps
./bin/avp-admin policy add-app avp-vps com.example.app
./bin/avp-admin policy remove-app avp-vps com.example.app
```

`refresh-ru` инициализирует политику и по умолчанию загружает последний снимок RIPEstat. Для проверки конкретного снимка можно передать дату после адреса VPS. Если загрузка или проверка завершилась ошибкой, VPS продолжит выдавать прежнюю политику. Повтор команды с тем же результатом сохраняет номер версии. Снимок хранится в `/var/lib/adaptivevpn/data/server/policy/current.json` и остаётся доступен после пересоздания контейнера.

Для ежедневного обновления после первого импорта используйте `./bin/avp-admin policy enable-refresh avp-vps`. Команда включает таймер systemd на VPS. Команда `./bin/avp-admin policy disable-refresh avp-vps` отключает таймер. Управляющая команда запускает отдельный контейнер с доступом на запись к каталогу политики. Основной контейнер читает данные из существующего тома. Это позволяет обновлять правила во время активных VPN-сессий.

Проверка выдачи с зарегистрированным профилем:

```sh
./bin/avp-client -config avp-profile/client.json -policy-cache avp-profile/policy.json
```

Для каждого профиля используйте свой файл кэша. Команда показывает номер версии и источник результата, сервер или сохранённый файл. [Формат и проверки API](PROTOCOL.md#политика-маршрутизации)

## Android-клиент с готовым профилем

Для сборки тестового APK в Linux или WSL нужны JDK, Android SDK Platform 33, Build Tools 33.0.2 и NDK r27d. Сборка включает `x86_64` для эмулятора и `arm64-v8a` для устройств. По умолчанию APK подписывается временным тестовым ключом. Для повторной установки с сохранением данных укажите постоянное хранилище подписи в `AVP_ANDROID_KEYSTORE`. [Сценарий сборки](../android/build.sh)

```sh
ANDROID_HOME=/path/to/sdk bash android/build.sh /tmp/AdaptiveVPN.apk
zip -j /tmp/avp-test-profile.zip \
  avp-profile/client.json avp-profile/server-ca.pem avp-profile/device.pem avp-profile/device.key
```

Для стенда используйте профиль отдельного тестового устройства. Архив содержит его закрытый ключ. Установите APK, передайте архив на устройство и выберите его через «Импортировать профиль». Нажмите «Подключить» и подтвердите системный запрос Android. После соединения приложение покажет версию применённых правил и отметит использование кэша при недоступном API. [Формат политики](PROTOCOL.md#политика-маршрутизации)

## Windows-клиент с готовым профилем

Соберите CLI из корня репозитория в WSL или Linux.

```bash
mkdir -p bin
GOOS=windows GOARCH=amd64 go build -o bin/avp-client.exe ./cmd/avp-client
```

Для Windows на ARM64 используйте `GOARCH=arm64`. В каталог с `avp-client.exe` положите подписанную `wintun.dll` той же архитектуры из официального архива Wintun. Скопируйте готовый профиль устройства вместе с файлами сертификатов и ключом в каталог с доступом для владельца профиля. [Загрузка Wintun](https://www.wintun.net/)

Откройте PowerShell от имени администратора внутри `AdaptiveVPN-Lab` и выполните команду. Для завершения нажмите `Ctrl+C`.

```powershell
.\avp-client.exe -config .\client.json
```

Флаг `-session-only` проверяет CONNECT-IP без создания адаптера, а `-policy-cache .\diagnostic-policy.json` проверяет загрузку политики. Подключение с готовым профилем доступно из CLI. Подключение по приглашению и мастер установки VPS входят в последующие этапы. [Архитектура Windows-клиента](ARCHITECTURE.md#windows-клиент-с-готовым-профилем)

## Локальная проверка установки

Этот сценарий создаёт временный Debian-хост с OpenSSH, отдельный Docker daemon и локальный реестр. Для запуска нужны Go, Python 3.10+, OpenSSH и Linux-хост Docker с поддержкой привилегированных тестовых контейнеров. Сценарий проверяет установку на хост без Docker, выход HTTP-трафика через туннель, повторную установку, подключение с тем же профилем после пересоздания контейнера и команды управления по SSH.

```sh
docker buildx build --platform linux/amd64 --load -t adaptivevpn/avp-server:0.1.0 .
python3 tests/integration/deployment.py adaptivevpn/avp-server:0.1.0
```
