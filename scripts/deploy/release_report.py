"""What the hub on this machine says of itself. deploy.sh runs this there: python3 - <hub.json> <question>, one of

    commit                     the commit the hub that answers was built from
    web <index.html>           nothing when that file is the page it serves
    databases                  the parts of its database that are on this machine, each with its file
    report <seconds> <seconds>  after a release, a line for its manager and one for every machine (the update view's
                               `release` field, server/internal/hub/releaseplan): "<name>: controller current / 0
                               draining sessions". The manager starts again on the new build once nothing is going on,
                               and a controller activates its own once the work its host runs itself ends: it waits up to
                               the first seconds for the one and the second for the others, then prints what it has.

It asks over loopback, with the hub's master token where the hub wants one; the databases are in its configuration. The
first two fail when the hub does not answer or serves something else. The report is a reading: a hub that does not answer, or is too old to say, prints nothing.
"""
import json
from pathlib import Path
import sys
import time
import urllib.request


def address(listen):
    host, _, port = (listen or ":18660").rpartition(":")
    host = host.strip("[]")
    if host in ("", "0.0.0.0", "::", "localhost") or host.startswith("127."):
        host = "127.0.0.1"
    return f"[{host}]" if ":" in host else host, port


def request(config, path, token, timeout, payload=None):
    host, port = address(config.get("listen"))
    headers = {"Authorization": "Bearer " + config.get("token", "")} if token else {}
    # The hub is on this machine: never through the environment's proxy.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    data = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(payload).encode()
    with opener.open(urllib.request.Request(f"http://{host}:{port}{path}", data=data, headers=headers), timeout=timeout) as response:
        return response.read(), response.headers


def ask(config, path, token=False):
    return request(config, path, token, 10)[0]


def manager(config, version):
    """The manager that runs beside the hub, and whether it is on the hub's build; None when there is none here."""
    for m in json.loads(ask(config, "/api/v1/managers", token=True))["managers"]:
        if m.get("builtin"):
            return m.get("version") or "an unknown build", bool(m.get("online")) and m.get("version") == version
    return None


def machines(config):
    return json.loads(ask(config, "/api/v1/hub/update", token=True)).get("release") or []


def until(seconds, probe):
    """What probe finds: (result, settled) is asked again until it is settled or the time is up."""
    deadline = time.monotonic() + seconds
    while True:
        result, settled = probe()
        if settled or time.monotonic() >= deadline:
            return result
        time.sleep(2)


def report(config, manager_seconds, controller_seconds):
    version = json.loads(ask(config, "/api/v1/health")).get("version")

    def its_manager():
        found = manager(config, version)
        return found, found is None or found[1]

    def its_machines():
        found = machines(config)
        return found, all(m.get("controller_current") for m in found if m.get("reachable"))

    if found := until(manager_seconds, its_manager):
        print("manager: on " + found[0] if found[1] else
              f"manager: still on {found[0]}; it starts again on the new build once nothing is going on")
    for m in until(controller_seconds, its_machines):
        print(f"{m.get('name') or m.get('id')}: {m.get('summary', '')}")


def databases(root, config):
    """The local databases that need a verified copy before a switch."""
    folder = Path(config.get("database_dir") or root / "db")
    for part in ("hub",) if (config.get("assistant") or {}).get("external") else ("hub", "manager"):
        yield part, folder / f"{part}.sqlite"


def main():
    path = Path(sys.argv[1])
    question, *rest = sys.argv[2:]
    if question == "databases" and not path.exists():
        return 0
    with open(path) as f:
        config = json.load(f)
    if question == "databases":
        for part, database in databases(path.parent, config):
            print(part, database)
        return 0
    if question == "report":
        try:
            report(config, *map(float, rest))
        except Exception:
            pass
        return 0
    try:
        if question == "commit":
            print(json.loads(ask(config, "/api/v1/health")).get("commit", ""))
        elif ask(config, "/") != Path(rest[0]).read_bytes():
            sys.exit("the hub does not serve the web client in place")
    except OSError as error:
        sys.exit(f"the hub does not answer: {error}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
