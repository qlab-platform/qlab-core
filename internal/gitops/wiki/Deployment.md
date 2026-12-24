# Первое приложение в Acme

В [acme/deployments](/acme/deployments) создайте файл `apps/hello.yaml`. Имя файла становится именем приложения. Используйте строчные латинские буквы и цифры, разделённые дефисами.

```yaml
image: docker.io/nginxinc/nginx-unprivileged:1.27-alpine
port: 8080
replicas: 1
```

Отправьте PR в main. Участник команды Acme может слить его самостоятельно. После синхронизации появятся Deployment и Service `app-hello` в namespace `tenant-acme`. Контейнер запускается без root. Допустимо от 0 до 3 реплик. Образ должен быть доступен узлу без авторизации.

Для обновления измените тег образа. Для остановки укажите `replicas: 0`. Для отката верните предыдущий тег через PR.

Проверка для оператора кластера

```sh
sudo k3s kubectl -n tenant-acme rollout status deployment/app-hello
sudo k3s kubectl -n tenant-acme get svc app-hello
```

[Далее — опубликовать приложение](Publication)
