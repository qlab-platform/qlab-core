"""Run on the QLab guest. Use temporary users and an image unique to this test."""

import base64
import gzip
import hashlib
import http.client
import io
import json
import os
import re
import secrets
import ssl
import subprocess
import sys
import tarfile
import time
import urllib.parse

tenant = sys.argv[1]
if (
    not re.fullmatch("[a-z][a-z0-9-]{0,31}", tenant)
    or tenant not in open("/etc/qlab/gitops/tenants").read().split()
):
    raise SystemExit("expected an existing tenant")
server = "git." + json.load(open("/etc/qlab/access.json"))["Domain"]
ctx = ssl.create_default_context(cafile="/etc/qlab/access-ca.crt")


def kube(*args, body=None):
    return subprocess.check_output(["k3s", "kubectl", *args], input=body, timeout=100)


def cli(*args):
    return kube(
        "-n",
        "qlab-git",
        "exec",
        "deploy/forgejo",
        "-c",
        "forgejo",
        "--",
        "forgejo",
        "admin",
        "user",
        *args,
    )


def req(
    path,
    method="GET",
    body=None,
    auth=None,
    ctype="application/json",
    ok=(200, 201, 202, 204),
):
    c = http.client.HTTPSConnection(server, context=ctx, timeout=30)
    headers = {"Content-Type": ctype}
    if auth:
        headers["Authorization"] = auth
    c.request(method, path, body, headers)
    r = c.getresponse()
    data = r.read()
    if r.status not in ok:
        raise Exception(
            method,
            path.split("?")[0],
            r.status,
            data[:160] if "token" not in path else "",
        )
    return r, data


owner = "token " + open("/etc/qlab/gitops/owner").read().strip()


def api(path, m="GET"):
    return req("/api/v1" + path, m, auth=owner)[1]


suffix = secrets.token_hex(4)
team = next(
    t["id"]
    for t in json.loads(api("/orgs/" + tenant + "/teams"))
    if t["name"] == "members"
)
accounts = []


def account(role):
    u = "qlreg-" + role + "-" + suffix
    cli(
        "create",
        "--username",
        u,
        "--email",
        u + "@qlab.invalid",
        "--random-password",
        "--random-password-length",
        "48",
        "--must-change-password=false",
    )
    accounts.append(u)
    tok = (
        cli(
            "generate-access-token",
            "--username",
            u,
            "--token-name",
            "qlab-test",
            "--scopes",
            "write:package",
            "--raw",
        )
        .decode()
        .strip()
    )
    return u, tok


name = "probe-" + suffix
repo = tenant + "/" + name
root = "/v2/" + repo
ns = "tenant-" + tenant


def bearer(cred):
    u, t = cred
    h = "Basic " + base64.b64encode((u + ":" + t).encode()).decode()
    r, b = req(
        "/v2/token?service=container_registry&scope=repository:" + repo + ":pull,push",
        auth=h,
    )
    return "Bearer " + json.loads(b)["token"]


def digest(b):
    return "sha256:" + hashlib.sha256(b).hexdigest()


def pack(obj):
    return json.dumps(obj, separators=(",", ":")).encode()


created = False
pod = False
try:
    writer = account("push")
    api("/teams/" + str(team) + "/members/" + writer[0], "PUT")
    other = account("outside")
    auth = bearer(writer)
    pull = bearer(
        ("qlpull-" + tenant, open("/etc/qlab/gitops/registry-" + tenant).read().strip())
    )
    outsider = bearer(other)

    def upload(blob, mt):
        r, _ = req(root + "/blobs/uploads/", "POST", b"", auth)
        loc = urllib.parse.urlsplit(r.getheader("Location"))
        path = (
            loc.path
            + "?"
            + (loc.query + "&" if loc.query else "")
            + "digest="
            + digest(blob)
        )
        req(path, "PUT", blob, auth, "application/octet-stream")
        return dict(
            size=len(blob),
            digest=digest(blob),
            mediaType="application/vnd.oci.image." + mt,
        )

    f = io.BytesIO()
    with tarfile.open(fileobj=f, mode="w") as t:
        b = open(sys.argv[2], "rb").read()
        x = tarfile.TarInfo("probe")
        x.mode = 0o755
        x.size = len(b)
        t.addfile(x, io.BytesIO(b))
    raw = f.getvalue()
    layer = upload(gzip.compress(raw), "layer.v1.tar+gzip")
    cfg = pack(
        dict(
            architecture={"aarch64": "arm64", "x86_64": "amd64"}[os.uname().machine],
            os="linux",
            config={"Entrypoint": ["/probe"]},
            rootfs=dict(type="layers", diff_ids=[digest(raw)]),
        )
    )
    config = upload(cfg, "config.v1+json")
    mt = "application/vnd.oci.image.manifest.v1+json"
    manifest = pack(dict(schemaVersion=2, mediaType=mt, config=config, layers=[layer]))
    path = root + "/manifests/v1"
    req(path, "PUT", manifest, auth, mt)
    created = True
    print("push ok", repo, flush=True)
    for who, token, allowed in [
        ("anonymous", None, False),
        ("nonmember", outsider, False),
        ("reader", pull, True),
    ]:
        r, b = req(path, auth=token, ok=(200,) if allowed else (401, 403, 404))
        print(who, r.status, flush=True)
        if allowed:
            assert digest(b) == digest(manifest)
    r, _ = req(root + "/blobs/uploads/", "POST", b"", pull, ok=(401, 403, 404))
    print("push by reader", r.status, flush=True)
    obj = dict(
        apiVersion="v1",
        kind="Pod",
        metadata={"name": name, "namespace": ns, "labels": {"app": "app-" + name}},
        spec=dict(
            automountServiceAccountToken=False,
            restartPolicy="Never",
            imagePullSecrets=[dict(name="qlab-registry")],
            containers=[
                dict(
                    name="probe",
                    image=server + "/" + repo + ":v1",
                    imagePullPolicy="Always",
                    securityContext=dict(
                        runAsNonRoot=True,
                        runAsUser=101,
                        allowPrivilegeEscalation=False,
                        capabilities={"drop": ["ALL"]},
                    ),
                    resources={
                        "limits": dict(cpu="50m", memory="32Mi"),
                        "requests": dict(cpu="10m", memory="16Mi"),
                    },
                )
            ],
        ),
    )
    kube("create", "-f", "-", body=pack(obj))
    pod = True
    for _ in range(35):
        status = json.loads(kube("-n", ns, "get", "pod", name, "-o", "json"))["status"]
        if status["phase"] in ["Succeeded", "Failed"]:
            break
        time.sleep(2)
    if status["phase"] != "Succeeded":
        raise Exception(str(status.get("containerStatuses"))[:600])
    assert kube("-n", ns, "logs", name).strip() == b"QLab registry OK"
    print("kubelet pull and execution ok")
finally:
    if pod:
        kube("-n", ns, "delete", "pod", name, "--wait=false")
    if created:
        req(
            "/api/v1/packages/" + tenant + "/container/" + name + "/v1",
            "DELETE",
            auth="token " + writer[1],
        )
    for u in accounts:
        if u == accounts[0]:
            req(
                "/api/v1/orgs/" + tenant + "/members/" + u,
                "DELETE",
                auth=owner,
                ok=(204, 200, 404),
            )
        cli("delete", "--username", u)
