// 本地验证用：起一个真正的 PostgreSQL（npm 包 embedded-postgres 自带的二进制），
//   - 后端的二进制用 SQL_DSN 连它，可以同时连多个实例、每个实例多个连接；
//   - 另开一个只在本机用的 HTTP 接口，联调脚本用它查库、核对结果。
// 数据目录是每次新建的临时目录（位置在就绪时打印出来），所以每次启动都是一个空库。
// 数据库的密码和查询接口的令牌每次启动随机生成，只出现在就绪时打印的两行里：查询接口能执行任意 SQL，
// 而这个库的用户是超级用户（能让 PostgreSQL 在本机执行命令），所以不能让本机上随便一个网页就能调它。
// 退出时只停掉 PostgreSQL，不删数据目录（和 harness.py 的运行目录一样留在系统临时目录里）。
// 只用虚构数据，不访问任何外部数据库或服务。
//
// 准备（一次，在仓库外找个目录。版本选和线上相同的大版本，写这个脚本时线上是 16.13）：
//   mkdir -p /tmp/pg16 && cd /tmp/pg16 && npm init -y && npm install embedded-postgres@16.13.0-beta.17
// 运行（一直运行，Ctrl+C 或 SIGTERM 时停掉）：
//   node scripts/sub-user-e2e/pg-server.mjs /tmp/pg16 [PG 端口，默认 39351] [查询接口端口，默认 39352]
// 就绪时打印一行 ready 和要设置的两个环境变量（用法见 harness.py 开头）。
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const installDir = path.resolve(process.argv[2] || process.cwd());
const pgPort = Number(process.argv[3] || 39351);
const queryPort = Number(process.argv[4] || 39352);
const PASSWORD = crypto.randomBytes(18).toString('base64url');
const QUERY_PATH = '/q/' + crypto.randomBytes(24).toString('base64url');

const require = createRequire(path.join(installDir, 'package.json'));
let entry;
try {
  entry = require.resolve('embedded-postgres');
} catch {
  console.error('在 ' + installDir + ' 里找不到 embedded-postgres，见本文件开头的准备步骤');
  process.exit(2);
}
const { default: EmbeddedPostgres } = await import(pathToFileURL(entry).href);
const pgModule = createRequire(entry)('pg');
// bigint 和整数形式的 numeric（COUNT、SUM 的结果）按数字返回，方便和脚本里的整数比较。
pgModule.types.setTypeParser(20, (value) => Number(value));
pgModule.types.setTypeParser(1700, (value) => (/^-?\d{1,15}$/.test(value) ? Number(value) : value));

const dataRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'sub-user-e2e-pg-'));
const serverLog = [];
const postgres = new EmbeddedPostgres({
  databaseDir: path.join(dataRoot, 'db'),
  user: 'postgres',
  password: PASSWORD,
  port: pgPort,
  persistent: true,
  // 每个后端实例的连接池默认可以开很多连接，这里放宽上限，免得联调因为连接数失败。
  postgresFlags: ['-c', 'max_connections=400', '-c', 'listen_addresses=127.0.0.1'],
  onLog: (message) => serverLog.push(String(message)),
  onError: (message) => serverLog.push(String(message))
});
await postgres.initialise();
await postgres.start();

const client = postgres.getPgClient();
await client.connect();

// 查询接口只给本机的联调脚本用。三道检查，任何一道不过都不执行：
//   - 路径里要带启动时随机生成的令牌（不知道令牌的进程和网页调不了）；
//   - 不接受带 Origin 的请求，Host 必须是本机这个端口（浏览器里的网页发来的跨站请求、DNS 重绑定）；
//   - 请求体必须声明为 JSON（浏览器要先发预检才能发这样的跨站请求，而这里不回应预检）。
function refusal(request) {
  const supplied = Buffer.from(String(request.url || ''));
  const expected = Buffer.from(QUERY_PATH);
  if (request.method !== 'POST' || supplied.length !== expected.length || !crypto.timingSafeEqual(supplied, expected)) {
    return [404, 'not found'];
  }
  const host = String(request.headers.host || '');
  if (request.headers.origin !== undefined || (host !== `127.0.0.1:${queryPort}` && host !== `localhost:${queryPort}`)) {
    return [403, 'this endpoint only serves local scripts'];
  }
  if (!/^application\/json\s*(;|$)/i.test(String(request.headers['content-type'] || ''))) {
    return [415, 'the body must be sent as application/json'];
  }
  return null;
}

const queryServer = http.createServer((request, response) => {
  const refused = refusal(request);
  if (refused) {
    request.resume();
    response.writeHead(refused[0], { 'Content-Type': 'application/json' });
    response.end(JSON.stringify({ error: refused[1] }));
    return;
  }
  let body = '';
  request.on('data', (chunk) => (body += chunk));
  request.on('end', async () => {
    try {
      const { sql, args } = JSON.parse(body || '{}');
      const result = await client.query(sql, args || []);
      response.writeHead(200, { 'Content-Type': 'application/json' });
      response.end(JSON.stringify({ rows: result.rows || [] }));
    } catch (error) {
      response.writeHead(500, { 'Content-Type': 'application/json' });
      response.end(JSON.stringify({ error: String(error && error.message ? error.message : error) }));
    }
  });
});
queryServer.listen(queryPort, '127.0.0.1', async () => {
  const version = (await client.query('SHOW server_version')).rows[0].server_version;
  console.log(`ready: PostgreSQL ${version} on 127.0.0.1:${pgPort}，数据目录 ${dataRoot}`);
  console.log(`E2E_PG_DSN='postgres://postgres:${PASSWORD}@127.0.0.1:${pgPort}/postgres?sslmode=disable'`);
  console.log(`E2E_PG_QUERY='http://127.0.0.1:${queryPort}${QUERY_PATH}'`);
});

let stopping = false;
async function shutdown() {
  if (stopping) return;
  stopping = true;
  queryServer.close();
  try {
    await client.end();
  } catch {
    /* 已经断开 */
  }
  try {
    await postgres.stop();
  } catch (error) {
    console.error('停止 PostgreSQL 失败：' + error);
  }
  process.exit(0);
}
process.on('SIGINT', shutdown);
process.on('SIGTERM', shutdown);
