# Приватные образы и Forgejo Actions

Registry доступен на том же HTTPS-адресе, что и Forgejo. Для базового домена `qlab.test` используйте `git.qlab.test`. Пакеты принадлежат [организации Acme](/acme/-/packages). Участники с правом записи могут публиковать образы. Доступ к образам разделяется по организациям, внутри одной организации разработчики могут прочитать образы друг друга.

## Загрузить образ

1. Убедитесь, что Docker daemon разрешает имя git.qlab.test в адрес VM и доверяет лабораторному CA. На машине разработчика настройки браузера не распространяются на Docker. Для получения открытого сертификата выполните `multipass exec qlab-full -- sudo cat /etc/qlab/access-ca.crt > ca.crt`. Установите сертификат для registry в вашей среде Docker. Для Linux это обычно /etc/docker/certs.d/git.qlab.test/ca.crt.
2. Создайте [токен Forgejo](/user/settings/applications) с областью `write:package`. При входе укажите логин Forgejo и введите токен в приглашении пароля. Не сохраняйте токен в Git или Dockerfile.
3. В каталоге с Dockerfile выполните команды ниже. Образ должен поддерживать архитектуру узла k3s и запуск от UID 101.

```sh
docker login git.qlab.test
docker build -t git.qlab.test/acme/backend:1.0 .
docker push git.qlab.test/acme/backend:1.0
```

## Выкатить приложение

В [acme/deployments](/acme/deployments) укажите в apps/backend.yaml

```yaml
image: git.qlab.test/acme/backend:1.0
port: 8080
replicas: 1
owners:
  users: [administrator]
```

Укажите своего владельца и [подтвердите PR](Deployment). Для воспроизводимой поставки используйте digest из docker push в формате `git.qlab.test/acme/backend@sha256:…`. Публикация нового содержимого под старым тегом сама по себе не перезапускает Pod. Смените тег или digest в Git.

Bootstrap настраивает доверие containerd к CA конкретного registry и создаёт Secret qlab-registry с правами чтения. Для локальных образов плагин автоматически указывает imagePullSecrets и Always. Секрет не монтируется в приложение. Приложение Acme не может указать локальный образ другого тенанта. Внешние образы не получают этот секрет. Извлечение образа выполняется узлом и не требует egress из Pod.

Общий лимит пакетов одного владельца — 1 ГиБ. Данные хранятся на общем томе Forgejo. Квота пакетов не входит в бюджет PVC тенанта. Следите за свободным местом и удаляйте старые версии.

## Тестовый runner в k3s

В [acme/ci-smoke](/acme/ci-smoke/actions) хранится диагностический workflow. Для запуска из исходников qlab-core оператор использует

```sh
make multipass-registry VM=qlab-full TENANT=acme
make multipass-actions VM=qlab-full TENANT=acme
```

Первый тест временно создаёт пользователей и образ, проверяет доступ, запускает контейнер и удаляет тестовые объекты. Нужен свободный бюджет Pod. Второй загружает Forgejo Runner 12.13.3 на Mac, проверяет SHA-256 в bootstrap и создаёт одноразовый runner в namespace qlab-ci. Он привязан только к ci-smoke. Статус можно посмотреть на вкладке Actions. После задания Pod, регистрация и Secret удаляются.

Режим host запускает команды внутри контейнера runner. Поддерживается только доверенная проверка. У неё нет Docker-сокета, токена Kubernetes и ключа публикации образов. В GitOps-репозиториях Actions отключены. Автосборка Dockerfile по push и автоматическое создание PR пока не подключены.
