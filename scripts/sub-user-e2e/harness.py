#!/usr/bin/env python3
"""子用户功能的本地联调和滚动发布演练用的小工具：起停真实的二进制、发 HTTP 请求、只读地查 SQLite 库。

每次运行都在一个新建的临时目录里用全新的 SQLite 库，不连接任何已有的数据库。

用法（在仓库根目录）：

    go build -o /tmp/one-api-new .
    ONE_API_NEW=/tmp/one-api-new python3 scripts/sub-user-e2e/scenario_fresh.py

    # 滚动发布演练还需要上一个版本的二进制：
    git archive -o /tmp/prev.tar v0.1.49 && mkdir -p /tmp/prev-src && tar -xf /tmp/prev.tar -C /tmp/prev-src
    (cd /tmp/prev-src && go build -o /tmp/one-api-prev .)
    ONE_API_NEW=/tmp/one-api-new ONE_API_OLD=/tmp/one-api-prev python3 scripts/sub-user-e2e/scenario_rollout.py

脚本结束时打印通过和失败的项数，有失败时退出码是 1。临时目录的位置会打印出来，里面有各个实例的日志。
"""
import hashlib
import hmac
import json
import os
import signal
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


def _binary(variable):
    path = os.environ.get(variable, "")
    if not path or not os.path.isfile(path):
        sys.exit("请用环境变量 %s 指定要运行的二进制（见 harness.py 开头的用法）" % variable)
    return os.path.abspath(path)


def new_binary():
    return _binary("ONE_API_NEW")


def old_binary():
    return _binary("ONE_API_OLD")


def make_run_dir(name):
    """新建一个临时目录作为这次运行的工作目录（库文件和日志都在里面）。"""
    path = tempfile.mkdtemp(prefix="sub-user-e2e-%s-" % name)
    print("运行目录：" + path)
    return path

_checks = {"passed": 0, "failed": []}


def check(condition, what, detail=""):
    if condition:
        _checks["passed"] += 1
        print("  ok    " + what)
    else:
        _checks["failed"].append(what)
        print("  FAIL  " + what + ("  <- " + str(detail)[:400] if detail != "" else ""))


def summary():
    print("\n通过 %d 项，失败 %d 项" % (_checks["passed"], len(_checks["failed"])))
    for what in _checks["failed"]:
        print("  FAIL  " + what)
    return not _checks["failed"]


class Server:
    """一个运行中的实例。"""

    def __init__(self, binary, run_dir, port, master, name):
        self.binary, self.run_dir, self.port, self.master, self.name = binary, run_dir, port, master, name
        self.base = "http://127.0.0.1:%d" % port
        self.process = None
        self.log_path = os.path.join(run_dir, "%s.log" % name)

    def start(self):
        os.makedirs(self.run_dir, exist_ok=True)
        env = {
            "PATH": os.environ.get("PATH", ""),
            "HOME": os.environ.get("HOME", ""),
            "SQLITE_PATH": os.path.join(self.run_dir, "one-api.db"),
            "PORT": str(self.port),
            "GIN_MODE": "release",
            "SESSION_SECRET": "e2e-session-secret",
        }
        if self.master:
            env["NODE_TYPE"] = "master"
        log = open(self.log_path, "w")
        # 每个实例有自己的日志目录，都在临时目录里。
        self.process = subprocess.Popen(
            [self.binary, "--log-dir", os.path.join(self.run_dir, "logs-" + self.name)],
            cwd=self.run_dir, env=env, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.time() + 60
        while time.time() < deadline:
            if self.process.poll() is not None:
                raise RuntimeError("%s exited early, see %s" % (self.name, self.log_path))
            try:
                with urllib.request.urlopen(self.base + "/api/status", timeout=2) as response:
                    if response.status == 200:
                        return self
            except Exception:
                time.sleep(0.3)
        raise RuntimeError("%s did not become ready, see %s" % (self.name, self.log_path))

    def stop(self):
        if self.process and self.process.poll() is None:
            self.process.send_signal(signal.SIGTERM)
            try:
                self.process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()
        self.process = None

    def call(self, method, path, token=None, body=None, raw_token=False):
        data = None
        headers = {}
        if body is not None:
            data = body.encode() if isinstance(body, str) else json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        if token:
            headers["Authorization"] = token if raw_token else "Bearer " + token
        request = urllib.request.Request(self.base + path, data=data, method=method, headers=headers)
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                status, text = response.status, response.read().decode()
        except urllib.error.HTTPError as error:
            status, text = error.code, error.read().decode()
        try:
            parsed = json.loads(text)
        except ValueError:
            parsed = {}
        return Result(status, text, parsed)

    def stripe_webhook(self, event, secret):
        """把一个事件按 Stripe 的方式签名后发给 /api/stripe/webhook，返回 HTTP 状态码。"""
        payload = json.dumps(event).encode()
        timestamp = str(int(time.time()))
        signature = hmac.new(secret.encode(), timestamp.encode() + b"." + payload, hashlib.sha256).hexdigest()
        request = urllib.request.Request(self.base + "/api/stripe/webhook", data=payload, method="POST", headers={
            "Content-Type": "application/json", "Stripe-Signature": "t=%s,v1=%s" % (timestamp, signature)})
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                return response.status
        except urllib.error.HTTPError as error:
            return error.code

    def login(self, username, password):
        result = self.call("POST", "/api/user/login", body={"username": username, "password": password})
        return result


class Result:
    def __init__(self, status, text, parsed):
        self.status, self.text, self.json = status, text, parsed if isinstance(parsed, dict) else {}

    @property
    def ok(self):
        return bool(self.json.get("success"))

    @property
    def data(self):
        return self.json.get("data")

    @property
    def message(self):
        return self.json.get("message", "")

    def __repr__(self):
        return "<%d %s>" % (self.status, self.text[:300])


def query(run_dir, sql, args=()):
    """只读地查库，返回行的列表（每行是一个 dict）。"""
    path = os.path.join(run_dir, "one-api.db")
    connection = sqlite3.connect("file:%s?mode=ro" % path, uri=True, timeout=10)
    connection.row_factory = sqlite3.Row
    try:
        return [dict(row) for row in connection.execute(sql, args).fetchall()]
    finally:
        connection.close()


def columns(run_dir, table):
    return [row["name"] for row in query(run_dir, "PRAGMA table_info(%s)" % table)]


def tables(run_dir):
    return [row["name"] for row in query(run_dir, "SELECT name FROM sqlite_master WHERE type = 'table'")]
