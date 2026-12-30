"use strict";
const $ = (id) => document.getElementById(id);
let session,
  base,
  rows = [],
  dirty = false,
  seq = 0,
  appName = "";
const tenant = () => $("tenant").value,
  mode = () => $("mode").value;
const ctx = () => ({ Tenant: tenant(), Mode: mode(), App: appName });
async function api(Action, data = {}) {
  const res = await fetch("/api", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ Action, ...data }),
  });
  if (!res.ok) throw Error(await res.text());
  return res.json();
}
function message(e) {
  $("msg").textContent = e.message || String(e);
}
function options(id, values) {
  $(id).replaceChildren(...values.map(([k, v]) => new Option(v, k)));
}
function button(label, fn) {
  const b = document.createElement("button");
  b.textContent = label;
  b.title =
    {
      "◉": "Показать или скрыть значение",
      "⟳": "Сгенерировать случайный секрет",
      "×": "Удалить строку",
    }[label] || label;
  b.setAttribute("aria-label", b.title);
  b.onclick = fn;
  return b;
}
function input(value, type, placeholder) {
  const i = document.createElement("input");
  i.type = type;
  i.value = value;
  i.placeholder = placeholder;
  i.autocomplete = "off";
  i.spellcheck = false;
  return i;
}
function entries(data) {
  return ["variables", "secrets"].flatMap((k) =>
    Object.entries(data[k] || {}).map(([key, value]) => ({
      key,
      value,
      secret: k === "secrets",
    })),
  );
}
function draw() {
  $("rows").replaceChildren();
  if (!rows.length)
    $("rows").textContent =
      "Дополнительных переменных пока нет. Добавьте строку или импортируйте .env.";
  for (const r of rows) {
    const line = document.createElement("div");
    line.className = "row" + (r.secret ? "" : " plain");
    const k = input(r.key, "text", "KEY"),
      v = input(
        r.value.replace(/\n/g, " "),
        r.secret ? "password" : "text",
        "Значение",
      );
    if (r.value.includes("\n")) {
      v.readOnly = true;
      v.title = "Для многострочного значения используйте YAML";
    }
    k.oninput = () => {
      r.key = k.value;
      dirty = true;
    };
    v.oninput = () => {
      r.value = v.value;
      dirty = true;
    };
    const type = button(r.secret ? "🔒 Секрет" : "Обычная", () => {
      if (r.secret && Object.hasOwn(base.secrets || {}, r.key))
        return message(
          "Сохранённый секрет нельзя публиковать как обычную переменную.",
        );
      if (r.secret && !confirm("Значение станет открытым в Git. Продолжить?"))
        return;
      r.secret = !r.secret;
      dirty = true;
      draw();
    });
    line.append(k, v, type);
    if (r.secret)
      line.append(
        button("◉", () => {
          v.type = v.type === "text" ? "password" : "text";
        }),
        button("⟳", () => {
          if (r.value && !confirm("Сгенерировать новое значение?")) return;
          r.value = Array.from(
            crypto.getRandomValues(new Uint8Array(32)),
            (n) => n.toString(16).padStart(2, "0"),
          ).join("");
          dirty = true;
          draw();
        }),
      );
    line.append(
      button("×", () => {
        rows = rows.filter((x) => x !== r);
        dirty = true;
        draw();
      }),
    );
    $("rows").append(line);
  }
}
function form() {
  if (mode() === "deployments") return { Deployment: $("manifest").value };
  const Variables = Object.create(null),
    Secrets = Object.create(null);
  for (const { key, value, secret } of rows) {
    if (
      !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key) ||
      key === "PORT" ||
      key in Variables ||
      key in Secrets
    )
      throw Error(
        "Проверьте имена и дубликаты ключей. PORT задаётся автоматически.",
      );
    (secret ? Secrets : Variables)[key] = value;
  }
  return { Variables, Secrets };
}
async function load(fresh = false) {
  const n = ++seq;
  $("panel").hidden = true;
  appName = fresh || $("app").value;
  if (!appName) {
    message("Нет приложений. Создайте первое в разделе деплоя.");
    return;
  }
  const b = await api("read", ctx());
  if (n !== seq) return;
  base = b;
  dirty = false;
  const env = mode() === "envs";
  $("heading").textContent = appName;
  $("meta").textContent = "main / " + b.rev.slice(0, 9);
  $("port").textContent = env
    ? "PORT = " + b.port
    : "apps/" + appName + ".yaml";
  $("env").hidden = !env;
  $("deploy").hidden = env;
  $("manifest").value =
    b.deployment ||
    "image: docker.io/nginxinc/nginx-unprivileged:1.27-alpine\nport: 8080\nreplicas: 1\n";
  rows = entries(b);
  draw();
  $("panel").hidden = false;
  message("");
  await refreshPRs(n);
}
async function refreshPRs(n, selected) {
  const { pulls } = await api("pulls", ctx());
  if (n !== seq) return;
  options("pulls", [
    ...pulls.map((p) => [p.number, "#" + p.number + " · " + p.title]),
    ["", "Ввести номер PR…"],
  ]);
  if (selected) $("pulls").value = selected;
}
async function choose(changeTenant = false) {
  $("panel").hidden = true;
  if (changeTenant)
    options(
      "mode",
      session.access[tenant()].map((r) => [
        r,
        r === "envs" ? "Переменные и секреты" : "Деплой",
      ]),
    );
  $("new").hidden = mode() !== "deployments";
  $("history").href =
    session.git + "/" + tenant() + "/deployments/commits/branch/main";
  const n = ++seq;
  const { apps } = await api("apps", ctx());
  if (n !== seq) return;
  options(
    "app",
    apps.map((a) => [a, a]),
  );
  await load();
}
function modal(title, hint, ok, fn) {
  $("forge").hidden = true;
  $("title").textContent = title;
  $("hint").textContent = hint;
  $("error").textContent = "";
  $("diff").textContent = "";
  $("reveal").hidden = true;
  $("bulk").hidden = true;
  $("ok").hidden = !ok;
  $("ok").textContent = ok;
  $("ok").onclick = async () => {
    try {
      $("ok").disabled = true;
      if ((await fn()) !== false) $("modal").close();
    } catch (e) {
      $("error").textContent = e.message;
    } finally {
      $("ok").disabled = false;
    }
  };
  $("modal").showModal();
}
function bulk(kind) {
  const replace = kind !== "import",
    yaml = kind === "yaml";
  const text = replace
    ? rows
        .map((r) => r.key + (yaml ? ": " : "=") + JSON.stringify(r.value))
        .join("\n")
    : "";
  modal(
    yaml ? "Плоский YAML" : "Редактор .env",
    replace
      ? "Здесь видны секреты. Удалённые строки исчезнут из конфигурации."
      : "Вставьте KEY=value. Новые ключи по умолчанию станут секретами.",
    "Применить",
    () => {
      const parsed = new Map();
      for (const line of $("bulk").value.split(/\r?\n/)) {
        if (!line.trim() || line.trim().startsWith("#")) continue;
        const i = line.indexOf(yaml ? ":" : "="),
          key = line.slice(0, i).trim();
        if (i < 1 || parsed.has(key) || !/^\w+$/.test(key))
          throw Error("Проверьте формат и дубликаты");
        const x = line.slice(i + 1).trim();
        const value = x.startsWith('"')
          ? JSON.parse(x)
          : x.startsWith("'") && x.endsWith("'")
            ? x.slice(1, -1)
            : x;
        if (typeof value !== "string") throw Error("Нужно строковое значение");
        if (key === "PORT") {
          if (value !== String(base.port))
            throw Error(
              "PORT изменяется в разделе Деплой. Текущий порт: " + base.port,
            );
          continue;
        }
        parsed.set(key, {
          key,
          value,
          secret: rows.find((r) => r.key === key)?.secret ?? true,
        });
      }
      rows = [
        ...(replace ? [] : rows.filter((r) => !parsed.has(r.key))),
        ...parsed.values(),
      ];
      dirty = true;
      draw();
    },
  );
  $("bulk").hidden = false;
  $("bulk").value = text;
  $("bulk").focus();
}
function diff(data, show) {
  if (mode() === "deployments")
    return (base.deployment || "") === data.Deployment
      ? ""
      : "main\n" + (base.deployment || "—") + "\nИзменения\n" + data.Deployment;
  const out = [];
  for (const k of ["Variables", "Secrets"]) {
    const a = base[k.toLowerCase()],
      b = data[k];
    for (const key of new Set([...Object.keys(a), ...Object.keys(b)])) {
      const old = Object.hasOwn(a, key) ? a[key] : undefined,
        next = Object.hasOwn(b, key) ? b[key] : undefined;
      if (old === next) continue;
      const fmt = (x) =>
        x === undefined
          ? "—"
          : k === "Secrets" && !show
            ? "••••••"
            : JSON.stringify(x);
      out.push(
        (old === undefined ? "+ " : next === undefined ? "− " : "~ ") +
          key +
          "   " +
          fmt(old) +
          " → " +
          fmt(next),
      );
    }
  }
  return out.join("\n");
}
function review(data, pr) {
  const summary = diff(data, false);
  if (!summary && !pr) throw Error("Нет изменений");
  modal(
    pr ? "PR #" + pr.number + " · " + pr.rev.slice(0, 9) : "Проверка изменений",
    tenant() +
      " / " +
      appName +
      " · " +
      mode() +
      (pr && !pr.canApprove
        ? " · В PR есть изменения вне этого раздела. Проверьте весь PR в Forgejo."
        : " → main"),
    pr ? (pr.canApprove && summary ? "Approve & Merge" : "") : "Создать PR",
    async () => {
      if (pr) {
        const { roles } = await api("approve", {
          ...ctx(),
          PR: pr.number,
          Revision: pr.rev,
          Base: base.rev,
        });
        message(
          "PR #" +
            pr.number +
            " подтверждён. QLab проверяет роли " +
            roles.join(" и ") +
            ".",
        );
        watchPR(pr.number, seq);
        return;
      }
      const { number, url } = await api("save", {
        ...ctx(),
        ...data,
        Revision: base.rev,
      });
      dirty = false;
      $("modal").close();
      message("Создан PR #" + number);
      try {
        await refreshPRs(seq, number);
        await compare(number);
      } catch (e) {
        message("Создан PR #" + number + ". " + e.message);
      }
      return false;
    },
  );
  if (pr) {
    $("forge").hidden = false;
    $("forge").href =
      session.git + "/" + tenant() + "/deployments/pulls/" + pr.number;
  }
  $("diff").textContent = summary || "Нет изменений";
  if (mode() === "envs") {
    let show = false;
    $("reveal").hidden = false;
    $("reveal").textContent = "Показать секреты";
    $("reveal").onclick = () => {
      show = !show;
      $("diff").textContent = diff(data, show);
      $("reveal").textContent = show ? "Скрыть" : "Показать секреты";
    };
  }
}
async function compare(PR) {
  const n = seq,
    b = await api("read", { ...ctx(), PR, Base: base.rev });
  if (seq !== n) return;
  review(
    { Deployment: b.deployment, Variables: b.variables, Secrets: b.secrets },
    { number: PR, rev: b.rev, canApprove: b.canApprove },
  );
}
$("compare").onclick = async () => {
  try {
    const PR = Number($("pulls").value || prompt("Номер PR в deployments"));
    if (Number.isInteger(PR) && PR > 0) await compare(PR);
  } catch (e) {
    message(e);
  }
};
async function watchPR(PR, n) {
  try {
    for (let i = 0; i < 8; i++) {
      await new Promise((resolve) => setTimeout(resolve, 3000));
      if (seq !== n) return;
      const status = await api("status", { ...ctx(), PR });
      if (seq !== n) return;
      if (status.merged) {
        if (!dirty && !$("modal").open) await load();
        message("PR #" + PR + " влит в main. Argo CD применит изменения.");
        return;
      }
      if (status.state !== "open") {
        message("PR закрыт без слияния.");
        return;
      }
    }
    message(
      "PR #" +
        PR +
        " ещё открыт. Проверьте наличие всех подтверждений и актуальность ветки в Forgejo.",
    );
  } catch (e) {
    message(e);
  }
}
$("review").onclick = () => {
  try {
    review(form());
  } catch (e) {
    message(e);
  }
};
$("modal").onclose = () => {
  $("bulk").value = "";
  $("diff").textContent = "";
  $("ok").onclick = $("reveal").onclick = null;
};
$("cancel").onclick = () => $("modal").close();
$("manifest").oninput = () => (dirty = true);
$("add").onclick = () => {
  rows.push({ key: "", value: "", secret: true });
  dirty = true;
  draw();
  $("rows").lastChild.firstChild.focus();
};
for (const id of ["raw", "import", "yaml"]) $(id).onclick = () => bulk(id);
$("new").onclick = () => {
  if (dirty && !confirm("Отменить несохранённые изменения?")) return;
  const name = prompt("Имя приложения");
  if (!name) return;
  if (
    !/^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$/.test(name) ||
    [...$("app").options].some((o) => o.value === name)
  )
    return message("Недопустимое или занятое имя");
  $("app").add(new Option(name, name));
  $("app").value = name;
  load().catch(message);
};
$("reset").onclick = () => load().catch(message);
for (const id of ["tenant", "mode", "app"]) {
  const el = $(id);
  el.onfocus = () => (el.dataset.prev = el.value);
  el.onpointerdown = el.onfocus;
  el.onchange = () => {
    if (dirty && !confirm("Отменить несохранённые изменения?")) {
      el.value = el.dataset.prev;
      return;
    }
    el.dataset.prev = el.value;
    dirty = false;
    (id === "app" ? load() : choose(id === "tenant")).catch(message);
  };
}
window.onbeforeunload = (e) => {
  if (dirty) {
    e.preventDefault();
    e.returnValue = "";
  }
};
api("list")
  .then((s) => {
    session = s;
    $("user").textContent = s.user;
    options(
      "tenant",
      Object.keys(s.access).map((t) => [t, t]),
    );
    if (!tenant())
      return message(
        "Нет локальных ролей envs или deployments. Обратитесь к администратору тенанта.",
      );
    return choose(true);
  })
  .catch(message);
