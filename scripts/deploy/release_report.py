"""The hub's report of every machine after a release (the update view's `release` field,
server/internal/hub/releaseplan): one line each, "<name>: controller current / 0 draining sessions".

Run on the hub's machine by deploy.sh: python3 - <hub.json> [seconds]. It asks the running hub with its master token
over loopback, waits up to the seconds given for every reachable machine's controller to be current (each activates
once the work its host runs itself ends), and prints what it has then. A hub that is older (no release field) or does
not answer prints nothing: the report is a reading, never a reason to fail the deploy.
"""
import json
import sys
import time
import urllib.request


def address(listen):
    host, _, port = (listen or ":18660").rpartition(":")
    host = host.strip("[]")
    if host in ("", "0.0.0.0", "::", "localhost") or host.startswith("127."):
        host = "127.0.0.1"
    return f"[{host}]" if ":" in host else host, port


def machines(url, token):
    request = urllib.request.Request(url, headers={"Authorization": "Bearer " + token})
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response).get("release") or []


def main():
    with open(sys.argv[1]) as f:
        config = json.load(f)
    wait = float(sys.argv[2]) if len(sys.argv) > 2 else 0
    host, port = address(config.get("listen"))
    url = f"http://{host}:{port}/api/v1/hub/update"
    deadline = time.monotonic() + wait
    while True:
        try:
            found = machines(url, config.get("token", ""))
        except Exception:
            return 0
        waiting = [m for m in found if m.get("reachable") and not m.get("controller_current")]
        if not waiting or time.monotonic() >= deadline:
            break
        time.sleep(2)
    for m in found:
        print(f"{m.get('name') or m.get('id')}: {m.get('summary', '')}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
