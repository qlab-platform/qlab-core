# qlab-core

Установка на один выделенный сервер Ubuntu 24.04 (arm64 или amd64). Для сборки нужен Go 1.26+. Для проверки нужны Make и Multipass.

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
