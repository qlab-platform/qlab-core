# Запросить PostgreSQL

Создайте fork [qlab/resources](/qlab/resources), добавьте файл `requests/acme/catalog.yaml` и предложите Pull Request обратно в `qlab/resources:main`. Репозиторий заявок общий. Не добавляйте пароли, персональные данные или другие секреты.

```yaml
storageGi: 2
```

Администратор сверяет членство автора в Acme, назначение и объём диска, затем сливает PR. Допустимо от 1 до 10 ГиБ. После применения CloudNativePG создаёт один экземпляр PostgreSQL. В namespace `tenant-acme` появятся сервис `db-catalog-rw:5432`, база `app` и Secret `db-catalog-app`. Имя берётся из файла.

Проверка для оператора кластера

```sh
sudo k3s kubectl -n tenant-acme get cluster.postgresql.cnpg.io db-catalog
```
