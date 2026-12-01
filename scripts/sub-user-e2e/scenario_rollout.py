#!/usr/bin/env python3
"""联调二：滚动发布演练。

同一个临时库上依次（默认是 SQLite；设了 E2E_PG_* 时是 PostgreSQL，见 harness.py 开头）：
  A. 上一个版本（写这个脚本时是 v0.1.49）作为主节点建库、造数据
  B. 新版本作为非主节点先启动（库里还没有新的表和列）
  C. 新版本的主节点启动并完成迁移，B 里的实例不重启
  D. 回滚：全部换回 v0.1.49
  E. 再次升级到新版本
"""
import os
import sys
import time

from harness import PG_DSN, Server, check, columns, make_run_dir, new_binary, old_binary, query, summary, tables

NEW, OLD = new_binary(), old_binary()
RUN = make_run_dir("rollout")
DOLLAR = 500000
NOT_READY = "Team management is not available yet, please try again in a few minutes."


def user_row(user_id):
    return query(RUN, "SELECT * FROM users WHERE id = ?", (user_id,))[0]


# PostgreSQL 上，主节点迁移（加列）之后，一直在运行的那个实例上读整行的查询会失败一两次再恢复
# （预编译的语句失效，见 scenario_pg_rolling.py）。受影响的是控制台和管理后台的请求，失败在读的那一步，
# 什么都还没有写。所以对那个实例的请求在 PostgreSQL 上重试几次，并记下重试过哪些；SQLite 上不重试。
stale_retries = []


def tolerant(call, what):
    result = call()
    attempts = 0
    while PG_DSN and not result.ok and attempts < 4:
        attempts += 1
        result = call()
    if attempts:
        stale_retries.append("%s（重试 %d 次）" % (what, attempts))
    return result


# ---------------------------------------------------------------- A
print("== A. v0.1.49 建库")
old = Server(OLD, RUN, 39221, master=True, name="a-old-master").start()
try:
    check(old.call("GET", "/api/status").ok, "旧版本的实例在运行")
    root = old.login("root", "12345678").data["access_token"]
    for name in ("owner", "plain"):
        check(old.call("POST", "/api/user/", root, {"username": name, "password": name + "-pass-1"}).ok, "创建用户 " + name)
    owner_login = old.login("owner", "owner-pass-1").data
    owner, owner_id = owner_login["access_token"], owner_login["id"]
    plain_id = old.login("plain", "plain-pass-1").data["id"]
    check(old.call("PUT", "/api/user/", root, {"id": owner_id, "quota": 10 * DOLLAR}).ok, "给 owner 10 美元")
    key = old.call("POST", "/api/token/", owner, {"name": "owner-key", "expired_time": -1, "unlimited_quota": True})
    owner_key = "sk-" + key.data["key"]
    check(old.call("GET", "/v1/models", owner_key).status == 200, "owner 的 API key 可用")
finally:
    old.stop()
check("parent_id" not in columns(RUN, "users") and "sub_user_transfers" not in tables(RUN), "库是 v0.1.49 的表结构：没有新的列和表")
check("top_up_refunds" not in tables(RUN), "也没有退款进度表")
check("sub_user_seats" not in columns(RUN, "group_configs"), "等级配置表没有席位列")

# ---------------------------------------------------------------- B
print("== B. 新版本的非主节点先启动")
follower = Server(NEW, RUN, 39222, master=False, name="b-new-follower").start()
leader = None
try:
    check("parent_id" not in columns(RUN, "users"), "非主节点没有去改表结构")
    check("top_up_refunds" not in tables(RUN), "非主节点没有建退款进度表")
    top_up_columns = set(columns(RUN, "top_ups"))
    login = follower.login("root", "12345678")
    check(login.ok and login.data["sub_user_seats"] == -1 and login.data["parent_id"] == 0, "root 可以登录，席位读出来是 -1", login)
    root = login.data["access_token"]
    owner = follower.login("owner", "owner-pass-1").data["access_token"]
    me = follower.call("GET", "/api/user/self", owner)
    check(me.ok and me.data["sub_user_seats"] == -1 and me.data["sub_user_seat_limit"] == 0 and me.data["quota"] == 10 * DOLLAR,
          "owner 读自己的资料正常，没有席位", me)
    check(follower.call("GET", "/v1/models", owner_key).status == 200, "owner 的 API key 可用")
    for path in ("/api/user/?page=1&pagesize=10", "/api/user/search?keyword=o", "/api/user/%d" % owner_id):
        check(follower.call("GET", path, root).ok, "管理员接口正常：" + path)
    listed = follower.call("GET", "/api/sub-user/", owner)
    check(listed.ok and listed.data["list"] == [] and listed.data["summary"]["seat_limit"] == 0, "成员列表为空、席位为 0", listed)
    for name, result in [
        ("创建成员", follower.call("POST", "/api/sub-user/", owner, {"username": "early", "password": "early-pass-1"})),
        ("划拨", follower.call("POST", "/api/sub-user/quota", owner, {"id": 9, "action": "allocate", "quota": 1})),
        ("成员日志", follower.call("GET", "/api/sub-user/logs", owner)),
    ]:
        check(not result.ok and result.message == NOT_READY, "还不可用：" + name, result)
    tier_response = follower.call("GET", "/api/group-config/", root)
    check(tier_response.ok and "sub_user_seats" not in tier_response.text, "等级配置的响应里没有席位字段")
    # 两个“在加列之前打开的表单”，留到迁移之后再保存。
    stale_user = follower.call("GET", "/api/user/%d" % plain_id, root).data
    stale_tier = [t for t in tier_response.data if t["group_key"] == "Start"][0]
    check(stale_user["sub_user_seats"] == -1, "用户表单里的席位是 -1", stale_user.get("sub_user_seats"))
    # 现有的操作照常。
    form = follower.call("GET", "/api/user/%d" % owner_id, root).data
    form["display_name"] = "Owner B"
    check(follower.call("PUT", "/api/user/", root, form).ok, "管理员原样保存用户表单")
    check(user_row(owner_id)["quota"] == 10 * DOLLAR and user_row(owner_id)["display_name"] == "Owner B", "保存之后余额不变，显示名已改")
    check(follower.call("PUT", "/api/group-config/", root, dict(stale_tier, description="saved before migration")).ok, "管理员保存等级配置")
    check(follower.call("POST", "/api/user/manage", root, {"username": "owner", "action": "disable"}).ok, "禁用 owner")
    check(follower.call("GET", "/v1/models", owner_key).status == 403, "禁用后 API key 被拒")
    check(follower.call("POST", "/api/user/manage", root, {"username": "owner", "action": "enable"}).ok, "启用 owner")
    check(follower.call("GET", "/v1/models", owner_key).status == 200, "启用后 API key 恢复")
    check(follower.call("POST", "/api/user/", root, {"username": "during", "password": "during-pass-1"}).ok, "新建用户正常")
    check(follower.call("POST", "/api/user/manage", root, {"username": "during", "action": "delete"}).ok, "删除用户正常")

    # ------------------------------------------------------------ C
    print("== C. 新版本的主节点启动并迁移，非主节点不重启")
    leader = Server(NEW, RUN, 39223, master=True, name="c-new-master").start()
    migrated_at = time.time()
    check({"parent_id", "sub_user_seats"} <= set(columns(RUN, "users")) and "sub_user_transfers" in tables(RUN), "主节点加了列、建了流水表")
    check("top_up_refunds" in tables(RUN), "主节点建了退款进度表")
    check({c for c in columns(RUN, "top_ups")} == top_up_columns, "充值订单表的列没有变", columns(RUN, "top_ups"))
    seats = {row["group_key"]: row["sub_user_seats"] for row in query(RUN, "SELECT group_key, sub_user_seats FROM group_configs")}
    check(seats == {"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10}, "已有的四个等级写入了默认席位", seats)
    row = user_row(owner_id)
    check(row["parent_id"] == 0 and row["sub_user_seats"] == -1 and row["quota"] == 10 * DOLLAR, "已有用户：主用户、按等级、余额不变",
          {k: row[k] for k in ("parent_id", "sub_user_seats", "quota")})

    # 迁移刚完成，非主节点可能还没有探测到：这时保存迁移之前打开的两个表单。
    stale_user["display_name"] = "Plain stale"
    check(tolerant(lambda: follower.call("PUT", "/api/user/", root, stale_user), "保存用户表单").ok, "保存迁移之前打开的用户表单")
    check(user_row(plain_id)["sub_user_seats"] == -1 and user_row(plain_id)["display_name"] == "Plain stale", "用户的席位仍然是按等级（没有被写成 0）",
          user_row(plain_id)["sub_user_seats"])
    stale_tier["description"] = "saved after migration"
    check(tolerant(lambda: follower.call("PUT", "/api/group-config/", root, stale_tier), "保存等级表单").ok, "保存迁移之前打开的等级表单")
    start_tier = query(RUN, "SELECT sub_user_seats, description FROM group_configs WHERE group_key = 'Start'")[0]
    check(start_tier == {"sub_user_seats": 2, "description": "saved after migration"}, "Start 的默认席位没有被清掉", start_tier)

    # 非主节点最多 5 秒探测一次，不需要重启。
    ready_after = None
    for _ in range(40):
        listed = tolerant(lambda: follower.call("GET", "/api/sub-user/", owner), "成员列表")
        if listed.ok and listed.data["summary"]["seat_limit"] == 2:
            ready_after = time.time() - migrated_at
            break
        time.sleep(0.5)
    check(ready_after is not None, "非主节点没有重启就用上了新的表结构", ready_after)
    print("        （迁移完成后 %.1f 秒）" % (ready_after or -1))
    created = tolerant(lambda: follower.call("POST", "/api/sub-user/", owner, {"username": "alice", "password": "alice-pass-1", "quota": 3 * DOLLAR}), "创建成员")
    check(created.ok, "在非主节点上创建子用户并划拨 3 美元", created)
    alice_id = created.data["id"]
    seen = leader.call("GET", "/api/sub-user/", owner).data
    check([m["username"] for m in seen["list"]] == ["alice"] and seen["summary"]["quota_total"] == 3 * DOLLAR, "主节点上看到同样的成员", seen["summary"])
    alice = leader.login("alice", "alice-pass-1").data["access_token"]
    alice_key = "sk-" + leader.call("POST", "/api/token/", alice, {"name": "alice-key", "expired_time": -1, "unlimited_quota": True}).data["key"]
    check(follower.call("GET", "/v1/models", alice_key).status == 200, "alice 的 API key 在两个实例上都可用")
    check("sub_user_seats" in tolerant(lambda: follower.call("GET", "/api/group-config/", root), "等级配置").text, "就绪之后等级配置的响应里有席位字段")
    if PG_DSN:
        print("        （PostgreSQL：主节点迁移之后，这个实例上重试过的请求：%s）" % ("、".join(stale_retries) or "没有"))
        errors = [line for line in open(follower.log_path, encoding="utf-8", errors="replace").read().splitlines() if "SQLSTATE" in line]
        other = [line[:200] for line in errors if "cached plan must not change result type" not in line]
        check(not other, "非主节点的日志里除了预编译语句失效之外没有别的数据库错误", other[:3])
        check(len(errors) <= 20, "预编译语句失效的报错是个位数到十几条的量级", len(errors))
finally:
    follower.stop()
    if leader:
        leader.stop()

# ---------------------------------------------------------------- D
print("== D. 回滚到 v0.1.49")
old = Server(OLD, RUN, 39224, master=True, name="d-old-master").start()
try:
    check({"parent_id", "sub_user_seats"} <= set(columns(RUN, "users")) and "sub_user_transfers" in tables(RUN), "旧版本启动后新的列和表还在")
    root = old.login("root", "12345678").data["access_token"]
    owner = old.login("owner", "owner-pass-1").data["access_token"]
    check(old.call("GET", "/api/user/self", owner).data["quota"] == 7 * DOLLAR, "owner 的余额是划拨之后的 7 美元")
    alice_login = old.login("alice", "alice-pass-1")
    check(alice_login.ok, "子用户在旧版本上是一个普通账号，可以登录", alice_login)
    check(old.call("GET", "/api/user/self", alice_login.data["access_token"]).data["quota"] == 3 * DOLLAR, "alice 的余额还在")
    check(old.call("GET", "/v1/models", alice_key).status == 200 and old.call("GET", "/v1/models", owner_key).status == 200, "两个 API key 都可用")
    check(old.call("GET", "/api/user/?page=1&pagesize=10", root).ok, "管理员的用户列表正常")
    # 旧版本的后台原样保存一个子用户：归属和席位这两列不受影响。
    form = old.call("GET", "/api/user/%d" % alice_id, root).data
    form["display_name"] = "Alice old"
    check(old.call("PUT", "/api/user/", root, form).ok, "旧版本的后台保存子用户的表单")
    row = user_row(alice_id)
    check(row["parent_id"] == owner_id and row["sub_user_seats"] == -1 and row["quota"] == 3 * DOLLAR and row["display_name"] == "Alice old",
          "子用户的归属、席位、余额都没有变", {k: row[k] for k in ("parent_id", "sub_user_seats", "quota")})
    check(old.call("POST", "/api/user/", root, {"username": "rolled", "password": "rolled-pass-1"}).ok, "旧版本新建用户")
    rolled = query(RUN, "SELECT parent_id, sub_user_seats FROM users WHERE username = 'rolled'")[0]
    check(rolled == {"parent_id": 0, "sub_user_seats": -1}, "旧版本建的用户，新列拿到的是默认值", rolled)
    # 旧版本不认识子用户：这里把 alice 删掉，余额会留在它的行上。
    check(old.call("POST", "/api/user/manage", root, {"username": "alice", "action": "delete"}).ok, "旧版本的后台删除了子用户 alice")
    row = user_row(alice_id)
    check(row["status"] == 3 and row["quota"] == 3 * DOLLAR and row["parent_id"] == owner_id, "alice 已删除，3 美元还在它的行上",
          {k: row[k] for k in ("status", "quota", "parent_id")})
finally:
    old.stop()

# ---------------------------------------------------------------- E
print("== E. 再次升级")
new = Server(NEW, RUN, 39225, master=True, name="e-new-master").start()
try:
    seats = {row["group_key"]: row["sub_user_seats"] for row in query(RUN, "SELECT group_key, sub_user_seats FROM group_configs")}
    check(seats == {"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10}, "默认席位没有被重复写入或改动", seats)
    owner = new.login("owner", "owner-pass-1").data["access_token"]
    listed = new.call("GET", "/api/sub-user/", owner).data
    check(listed["list"] == [] and listed["summary"]["seats_used"] == 0, "成员列表里没有已删除的 alice", listed["summary"])
    check(user_row(alice_id)["quota"] == 0 and user_row(owner_id)["quota"] == 10 * DOLLAR, "alice 留下的 3 美元回到了 owner",
          (user_row(alice_id)["quota"], user_row(owner_id)["quota"]))
    ledger = [(t["username"], t["type"], t["quota"]) for t in new.call("GET", "/api/sub-user/transfers", owner).data["list"]]
    check(ledger == [("deleted", 3, 3 * DOLLAR), ("alice", 1, 3 * DOLLAR)] or
          (len(ledger) == 2 and ledger[0][1:] == (3, 3 * DOLLAR) and ledger[1] == ("alice", 1, 3 * DOLLAR)),
          "流水：划拨 3 美元，删除后收回 3 美元", ledger)
    check(new.call("POST", "/api/sub-user/", owner, {"username": "bob", "password": "bob-pass-01"}).ok, "可以继续创建成员")
finally:
    new.stop()

for name in ("b-new-follower", "c-new-master", "e-new-master", "a-old-master", "d-old-master"):
    log = open(os.path.join(RUN, name + ".log")).read()
    check("panic" not in log.lower(), "%s 的日志里没有 panic" % name)
sys.exit(0 if summary() else 1)
