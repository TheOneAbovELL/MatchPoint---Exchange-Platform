#!/usr/bin/env python3
"""Checks the running Docker Compose deployment from the outside.

    python infrastructure/scripts/check-docker.py [--distro Ubuntu]

It restarts the whole stack once (keeping volumes) to prove that data survives.
Needs the stack up (.\\matchpoint.ps1 start -Mode docker).
"""
import argparse
import base64
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ENV = dict(line.split("=", 1) for line in (ROOT / ".env").read_text(encoding="utf-8").splitlines()
           if "=" in line and not line.startswith("#"))
WEB = f"http://localhost:{ENV.get('WEB_PORT', '3000')}"
PROM = f"http://localhost:{ENV.get('PROMETHEUS_PORT', '9090')}"
GRAFANA = f"http://localhost:{ENV.get('GRAFANA_PORT', '3001')}"
failures = 0
passes = 0


def check(condition, message):
    global failures, passes
    print(("   ok   " if condition else "   FAIL ") + message)
    if condition:
        passes += 1
    else:
        failures += 1
    return condition


def docker(args, distro):
    if os.name == "nt":
        root = subprocess.run(["wsl.exe", "-d", distro, "--", "wslpath", "-a", ROOT.as_posix()],
                              capture_output=True, check=True).stdout.decode().strip()
        command = ["wsl.exe", "-d", distro, "--cd", root, "--", "docker", *args]
    else:
        command = ["docker", *args]
    done = subprocess.run(command, cwd=ROOT, capture_output=True, timeout=600)
    if done.returncode:
        raise SystemExit(f"docker {' '.join(args)} failed: {done.stderr.decode(errors='replace')}")
    return done.stdout.decode("utf-8", "replace").replace("\x00", "")


def http(method, url, body=None, token=None, basic=None):
    headers = {}
    if body is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(body).encode()
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if basic:
        headers["Authorization"] = "Basic " + base64.b64encode(basic.encode()).decode()
    request = urllib.request.Request(url, data=body, headers=headers, method=method)
    with urllib.request.urlopen(request, timeout=15) as response:
        text = response.read().decode()
        return json.loads(text) if text.startswith(("{", "[")) else text


def login(email, password):
    return http("POST", f"{WEB}/api/v1/auth/login", {"email": email, "password": password})


def wait_ready(seconds=90):
    until = time.time() + seconds
    while time.time() < until:
        try:
            http("GET", f"{WEB}/api/openapi.json")
            admin = login(ENV["ADMIN_EMAIL"], ENV["ADMIN_PASSWORD"])["accessToken"]
            if http("GET", f"{WEB}/api/v1/admin/engine/status", token=admin)["state"] == "READY":
                return admin
        except (OSError, urllib.error.HTTPError, ValueError):
            pass
        time.sleep(1)
    raise SystemExit("the stack did not become ready")


def reconcile(admin):
    for _ in range(40):
        report = http("POST", f"{WEB}/api/v1/admin/engine/reconcile", token=admin)
        if report["projectionSequence"] == report["engineSequence"]:
            return report
        time.sleep(0.5)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--distro", default="Ubuntu")
    distro = parser.parse_args().distro

    print("== services and exposure")
    rows = [json.loads(line) for line in docker(["compose", "ps", "--format", "json"], distro).splitlines() if line]
    services = {row["Service"]: row for row in rows}
    check(len(services) == 7, f"seven services are running ({', '.join(sorted(services))})")
    for name, row in sorted(services.items()):
        healthy = row["State"] == "running" and row.get("Health") == "healthy"
        check(healthy, f"{name}: {row['State']} {row.get('Health') or '(no health check)'}")
        published = {(p["URL"], p["PublishedPort"]) for p in row.get("Publishers") or [] if p.get("PublishedPort")}
        if name in ("engine", "postgres", "redis"):
            check(not published, f"{name} publishes no port")
        else:
            check(published and all(url == "127.0.0.1" for url, _ in published), f"{name} publishes on 127.0.0.1 only")
    for name in ("engine", "api", "web"):
        user = docker(["inspect", "--format", "{{.Config.User}}", services[name]["Name"]], distro).strip()
        check(user not in ("", "0", "root"), f"{name} runs as a non-root user ({user})")

    print("== data survives a stop and start of every container")
    admin = wait_ready()
    demo = subprocess.run(["node", str(ROOT / "infrastructure" / "scripts" / "demo.mjs")], capture_output=True, timeout=300)
    check(demo.returncode == 0, "the demo walk-through passes against the containers")
    before_report = reconcile(admin)
    check(before_report["consistent"], f"engine and database reconcile at event {before_report['engineSequence']}")
    before_status = http("GET", f"{WEB}/api/v1/admin/engine/status", token=admin)
    maya = login("maya@demo.matchpoint.test", ENV["DEMO_PASSWORD"])
    account_url = f"{WEB}/api/v1/accounts/{maya['user']['accountId']}"
    before_account = http("GET", account_url, token=maya["accessToken"])

    docker(["compose", "down"], distro)  # volumes are kept
    docker(["compose", "up", "-d", "--wait"], distro)

    admin = wait_ready()
    status = http("GET", f"{WEB}/api/v1/admin/engine/status", token=admin)
    recovery = http("GET", f"{WEB}/api/v1/admin/engine/recovery", token=admin)
    check(status["engineId"] == before_status["engineId"], "the engine recovered the same history")
    check(status["sequence"] == before_status["sequence"], f"same event sequence ({status['sequence']})")
    check(recovery["succeeded"] and not recovery["warnings"], f"recovery succeeded without warnings ({recovery['durationMicros']} us)")
    again = login("maya@demo.matchpoint.test", ENV["DEMO_PASSWORD"])
    check(again["user"]["id"] == maya["user"]["id"], "users survived in PostgreSQL")
    check(http("GET", account_url, token=again["accessToken"]) == before_account, "account balances and positions are identical")
    after_report = reconcile(admin)
    check(after_report["consistent"], "still reconciles after the restart")

    print("== monitoring")
    subprocess.run(["node", str(ROOT / "infrastructure" / "scripts" / "demo.mjs")], capture_output=True, timeout=300)
    time.sleep(20)  # a few scrapes, so rates have two points
    targets = http("GET", f"{PROM}/api/v1/targets")["data"]["activeTargets"]
    check(bool(targets) and all(t["health"] == "up" for t in targets),
          f"Prometheus targets up: {', '.join(t['labels']['job'] for t in targets)}")
    dashboard = json.loads((ROOT / "infrastructure" / "grafana" / "dashboards" / "matchpoint.json").read_text(encoding="utf-8"))
    empty = []
    total = 0
    for panel in dashboard["panels"]:
        for target in panel["targets"]:
            total += 1
            answer = http("GET", f"{PROM}/api/v1/query?" + urllib.parse.urlencode({"query": target["expr"]}))
            if not answer["data"]["result"]:
                empty.append(f"{panel['title']}: {target['expr']}")
    # An error counter has no series until an error happens.
    unexpected = [e for e in empty if "errors_total" not in e and 'status=~"4..|5.."' not in e]
    check(not unexpected, f"{total - len(empty)} of {total} dashboard queries return data")
    for line in empty:
        print(f"        empty: {line}")
    grafana = "admin:" + ENV["GRAFANA_PASSWORD"]
    health = http("GET", f"{GRAFANA}/api/datasources/uid/matchpoint-prom/health", basic=grafana)
    check(health.get("status") == "OK", "Grafana reaches Prometheus")
    found = http("GET", f"{GRAFANA}/api/dashboards/uid/matchpoint", basic=grafana)
    check(len(found["dashboard"]["panels"]) == len(dashboard["panels"]),
          f"Grafana provisioned the dashboard with {len(found['dashboard']['panels'])} panels")

    print(f"\npassed={passes} failed={failures}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
