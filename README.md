# qlab-core

Установка на один выделенный сервер Ubuntu 24.04 (arm64 или amd64). Для сборки нужен Go 1.26+. Для проверки нужны Make и Multipass.

## Полная установка с администратором

Соберите Linux-бинарник командой `make build` и скопируйте его на выделенный сервер. Для развертывания базовой инфраструктуры, PostgreSQL, Forgejo и Authelia используйте

```sh
sudo ./bootstrap install qlab.test
sudo cat /etc/qlab/administrator.password
```

Команда install включает K3s и PostgreSQL независимо от qlab.yaml. Домен задаётся один раз. Для входа настройте DNS и доверие к локальному CA по инструкции ниже, затем откройте https://git.qlab.test/user/oauth2/authelia и войдите как `administrator`. Для другого домена замените qlab.test в URL. Учётная запись создаётся в Authelia при первой установке доступа. Forgejo создаёт профиль при первом OIDC-входе и назначает права администратора через группу `forgejo-admins`. Права Kubernetes не выдаются.

Пароль уникален для установки. Получите его на сервере, сохраните в менеджере паролей и удалите файл administrator.password (root, 0600). Установщик использует сохранённый в access.json хеш Argon2id и не восстанавливает удалённый открытый пароль. Удаление файла не меняет сам пароль. Восстановление пароля через веб пока отключено.

Только для первоначального заполнения приватного репозитория выполните `sudo ./bootstrap install qlab.test users.yaml`. После активации Argo CD управляйте списком через Git и запускайте install без файла. Логин administrator и его адрес administrator@qlab.test зарезервированы. Без файла сохраняется уже загруженный каталог. Установки, созданные до появления этой функции, продолжают использовать прежний каталог без автоматического добавления администратора.

Для Multipass команда `make install VM=имя DOMAIN=qlab.test` устанавливает стек на существующую VM. `make multipass-install` проверяет новую установку, повторный запуск и вход с проверкой прав в одноразовой VM. Добавьте `KEEP=1 VM=qlab-full`, чтобы сохранить её.

## Cilium и внешний DNS

Bootstrap устанавливает Cilium 1.20.6 через Helm SDK до ожидания Ready узла. Используются IPAM Kubernetes и kube-proxy. Flannel и встроенный обработчик политик k3s отключены. Архив [Helm Chart](https://helm.cilium.io/cilium-1.20.6.tgz) встроен в бинарник, SHA-256 `f7039072dc5b78e038aa6327deb37f6e74f9a0a659b9a2113e9616aab750d46a`. Образы Cilium и operator-generic загружаются с quay.io. При запуске k3s выбираются IPv4 DNS-серверы из /run/systemd/resolve/resolv.conf либо /etc/resolv.conf без локального stub. VM должна иметь сетевой доступ к upstream DNS и целевым сайтам.

Для миграции старого одноузлового стенда QLab с Flannel сначала сделайте резервную копию и снимок остановленной VM. Обеспечьте доступ к образам, окно обслуживания и доступ к консоли узла. Команда prepare-cilium принимает только штатный unit QLab. Нужна перезагрузка для пересоздания сети Pod и очистки старых правил. Не запускайте gitops до готовности Cilium. Уберите настройки старого прокси из приложений.

```sh
sudo ./bootstrap prepare-cilium
sudo reboot
# После перезагрузки
sudo ./bootstrap apply --config qlab.yaml
sudo k3s kubectl -n kube-system rollout status ds/cilium
sudo ./bootstrap gitops
sudo k3s kubectl -n tenant-acme get cep,cnp
```

Для проверки на действующем стенде выполните `make multipass-network VM=qlab-full`. Тест создаёт временный namespace и проверяет оба сайта из контрольного Pod, смену разрешённого имени и отзыв доступа. Для успешного теста нужны внешние подключения к example.com и www.iana.org по TCP/443.

При сбое миграции восстановите снимок целиком. [Примеры разрешений по именам](internal/gitops/wiki/Network.md).

## Образы и CI

[Forgejo Container Registry и тестовый runner](internal/gitops/wiki/Registry.md) работают через git.<домен>. При обновлении запустите `sudo ./bootstrap install qlab.test` со своим доменом. Bootstrap делает организации тенантов приватными, создаёт изолированные учётные записи qlpull-<тенант> и настраивает узел k3s. Резервируйте /etc/qlab/gitops вместе с данными Forgejo. Для узла добавляется запись в /etc/hosts и шаблон cloud-init. Для containerd настраивается CA в registries.yaml и certs.d. При конфликте с внешней конфигурацией установка останавливается.

```sh
make multipass-registry VM=qlab-full TENANT=acme
make multipass-actions VM=qlab-full TENANT=acme
```

Диагностический runner работает только во время теста в отдельном Pod qlab-ci. Проверка не выполняет произвольную сборку образов. Используйте один и тот же тип архитектуры для хоста сборки и Multipass.

## GitOps и Forgejo Wiki

Для полной установки выполните `sudo ./bootstrap install qlab.test`. Эта команда включает GitOps. Для обновления старого стенда с администратором используйте эту же команду, чтобы обновить и Authelia. Для повторного применения только GitOps используйте `sudo ./bootstrap gitops`. Поддерживается одноузловой лабораторный K3s.

[Начните с Wiki](https://git.qlab.test/qlab/resources/wiki/Home). Исходники инструкций находятся в [internal/gitops/wiki](internal/gitops/wiki). Установщик создаёт отсутствующие страницы и сохраняет пользовательские правки. Примеры в Wiki можно опубликовать через PR, автоматически тестовые нагрузки при установке не запускаются.

| Репозиторий | Файлы | Доступ на слияние в main |
| --- | --- | --- |
| qlab/users | users.yaml | qlab/administrators |
| qlab/resources | resources/acme/budgets.yaml и resources/acme/databases.yaml | qlab/administrators |
| acme/access | [users.yaml](internal/gitops/wiki/Access.md) | acme-admins или встроенный administrator |
| acme/deployments | apps/hello.yaml | deployments, с секретами также envs |
| acme/deployments | envs/hello.yaml и secrets/hello.yaml | envs |
| acme/publications | routes/shop.yaml | publications |
| acme/network | hello.yaml | network |

[Бюджет CPU, памяти и диска](internal/gitops/wiki/Resources.md) без resources/<тенант>/budgets.yaml равен нулю. Перед обновлением перенесите бюджеты и заявки в папки тенантов. Прежние файлы requests поддерживаются для чтения до переноса баз. [Лимиты приложений](internal/gitops/wiki/Deployment.md) задаются на реплику. Для проверки на действующем стенде выполните `make multipass-budget VM=qlab-full`. Тест использует временный namespace с отдельной базой и двумя репликами.

Служба `qlab-access` проверяет [подтверждение SHA в PR](internal/gitops/wiki/Deployment.md) по текущей main в qlab/users и <тенант>/access. При обновлении через `sudo ./bootstrap gitops` установщик отключает qlab-owners. Проверьте, что имя access свободно в каждой организации. Назначьте [локальные роли](internal/gitops/wiki/Access.md) через PR. Старое поле `owners` игнорируется при синхронизации, удалите его при следующем изменении файла. Прежние владельцы не получают прав на весь тенант автоматически.

При обновлении связи между приложениями закрываются. Заранее подготовьте [разрешения](internal/gitops/wiki/Network.md) для обеих сторон. После установки проверяйте `sudo k3s kubectl -n qlab-self get deployment qlab-access` и состояние Argo CD.

Все репозитории кроме общего qlab/resources приватные. Для заявки используйте fork и PR. В main запрещены прямые push. Подтверждением служит слияние уполномоченным участником. Второй голос не требуется. Глобальные администраторы Forgejo сохраняют системные полномочия.

В qlab/users добавляйте записи под ключом users. Группа administrators разрешает управлять пользователями и сливать заявки. Имя тенанта в groups даёт доступ к его репозиториям. Членство обновляется при следующем входе через OIDC. Не храните открытые пароли. Хеши Argon2id, созданные через bootstrap hash-password, доступны участникам приватного репозитория и остаются в истории Git. Встроенный administrator хранится отдельно. Резервируйте /etc/qlab/gitops вместе с закрытым состоянием установки. Токен владельца принадлежит локальной учётной записи qlab-automation, Argo CD получает отдельный токен только на чтение.

Для дополнительного тенанта с новым именем выполните `sudo ./bootstrap tenant studio`. Установщик создаст организацию, команду members, репозитории, namespace tenant-studio, квоты и отдельные проекты Argo CD. Применяется конфигурация из main. Плагин преобразует ограниченный формат YAML в разрешённые типы объектов. Пользовательские скрипты не исполняются. [Публикации](internal/gitops/wiki/Publication.md) работают через HTTPS по адресу `<маршрут>.<тенант>.apps.<базовый-домен>`. В routes/shop.yaml поле `visibility` принимает public (без входа), internal (любой вошедший), private (группа тенанта, по умолчанию) или none (отключено). Для локальной проверки используйте /etc/qlab/apps-ca.crt. Traefik удаляет Cookie и Set-Cookie на границе приложений. Для полноценной изоляции недоверенных приложений нужны дополнительные проверки и усиление политик безопасности.

Используется [Argo CD Core 3.6.7](https://github.com/argoproj/argo-cd/blob/v3.6.7/manifests/core-install.yaml) без UI. SHA-256 исходного манифеста до gzip — `4ef58c3726ada9932de025ac6891cf473e2aefacfbf4d70b63a44f287947094f`. Для установки нужны quay.io и public.ecr.aws. Плагин монтируется с узла из /opt/qlab/gitops. Автоудаление при удалении файла включено для публикаций и сетевых правил. Для исправления некорректного YAML слейте исправление в main. Некорректный файл может заблокировать синхронизацию всего приложения, пока не исправлен.

```sh
sudo k3s kubectl -n argocd get applications
sudo k3s kubectl -n argocd describe application qlab-users
sudo k3s kubectl -n tenant-acme get deploy,svc,ingress,cluster.postgresql.cnpg.io
```

## Быстрый старт

```sh
make multipass             # чистая VM, удалить после теста
make multipass-keep        # сохранить qlab-k3s даже при ошибке теста
make shell                 # войти в сохранённую VM
```

Команда make multipass KEEP=1 эквивалентна make multipass-keep. Если имя занято, укажите другое, например make multipass-keep VM=qlab-next и make shell VM=qlab-next. Существующие VM не переиспользуются.

На тестовой VM (2 CPU, 4 ГиБ RAM, диск 16 ГиБ) можно выполнить

```sh
sudo ./bootstrap check --config qlab.yaml
sudo k3s kubectl get nodes -o wide
sudo k3s kubectl get pods -A
sudo journalctl -u k3s -n 50
```

## Компоненты

Файл qlab.yaml выбирает компоненты для каждого запуска. Без --config управляются только базовые каталоги и JSON. Значение false исключает компонент из проверки и установки, сохраняя уже установленные сервисы и данные.

* k3s включён. Bootstrap скачивает K3s v1.37.4+k3s1 из GitHub Releases, проверяет SHA-256 и создаёт k3s.service со встроенным containerd. Требуется доступ к GitHub и реестрам образов. Поддерживается один узел. Проверяется состояние Ready узла, готовность всех системных подов проверяйте отдельно. Замена другой версии и обновление существующего unit не поддерживаются.
* postgresql включён и требует k3s. Установщик использует client-go с /etc/rancher/k3s/k3s.yaml и Helm SDK. В qlab-system устанавливается оператор CloudNativePG, в qlab-infra создаются Secret qlab-pg-app и Cluster qlab-pg с одним экземпляром. База и пользователь называются qlab. Сервис записи внутри кластера — qlab-pg-rw.qlab-infra.svc:5432. Хранилище самого K3s остаётся отдельным.

### Проверка PostgreSQL

```sh
sudo k3s kubectl -n qlab-system get deployment cnpg
sudo k3s kubectl -n qlab-infra get clusters.postgresql.cnpg.io,pods,pvc,svc
sudo k3s kubectl -n qlab-infra describe secret qlab-pg-app
sudo k3s kubectl -n qlab-infra exec qlab-pg-1 -c postgres -- psql -d qlab -c 'SELECT version()'
```

PVC qlab-pg-1 запрашивает 5 ГиБ у local-path. Это локальный каталог на диске VM. Размер запроса сам по себе не задаёт жёсткую квоту. Удаление VM, PVC или namespace может привести к потере данных. Репликации на другой узел и резервного копирования пока нет.

Пароль создаётся один раз. При потере Secret существующей базы восстановите его из резервной копии. Установщик не сбрасывает пароль и не заменяет несовместимую конфигурацию кластера. Не удаляйте Secret и не выводите его содержимое в логи. Доступ приложений из других namespaces нужно настроить отдельно.

Официальный [чарт CloudNativePG 0.30.0](https://github.com/cloudnative-pg/charts/releases/download/cloudnative-pg-v0.30.0/cloudnative-pg-0.30.0.tgz) встроен в бинарник из internal/platform/cnpg.tgz. SHA-256 по индексу репозитория равен `993da831f6ef8dd38b8d22da88a4c21fc4d5a520c02a1ceee4cde4f593e77c3c`. Образ PostgreSQL выбирает оператор по умолчанию. Нужен доступ к ghcr.io. Helm CLI на сервере не нужен. Миграция баз, установленных на хосте, не выполняется.

## Сборка

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bootstrap ./cmd/bootstrap
```

Для ARM64 замените amd64 на arm64. Скопируйте bootstrap и qlab.yaml на сервер и выполните

```sh
sudo ./bootstrap plan --config qlab.yaml
sudo ./bootstrap apply --config qlab.yaml
sudo ./bootstrap check --config qlab.yaml
```

plan выводит список операций без записи. apply выполняет их и заново проверяет состояние. check возвращает код 1 при расхождении или ошибке. Повторный apply на подготовленном сервере выводит changes=0. Одновременный запуск блокируется через flock на /etc.

| Путь | Режим |
| --- | --- |
| /etc/qlab | 0750 |
| /etc/qlab/qlab.json | 0640 |
| /var/lib/qlab | 0750 |
| /var/log/qlab | 0750 |

Установщик управляет правами только перечисленных путей. Ожидается владелец root. Группа существующих объектов сохраняется. Символические ссылки и конфигурация с несколькими жёсткими ссылками приводят к ошибке. Используйте доверенную файловую систему.

При первом запуске создаётся JSON с полями data_dir и log_dir. В этой версии пути фиксированы. Существующий файл сохраняется без проверки содержимого. После частичного сбоя устраните причину и повторите apply. Автоматического отката нет.

## Тесты

```sh
make test
make multipass
```

Последняя команда требует работающий Multipass. Тест собирает Linux-бинарник под архитектуру хоста, создаёт временную VM Ubuntu 24.04, проверяет план, два применения, исправление прав, восстановление остановленного K3s и итоговое состояние, затем удаляет созданную VM.

Тест использует профиль из qlab.yaml с обоими компонентами. Он записывает контрольную строку через сервис записи с паролем из Secret, перезапускает VM, сравнивает boot ID, проверяет строку до повторного apply и после него. Дополнительно сравниваются PVC, версия Secret и имена ревизий Helm. В сохранённой VM остаётся таблица bootstrap_probe.

## Выделенная БД проекта

Пример для администратора после установки CloudNativePG. На сервере выполните

```sh
sudo k3s kubectl apply -f examples/tenant-postgres.yaml
sudo k3s kubectl -n tenant-demo get clusters.postgresql.cnpg.io,pvc
```

Отдельный экземпляр project-pg имеет свой PVC и Secret project-pg-app. Приложения в tenant-demo используют project-pg-rw:5432, базу project и поля username/password из Secret. Для предоставления доступа тенантам ещё нужны RBAC, NetworkPolicy и квоты. Не выдавайте пользователям kubeconfig K3s.

## Forgejo и Authelia (тестовый профиль)

Сначала примените qlab.yaml с включённым PostgreSQL. Нужны Traefik, CloudNativePG и доступ к реестрам Docker Hub и Codeberg. На рабочей машине подготовьте закрытый файл пользователей.

```sh
go run ./cmd/bootstrap hash-password
cp examples/users.yaml users.yaml
```

Замените заглушку хешем, задайте логин, имя и email. Скопируйте users.yaml и Linux-бинарник на сервер. Установку и дальнейшие изменения пользователей запускайте одной командой на сервере.

```sh
sudo ./bootstrap access qlab.test users.yaml
```

Для запуска из репозитория после подготовки users.yaml на Mac можно использовать `make access VM=имя-виртуалки`. Команда обновляет файл users.yaml на VM. Отдельный этап access не входит в plan/check или make multipass. Применение повторяет server-side apply и не дублирует источник OAuth. После включения GitOps локальные изменения через access с файлом заблокированы. Каталог в памяти Authelia обновляется при изменении Secret. Удаление пользователя из YAML не отзывает существующие токены Forgejo.

* auth.qlab.test — Authelia с файловым каталогом и SQLite на PVC. Один фактор, локальный файловый notifier.
* git.qlab.test — Forgejo, отдельный PostgreSQL в qlab-git и PVC для Git. Вход через authelia по OIDC. Группа forgejo-admins даёт права администратора при входе. На новой установке первый UID занимает локальная служебная учётная запись qlab-reserved с ролью администратора и случайным паролем, который установщик не сохраняет. Это позволяет снимать права с последнего администратора OIDC. SSH отключён.
* apps.qlab.test/api/health — проверка ForwardAuth после применения examples/protected-ingress.yaml на домене qlab.test. Middleware qlab-auth/authelia подключается только к выбранным Ingress в этом namespace. Запрос без сессии перенаправляется на вход. Для другого namespace создайте свой middleware и укажите разрешённый домен в политике Authelia.

Для браузера направьте имена на IP VM и добавьте публичный /etc/qlab/access-ca.crt в доверенные сертификаты тестового профиля. Автоматического продления нет, срок сертификатов один год. Домен задаётся при первой установке. Сохраните закрытую резервную копию /etc/qlab/access.json (ключи TLS, OIDC, сессий и шифрования), баз и томов. Не публикуйте файл состояния и пароли в Git. Профиль предназначен для лабораторной сети.

## Редактор приложений

[QLab Apps](https://envs.self.qlab.test/) использует Authelia и роли из Git. [Инструкция для деплоя, ENV и SOPS](internal/gitops/wiki/Environments.md). Направьте envs.self.<домен> на адрес узла, используйте HTTPS на порту 443 и настройте доверие к /etc/qlab/apps-ca.crt для редактора и /etc/qlab/access-ca.crt для входа. Для обновления старого стенда выполните `sudo ./bootstrap access <домен>`, затем `sudo ./bootstrap gitops`. Traefik проверяет внутренний сертификат редактора через ServersTransport.

При первом обновлении через `sudo ./bootstrap gitops` установщик загружает SOPS v3.12.2 с GitHub и проверяет SHA-256. Для автономной установки заранее положите бинарник sops-v3.12.2.linux.arm64 или sops-v3.12.2.linux.amd64 в /opt/qlab/sops. Проверка обязательна и для локального файла. Включите /etc/qlab/gitops/age-* в закрытую резервную копию. Роль envs назначается явно, в том числе для administrator.

Зона `self.<домен>` предназначена для сервисов платформы. Каждый сервис получает отдельное имя, правило Authelia и сертификат. Приложения тенантов остаются в `<приложение>.<тенант>.apps.<домен>`. Для локальной проверки через Chrome используйте Environments.command.

В namespace `qlab-self` Traefik передаёт запросы через Service с селектором на Deployment `qlab-envs`. Установщик импортирует в локальный containerd K3s образ из статических бинарников bootstrap и SOPS. Реестр не требуется. После замены узла заново запустите bootstrap gitops. Pod работает без hostPath и токена Kubernetes. Доступ к Secret editor-credentials означает доступ к ключам всех тенантов, поэтому не выдавайте участникам тенанта права в qlab-self.

qlab-envs обслуживает HTTPS и создаёт PR через Forgejo. qlab-access проверяет права и SOPS. qlab-secrets читает main каждые 20 секунд и создаёт версионные Kubernetes Secrets. Argo CD получает только ссылки и обычные переменные. Защита SOPS распространяется на Git. Для кластера отдельно ограничьте доступ к Secret, резервным копиям и узлу.

### Фоновые контроллеры

В qlab-self работают также два однорепличных Deployment со стратегией Recreate. Команда `sudo ./bootstrap gitops` переносит контроллеры по очереди. Перед запуском каждого Deployment установщик останавливает прежний процесс и после первого успешного цикла удаляет его unit. Для проверки используйте `sudo k3s kubectl -n qlab-self get deployments`. У фоновых контроллеров нет внешних маршрутов.

* qlab-access проверяет PR через Forgejo. Токен ServiceAccount не монтируется.
* qlab-secrets использует Forgejo только для чтения. Отдельная Role в каждом tenant namespace даёт list для Pod и Deployment и list/create/delete для Secret. Контроллер выбирает метаданные по метке qlab-env=managed и проверяет UID и resourceVersion при удалении. Сама RBAC-роль распространяется на все Secret соответствующего namespace, поэтому доступ к ServiceAccount контроллера следует ограничивать так же строго, как к секретам тенантов.

## Grafana

Grafana and one shared Prometheus run in `qlab-self`. Tenant data sources use prom-label-proxy on port 8080. The platform uses port 9090. Upgrades keep the prom-qlab volume and scale old tenant deployments to zero after Grafana sync. Old tenant PVCs are retained without merging their history. On upgrade run `bootstrap access <domain>` before `bootstrap gitops` to register the OIDC client. Provide DNS for `grafana.self.<domain>` and trust the apps CA. See [dashboards and access roles](internal/gitops/wiki/Grafana.md).

### Логи подов

При установке и обновлении через `bootstrap gitops` в `qlab-self` создаётся один Deployment `qlab-logs` с Alloy и Loki. Alloy читает логи через Kubernetes API с правами Role в `qlab-self` и настроенных `tenant-*`. Идентификатор Loki берётся из namespace Kubernetes. Grafana передаёт его через серверный заголовок X-Scope-OrgID. Доступ к порту 3100 ограничен политикой Cilium. [Доступ и запросы LogQL](internal/gitops/wiki/Grafana.md).

Loki хранит данные на локальном PVC (запрос 1 GiB), там же Alloy сохраняет позиции чтения. Компактор удаляет данные старше 7 дней с задержкой. У local-path запрос объёма не гарантирует жёсткую квоту. Следите за свободным местом на узле. Установка рассчитана на один экземпляр без репликации. При простое сборщика короткоживущие поды могут исчезнуть до чтения.

Будущую проверку JSON добавляйте в `loki.process "format"` в [pods.alloy](internal/observability/pods.alloy), сохраняя выбор тенанта по данным Kubernetes. Не используйте поля сообщения для маршрутизации между тенантами.

## QLab Gateway с ручным DNS

На отдельной Ubuntu VPS нужны публичный IPv4, свободные TCP 80/443 и UDP 51820 и поддержка WireGuard. Разрешите эти порты в облачном firewall. Зарезервируйте 10.77.0.1 и 10.77.0.2 на VPS. На сервере QLab нужен исходящий UDP 51820. Сначала установите QLab с публичным базовым доменом. Для существующей установки обновите bootstrap и выполните `sudo ./bootstrap gitops`. Локальные домены .test для публичных сертификатов не подходят.

Проверьте отпечаток хоста по консоли провайдера и настройте вход по SSH-ключу от root сервера QLab. Установщик использует строгую проверку known_hosts. На сервере QLab можно установить собранный Linux-бинарник командой `sudo install -m755 bootstrap /usr/local/bin/qlab`.

```sh
sudo qlab install-gateway --name ru-1 --ssh root@203.0.113.10 --platform
sudo qlab gateway dns
sudo qlab gateway list
sudo qlab gateway status ru-1
```

Замените адрес на реальный IP. Для нестандартного ключа добавьте `--identity /root/.ssh/my_key`. Повторный запуск обновляет конфигурацию. Без `--platform` новая VPS обслуживает только публикации. Для второй VPS повторите команду с другим IP и именем. Регистрация публикует только открытые параметры через PR в приватном qlab/gateways. Команды `gateway enable NAME`, `disable NAME`, `remove NAME` меняют регистрацию в Git. Удаление не очищает VPS. При выводе из эксплуатации удалите DNS, отключите шлюз и уничтожьте VPS либо удалите её ключи и службы. Команда `gateway upgrade NAME` использует стандартный SSH-ключ. Если SSH доступен только на административном хосте, получите публичный ключ командой `sudo qlab gateway public-key NAME` на сервере QLab. С административного хоста запустите следующие команды с подставленными переменными. Используйте тот же SSH-ключ и два отдельных соединения. Последний аргумент true включает проверку Forgejo с VPS. Подтверждение необходимо выполнить в течение 180 секунд, иначе сработает откат SSH и firewall.

```sh
nonce=$(openssl rand -hex 16)
ssh -S none -o StrictHostKeyChecking=yes -o BatchMode=yes "$target" bash -s -- "$public_key" "$nonce" "$domain" true < internal/gateway/gateway.sh &&
ssh -S none -o StrictHostKeyChecking=yes -o BatchMode=yes "$target" bash /etc/qlab-gateway/confirm.sh "$nonce"
```

Добавьте возвращённый открытый ключ VPS в исходную команду установки через `--peer-key`. В этом режиме SSH не выполняется.

Перенесите записи из `gateway dns` в панель DNS. Для нескольких одинаково настроенных точек входа у edge будет несколько A-записей. Следите за доступностью и вручную убирайте неработающие IP. GeoDNS и автоматическое обновление записей в этом режиме отсутствуют. На Mac [Gateway.command](examples/Gateway.command) проверяет HTTPS через каждую VPS с доступом к платформе и выбирает самую быструю при запуске. Укажите `QLAB_VM`, если имя VM отличается от qlab-full. Для явного выбора передайте имя шлюза первым аргументом. После смены VPN перезапустите launcher. Он использует отдельный временный профиль Chrome.

В qlab-self процесс qlab-gateway устанавливает исходящие туннели в отдельных сетевых стеках без доступа к сетевым интерфейсам хоста. HAProxy передаёт TLS и PROXY v2 по туннелю. Gateway проверяет SNI, HTTP Host, разрешения узла и маршруты из Git. Сертификаты автоматически получает ACME-клиент Go в Pod, ключи находятся на PVC. Для HTTPS к Let's Encrypt предусмотрен фиксированный TCP-проход через VPS. Внутренний HTTPS до Traefik проверяется по локальным CA. Отдельный qlab-gateway-controller опрашивает Git раз в 20 секунд и публикует снимок в qlab-edge-routes. Kubernetes доставляет его через read-only том с задержкой. При истечении 150 секунд без свежей политики новые запросы отклоняются. Каждый шлюз получает отдельный Pod, ключ WireGuard, PVC и ограничение исходящего трафика до своего IP и Traefik. Резервируйте PVC и /etc/qlab/gitops/edge-*. Для старой установки с одним узлом сначала выполните gitops, чтобы сохранить старый ключ. Установки с несколькими старыми узлами требуют поэтапного переподключения с разными ключами. В Grafana откройте организацию qlab и дашборд Gateways. Статус отражает доступность туннеля и экспортера. Для проверки внешнего доступа дополнительно используйте HTTPS GET /api/healthz на git-домене.

[Кастомные домены и ограничения публикаций](internal/gitops/wiki/Gateway.md)


### Безопасность gateway

Установщик рассчитан на выделенную VPS. Он закрывает входящие и пересылаемые соединения по умолчанию, сохраняет SSH по ключу на текущем порту, HTTP, HTTPS, WireGuard и необходимые сетевые протоколы. Пробросы SSH и парольный вход выключены. Проверьте доступ к консоли провайдера заранее. Для Zabbix на TCP 10050 разрешены только явные IPv4 из Server основного конфигурационного файла. На VPS включены unattended-upgrades без автоматических перезагрузок. Обновления ядра могут потребовать планового перезапуска.

Для ручного DNS посмотрите строку CAA в логах Pod gateway. Укажите запись issue с выданным accounturi на A-записи edge, куда ведут CNAME. Добавьте issuewild со значением `;`, если wildcard-сертификаты не нужны. Не меняйте политику корня зоны без проверки остальных сайтов. При утрате PVC или добавлении новой точки входа проверьте разрешённые ACME-аккаунты до переключения DNS. Для нескольких независимых ACME-клиентов используйте раздельные адреса до настройки общей проверки доменов. HTTP-01 и TLS-ALPN-01 требуют, чтобы проверка попала к нужному клиенту.

В Grafana организации qlab доступны дашборды qlab-self, Gateways и Безопасность. Метрики SSH за последние 5 минут агрегируются на VPS. Проба HTTPS проверяет путь от самой VPS до Git через локальный HAProxy. Это не внешняя проверка DNS. Для отказа всей платформы нужен независимый монитор. Правила из internal/gitops/security_rules.yml загружены только в prom-qlab.

Чтобы подключить Telegram, запустите на сервере QLab `sudo qlab gateway telegram` в интерактивном терминале. Введите токен и числовой chat ID. Значения сохраняются в Secret qlab-self/qlab-telegram и подхватываются автоматически. Оповещения приходят при переходах FIRING и RESOLVED. После перезапуска уведомителя активные события отправляются повторно. Без секрета отправка отключена.

## Защита домашнего сервера

Профиль рассчитан на выделенную Ubuntu Server 24.04, один узел K3s с SQLite и Cilium. На ноутбуке с Linux x86-64 собирайте с GOARCH=amd64. На ARM64 используйте GOARCH=arm64. Перед установкой проверьте отдельный вход по SSH с ключом, наличие консоли и доступ Ubuntu к зеркалам обновлений и реестрам образов. Установщик проверяет общие параметры sshd, отказывается продолжать при парольном входе или нестандартном порте и не меняет ключи. Исключения Match проверьте самостоятельно.

```sh
sudo install -m755 bootstrap /usr/local/bin/qlab
sudo qlab install snmpsh.ru
sudo qlab security status
```

Команда install включает профиль автоматически. Команда apply --config сохраняет прежний режим частичной установки. Для обновления старой полной установки сначала сделайте независимый снимок диска. В окно обслуживания запустите `sudo qlab security apply` и затем `sudo qlab security status`. При добавлении конфигурации K3s сервер перезапускается, существующие Kubernetes Secrets перезаписываются через API. При конфликте повторите security apply. Снимки, старые страницы SQLite и файлы на узле могут содержать прежние данные. Сохраняйте ключи отдельно и включите шифрование диска при установке Ubuntu. Не предоставляйте друзьям SSH и kubeconfig.

- Таблица nftables inet qlab_host фильтрует входящие пакеты до DNAT. Открыты TCP 22, 80 и 443, ответы, ICMP и DHCP. Интерфейсы Cilium и loopback обслуживаются отдельно. Внешние подключения к kubelet, API и NodePort блокируются. Другие входящие сервисы на этом ноутбуке могут перестать работать. Не запускайте параллельно менеджер, очищающий правила nftables.
- Системные пространства qlab-auth, qlab-git, qlab-infra и qlab-system принимают подключения Pod по списку разрешённых источников. Ограничения приложений на частные IPv4-сети остаются в Cilium. На роутере отдельно выделите VLAN, запретите новые соединения из неё в домашнюю сеть, разрешите административный SSH и доступ по HTTPS, отключите проброс портов. Firewall хоста сам по себе не изолирует скомпрометированный root от домашней сети.
- Tenant namespaces используют restricted. Для новых контейнеров LimitRange задаёт 512 MiB временного диска и запрос 16 MiB. Суммарный лимит тенанта 8 GiB. Лимит процессов 512 на Pod действует и для системных Pod. Бюджеты CPU, RAM и запросов PVC остаются в Git. Local-path не гарантирует жёсткий предел фактического размера PVC. Изменения Pod применяются при пересоздании.
- Аудит Kubernetes пишет метаданные в /var/log/qlab/audit.log с ротацией. Доступ ограничен root. Автообновления используют разрешённые источники Ubuntu без автоматической перезагрузки. Если обнаружена батарея, logind игнорирует закрытие крышки после перезагрузки. Проверьте охлаждение и настройки питания BIOS.
- В организации qlab дашборд «QLab · Сервер» показывает CPU, доступную RAM, файловую систему K3s, состояние firewall, журнала, датчики температуры и батарею при наличии. Сбор раз в минуту. Правила Prometheus подключены к `sudo qlab gateway telegram`. Если весь сервер выключен или нет интернета, для оповещения потребуется внешний монитор.
- Команда security status сообщает о недостающих обязательных проверках кодом ошибки. Для настроенного шлюза выводит его метрики. Наличие правил не доказывает полноценную изоляцию, проверьте доступ также из домашней сети.

### Зашифрованные резервные копии

Таймер qlab-backup.timer запускается в 03:15 по местному времени. До настройки репозитория задания пропускаются. На сервере установите restic и python3. Подготовьте независимое хранилище, например SFTP с отдельным ключом и проверенным known_hosts. В /etc/qlab-backup/repository укажите одну строку с адресом репозитория Restic, в /etc/qlab-backup/password сохраните отдельную длинную парольную фразу. Оба файла должны принадлежать root с режимом 0600. Сохраните пароль и доступ к хранилищу вне ноутбука. Только для нового хранилища выполните первую команду.

```sh
sudo restic --repository-file /etc/qlab-backup/repository --password-file /etc/qlab-backup/password init
sudo systemctl start qlab-backup.service
sudo journalctl -u qlab-backup.service
sudo restic --repository-file /etc/qlab-backup/repository --password-file /etc/qlab-backup/password restore latest --verify --target /root/qlab-recovery
```

Восстанавливайте в пустой каталог. Снимок включает state.db, SQL-дампы текущих primary CloudNativePG, /etc/qlab, настройки и ключи K3s и local-path. Живые файлы PVC и базы снимаются в разное время. Для PostgreSQL используйте SQL-дампы. Перед критической миграцией остановите запись и отдельно проверьте восстановление на изолированном узле. Удаление старых снимков автоматически не выполняется. Следите за свободным местом на сервере и в хранилище. При настроенном репозитории после 36 часов без успешного backup и check срабатывает HostBackupOverdue.

## Обновление из локальной сборки

Полный install устанавливает CLI в /usr/local/bin/qlab. Версию и Git SHA показывает `qlab version`. Рабочее дерево с изменёнными отслеживаемыми файлами отмечается суффиксом -dirty. Для ноутбука x86-64 соберите на Mac следующим образом. Для ARM используйте GOARCH=arm64.

```sh
make build GOARCH=amd64 VERSION=0.1.1
scp bootstrap ubuntu@qlab-server:~/qlab-new
```

На сервере используйте только доверенный файл. Проверка ELF, архитектуры и пути Go-пакета не подтверждает происхождение бинарника. Он запускается от root. Перед обновлением сделайте отдельную резервную копию. На старых установках без профиля защиты первая миграция может включить firewall, перезапустить K3s и переписать Secrets. Проверьте SSH по ключу на порту 22 и доступ к консоли.

```sh
sudo qlab update ./qlab-new
qlab version
sudo qlab security status
```

Если прежняя сборка ещё не знает команду update, один раз выполните `chmod +x ./qlab-new` и `sudo ./qlab-new update ./qlab-new`. Существующие домен и список тенантов читаются из /etc/qlab. Не передавайте users.yaml. Обновление требует исправного ядра платформы, смена версий K3s, Cilium и PostgreSQL сюда не входит. Внешние VPS обновляются отдельно.

Install и update используют один путь настройки доступа и GitOps. Новый сервис добавляйте в полную установку internal/gitops через apply или monApply с явным namespace qlab-self. Задайте readinessProbe. Для Deployment выводятся created, updated или unchanged по generation, затем проверяется rollout. Изменение общего бинарника меняет образ сразу у нескольких Deployment, поэтому возможна пауза в работе.

После успешной сверки список управляемых объектов и их UID хранится в /etc/qlab/gitops/self-inventory.json. Первый запуск регистрирует существующие объекты менеджера qlab-gitops. Удаление работает с последующей сверки только для ранее зарегистрированных типов из selfKinds в qlab-self, с проверкой UID, метки, менеджера, отсутствия владельцев и версии ресурса. Secret, ConfigMap, PVC и данные тенантов исключены из этой очистки. Удаление кода до первой регистрации оставит старый объект на месте.

Добавляйте изменения данных в конец списка миграций в cmd/bootstrap/update.go. После каждого успешного шага сохраняется номер в /etc/qlab/release/schema.json. При сбое устраните причину и повторите ту же команду. Шаг должен выдерживать повторный запуск после прерывания до записи номера. Старшая неизвестная схема останавливает обновление.

Предыдущая отличающаяся сборка сохраняется в /usr/local/bin/qlab.previous. Новый CLI публикуется через rename после проверки сервисов. Файл /etc/qlab/release/version содержит версию последней завершённой установки. Сбой может оставить частично применённые манифесты и миграции. Замена бинарника сама по себе их не отменяет. Автоматического отката данных нет.

## Перезагрузка и питание

На Ubuntu 24.04 команда `sudo qlab status` показывает время работы, источник питания и заряд, готовность узла и основных сервисов, базы CloudNativePG, активные Deployment тенантов, синхронизацию Argo CD и состояние туннелей. Код возврата ненулевой при неполной проверке или недоступности. Количество приложений не включает Deployment, масштабированные до нуля. Это проверка состояния Kubernetes, а не HTTP-запрос к каждому приложению.

При установке и обновлении QLab записывает 90-qlab-shutdown.conf в каталог конфигурации kubelet. При первом добавлении на работающем узле выполняется перезапуск K3s. Запланируйте окно обслуживания. Для обычного reboot и poweroff kubelet запрашивает до 120 секунд, включая последние 30 секунд для критических Pod. В logind задаётся предел 130 секунд с учётом настроек unattended-upgrades. Проверка доступна через `sudo qlab security status`. Резкое отключение питания, принудительная перезагрузка и зависание ядра обходят этот механизм. На одном узле приложения недоступны на время перезапуска.

Файл /etc/qlab/power.json создаётся один раз. Настройки перечитываются каждые 10 секунд.

```json
{"shutdownOnLowBattery":true,"shutdownThreshold":10,"shutdownDelay":60}
```

- qlab-power.timer запускается независимо от K3s. При питании от батареи и заряде всех системных аккумуляторов не выше порога начинается отсчёт. Порог задаётся в процентах от 1 до 50, задержка в секундах от 10 до 3600. Перед запросом PowerOff через logind питание проверяется повторно. При возврате сети до запроса отсчёт отменяется. Пропущенные измерения свыше 25 секунд сбрасывают отсчёт. Аккумуляторы периферии с атрибутом scope=Device исключаются.
- Чтобы отключить автовыключение, задайте shutdownOnLowBattery равным false. Проверьте датчики через status и подберите порог с запасом на выключение, особенно для изношенной батареи. Автовключение при возврате сети настраивается в BIOS, если ноутбук это поддерживает.
- qlab-boot.timer проверяет готовность с 30-й секунды загрузки. Если через пять минут остались ошибки, отправляет один отчёт degraded, продолжает проверки до online и прекращает их до следующего старта. Для уведомлений используется существующий Secret из `sudo qlab gateway telegram`. Если API временно недоступен, отправка откладывается. Без настроенного бота результат доступен в журнале. Для диагностики выполните `sudo journalctl -b -u qlab-boot -u qlab-power`.
- На VPS qlab-watch.timer каждые 30 секунд после окончания проверки контролирует HAProxy, подключение через WireGuard и для платформенного шлюза HTTPS Forgejo. Проверка выполняется локально на VPS без зависимости от Prometheus, ключей Kubernetes или публичного DNS. Для уже установленной VPS используйте процедуру gateway upgrade или установку через административный хост. Новые установки включают таймер автоматически.
- На самой VPS выполните `sudo qlab-watch-telegram` и введите токен отдельного Telegram-бота и chat ID. Значения сохраняются в /etc/qlab-gateway/watch.json с доступом root. Отправка начинается после трёх минут непрерывной недоступности. При восстановлении приходит отдельное сообщение. Без токена смотрите `sudo journalctl -u qlab-watch`. При отказе самой VPS или её интернета уведомление с этой VPS не придёт.

## Разработка GitOps

`cmd/bootstrap` связывает команды из `internal/cli` с операциями на узле.
`internal/gitops` координирует установку и синхронизацию репозиториев.
Инвентарь применённых ресурсов принадлежит сеансу `internal/installer`.
Общие конструкторы Kubernetes находятся в `internal/manifests`, клиенты внешних сервисов в `internal/clients`.

Для изменения формата приложений начните с `internal/workloads`. Правила сети находятся в `internal/networking`, переменные окружения в `internal/environments`, квоты в `internal/tenants`. За метрики, логи и дашборды отвечает `internal/observability`. При изменении манифестов проверяйте различия с эталонами из `internal/gitops/contract_test.go` через `make test`.

Для проверки обновления укажите путь к доверенному Linux-бинарнику предыдущей версии под архитектуру VM. Тест установит его с правами root на новой VM, обновит QLab из текущих исходников, сверит ключи и тома мониторинга и проверит повторную установку. Нужен доступ из VM к GitHub и реестрам образов.

```sh
QLAB_FULL=1 QLAB_UPGRADE_FROM=/path/to/previous go test -tags multipass -count=1 -timeout 50m -v ./integration
```
