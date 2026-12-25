"""The Inbox page with its deliveries (server/internal/assistant/inboxview, inboxconsumers), a domain of
scripts/mock/mock_domains.py. Every name and word in it is made up.

MOCK_INBOX_FLOW=1|states|empty|many|tab_error serves GET /api/v1/inbox/items (50 a page), one item, the
mark, Send to Main and Retry routes and the linked delegated task:
  states     each thing a row can say: untrusted, waiting for a retry, a scheduled digest, sending, delivered with a link,
             failed, maybe arrived, filed by a rule, handled with a to-do and a task, long Chinese and English titles
  empty      no messages
  many       a hundred messages, fifty at a time
  tab_error  only the open tab loads; the others answer 503
GET /mock/inbox_flow?scene=<one> switches it; a send or a retry is delivered a few seconds later.
"""
import copy
import os
import time
from datetime import datetime, timedelta, timezone
from urllib.parse import unquote

MODE = os.environ.get("MOCK_INBOX_FLOW", "")
HELP = "MOCK_INBOX_FLOW=1|states|empty|many|tab_error  the Inbox page with deliveries; /mock/inbox_flow?scene=… switches"
SCENES = ("states", "empty", "many", "tab_error")
SESSION = "a1f3c2d4-0000-4000-8000-000000000001"
STATE = {"scene": "states", "items": [], "sending": {}}


def at(**kw):
    """A time relative to now; negative amounts are in the past."""
    return (datetime.now(timezone.utc) + timedelta(**kw)).replace(microsecond=0).isoformat().replace("+00:00", "Z")


def delivery(item_id, state, rule="builtin/owner-send", run=None, **kw):
    d = {"rule_id": rule, "item_id": item_id, "version": "v1", "state": state, "not_before": kw.pop("not_before", at()),
         "created_at": at(minutes=-6), "run_id": run or "inbox-run-demo-%s" % item_id.split(":")[1]}
    d.update(kw)
    return d


def item(key, title, preview, minutes, **kw):
    item_id = "http:%s" % key
    out = {"id": item_id, "source": "ci-alerts", "sender": "CI Bot", "title": title, "preview": preview,
           "started_at": at(minutes=-minutes), "updated_at": at(minutes=-minutes), "state": "open"}
    out.update(kw)
    return out


def rows():
    """The states a row can have. The open tab shows them in this order (newest first)."""
    chat = {"source": "chat-demo", "adapter_id": "chat-demo", "conversation": "发布演示群", "sender": "Alex Demo",
            "trust_level": "external_untrusted", "deep_link": "https://example.com/chat/demo"}
    long_title = ("Production rollout checklist for the demo service needs a second pair of eyes before the window "
                  "closes on Friday afternoon")
    return [
        item("open", "请看一下演示环境的发布单", "prod 发布单等你确认，窗口是今晚 22:00 到 23:00，超时要重新走审批。", 2,
             addressed_to="owner", more=True, **chat),
        item("short", "OK", "OK", 4, **dict(chat, sender="Sam Demo", deep_link=None)),
        item("retrying", "Disk usage above 90% on demo-db-1", "Disk usage above 90% on demo-db-1 Volume /data is filling at 2 GB an hour.",
             7, deliveries=[delivery("http:retrying", "pending", error="the computer is offline", not_before=at(minutes=5))]),
        item("digest", "周报提醒：本周五前提交", "周报提醒：本周五前提交 各组把本周进展和风险填到示例文档里。", 11,
             source="mail-demo", sender="Jordan Demo", addressed_to="cc",
             deliveries=[delivery("http:digest", "pending", rule="weekly-digest", not_before=at(hours=5))]),
        item("running", "Nightly build failed on main", "Nightly build failed on main Step test exited with code 1.", 14,
             deliveries=[delivery("http:running", "running")]),
        item("delivered", "请求评审：收件箱改版的接口定义", "麻烦今天看一下接口定义的改动，主要是新增的两个字段。", 21,
             addressed_to="assistant", **dict(chat, sender="Casey Demo"),
             deliveries=[delivery("http:delivered", "delivered", ref="session:macbook/" + SESSION, finished_at=at(minutes=-20))]),
        item("failed", "Certificate for demo.example.com expires in 3 days", "Certificate for demo.example.com expires in 3 days Renew it before Monday.",
             33, addressed_to="owner", deliveries=[delivery("http:failed", "failed", error="还没有可以接收的主对话。", outcome="还没有可以接收的主对话。")]),
        item("uncertain", "付款回调接口超时", "付款回调接口超时 过去 10 分钟有 3 次超时，示例网关返回 504。", 48,
             deliveries=[delivery("http:uncertain", "uncertain")]),
        item("long", long_title, long_title + " — the checklist lives at example.com/checklist and lists every step.", 65,
             source="github-demo", sender="release-bot", conversation="example-org/example-repo-with-an-unusually-long-name#1234",
             trust_level="external_untrusted", addressed_to="both", more=True,
             deliveries=[delivery("http:long", "delivered", rule="release-watch", outcome="已记入发布清单", ref="https://example.com/runs/42")]),
        item("handled", "帮忙确认一下示例账号的权限", "帮忙确认一下示例账号的权限 新同事需要访问演示项目的只读权限。", 90,
             state="handled", handled_by="assistant", triage_note="已回复：今天下班前开通只读权限", addressed_to="both",
             done_at=at(minutes=-80), linked_todo_id="todo_demo_7", linked_a2a_task_id="xa2a_demo", **chat,
             deliveries=[delivery("http:handled", "delivered", ref="session:macbook/" + SESSION)]),
        item("filed", "[Dependabot] Bump the demo dependencies", "[Dependabot] Bump the demo dependencies 4 updates in example-org/example-repo.",
             120, source="github-demo", sender="dependabot", state="archived", done_at=at(minutes=-118),
             deliveries=[delivery("http:filed", "delivered", rule="fold-dependabot", reason="gate_archived", outcome="Dependabot")]),
    ]


def many():
    titles = ["构建通知：演示服务第 %d 次发布", "Alert %d: latency above threshold on demo-api", "周会纪要 #%d 待确认"]
    out = []
    for i in range(100):
        title = titles[i % 3] % (i + 1)
        extra = {}
        if i % 11 == 3:
            extra["deliveries"] = [delivery("http:m%d" % i, "delivered")]
        out.append(item("m%d" % i, title, title + " —— 示例内容，方便检查列表在一百条时不变形。", 3 * i + 1, **extra))
    return out


def reset(scene):
    STATE["scene"] = scene
    STATE["items"] = [] if scene == "empty" else many() if scene == "many" else copy.deepcopy(rows())
    STATE["sending"] = {}


def settle():
    """What was sent a few seconds ago has arrived."""
    for run, sent in list(STATE["sending"].items()):
        if time.time() - sent < 3:
            continue
        del STATE["sending"][run]
        for x in STATE["items"]:
            for d in x.get("deliveries", []):
                if d["run_id"] == run:
                    d.update(state="delivered", ref="session:macbook/" + SESSION, error="", outcome="", finished_at=at())


def listed(x):
    return {k: v for k, v in x.items() if v is not None}


def find(item_id):
    return next((x for x in STATE["items"] if x["id"] == item_id), None)


def page(h, req):
    settle()
    state = (req.query.get("state") or ["open"])[0]
    if STATE["scene"] == "tab_error" and state != "open":
        return h.send_json({"error": "the inbox is not available right now", "code": "inbox_unavailable"}, 503)
    source = (req.query.get("source") or [""])[0]
    limit = int((req.query.get("limit") or ["50"])[0])
    before = int((req.query.get("before") or ["0"])[0])
    mine = [x for x in STATE["items"] if not source or x["source"] == source]
    counts = {s: sum(1 for x in mine if x["state"] == s) for s in ("open", "handled", "archived")}
    counts["all"] = len(mine)
    match = sorted((x for x in mine if state == "all" or x["state"] == state), key=lambda x: x["updated_at"], reverse=True)
    out = {"items": [listed(x) for x in match[before:before + limit]], "counts": counts}
    if before + limit < len(match):
        out["next_before"] = str(before + limit)
    return h.send_json(out)


def missing(h):
    return h.send_json({"error": "That message isn't in the inbox any more.", "code": "inbox_item_not_found"}, 404)


def one(h, req):
    x = find(unquote(req.match["id"]))
    if x is None:
        return missing(h)
    content = "Source: %s\nSender: %s\n\n%s\n\n第二段：这里是展开后看到的全文，包含完整的上下文和链接 https://example.com/detail 。" % (
        x["source"], x.get("sender", ""), x["preview"])
    return h.send_json(dict(listed(x), content=content))


def mark(h, req):
    x = find(unquote(req.match["id"]))
    if x is None:
        return missing(h)
    state = req.json().get("state", "open")
    x["state"] = state
    if state == "open":
        x.pop("done_at", None)
        x.pop("handled_by", None)
    else:
        x["done_at"] = at()
        if state == "handled":
            x["handled_by"] = "owner"
    return h.send_json(dict(listed(x), content=x["preview"]))


def deliver(h, req):
    x = find(unquote(req.match["id"]))
    if x is None:
        return missing(h)
    mine = [d for d in x.get("deliveries", []) if d["rule_id"] == "builtin/owner-send"]
    if mine:
        return h.send_json(mine[0])
    d = delivery(x["id"], "running")
    x.setdefault("deliveries", []).insert(0, d)
    STATE["sending"][d["run_id"]] = time.time()
    return h.send_json(dict(d, state="pending"))


def retry(h, req):
    run = unquote(req.match["run_id"])
    runs = [d for x in STATE["items"] for d in x.get("deliveries", []) if d["run_id"] == run]
    if not runs:
        return h.send_json({"error": "That delivery isn't on record any more.", "code": "inbox_run_not_found"}, 404)
    for d in runs:
        if d["state"] in ("failed", "uncertain"):
            d.update(state="running", error="", outcome="")
            STATE["sending"][run] = time.time()
    return h.send_json({"runs": runs})


def task(h, req):
    return h.send_json({"task_id": req.match["id"], "peer_id": "demo-peer", "state": "completed",
                        "summary": "演示协作方已确认权限清单。", "events": []})


def register(d):
    d.help(HELP)
    if not MODE:
        return

    def switch(h, req):
        scene = (req.query.get("scene") or ["states"])[0]
        if scene not in SCENES:
            return h.send_json({"error": "scene must be one of " + ", ".join(SCENES)}, 400)
        reset(scene)
        return h.send_json({"scene": scene})

    reset(MODE if MODE in SCENES else "states")
    d.on_reset(lambda: reset(STATE["scene"]))
    d.route("GET", "/mock/inbox_flow", switch)
    d.route("GET", "/api/v1/inbox/items", page)
    d.route("GET", r"/api/v1/inbox/items/(?P<id>[^/]+)", one)
    d.route("POST", r"/api/v1/inbox/items/(?P<id>[^/]+)/mark", mark)
    d.route("POST", r"/api/v1/inbox/items/(?P<id>[^/]+)/deliver", deliver)
    d.route("POST", r"/api/v1/inbox/runs/(?P<run_id>[^/]+)/retry", retry)
    d.route("GET", r"/api/v1/a2a/tasks/(?P<id>xa2a_demo)", task)
