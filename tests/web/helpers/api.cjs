'use strict';
// 以真实中心 API 做测试数据准备与越权断言（Node fetch + NODE_EXTRA_CA_CERTS 信任组织 CA）。
const crypto = require('node:crypto');
const net = require('node:net');
const { stateAdmin, stateUser } = require('./env.cjs');

const CLIENT_ID = 'feedstock-web';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function sha256Hex(data) {
  return crypto.createHash('sha256').update(data).digest('hex');
}

function b64url(buf) {
  return Buffer.from(buf).toString('base64url');
}

function makeJar() {
  const cookies = new Map();
  return {
    update(res) {
      const list = typeof res.headers.getSetCookie === 'function' ? res.headers.getSetCookie() : [];
      for (const raw of list) {
        const pair = raw.split(';')[0];
        const i = pair.indexOf('=');
        if (i > 0) cookies.set(pair.slice(0, i).trim(), pair.slice(i + 1).trim());
      }
    },
    header() {
      return [...cookies.entries()].map(([k, v]) => `${k}=${v}`).join('; ');
    },
    clear() {
      cookies.clear();
    },
  };
}

function buildQuery(query) {
  if (!query) return '';
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue;
    if (Array.isArray(v)) for (const item of v) p.append(k, String(item));
    else p.append(k, String(v));
  }
  const s = p.toString();
  return s ? `?${s}` : '';
}

/**
 * 直接向中心发请求（不抛非 2xx）；返回 { status, body, headers }。
 * body: 对象 → JSON；form: 对象 → x-www-form-urlencoded。
 */
async function request(baseUrl, method, pathname, opts = {}) {
  const url = `${baseUrl.replace(/\/+$/, '')}${pathname}${buildQuery(opts.query)}`;
  const headers = { Accept: 'application/json', ...(opts.headers || {}) };
  if (opts.token) headers.Authorization = `Bearer ${opts.token}`;
  if (opts.jar && opts.jar.header()) headers.Cookie = opts.jar.header();
  let body;
  if (opts.form) {
    headers['Content-Type'] = 'application/x-www-form-urlencoded';
    body = new URLSearchParams(opts.form).toString();
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(opts.body);
  }
  let res;
  try {
    res = await fetch(url, { method, headers, body, redirect: opts.redirect || 'follow' });
  } catch (err) {
    const e = new Error(`请求中心失败 ${method} ${pathname}: ${err.message}`);
    e.cause = err;
    throw e;
  }
  opts.jar?.update(res);
  const text = await res.text();
  let parsed = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = text;
    }
  }
  return { status: res.status, body: parsed, headers: res.headers, location: res.headers.get('location') };
}

/** 业务 POST（带 Bearer），返回 { status, body }；非 2xx 不抛错。 */
async function apiPost(baseUrl, token, pathname, opts = {}) {
  const res = await request(baseUrl, 'POST', `/api/v1${pathname}`, { ...opts, token: token || undefined });
  return { status: res.status, body: res.body, requestId: res.headers.get('x-request-id') };
}

/**
 * 以真实浏览器同款流程取得 access token：
 * POST /auth/login →（必要时先改密）→ PKCE S256 /oauth/authorize → /oauth/token。
 * 不会把 access/refresh token 写入磁盘或日志。
 */
async function pkceLogin(baseUrl, username, password, opts = {}) {
  const origin = new URL(baseUrl).origin;
  const jar = makeJar();
  let login = await request(baseUrl, 'POST', '/api/v1/auth/login', { body: { username, password }, jar, headers: { Origin: origin } });
  if (login.status !== 200) {
    throw new Error(`API 登录失败（${username}）：HTTP ${login.status} ${login.body?.code || ''} ${login.body?.detail || ''}`);
  }
  if (login.body.password_change_required) {
    if (!opts.newPassword) {
      throw new Error(`用户 ${username} 仍要求改密；请先完成后端 E2E 或提供已改密凭据（不应静默跳过）`);
    }
    const cp = await request(baseUrl, 'POST', '/api/v1/auth/password', {
      body: { current_password: password, new_password: opts.newPassword },
      jar,
      headers: { Origin: origin },
    });
    if (cp.status !== 204) {
      throw new Error(`API 改密失败（${username}）：HTTP ${cp.status} ${cp.body?.code || ''}`);
    }
    password = opts.newPassword;
    login = await request(baseUrl, 'POST', '/api/v1/auth/login', { body: { username, password }, jar, headers: { Origin: origin } });
    if (login.status !== 200 || login.body.password_change_required) {
      throw new Error(`API 改密后重新登录失败（${username}）：HTTP ${login.status}`);
    }
  }

  const verifier = b64url(crypto.randomBytes(32));
  const challenge = b64url(crypto.createHash('sha256').update(verifier).digest());
  const state = b64url(crypto.randomBytes(16));
  const redirectUri = `${origin}/oauth/callback`;
  const auth = await request(baseUrl, 'GET', '/api/v1/oauth/authorize', {
    query: {
      response_type: 'code',
      client_id: CLIENT_ID,
      redirect_uri: redirectUri,
      code_challenge: challenge,
      code_challenge_method: 'S256',
      state,
    },
    jar,
    redirect: 'manual',
  });
  if (auth.status !== 302 || !auth.location) {
    throw new Error(`OAuth authorize 失败（${username}）：HTTP ${auth.status} ${auth.body?.code || ''}`);
  }
  const loc = new URL(auth.location);
  if (loc.searchParams.get('state') !== state) throw new Error('OAuth 回调 state 不匹配');
  const code = loc.searchParams.get('code');
  if (!code) throw new Error('OAuth 回调缺少 code');
  const tok = await request(baseUrl, 'POST', '/api/v1/oauth/token', {
    form: {
      grant_type: 'authorization_code',
      code,
      client_id: CLIENT_ID,
      redirect_uri: redirectUri,
      code_verifier: verifier,
    },
    jar,
    headers: { Origin: origin },
  });
  if (tok.status !== 200 || !tok.body || typeof tok.body.access_token !== 'string') {
    throw new Error(`OAuth token 交换失败（${username}）：HTTP ${tok.status} ${tok.body?.code || ''}`);
  }
  return { accessToken: tok.body.access_token, user: login.body.user, jar };
}

/** 用 state 中的账号（admin/alice/bob/charlie）登录取得 access token。 */
async function loginAs(state, key, opts = {}) {
  const creds = key === 'admin' ? stateAdmin(state) : stateUser(state, key);
  return pkceLogin(state.base_url, creds.username, creds.password, opts);
}

async function isConnectorOnline(state, connectorId) {
  const admin = await loginAs(state, 'admin');
  const res = await apiPost(state.base_url, admin.accessToken, '/connectors/list');
  if (res.status !== 200 || !Array.isArray(res.body)) return false;
  const c = res.body.find((x) => x.connector_id === connectorId);
  return !!c && c.online === true;
}

async function waitFor(fn, { timeoutMs = 30000, intervalMs = 500, label = '条件' } = {}) {
  const deadline = Date.now() + timeoutMs;
  let lastErr;
  while (Date.now() < deadline) {
    try {
      const value = await fn();
      if (value) return value;
    } catch (err) {
      lastErr = err;
    }
    await sleep(intervalMs);
  }
  throw new Error(`等待超时（${label}，${timeoutMs}ms）${lastErr ? `：${lastErr.message}` : ''}`);
}

function findFreePort(host = '127.0.0.1') {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on('error', reject);
    srv.listen(0, host, () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

/**
 * 同时占用并返回 count 个互不相同的空闲端口（先在全部监听成功后再统一释放，避免逐个获取时端口重复）。
 * 连接器 Go 二进制会同时打开 HTTPS 与本地 MCP 监听（mcp_listen_port 显式指定），故测试连接器需要一对端口。
 */
function findFreePorts(count = 1, host = '0.0.0.0') {
  return new Promise((resolve, reject) => {
    const servers = [];
    const ports = [];
    let settled = false;
    const fail = (err) => {
      if (settled) return;
      settled = true;
      for (const srv of servers) {
        try {
          srv.close();
        } catch {
          // 忽略
        }
      }
      reject(err);
    };
    const listenNext = () => {
      if (ports.length === count) {
        let pending = servers.length;
        for (const srv of servers) {
          srv.close(() => {
            pending -= 1;
            if (pending === 0 && !settled) {
              settled = true;
              resolve(ports);
            }
          });
        }
        return;
      }
      const srv = net.createServer();
      servers.push(srv);
      srv.unref();
      srv.once('error', fail);
      srv.listen(0, host, () => {
        ports.push(srv.address().port);
        listenNext();
      });
    };
    listenNext();
  });
}

module.exports = {
  CLIENT_ID,
  sleep,
  sha256Hex,
  b64url,
  request,
  apiPost,
  pkceLogin,
  loginAs,
  isConnectorOnline,
  waitFor,
  findFreePort,
  findFreePorts,
};
