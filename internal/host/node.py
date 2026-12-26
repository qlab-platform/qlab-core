"""QLab single-node power guard and boot report. No dependencies outside Ubuntu."""
import base64
import json
import re
import subprocess
import sys
import time
import urllib.parse
import urllib.request
from pathlib import Path

RUN = Path('/run/qlab-node')
CONF = Path('/etc/qlab/power.json')
POWER = Path('/sys/class/power_supply')
DEFAULTS = dict(shutdownOnLowBattery=True, shutdownThreshold=10, shutdownDelay=60)


def settings(path=CONF):
    cfg = json.loads(path.read_text()) if path.exists() else {}
    if not isinstance(cfg, dict) or set(cfg) - set(DEFAULTS):
        raise ValueError('unknown power settings')
    cfg = DEFAULTS | cfg
    for key, lo, hi in [('shutdownThreshold', 1, 50), ('shutdownDelay', 10, 3600)]:
        if type(cfg[key]) is not int or not lo <= cfg[key] <= hi:
            raise ValueError(key)
    if type(cfg['shutdownOnLowBattery']) is not bool:
        raise ValueError('shutdownOnLowBattery')
    return cfg


def read(path, fallback=''):
    try:
        return path.read_text().strip()
    except OSError:
        return fallback


def power(root=POWER):
    batteries = []
    online = False
    for dev in root.glob('*'):
        if read(dev/'scope') == 'Device' or read(dev/'present') == '0':
            continue
        if read(dev/'type') != 'Battery':
            online |= read(dev/'online') == '1'
            continue
        cap = read(dev/'capacity')
        if not cap.isdecimal() or not 0 <= int(cap) <= 100:
            return 'unknown', []
        batteries.append((int(cap), read(dev/'status')))
    if not batteries:
        return 'AC' if online else 'no battery', []
    caps = [c for c, _ in batteries]
    if online or any(s == 'Charging' for _, s in batteries):
        return 'AC', caps
    if all(s in ('Discharging', 'Not charging', 'Full') for _, s in batteries) and any(
            s == 'Discharging' for _, s in batteries):
        return 'battery', caps
    return 'unknown', caps


def low(cfg, sample):
    source, caps = sample
    return (cfg['shutdownOnLowBattery'] and source == 'battery' and bool(caps)
            and max(caps) <= cfg['shutdownThreshold'])


def guard(cfg, sample, now, marker, shutdown):
    if not low(cfg, sample()):
        if marker.exists():
            marker.unlink()
            print('Low battery shutdown cancelled')
        return
    try:
        start, last = map(float, read(marker).split())
    except ValueError:
        start = last = -1
    if not 0 <= start <= last <= now or now - last > 25:
        start = now
        print('Low battery, waiting', cfg['shutdownDelay'], 'seconds')
    marker.write_text(f'{start} {now}')
    if now - start >= cfg['shutdownDelay']:
        if not low(cfg, sample()):
            marker.unlink()
            return
        print('Battery still low, requesting shutdown via logind', flush=True)
        shutdown()
        marker.unlink()


def command(*args):
    return subprocess.check_output(args, timeout=12, stderr=subprocess.DEVNULL).decode()


def kube(*args):
    return command('/usr/local/bin/k3s', 'kubectl', '--request-timeout=8s', *args)


def ready(obj):
    spec, status = obj['spec'], obj.get('status', {})
    count = spec.get('replicas', status.get('desiredNumberScheduled', 1))
    return (status.get('observedGeneration', 0) >= obj['metadata']['generation']
            and status.get('readyReplicas', status.get('numberReady', 0)) == count
            and status.get('updatedReplicas', status.get('updatedNumberScheduled', 0)) == count)


def inspect():
    lines = []
    healthy = True

    def check(name, ok):
        nonlocal healthy
        healthy &= bool(ok)
        lines.append(('✓ ' if ok else '✗ ') + name)

    try:
        nodes = json.loads(kube('get', 'nodes', '-o', 'json'))['items']
        check('K3s', len(nodes) == 1 and any(c['type']=='Ready' and c['status']=='True'
              for c in nodes[0]['status']['conditions']))
        workloads = json.loads(kube('get', 'deploy,sts,ds', '-A', '-o', 'json'))['items']
        by_name = {(o['metadata']['namespace'], o['metadata']['name']):o for o in workloads}
        required = {'kube-system':['cilium','coredns','traefik'], 'qlab-auth':['authelia'],
                    'qlab-git':['forgejo'], 'argocd':['argocd-application-controller','argocd-repo-server'],
                    'qlab-self':['qlab-access','qlab-envs','qlab-secrets','grafana','prom-qlab']}
        inventory = Path('/etc/qlab/gitops/self-inventory.json')
        if inventory.exists():
            required['qlab-self'] = [k.split('/',1)[1] for k in json.loads(inventory.read_text())
                                     if k.startswith('Deployment/')]
        for ns, names in required.items():
            for name in sorted(names):
                obj = by_name.get((ns, name))
                check(name, obj and obj['spec'].get('replicas',1) > 0 and ready(obj))
        dbs = json.loads(kube('get','clusters.postgresql.cnpg.io','-A','-o','json'))['items']
        for ns, name in [('qlab-infra','qlab-pg'),('qlab-git','forgejo-pg')]:
            check(name, any(d['metadata']['namespace']==ns and d['metadata']['name']==name and
                  any(c['type']=='Ready' and c['status']=='True' for c in d.get('status',{}).get('conditions',[]))
                  for d in dbs))
        for d in dbs:
            if d['metadata']['namespace'].startswith('tenant-'):
                check(d['metadata']['namespace']+'/'+d['metadata']['name'],
                      any(c['type']=='Ready' and c['status']=='True' for c in d.get('status',{}).get('conditions',[])))
        apps = [o for (ns,_),o in by_name.items() if ns.startswith('tenant-') and o['kind']=='Deployment'
                and o['spec'].get('replicas',1)>0]
        good = sum(ready(o) for o in apps)
        check(f'Applications {good}/{len(apps)}', good == len(apps))
        for o in apps:
            if not ready(o):
                lines.append('  '+o['metadata']['namespace']+'/'+o['metadata']['name'])
        argo = json.loads(kube('get','applications.argoproj.io','-n','argocd','-o','json'))['items']
        check('Argo CD sync', argo and all(
            a.get('status',{}).get('sync',{}).get('status')=='Synced' and
            a.get('status',{}).get('health',{}).get('status')=='Healthy' for a in argo))
        edges = read(Path('/etc/qlab/gitops/edge-apps')).split()
        if not edges:
            lines.append('Gateway not configured')
        for edge in edges:
            ip = kube('-n','qlab-self','get','svc',edge,'-o','jsonpath={.spec.clusterIP}')
            metrics = kube('-n','qlab-self','exec','deploy/prom-qlab','-c','prometheus','--',
                           'wget','-qO-','-T','6','http://'+ip+':9103/metrics')
            check(edge, re.search(r'^qlab_gateway_up\{.*\} 1$',metrics,re.M) and not
                  re.search(r'^qlab_gateway_https_up\{.*\} 0$',metrics,re.M))
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        check('Cluster check incomplete', False)
    return healthy, lines


def notify(text):
    secret = json.loads(kube('-n','qlab-self','get','secret','qlab-telegram',
                             '--ignore-not-found','-o','json') or '{}')
    if not secret:
        print('Telegram not configured')
        return
    data = secret['data']
    token, chat = (base64.b64decode(data[k]).decode().strip() for k in ('token','chat-id'))
    if not re.fullmatch(r'[0-9]+:[a-zA-Z0-9_-]+', token) or not re.fullmatch(r'-?[0-9]+',chat):
        raise ValueError('Telegram configuration')
    params = urllib.parse.urlencode(dict(chat_id=chat,text=text[:3900])).encode()
    with urllib.request.urlopen('https://api.telegram.org/bot'+token+'/sendMessage',params,timeout=8) as r:
        if not json.load(r)['ok']:
            raise ValueError('Telegram rejected message')


def main(action):
    if action=='power':
        guard(settings(), power, time.monotonic(), RUN/'low',
              lambda: command('busctl','call','org.freedesktop.login1','/org/freedesktop/login1',
                              'org.freedesktop.login1.Manager','PowerOff','b','false'))
        return 0
    uptime = int(float(read(Path('/proc/uptime')).split()[0]))
    source, caps = power()
    healthy, lines = inspect()
    lines.insert(0, f'Uptime {uptime//3600}h {uptime//60%60}m {uptime%60}s · {source} '+', '.join(f'{c}%' for c in caps))
    print('\n'.join(lines))
    if action == 'status':
        return int(not healthy)
    marker = RUN/'boot'
    state = 'online' if healthy else 'degraded'
    if (healthy or uptime>=300) and read(marker)!=state:
        notify('QLab '+state+' · '+read(Path('/etc/hostname'))+'\n'+'\n'.join(lines))
        marker.write_text(state)
    if healthy:
        (RUN/'complete').touch()
    return 0


if __name__ == '__main__':
    try:
        sys.exit(main(sys.argv[1]))
    except Exception as error:
        print('QLab node check failed:', type(error).__name__, file=sys.stderr)
        sys.exit(1)
