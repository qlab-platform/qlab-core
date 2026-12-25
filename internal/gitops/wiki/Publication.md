# Как опубликовать приложение

Сначала [создайте Deployment hello](Deployment). В [acme/publications](/acme/publications) создайте `routes/shop.yaml` или измените существующий файл через Pull Request.

```yaml
application: hello
visibility: private
```

[Подтвердите PR с ролью publications](Deployment). Для Traefik вручную добавлять порты не нужно. Перед публикацией public проверьте [доступ к другим приложениям](Network). После слияния в main Argo CD настроит Traefik. При базовом домене `{{DOMAIN}}` адрес будет [https://shop.acme.apps.{{DOMAIN}}](https://shop.acme.apps.{{DOMAIN}}). Имя файла задаёт первую часть адреса. Тенант определяется по репозиторию, а базовый домен берётся из установки QLab. Маршрут ведёт к Service `app-hello` в namespace `tenant-acme`.

| visibility | Доступ |
| --- | --- |
| public | Без входа в QLab. Собственная авторизация приложения может остаться. |
| internal | Любой вошедший пользователь Authelia, включая другие тенанты. |
| private | Только пользователь с группой acme в Authelia. Глобальный администратор без этой группы тоже получает 403. Это режим по умолчанию. |
| none | Ingress удаляется. Service и приложение остаются внутри кластера. |

Для отключения достаточно заменить содержимое файла следующим блоком или удалить файл через PR.

```yaml
visibility: none
```

Дождитесь Synced в Argo CD. Ошибка в YAML может оставить действующим предыдущее правило. Перед отключением чувствительного сервиса проверьте, что маршрут действительно исчез.

## Проверка с Mac

Пример для VM qlab-full

```sh
multipass exec qlab-full -- sudo cat /etc/qlab/apps-ca.crt > apps-ca.crt
ip=$(multipass exec qlab-full -- hostname -I | awk '{print $1}')
curl --cacert apps-ca.crt --resolve shop.acme.apps.{{DOMAIN}}:443:$ip -i https://shop.acme.apps.{{DOMAIN}}/
```

Для nginx в public ожидается 200. В internal и private браузер без сессии будет направлен на вход. Для none ожидается отсутствие Ingress. HTTP 503 может означать, что приложение ещё не готово.

Инструкции для оператора

```sh
sudo k3s kubectl -n argocd get app qlab-publications-acme
sudo k3s kubectl -n tenant-acme get ingress
```

Для браузера нужны DNS и доверие к обоим лабораторным центрам сертификации (access-ca.crt и apps-ca.crt). Для интернета потребуется публичный DNS, доступный порт 443 и доверенный сертификат. Само переключение в public не открывает локальную VM в интернете.

Публикации работают по HTTPS. Traefik проверяет сессию до передачи запроса. Для защиты общей сессии QLab в этой версии приложения не получают Cookie, а браузер не получает Set-Cookie от приложений. Учитывайте это для приложений с собственными сессиями.
