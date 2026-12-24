# Бюджет тенанта

В [qlab/resources](/qlab/resources) у каждого тенанта своя папка. Изменения подтверждает администратор платформы.

```text
resources/
  acme/
    budgets.yaml
    databases.yaml
  cubeshield/
    budgets.yaml
    databases.yaml
```

**Без budgets.yaml у тенанта нет ресурсов.** Подготовьте бюджет до создания приложений и баз. Если удалить файл, после синхронизации Kubernetes запретит новые Pod, тома, Deployment, Service, Ingress и кластеры PostgreSQL. Уже запущенные Pod не останавливаются, но не смогут пересоздаться. Данные не удаляются. Ошибка в YAML может оставить действующей предыдущую квоту.

Пример `resources/acme/budgets.yaml` для двух баз на 5 и 10 ГиБ

```yaml
cpu: 2000m
memory: 2048Mi
storageGi: 15
```

1000m — одно ядро CPU. 1024Mi — 1 ГиБ памяти. Для CPU подходят также 2 или 0.5. Для памяти используйте целое число Mi или Gi. Если бюджет задан, но в нём нет storageGi, квота на тома равна 12 ГиБ. Укажите storageGi: 0, чтобы не выдавать диск.

Argo CD создаёт ResourceQuota compute для namespace тенанта. Квота ограничивает суммы requests и limits всех активных Pod, включая базы данных. Лимиты учитываются независимо от текущей загрузки. Лимит одной базы 500m и 512Mi вместе с двумя [репликами приложения](Deployment) по 300m и 256Mi занимает 1100m и 1024Mi. Остаётся 900m и 1024Mi. Квота requests.storage учитывает запрошенный размер PVC. Она не ограничивает фактическую запись на local-path.

Каждая квота действует независимо. Сумма бюджетов не сверяется автоматически с размером узла. На одном компьютере оставьте запас на ОС, Cilium, Forgejo и остальные сервисы платформы. Уменьшение бюджета не остановит уже работающие Pod. Сначала уменьшите число реплик или лимиты нагрузок.

```sh
sudo k3s kubectl get resourcequota -A
sudo k3s kubectl -n tenant-acme describe quota compute
sudo k3s kubectl -n tenant-acme top pods
```

## Запросить PostgreSQL

Создайте fork [qlab/resources](/qlab/resources), измените `resources/acme/databases.yaml` и откройте PR в main. Сохраните имеющиеся записи и добавляйте новые элементы в список. Репозиторий общий, не указывайте пароли.

```yaml
databases:
  - orders:
      storageGi: 5
      requests:
        cpu: 100m
        memory: 256Mi
      limits:
        cpu: 500m
        memory: 512Mi
  - main:
      storageGi: 10
      requests:
        cpu: 100m
        memory: 256Mi
      limits:
        cpu: 500m
        memory: 512Mi
```

Каждый элемент содержит только одно имя. Внутри него storageGi, requests и limits имеют одинаковый отступ. До трёх баз на тенанта, от 1 до 10 ГиБ на базу. Имя может повторяться в другом тенанте. Пустой список записывается как `databases: []`. Если requests и limits опустить, действуют значения из примера.

Каждая запись создаёт отдельный одноузловой кластер PostgreSQL. Например, для catalog появятся кластер db-catalog, сервис db-catalog-rw:5432, база app и Secret db-catalog-app. Имя записи определяет идентичность кластера. Переименование создаст другой кластер и не перенесёт данные. Удаление записи не удаляет базу и не освобождает диск. Уменьшение размера диска не поддерживается. Изменение лимитов может вызвать перезапуск.

При переходе со старого формата перенесите все requests/acme/*.yaml за один PR и удалите эти файлы в том же коммите. Сохраните исходные имена баз. Перенесите старый бюджет в resources/acme/budgets.yaml. Путь budgets/acme.yaml больше не выдаёт ресурсы.

Секрет хранится в Kubernetes. Создание базы не выдаёт приложению сетевого доступа и не монтирует пароль автоматически. Тип databases в network пока не поддерживается. Для проверки администратор может выполнить запрос из Pod базы.

```sh
sudo k3s kubectl -n tenant-acme exec db-catalog-1 -c postgres -- psql -d app -c 'SELECT current_database();'
```

Проверка для оператора кластера

```sh
sudo k3s kubectl -n tenant-acme get cluster.postgresql.cnpg.io db-catalog
```
