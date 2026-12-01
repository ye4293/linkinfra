#!/usr/bin/env python3
"""联调一：全新的 SQLite 库，新版本的二进制作为主节点，把子用户的完整流程走一遍。"""
import sys

from harness import Server, check, columns, make_run_dir, new_binary, query, summary, tables

NEW = new_binary()
RUN = make_run_dir("fresh")
DOLLAR = 500000

server = Server(NEW, RUN, 39211, master=True, name="new-master").start()
try:
    print("== 启动和迁移")
    check({"parent_id", "sub_user_seats"} <= set(columns(RUN, "users")), "users 表有 parent_id 和 sub_user_seats")
    check("sub_user_seats" in columns(RUN, "group_configs"), "group_configs 表有 sub_user_seats")
    check("sub_user_transfers" in tables(RUN), "有 sub_user_transfers 表")
    check("top_up_refunds" in tables(RUN), "有 top_up_refunds 表（Checkout 充值的退款进度）")
    seats = {row["group_key"]: row["sub_user_seats"] for row in query(RUN, "SELECT group_key, sub_user_seats FROM group_configs")}
    check(seats == {"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10}, "四个等级的默认席位是 2、3、6、10", seats)
    check(len(query(RUN, "SELECT * FROM options WHERE key = 'MigratedSubUserSeatsV1'")) == 1, "默认席位的迁移标记已写入")

    print("== 准备账号")
    login = server.login("root", "12345678")
    check(login.ok, "root 登录", login)
    root = login.data["access_token"]
    check(login.data.get("parent_id") == 0, "登录响应里 root 的 parent_id 是 0", login.data)
    created = server.call("POST", "/api/user/", root, {"username": "owner", "password": "owner-pass-1", "display_name": "Owner"})
    check(created.ok, "管理员创建主用户 owner", created)
    owner_login = server.login("owner", "owner-pass-1")
    owner = owner_login.data["access_token"]
    owner_id = owner_login.data["id"]
    saved = server.call("PUT", "/api/user/", root, {"id": owner_id, "quota": 10 * DOLLAR})
    check(saved.ok, "管理员给 owner 10 美元余额", saved)
    self_view = server.call("GET", "/api/user/self", owner).data
    check(self_view["group"] == "Start" and self_view["sub_user_seat_limit"] == 2 and self_view["sub_user_seats"] == -1,
          "owner 在 Start 等级，生效的席位是 2（没有单独设置）", {k: self_view.get(k) for k in ("group", "sub_user_seats", "sub_user_seat_limit")})

    print("== 创建子用户")
    listed = server.call("GET", "/api/sub-user/", owner)
    check(listed.ok and listed.data["summary"] == {"seat_limit": 2, "seats_used": 0, "quota_total": 0} and listed.data["list"] == [],
          "成员列表为空，席位 0/2", listed)
    alice = server.call("POST", "/api/sub-user/", owner, {"username": "alice", "password": "alice-pass-1", "quota": 2 * DOLLAR})
    check(alice.ok and alice.data["quota"] == 2 * DOLLAR, "创建 alice 并同时划拨 2 美元", alice)
    alice_id = alice.data["id"]
    bob = server.call("POST", "/api/sub-user/", owner, {"username": "bob", "password": "bob-pass-01", "display_name": "Bob"})
    check(bob.ok and bob.data["quota"] == 0, "创建 bob，余额为 0", bob)
    bob_id = bob.data["id"]
    full = server.call("POST", "/api/sub-user/", owner, {"username": "carol", "password": "carol-pass-1"})
    check(not full.ok and full.message == "All seats are in use.", "第三个被拒绝：席位已满", full)
    dup = server.call("POST", "/api/sub-user/", owner, {"username": "root", "password": "whatever-1"})
    check(not dup.ok, "用户名与已有账号重复被拒绝", dup)
    row = query(RUN, "SELECT parent_id, quota, gift_quota, role, aff_code, \"group\" FROM users WHERE id = ?", (alice_id,))[0]
    check(row == {"parent_id": owner_id, "quota": 2 * DOLLAR, "gift_quota": 0, "role": 1, "aff_code": None, "group": "Start"},
          "库里 alice 的归属、余额、角色正确，没有赠额和邀请码", row)
    check(query(RUN, "SELECT quota FROM users WHERE id = ?", (owner_id,))[0]["quota"] == 8 * DOLLAR, "owner 的余额减了 2 美元")

    print("== 子用户自己")
    alice_login = server.login("alice", "alice-pass-1")
    check(alice_login.ok and alice_login.data["parent_id"] == owner_id, "alice 可以登录，登录响应里带着主用户的 id", alice_login)
    alice_token = alice_login.data["access_token"]
    alice_self = server.call("GET", "/api/user/self", alice_token).data
    check(alice_self["parent_id"] == owner_id and alice_self["sub_user_seat_limit"] == 0 and alice_self["aff_code"] == "",
          "alice 的资料：有主用户、没有席位、没有邀请码", {k: alice_self.get(k) for k in ("parent_id", "sub_user_seat_limit", "aff_code")})
    key = server.call("POST", "/api/token/", alice_token, {"name": "alice-key", "expired_time": -1, "unlimited_quota": True})
    check(key.ok, "alice 创建 API key", key)
    api_key = "sk-" + key.data["key"]
    check(server.call("GET", "/v1/models", api_key).status == 200, "alice 的 API key 可以通过转发接口的鉴权")
    for name, method, path, body in [
        ("成员列表", "GET", "/api/sub-user/", None),
        ("创建成员", "POST", "/api/sub-user/", {"username": "nested", "password": "nested-pass"}),
        ("兑换码", "POST", "/api/user/topup", {"key": "x"}),
        ("Stripe 充值", "POST", "/api/user/stripe/pay", {"amount": 10}),
        ("充值下单", "POST", "/api/charge/create_order", {"charge_id": 1}),
        ("邀请码", "GET", "/api/user/aff", None),
        ("注销自己", "DELETE", "/api/user/self", None),
    ]:
        result = server.call(method, path, alice_token, body)
        check(result.status == 403, "alice 不能调用：" + name, result)
    check(server.call("GET", "/api/log/self?page=1&pagesize=10", alice_token).ok, "alice 可以看自己的日志")

    print("== 划拨、回收和流水")
    moved = server.call("POST", "/api/sub-user/quota", owner, {"id": bob_id, "action": "allocate", "quota": DOLLAR})
    check(moved.ok and moved.data["owner_quota"] == 7 * DOLLAR and moved.data["member"]["quota"] == DOLLAR, "给 bob 划拨 1 美元", moved)
    moved = server.call("POST", "/api/sub-user/quota", owner, {"id": alice_id, "action": "reclaim", "all": True})
    check(moved.ok and moved.data["quota"] == 2 * DOLLAR and moved.data["owner_quota"] == 9 * DOLLAR, "从 alice 全部收回 2 美元", moved)
    too_much = server.call("POST", "/api/sub-user/quota", owner, {"id": bob_id, "action": "allocate", "quota": 100 * DOLLAR})
    check(not too_much.ok and too_much.message == "Your balance is not enough.", "余额不够时划拨被拒绝", too_much)
    foreign = server.call("POST", "/api/sub-user/quota", owner, {"id": 1, "action": "allocate", "quota": 1})
    check(not foreign.ok and foreign.message == "Member not found.", "不能给不是自己成员的账号（root）划拨", foreign)
    transfers = server.call("GET", "/api/sub-user/transfers", owner)
    summary_rows = [(t["username"], t["type"], t["quota"]) for t in transfers.data["list"]]
    check(summary_rows == [("alice", 2, 2 * DOLLAR), ("bob", 1, DOLLAR), ("alice", 1, 2 * DOLLAR)], "流水三条，新的在前", summary_rows)
    logs = server.call("GET", "/api/sub-user/logs?pagesize=50", owner)
    member_ids = {log["user_id"] for log in logs.data["list"]}
    check(logs.ok and member_ids and member_ids <= {alice_id, bob_id}, "成员日志里只有自己成员的记录", member_ids)
    check(server.call("GET", "/api/sub-user/logs?user_id=1", owner).message == "Member not found.", "不能查不是自己成员的日志")
    check(server.call("GET", "/api/sub-user/logs/stat", owner).data == {"quota": 0}, "消耗合计为 0（没有调用过）")

    print("== 启用、禁用和重置密码")
    disabled = server.call("POST", "/api/sub-user/manage", owner, {"id": alice_id, "action": "disable"})
    check(disabled.ok and disabled.data["status"] == 2, "禁用 alice", disabled)
    check(server.call("GET", "/v1/models", api_key).status == 403, "禁用后 alice 的 API key 立即被拒")
    check(not server.call("GET", "/api/user/self", alice_token).ok, "禁用后 alice 的控制台被拒")
    check(not server.login("alice", "alice-pass-1").ok, "禁用后 alice 不能登录")
    check(server.call("POST", "/api/sub-user/manage", owner, {"id": alice_id, "action": "enable"}).ok, "启用 alice")
    check(server.call("GET", "/v1/models", api_key).status == 200, "启用后 alice 的 API key 恢复")
    reset = server.call("PUT", "/api/sub-user/", owner, {"id": alice_id, "password": "alice-new-pass"})
    check(reset.ok, "重置 alice 的密码", reset)
    check(not server.call("GET", "/api/user/self", alice_token).ok, "重置密码后旧的控制台登录失效")
    alice_new_login = server.login("alice", "alice-new-pass")
    check(not server.login("alice", "alice-pass-1").ok and alice_new_login.ok, "只有新密码能登录")
    alice_new_token = alice_new_login.data["access_token"]
    check(server.call("GET", "/v1/models", api_key).status == 200, "重置密码不影响 API key")

    print("== 主用户被禁用")
    check(server.call("POST", "/api/user/manage", root, {"username": "owner", "action": "disable"}).ok, "管理员禁用 owner")
    check(server.call("GET", "/v1/models", api_key).status == 403, "主用户被禁用后，子用户的 API key 被拒")
    check(not server.login("alice", "alice-new-pass").ok, "主用户被禁用后，子用户不能登录")
    check(server.call("POST", "/api/user/manage", root, {"username": "owner", "action": "enable"}).ok, "管理员恢复 owner")
    check(server.call("GET", "/v1/models", api_key).status == 200, "主用户恢复后，子用户的 API key 恢复")

    print("== 管理员：席位")
    saved = server.call("PUT", "/api/user/", root, {"id": owner_id, "sub_user_seats": 3})
    check(saved.ok, "管理员给 owner 单独设置 3 个席位", saved)
    check(server.call("GET", "/api/sub-user/", owner).data["summary"]["seat_limit"] == 3, "owner 的席位变成 3")
    carol = server.call("POST", "/api/sub-user/", owner, {"username": "carol", "password": "carol-pass-1"})
    check(carol.ok, "现在可以创建第三个成员 carol", carol)
    carol_id = carol.data["id"]
    form = server.call("GET", "/api/user/%d" % owner_id, root).data
    form["parent_id"] = 1
    check(server.call("PUT", "/api/user/", root, form).ok, "管理员原样保存 owner 的表单（混进一个 parent_id）")
    row = query(RUN, "SELECT parent_id, sub_user_seats, quota FROM users WHERE id = ?", (owner_id,))[0]
    check(row == {"parent_id": 0, "sub_user_seats": 3, "quota": 9 * DOLLAR}, "parent_id 没有被改，席位和余额不变", row)
    tiers = {t["group_key"]: t for t in server.call("GET", "/api/group-config/", root).data}
    start = tiers["Start"]
    check(start["sub_user_seats"] == 2, "等级配置接口返回 Start 的席位 2", start)
    start["sub_user_seats"] = 4
    check(server.call("PUT", "/api/group-config/", root, start).ok, "管理员把 Start 的席位改成 4")
    server.call("POST", "/api/user/", root, {"username": "plain", "password": "plain-pass-1"})
    plain = server.login("plain", "plain-pass-1").data["access_token"]
    check(server.call("GET", "/api/sub-user/", plain).data["summary"]["seat_limit"] == 4, "没有单独设置的账号按等级有 4 个席位")
    check(server.call("GET", "/api/sub-user/", owner).data["summary"]["seat_limit"] == 3, "单独设置过的 owner 仍然是 3")

    print("== 管理员：按差额改余额")
    plain_id = query(RUN, "SELECT id FROM users WHERE username = 'plain'")[0]["id"]

    def plain_quota():
        return query(RUN, "SELECT quota FROM users WHERE id = ?", (plain_id,))[0]["quota"]

    added = server.call("PUT", "/api/user/", root, {"id": plain_id, "quota_delta": 4 * DOLLAR})
    check(added.ok and added.data == {"quota": 4 * DOLLAR, "quota_delta": 4 * DOLLAR} and plain_quota() == 4 * DOLLAR, "给 plain 加 4 美元", added)
    # 同时带着最终值和差额（后台表单的提交方式）：用的是差额。
    zeroed = server.call("PUT", "/api/user/", root, {"id": plain_id, "quota": 0, "quota_delta": -4 * DOLLAR})
    check(zeroed.ok and zeroed.data == {"quota": 0, "quota_delta": -4 * DOLLAR} and plain_quota() == 0, "把 plain 的余额改成 0，生效", zeroed)
    floor = server.call("PUT", "/api/user/", root, {"id": plain_id, "quota_delta": -DOLLAR})
    check(floor.ok and floor.data == {"quota": 0, "quota_delta": 0} and plain_quota() == 0, "余额是 0 时再扣：不会变成负数", floor)
    bad = server.call("PUT", "/api/user/", root, {"id": plain_id, "display_name": "Should not be saved", "quota_delta": 1.5})
    check(not bad.ok and query(RUN, "SELECT display_name FROM users WHERE id = ?", (plain_id,))[0]["display_name"] != "Should not be saved",
          "差额不是整数时整个请求不处理", bad)
    adjusted = [row["content"] for row in query(RUN, "SELECT content FROM logs WHERE user_id = ? AND content LIKE 'Admin adjusted user quota%' ORDER BY id", (plain_id,))]
    check(len(adjusted) == 2 and adjusted[0].startswith("Admin adjusted user quota by +") and adjusted[1].startswith("Admin adjusted user quota by -"),
          "两次实际发生的调整各有一条日志，没有改动的那次不写", adjusted)

    print("== 管理员：删除和提升")
    for name, result in [
        ("删除还有成员的 owner", server.call("POST", "/api/user/manage", root, {"username": "owner", "action": "delete"})),
        ("批量删除里有子用户", server.call("POST", "/api/user/batchdelete", root, {"ids": [alice_id]})),
        ("把子用户提升为管理员", server.call("POST", "/api/user/manage", root, {"username": "alice", "action": "promote"})),
    ]:
        check(not result.ok, "被拒绝：" + name, result)
    removed = server.call("POST", "/api/user/manage", root, {"username": "bob", "action": "delete"})
    check(removed.ok, "管理员删除 bob（余额 1 美元）", removed)
    check(query(RUN, "SELECT quota FROM users WHERE id = ?", (owner_id,))[0]["quota"] == 10 * DOLLAR, "bob 的余额回到了 owner")
    check(query(RUN, "SELECT quota, status FROM users WHERE id = ?", (bob_id,))[0] == {"quota": 0, "status": 3}, "bob 已删除，余额为 0")
    newest = server.call("GET", "/api/sub-user/transfers", owner).data["list"][0]
    check((newest["username"], newest["type"], newest["quota"], newest["operator_id"]) == ("bob", 3, DOLLAR, 0), "流水里记着从已删除的 bob 收回 1 美元", newest)
    listed = server.call("GET", "/api/sub-user/", owner).data
    check([m["username"] for m in listed["list"]] == ["carol", "alice"] and listed["summary"]["seats_used"] == 2, "列表里不再有 bob，席位空出", listed["summary"])

    print("== 欠款清算")
    check(server.call("PUT", "/api/user/", root, {"id": carol_id, "quota": -3 * DOLLAR}).ok, "把 carol 的余额改成 -3 美元（模拟收回之后才结算的用量）")
    listed = server.call("GET", "/api/sub-user/", owner).data
    check(query(RUN, "SELECT quota FROM users WHERE id = ?", (carol_id,))[0]["quota"] == 0, "打开成员列表后 carol 的欠款被清算")
    check(query(RUN, "SELECT quota FROM users WHERE id = ?", (owner_id,))[0]["quota"] == 7 * DOLLAR, "欠款记到 owner 头上")

    print("== 主用户删除成员")
    HALF = DOLLAR // 2
    check(server.call("POST", "/api/sub-user/quota", owner, {"id": carol_id, "action": "allocate", "quota": 3 * HALF}).ok, "给 carol 划拨 1.5 美元")
    carol_login = server.login("carol", "carol-pass-1").data
    carol_token = carol_login["access_token"]
    carol_key = "sk-" + server.call("POST", "/api/token/", carol_token, {"name": "carol-key", "expired_time": -1, "unlimited_quota": True}).data["key"]
    check(server.call("GET", "/v1/models", carol_key).status == 200, "carol 的 API key 可用")
    check(server.call("POST", "/api/sub-user/manage", alice_new_token, {"id": carol_id, "action": "delete"}).status == 403, "成员不能删除别的成员")
    removed = server.call("POST", "/api/sub-user/manage", owner, {"id": carol_id, "action": "delete"})
    check(removed.ok and removed.data["returned"] == 3 * HALF and removed.data["owner_quota"] == 7 * DOLLAR
          and removed.data["member"]["username"] == "carol", "主用户删除 carol：1.5 美元回到主用户", removed)
    row = query(RUN, "SELECT username, status, quota, password, email, access_token, parent_id FROM users WHERE id = ?", (carol_id,))[0]
    check(row["status"] == 3 and row["username"].startswith("deleted_") and row["quota"] == 0 and row["parent_id"] == owner_id,
          "库里：行还在，状态是已删除，余额为 0，归属不变", {k: row[k] for k in ("username", "status", "quota", "parent_id")})
    check(row["password"] == "" and row["email"] == "" and len(row["access_token"]) == 32 and row["access_token"] != carol_token,
          "库里：密码和邮箱清掉了，access token 换成了新的")
    check(not server.login("carol", "carol-pass-1").ok, "删除后 carol 不能登录")
    check(not server.call("GET", "/api/user/self", carol_token).ok, "删除后 carol 的控制台登录失效")
    check(server.call("GET", "/v1/models", carol_key).status == 403, "删除后 carol 的 API key 立即被拒")
    listed = server.call("GET", "/api/sub-user/", owner).data
    check([m["username"] for m in listed["list"]] == ["alice"] and listed["summary"]["seats_used"] == 1, "列表里只剩 alice，席位空出", listed["summary"])
    newest = server.call("GET", "/api/sub-user/transfers", owner).data["list"][0]
    check((newest["username"], newest["type"], newest["quota"]) == ("carol", 3, 3 * HALF), "流水里记着从已删除的 carol 收回 1.5 美元", newest)
    again = server.call("POST", "/api/sub-user/manage", owner, {"id": carol_id, "action": "delete"})
    check(not again.ok and again.message == "Member not found.", "已经删除的不能再删", again)
    check(server.call("GET", "/api/sub-user/logs?user_id=%d" % carol_id, owner).ok, "主用户仍然可以查已删除成员的日志")
    recreated = server.call("POST", "/api/sub-user/", owner, {"username": "carol", "password": "carol-pass-2"})
    check(recreated.ok and recreated.data["id"] != carol_id and recreated.data["quota"] == 0, "同一个用户名可以再建，是一个新的账号", recreated)
    check(not server.login("carol", "carol-pass-1").ok and server.login("carol", "carol-pass-2").ok, "旧密码登不上新账号")
    check(server.call("GET", "/api/user/self", owner).data["sub_user_seats_used"] == 2, "个人资料里已用的席位是 2")

    print("== 管理员的旧表单不能撤销主用户的操作")
    # 后台的用户表单把读到的整个对象带回来保存，其中有状态和 access token。表单打开之后主用户对这个成员
    # 做了禁用、重置密码或者删除，管理员再保存：带回来的旧值不能把这三件事撤销。
    dora_id = server.call("POST", "/api/sub-user/", owner, {"username": "dora", "password": "dora-pass-1"}).data["id"]
    CHANGED = "This team member was changed after this page was loaded. Reload the page and try again."
    REMOVED = "This team member has been removed and can no longer be changed."

    def stale_save(change):
        form = server.call("GET", "/api/user/%d" % dora_id, root).data
        change()
        form["display_name"] = "Saved by admin"
        return server.call("PUT", "/api/user/", root, form)

    def dora_row():
        return query(RUN, "SELECT username, status, access_token, display_name FROM users WHERE id = ?", (dora_id,))[0]

    saved = stale_save(lambda: server.call("POST", "/api/sub-user/manage", owner, {"id": dora_id, "action": "disable"}))
    check(not saved.ok and saved.message == CHANGED and dora_row()["status"] == 2, "主用户禁用成员之后，管理员保存旧表单被拒绝，成员仍然是禁用的", saved)
    check(not server.login("dora", "dora-pass-1").ok, "被禁用的成员不能登录")
    check(server.call("POST", "/api/sub-user/manage", owner, {"id": dora_id, "action": "enable"}).ok, "主用户重新启用它")
    old_token = dora_row()["access_token"]
    saved = stale_save(lambda: server.call("PUT", "/api/sub-user/", owner, {"id": dora_id, "password": "dora-pass-2"}))
    check(not saved.ok and saved.message == CHANGED and dora_row()["access_token"] != old_token,
          "主用户重置密码之后，管理员保存旧表单被拒绝，作废的 access token 没有被写回去", saved)
    check(not server.call("GET", "/api/user/self", old_token).ok, "旧的 access token 不能用")
    fine = stale_save(lambda: None)
    check(fine.ok and dora_row()["display_name"] == "Saved by admin", "没有人动过它的时候，管理员照常保存", fine)
    saved = stale_save(lambda: server.call("POST", "/api/sub-user/manage", owner, {"id": dora_id, "action": "delete"}))
    row = dora_row()
    check(not saved.ok and saved.message == REMOVED and row["status"] == 3 and row["username"].startswith("deleted_"),
          "主用户删除成员之后，管理员保存旧表单被拒绝，成员没有复活", saved)
    revived = server.call("POST", "/api/user/manage", root, {"username": row["username"], "action": "enable"})
    check(not revived.ok and revived.message == REMOVED and dora_row()["status"] == 3, "已删除的成员不能用启用把它放回来", revived)
    check(server.call("GET", "/api/user/self", owner).data["sub_user_seats_used"] == 2, "已用的席位还是 2")

    print("== Stripe webhook：退款事件")
    # 真实的 Stripe 退款要向 Stripe 查订单号，本地没有可用的密钥，所以这里只验证不需要查询的部分：
    # 路由接上了、验签生效、不处理的事件不动数据。扣回的规则在单元测试里（model/topup_refund_test.go）。
    SECRET = "whsec_e2e_local_only"
    check(server.call("PUT", "/api/option/", root, {"key": "StripeWebhookSecret", "value": SECRET}).ok, "设置 webhook 的签名密钥（只在这个临时库里）")

    def refund_event(charge):
        base = {"id": "ch_e2e", "object": "charge", "status": "succeeded", "currency": "usd", "amount": 1000, "amount_refunded": 1000, "refunded": True}
        base.update(charge)
        return {"id": "evt_e2e", "object": "event", "api_version": "2024-04-10", "type": "charge.refunded", "data": {"object": base}}

    before = query(RUN, "SELECT id, quota, topup_quota FROM users ORDER BY id")
    check(server.stripe_webhook(refund_event({"payment_intent": None}), "whsec_wrong") == 400, "签名不对的退款事件被拒绝（400）")
    check(server.stripe_webhook(refund_event({"payment_intent": None}), SECRET) == 200, "没有 payment_intent 的退款事件：200，不处理")
    check(server.stripe_webhook(refund_event({"payment_intent": "pi_e2e", "amount_refunded": 0, "refunded": False}), SECRET) == 200, "退款金额是 0 的事件：200，不处理")
    # 带 payment_intent、金额也正常的事件会去请求 Stripe 的接口查订单号。这个脚本不向外部服务发请求，
    # 所以不发这样的事件；“查不了订单号时回 503”在 controller/topup_stripe_refund_test.go 里测。
    check(query(RUN, "SELECT id, quota, topup_quota FROM users ORDER BY id") == before, "这几个事件都没有动任何余额")
    check(query(RUN, "SELECT COUNT(*) AS n FROM top_up_refunds")[0]["n"] == 0, "没有留下退款进度")

    print("== 最后核对")
    family = query(RUN, "SELECT COALESCE(SUM(quota), 0) AS total FROM users WHERE id = ? OR parent_id = ?", (owner_id, owner_id))[0]["total"]
    check(family == 7 * DOLLAR, "一家的余额合计是 10 - 3 = 7 美元", family)
    ledger = query(RUN, "SELECT type, COUNT(*) AS n, SUM(quota) AS total FROM sub_user_transfers WHERE parent_id = ? GROUP BY type ORDER BY type", (owner_id,))
    check(ledger == [{"type": 1, "n": 3, "total": 9 * HALF}, {"type": 2, "n": 1, "total": 2 * DOLLAR},
                     {"type": 3, "n": 2, "total": 5 * HALF}, {"type": 4, "n": 1, "total": 3 * DOLLAR}], "流水按类型的合计正确", ledger)
finally:
    server.stop()

log = open(server.log_path).read()
check("panic" not in log.lower(), "服务日志里没有 panic")
sys.exit(0 if summary() else 1)
