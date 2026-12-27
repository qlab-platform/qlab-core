package observability

// Dashboards are seeded once. Edits made in Grafana survive reconciliation.
func Overview(tenant string, private bool) M {
	ds := M{"type": "prometheus", "uid": "qlab-metrics"}
	panels := []M{}
	add := func(kind, title, query, legend, unit string, x, y, w, h int) {
		panels = append(panels, metricPanel(len(panels)+1, kind, title, query, legend, unit, x, y, w, h))
	}
	uid, title := "kubernetes", "Kubernetes · "+tenant
	group := "app"
	legend := "{{app}}"
	if tenant == "qlab" {
		title = "QLab · Ресурсы кластера"
		group = "tenant"
		legend = "{{tenant}}"
		add("stat", "CPU кластера", "qlab_cluster_cpu_cores", "", "cores", 0, 0, 6, 4)
		add("stat", "CPU · загрузка", "100 * qlab_cluster_cpu_cores / qlab_cluster_cpu_capacity", "", "percent", 6, 0, 6, 4)
		add("stat", "Память кластера", "qlab_cluster_memory_bytes", "", "bytes", 12, 0, 6, 4)
		add("stat", "Память · загрузка", "100 * qlab_cluster_memory_bytes / qlab_cluster_memory_capacity", "", "percent", 18, 0, 6, 4)
	} else {
		if private {
			uid, title = "workloads", "Pod · "+tenant
			group = "pod"
			legend = "{{pod}}"
		}
		add("stat", "Приложения", "sum(qlab_apps)", "", "short", 0, 0, 4, 4)
		add("stat", "Pod", "sum(qlab_pods)", "", "short", 4, 0, 4, 4)
		add("stat", "Готовые реплики", "sum(qlab_replicas_ready) or vector(0)", "", "short", 8, 0, 4, 4)
		add("stat", "CPU", "sum(qlab_cpu_cores) or vector(0)", "", "cores", 12, 0, 4, 4)
		add("stat", "Память", "sum(qlab_memory_bytes) or vector(0)", "", "bytes", 16, 0, 4, 4)
		add("stat", "Перезапуски Pod", "sum(qlab_restarts_total) or vector(0)", "", "short", 20, 0, 4, 4)
	}
	series := func(metric string) string {
		expr := "sum by (" + group + ") (" + metric + ")"
		if group == "tenant" {
			return "(" + expr + " or on(tenant) (0 * (qlab_pods == 0)))"
		}
		return expr
	}
	add("timeseries", "CPU · ядра", series("qlab_cpu_cores"), legend, "cores", 0, 4, 12, 8)
	add("timeseries", "Память · рабочий набор", series("qlab_memory_bytes"), legend, "bytes", 12, 4, 12, 8)
	if tenant == "qlab" {
		add("timeseries", "Доля CPU кластера по тенантам", series("qlab_cpu_cores")+" * 100 / scalar(qlab_cluster_cpu_capacity)", legend, "percent", 0, 12, 12, 7)
		add("timeseries", "Доля памяти кластера по тенантам", series("qlab_memory_bytes")+" * 100 / scalar(qlab_cluster_memory_capacity)", legend, "percent", 12, 12, 12, 7)
		add("timeseries", "CPU вне тенантов · оценка", "clamp_min(qlab_cluster_cpu_cores - scalar(sum(qlab_cpu_cores) or vector(0)),0)", "Система", "cores", 0, 19, 12, 7)
		add("timeseries", "Память вне тенантов · оценка", "clamp_min(qlab_cluster_memory_bytes - scalar(sum(qlab_memory_bytes) or vector(0)),0)", "Система", "bytes", 12, 19, 12, 7)
		add("timeseries", "Pod по тенантам", "qlab_pods", legend, "short", 0, 26, 12, 7)
		add("timeseries", "Перезапуски за 15 минут", series("increase(qlab_restarts_total[15m])"), legend, "short", 12, 26, 12, 7)
	} else {
		add("timeseries", "Реплики · готово / запрошено", "qlab_replicas_ready", "{{app}} · готово", "short", 0, 12, 12, 7)
		p := panels[len(panels)-1]
		p["targets"] = append(p["targets"].([]M), M{"refId": "B", "expr": "qlab_replicas_desired", "legendFormat": "{{app}} · запрошено", "datasource": ds})
		add("timeseries", "Перезапуски за 15 минут", series("increase(qlab_restarts_total[15m])"), legend, "short", 12, 12, 12, 7)
	}
	row := 19
	if tenant == "qlab" {
		row = 33
	}
	add("table", "Запущенные приложения и Pod", "qlab_pod_ready", "", "short", 0, row, 24, 9)
	return M{"uid": uid, "title": title, "tags": []string{"qlab", "kubernetes"}, "schemaVersion": 41, "editable": true, "refresh": "30s", "timezone": "browser", "time": M{"from": "now-1h", "to": "now"}, "panels": panels}
}

func GatewayDashboard() M {
	d := Overview("qlab", false)
	d["uid"] = "gateways"
	d["title"] = "QLab · Gateways"
	d["tags"] = []string{"qlab", "gateway"}
	var panels []M
	for i, v := range []struct{ title, expr, unit string }{
		{"Доступность · 1 = онлайн", "qlab_gateway_up", "short"},
		{"Задержка TCP через туннель", "qlab_gateway_rtt_seconds * 1000", "ms"},
		{"Входящий трафик QLab", "rate(qlab_gateway_rx_bytes[3m])", "Bps"},
		{"Исходящий трафик QLab", "rate(qlab_gateway_tx_bytes[3m])", "Bps"},
		{"CPU на VPS", "100 * (1 - rate(qlab_gateway_idle_ticks[3m]) / rate(qlab_gateway_cpu_ticks[3m]))", "percent"},
		{"Занятая память", "100 * qlab_gateway_ram_used / qlab_gateway_ram_total", "percent"},
		{"Свободно на диске", "qlab_gateway_disk_free", "bytes"},
		{"Соединения HAProxy", "qlab_gateway_connections", "short"},
		{"С последнего рукопожатия", "time() - qlab_gateway_last_handshake_time_sec > 0", "s"},
		{"Сбор метрик шлюзов", "up{job=\"gateway\"}", "short"},
	} {
		p := metricPanel(i+1, "timeseries", v.title, v.expr, "{{gateway}}", v.unit, (i%2)*12, i/2*7, 12, 7)
		panels = append(panels, p)
	}
	d["panels"] = panels
	return d
}

func metricPanel(id int, kind, title, query, legend, unit string, x, y, w, h int) M {
	ds := M{"type": "prometheus", "uid": "qlab-metrics"}
	target := M{"refId": "A", "expr": query, "legendFormat": legend, "datasource": ds, "range": kind == "timeseries", "instant": kind != "timeseries"}
	defaults := M{"unit": unit, "color": M{"mode": "palette-classic"}, "noValue": "—"}
	opts := M{"tooltip": M{"mode": "multi", "sort": "desc"}, "legend": M{"displayMode": "list", "placement": "bottom", "showLegend": true}}
	p := M{"id": id, "type": kind, "title": title, "gridPos": M{"x": x, "y": y, "w": w, "h": h}, "datasource": ds, "targets": []M{target}, "fieldConfig": M{"defaults": defaults, "overrides": []M{}}, "options": opts}
	switch kind {
	case "timeseries":
		defaults["custom"] = M{"fillOpacity": 13, "lineWidth": 2, "showPoints": "never", "spanNulls": false}
		defaults["min"] = 0
	case "stat":
		p["options"] = M{"colorMode": "value", "textMode": "value", "graphMode": "none", "reduceOptions": M{"calcs": []string{"lastNotNull"}, "values": false}}
	case "table":
		target["format"] = "table"
		p["options"] = M{"showHeader": true, "cellHeight": "sm"}
		p["transformations"] = []M{{"id": "organize", "options": M{"excludeByName": M{"Time": true, "__name__": true, "job": true, "instance": true}, "renameByName": M{"Value": "Готов (1/0)", "tenant": "Тенант", "app": "Приложение", "pod": "Pod"}}}}
	}
	return p
}

func SelfDashboard() M {
	d := Overview("qlab", false)
	d["uid"] = "qlab-self"
	d["title"] = "QLab · qlab-self"
	var panels []M
	for i, v := range [][3]string{
		{"CPU · ядра", "sum(qlab_self_cpu_cores)", "cores"},
		{"Рабочая память", "sum(qlab_self_memory_bytes)", "bytes"},
		{"Готовые Pod", "sum(qlab_self_pod_ready)", "short"},
		{"Перезапуски за час", "sum(increase(qlab_self_restarts_total[1h]))", "short"},
	} {
		panels = append(panels, metricPanel(i+1, "stat", v[0], v[1], "", v[2], i*6, 0, 6, 4))
	}
	for i, v := range [][3]string{
		{"CPU по сервисам", "sum by(app)(qlab_self_cpu_cores)", "cores"},
		{"Память по сервисам", "sum by(app)(qlab_self_memory_bytes)", "bytes"},
		{"CPU от лимита", "100 * sum by(app)(qlab_self_cpu_cores) / (sum by(app)(qlab_self_limits_cpu_cores) > 0)", "percent"},
		{"Память от лимита", "100 * sum by(app)(qlab_self_memory_bytes) / (sum by(app)(qlab_self_limits_memory_bytes) > 0)", "percent"},
		{"Запрошенные ядра CPU", "sum by(app)(qlab_self_requests_cpu_cores)", "cores"},
		{"Запрошенная память", "sum by(app)(qlab_self_requests_memory_bytes)", "bytes"},
		{"Не хватает реплик", "qlab_self_replicas_desired - qlab_self_replicas_ready", "short"},
		{"Перезапуски за 15 минут", "sum by(app)(increase(qlab_self_restarts_total[15m]))", "short"},
	} {
		panels = append(panels, metricPanel(i+5, "timeseries", v[0], v[1], "{{app}}", v[2], i%2*12, 4+i/2*8, 12, 8))
	}
	panels = append(panels, metricPanel(13, "table", "Готовность Pod", "qlab_self_pod_ready", "", "short", 0, 36, 24, 9))
	d["panels"] = panels
	return d
}
func SecurityDashboard() M {
	d := Overview("qlab", false)
	d["uid"] = "gateway-security"
	d["title"] = "QLab · Безопасность"
	var panels []M
	for i, v := range [][3]string{
		{"Неудачные входы SSH за 5 минут", "qlab_gateway_ssh_failed", "short"},
		{"Входы по ключу за 5 минут", "qlab_gateway_ssh_accepted", "short"},
		{"Пакеты, отклонённые firewall", "rate(qlab_gateway_firewall_drops[5m])", "pps"},
		{"Входы Authelia · ошибки за 5 минут", "increase(qlab_gateway_auth_failed_total[5m])", "short"},
		{"Неизвестный Host или SNI за 5 минут", "increase(qlab_gateway_rejected_total[5m])", "short"},
		{"Ограниченные запросы за 5 минут", "increase(qlab_gateway_limited_total[5m])", "short"},
		{"Доступность туннеля", "qlab_gateway_up", "short"},
		{"Сертификаты · до истечения", "(qlab_gateway_cert_expiry_seconds-time())/86400", "d"},
		{"Изменения конфигурации за час", "increase(qlab_gateway_policy_changes_total[1h])", "short"},
		{"Трафик в кластер", "rate(qlab_gateway_rx_bytes[5m])", "Bps"},
		{"Активные оповещения", "ALERTS{alertstate=\"firing\"}", "short"},
		{"Проверка HTTPS с VPS", "qlab_gateway_https_up", "short"},
	} {
		legend := "{{gateway}}"
		if i == 7 {
			legend += " · {{host}}"
		}
		if i == 10 {
			legend = "{{alertname}}"
		}
		panels = append(panels, metricPanel(i+1, "timeseries", v[0], v[1], legend, v[2], i%2*12, i/2*7, 12, 7))
	}
	d["panels"] = panels
	return d
}

func HostDashboard() M {
	d := Overview("qlab", false)
	d["uid"] = "qlab-host"
	d["title"] = "QLab · Сервер"
	var panels []M
	for i, v := range [][3]string{
		{"CPU", "100 * qlab_cluster_cpu_cores / qlab_cluster_cpu_capacity", "percent"},
		{"Доступная память", "qlab_host_memory_available_bytes", "bytes"},
		{"Свободно на диске K3s", "qlab_host_available_bytes", "bytes"},
		{"Диск занят", "100 * (1 - qlab_host_available_bytes / qlab_host_disk_bytes)", "percent"},
		{"Максимальная температура датчиков", "qlab_host_temperature_celsius", "celsius"},
		{"Заряд батареи", "qlab_host_battery_percent", "percent"},
		{"Работа от батареи", "qlab_host_discharging", "short"},
		{"Возраст данных", "time() - qlab_host_timestamp_seconds", "s"},
		{"Firewall", "qlab_host_firewall_ok", "short"},
		{"Журнал аудита", "qlab_host_audit_ok", "short"},
	} {
		legend := v[0]
		if i == 5 || i == 6 {
			legend = "{{battery}}"
		}
		panels = append(panels, metricPanel(i+1, "timeseries", v[0], v[1], legend, v[2], i%2*12, i/2*7, 12, 7))
	}
	d["panels"] = panels
	return d
}
