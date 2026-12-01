#!/usr/bin/env python3
"""联调三（只在 PostgreSQL 上）：滚动升级时主节点迁移的那一刻，另一个还在运行的实例上哪些请求会失败。

后端开着 GORM 的 PrepareStmt。PostgreSQL 上，表加了列之后，已经预编译的 SELECT * 再执行会报
"cached plan must not change result type"（SQLSTATE 0A000），要等这条语句被重新预编译；GORM 遇到错误
会丢掉这条语句、下一次重新预编译，所以是失败几次之后自己恢复（并发越高，失败的次数越多：连接池里
每个连接上都留着一份）。SQLite 没有这个现象，scenario_rollout.py 在 SQLite 上测不出来。

这个脚本确认的是：
  - 一直运行的是新版本的实例时（follower-first，推荐的顺序），API 转发的请求一个都不失败：鉴权、计价、
    预扣费读用户的查询都点名了要读的列（见 model.relayUserColumns、model.userRemindSettings）；
  - 一直运行的是上一个版本的实例时（master-first），余额充足的账号的 API 请求不失败；余额不多的账号的请求
    要走预扣费，上一个版本在那里读整行，会失败（脚本把它打印出来，不算失败项）。这就是推荐先升级非主节点的原因；
  - 控制台和管理后台里读整行的那几条查询（登录、会话校验等，上一个版本就是这样）会失败一两次，然后恢复；
  - 扣费的账目前后一致；
  - 以后的发布再给 users 加列时，主用户、成员和余额不多的账号的 API 请求同样不失败。

两种升级顺序各跑一遍（每次要用新启动的 pg-server.mjs）：

    python3 scripts/sub-user-e2e/scenario_pg_rolling.py master-first     # 先升级主节点，看另一个旧版本的实例
    python3 scripts/sub-user-e2e/scenario_pg_rolling.py follower-first   # 先升级非主节点，再升级主节点，看那个新版本的非主节点
"""
import http.server
import json
import re
import sys
import threading
import time

from harness import PG_DSN, Server, check, make_run_dir, new_binary, old_binary, query, summary

if not PG_DSN:
    sys.exit("这个脚本只在 PostgreSQL 上有意义：请设置 E2E_PG_DSN 和 E2E_PG_QUERY（见 harness.py 开头）")
ORDER = sys.argv[1] if len(sys.argv) > 1 else ""
if ORDER not in ("master-first", "follower-first"):
    sys.exit(__doc__)

NEW, OLD = new_binary(), old_binary()
RUN = make_run_dir("pg-rolling-" + ORDER)
DOLLAR = 500000
UPSTREAM_PORT = 39361
CACHED_PLAN = "cached plan must not change result type"


class Upstream(http.server.BaseHTTPRequestHandler):
    """只会回答 chat completions 的模拟上游，用量是固定的。"""

    def log_message(self, *args):
        pass

    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        try:
            request = json.loads(self.rfile.read(length) or b"{}")
        except ValueError:
            request = {}
        body = json.dumps({
            "id": "chatcmpl-mock", "object": "chat.completion", "created": int(time.time()),
            "model": request.get("model", "gpt-3.5-turbo"),
            "choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "stop"}],
            "usage": {"prompt_tokens": 200, "completion_tokens": 100, "total_tokens": 300},
        }).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


upstream = http.server.ThreadingHTTPServer(("127.0.0.1", UPSTREAM_PORT), Upstream)
threading.Thread(target=upstream.serve_forever, daemon=True).start()

servers = []


def start(binary, port, master, name):
    server = Server(binary, RUN, port, master=master, name=name).start()
    servers.append(server)
    return server


def log_since(server, offset):
    return open(server.log_path, encoding="utf-8", errors="replace").read()[offset:]


def log_size(server):
    return len(open(server.log_path, encoding="utf-8", errors="replace").read())


def database_errors(log):
    """日志里数据库报的错，分成“预编译语句失效”和其他。"""
    lines = [line for line in log.splitlines() if "SQLSTATE" in line]
    stale = [line for line in lines if CACHED_PLAN in line]
    return stale, [line[:220] for line in lines if CACHED_PLAN not in line]


LOW_BALANCE = 6000
LOW_LABEL = "余额不多的账号（走预扣费）"


def low_balance_probe(server, key, label):
    """余额不到预扣额 100 倍的账号：它的请求要走预扣费（model.PreConsumeTokenQuota），那里要读用户的提醒设置。"""
    return ("转发  %s %s POST /v1/chat/completions" % (label, LOW_LABEL), lambda: server.call("POST", "/v1/chat/completions", key, {
        "model": "gpt-3.5-turbo", "messages": [{"role": "user", "content": "hi"}]}))


def trusted_without_pre_consume(server, user_id):
    """这个实例的日志里，这个用户有几次“余额充足，不预扣”。"""
    log = open(server.log_path, encoding="utf-8", errors="replace").read()
    return log.count("user %d has enough quota" % user_id)


def relay_probes(server, key, label):
    def chat():
        return server.call("POST", "/v1/chat/completions", key, {
            "model": "gpt-3.5-turbo", "messages": [{"role": "user", "content": "hi"}]})
    return [
        ("转发  %s GET /v1/models" % label, lambda: server.call("GET", "/v1/models", key)),
        ("转发  %s POST /v1/chat/completions" % label, chat),
        ("转发  %s GET /v1/dashboard/billing/subscription" % label, lambda: server.call("GET", "/v1/dashboard/billing/subscription", key)),
    ]


def good(name, result):
    if name.startswith("转发"):
        return result.status == 200 and "error" not in result.json
    return result.status == 200 and result.ok


def run_round(probes, label):
    outcomes = {}
    for name, probe in probes:
        result = probe()
        outcomes[name] = "ok" if good(name, result) else "失败 %d %s" % (result.status, (result.message or result.text)[:140].replace("\n", " "))
    failed = [(name, outcome) for name, outcome in outcomes.items() if outcome != "ok"]
    print("     %s：通过 %d / %d" % (label, len(outcomes) - len(failed), len(outcomes)))
    for name, outcome in failed:
        print("       %-52s %s" % (name, outcome))
    return outcomes


def failed_in(rounds, prefix=""):
    return sorted({name for outcomes in rounds for name, outcome in outcomes.items() if outcome != "ok" and name.startswith(prefix)})


try:
    # ---------------------------------------------------------------- 旧版本建库、造数据
    print("== 上一个版本建库")
    old_master = start(OLD, 39241, True, "old-master")
    root = old_master.login("root", "12345678").data["access_token"]
    check(old_master.call("POST", "/api/user/", root, {"username": "owner", "password": "owner-pass-1"}).ok, "创建用户 owner")
    owner_login = old_master.login("owner", "owner-pass-1").data
    owner, owner_id = owner_login["access_token"], owner_login["id"]
    check(old_master.call("PUT", "/api/user/", root, {"id": owner_id, "quota": 10 * DOLLAR}).ok, "给 owner 10 美元")
    group = old_master.call("GET", "/api/user/self", owner).data["group"]
    check(old_master.call("POST", "/api/channel/", root, {
        "type": 1, "name": "mock-upstream", "key": "sk-mock", "base_url": "http://127.0.0.1:%d" % UPSTREAM_PORT,
        "models": "gpt-3.5-turbo", "group": group, "status": 1}).ok, "创建指向模拟上游的渠道")
    key = old_master.call("POST", "/api/token/", owner, {"name": "owner-key", "expired_time": -1, "unlimited_quota": True})
    owner_key = "sk-" + key.data["key"]
    # 余额不多的账号：余额不到预扣额的 100 倍，每个请求都走预扣费。
    check(old_master.call("POST", "/api/user/", root, {"username": "lowbal", "password": "lowbal-pass-1"}).ok, "创建用户 lowbal")
    low_login = old_master.login("lowbal", "lowbal-pass-1").data
    low, low_id = low_login["access_token"], low_login["id"]
    check(old_master.call("PUT", "/api/user/", root, {"id": low_id, "quota": LOW_BALANCE}).ok, "给 lowbal %d 额度" % LOW_BALANCE)
    low_key = "sk-" + old_master.call("POST", "/api/token/", low, {"name": "low-key", "expired_time": -1, "unlimited_quota": True}).data["key"]

    # ---------------------------------------------------------------- 一直运行的那个实例
    if ORDER == "master-first":
        print("== 另一个实例：上一个版本的非主节点，升级主节点时它一直在运行")
        survivor = start(OLD, 39242, False, "survivor-old-follower")
    else:
        print("== 先把非主节点换成新版本（库还没有迁移），升级主节点时它一直在运行")
        survivor = start(NEW, 39242, False, "survivor-new-follower")

    low_probe = low_balance_probe(survivor, low_key, "lowbal")
    probes = relay_probes(survivor, owner_key, "owner") + [
        low_probe,
        ("控制台  登录（root）", lambda: survivor.login("root", "12345678")),
        ("控制台  登录（owner）", lambda: survivor.login("owner", "owner-pass-1")),
        ("控制台  GET /api/user/self", lambda: survivor.call("GET", "/api/user/self", owner)),
        ("控制台  PUT /api/user/self", lambda: survivor.call("PUT", "/api/user/self", owner, {"display_name": "Owner"})),
        ("控制台  GET /api/token/", lambda: survivor.call("GET", "/api/token/?p=0", owner)),
        ("控制台  GET /api/log/self", lambda: survivor.call("GET", "/api/log/self?p=0", owner)),
        ("控制台  GET /api/user/topup/self", lambda: survivor.call("GET", "/api/user/topup/self?page=1&pagesize=10", owner)),
        ("控制台  GET /api/user/aff", lambda: survivor.call("GET", "/api/user/aff", owner)),
        ("控制台  GET /api/user/models", lambda: survivor.call("GET", "/api/user/models", owner)),
        ("后台  GET /api/user/", lambda: survivor.call("GET", "/api/user/?p=0", root)),
        ("后台  GET /api/user/search", lambda: survivor.call("GET", "/api/user/search?keyword=owner", root)),
        ("后台  GET /api/user/:id", lambda: survivor.call("GET", "/api/user/%d" % owner_id, root)),
        ("后台  PUT /api/user/", lambda: survivor.call("PUT", "/api/user/", root, {"id": owner_id, "display_name": "Owner"})),
        ("后台  GET /api/group-config/", lambda: survivor.call("GET", "/api/group-config/", root)),
        ("后台  GET /api/channel/", lambda: survivor.call("GET", "/api/channel/?p=0", root)),
        ("后台  GET /api/log/", lambda: survivor.call("GET", "/api/log/?p=0", root)),
    ]
    chats = 0
    warm = [run_round(probes, "迁移之前第 %d 轮" % index) for index in (1, 2)]
    chats += 2
    check(not failed_in(warm), "迁移之前这个实例上的请求都正常（语句都预编译好了）", failed_in(warm))
    check(trusted_without_pre_consume(survivor, owner_id) == 2 and trusted_without_pre_consume(survivor, low_id) == 0,
          "owner 的请求不预扣，lowbal 的请求走了预扣费", (trusted_without_pre_consume(survivor, owner_id), trusted_without_pre_consume(survivor, low_id)))
    mark = log_size(survivor)

    # ---------------------------------------------------------------- 主节点换成新版本（迁移）
    print("== 主节点换成新版本：它启动时迁移")
    old_master.stop()
    new_master = start(NEW, 39243, True, "new-master")
    columns = [row["column_name"] for row in query(RUN, "SELECT column_name FROM information_schema.columns WHERE table_name = 'users'")]
    check("parent_id" in columns and "sub_user_seats" in columns, "主节点给 users 加了列")

    rounds = [run_round(probes, "迁移之后第 %d 轮" % index) for index in range(1, 6)]
    chats += 5
    relay_failed = failed_in(rounds, "转发")
    if ORDER == "follower-first":
        check(not relay_failed, "API 转发的请求一个都没有失败（包括余额不多、走预扣费的账号）", relay_failed)
    else:
        # 一直运行的是上一个版本：它在预扣费里读整个用户，这条语句在加列之后会失败。
        check(relay_failed in ([], [low_probe[0]]), "余额充足的账号的 API 请求一个都没有失败", relay_failed)
        low_failures = sum(1 for outcomes in rounds if outcomes[low_probe[0]] != "ok")
        print("     上一个版本的实例上，余额不多的账号的请求失败了 %d 次（它在预扣费里读整行）" % low_failures)
    check(not failed_in(rounds[-2:]), "失败过的请求都自己恢复了（最后两轮全部通过）", failed_in(rounds[-2:]))
    stale, other = database_errors(log_since(survivor, mark))
    console_failed = failed_in(rounds)
    print("     失败过的请求 %d 种：%s" % (len(console_failed), "、".join(name.split("  ")[1] for name in console_failed)))
    places = sorted({match.group(1).split("/")[-1] for line in stale for match in [re.search(r"(\S+\.go:\d+)", line)] if match})
    print("     日志里预编译语句失效的报错 %d 条，出自 %s" % (len(stale), places))
    check(len(stale) > 0, "这个实例上确实出现了预编译语句失效（否则这次运行没有复现要测的情况）")
    check(not other, "除此之外没有别的数据库错误", other[:3])
    check(len(stale) <= 20, "失败的次数是个位数到十几次的量级", len(stale))

    # 用量和消费日志是请求结束之后异步写的：等它们落库再读。
    time.sleep(3)
    usage = query(RUN, "SELECT quota, used_quota, request_count FROM users WHERE id = ?", (owner_id,))[0]
    consumed = query(RUN, "SELECT COUNT(*) AS n, COALESCE(SUM(quota), 0) AS quota FROM logs WHERE type = 2 AND user_id = ?", (owner_id,))[0]
    check(usage["quota"] + usage["used_quota"] == 10 * DOLLAR and usage["used_quota"] > 0, "余额加已用正好是 10 美元", usage)
    check(usage["request_count"] == chats and consumed["n"] == chats and consumed["quota"] == usage["used_quota"],
          "%d 次调用都记了账，消费日志的合计等于已用" % chats, (usage, consumed))
    low_ok = sum(1 for outcomes in warm + rounds if outcomes[low_probe[0]] == "ok")
    low_usage = query(RUN, "SELECT quota, used_quota, request_count FROM users WHERE id = ?", (low_id,))[0]
    check(low_usage["quota"] + low_usage["used_quota"] == LOW_BALANCE and low_usage["request_count"] == low_ok and low_ok >= 4,
          "lowbal 成功的 %d 次调用都记了账，余额加已用正好是 %d；失败的请求没有扣费" % (low_ok, LOW_BALANCE), low_usage)
    check(trusted_without_pre_consume(survivor, low_id) == 0, "lowbal 的请求自始至终走的是预扣费")

    # ---------------------------------------------------------------- 以后的发布再给 users 加列
    print("== 两个实例都是新版本之后：以后的发布再给 users 加列")
    if ORDER == "master-first":
        survivor.stop()
        follower = start(NEW, 39244, False, "new-follower")
    else:
        follower = survivor
    owner = new_master.login("owner", "owner-pass-1").data["access_token"]
    ready = False
    for _ in range(40):
        listed = follower.call("GET", "/api/sub-user/", owner)
        if listed.ok and listed.data["summary"]["seat_limit"] == 2:
            ready = True
            break
        time.sleep(0.5)
    check(ready, "非主节点用上了新的表结构")
    created = follower.call("POST", "/api/sub-user/", owner, {"username": "alice", "password": "alice-pass-1", "quota": DOLLAR})
    check(created.ok, "创建成员 alice 并划拨 1 美元", created)
    alice_id = created.data["id"]
    alice = follower.login("alice", "alice-pass-1").data["access_token"]
    alice_key = "sk-" + follower.call("POST", "/api/token/", alice, {"name": "alice-key", "expired_time": -1, "unlimited_quota": True}).data["key"]

    later = []
    for server, name in ((new_master, "主节点"), (follower, "非主节点")):
        later += relay_probes(server, owner_key, name + " owner") + relay_probes(server, alice_key, name + " alice")
        later.append(low_balance_probe(server, low_key, name + " lowbal"))
    warm = [run_round(later, "加列之前第 %d 轮" % index) for index in (1, 2, 3)]
    check(not failed_in(warm), "加列之前两个实例上主用户和成员的 API 请求都正常", failed_in(warm))
    marks = {server.name: log_size(server) for server in (new_master, follower)}
    query(RUN, 'ALTER TABLE "users" ADD "added_by_a_later_release" int DEFAULT 0')
    rounds = [run_round(later, "加列之后第 %d 轮" % index) for index in (1, 2, 3)]
    check(not failed_in(rounds), "加列之后两个实例上主用户、成员和余额不多的账号的 API 请求一个都没有失败", failed_in(rounds))
    for server in (new_master, follower):
        stale, other = database_errors(log_since(server, marks[server.name]))
        check(not stale and not other, "%s 的日志里没有数据库错误" % server.name, (stale + other)[:3])

    time.sleep(3)
    member = query(RUN, "SELECT quota, used_quota, request_count FROM users WHERE id = ?", (alice_id,))[0]
    check(member["quota"] + member["used_quota"] == DOLLAR and member["request_count"] == 12, "成员的 12 次调用都记了账，余额加已用正好是 1 美元", member)
    for server in servers:
        log = open(server.log_path, encoding="utf-8", errors="replace").read()
        check("panic" not in log.lower(), "%s 的日志里没有 panic" % server.name)
finally:
    for server in servers:
        server.stop()
    upstream.shutdown()

sys.exit(0 if summary() else 1)
