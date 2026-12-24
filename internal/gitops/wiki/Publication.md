# Опубликовать приложение

Сначала [создайте Deployment hello](Deployment). Затем в [acme/publications](/acme/publications) добавьте файл `routes/shop.yaml`.

```yaml
application: hello
```

После слияния в main Traefik направит запросы с `shop.acme.apps.test` на сервис `app-hello` в namespace Acme. Имя хоста выводится из пути. Указать чужой домен или другой namespace нельзя.

Лабораторный маршрут открыт по HTTP без авторизации. Не передавайте по нему секреты. Для проверки с Mac замените IP адресом своей VM из `multipass list`.

```sh
curl --resolve shop.acme.apps.test:80:192.168.252.13 http://shop.acme.apps.test/
```

HTTP 404 обычно означает, что правило ещё не применилось. При 503 проверьте наличие готовых реплик приложения и имя сервиса.
