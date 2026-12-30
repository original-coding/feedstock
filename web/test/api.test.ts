import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ApiClient, TokenStore, buildQueryString } from '../src/lib/api';
import {
  ApiError,
  NetworkError,
  describeError,
  fieldMessage,
  parseProblem,
  readProblem,
} from '../src/lib/problem';

interface Call {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: BodyInit | null | undefined;
  credentials: RequestCredentials | undefined;
}

type Handler = (call: Call) => Response | Promise<Response>;

function makeFetch(handlers: Handler[]) {
  const calls: Call[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers: Record<string, string> = {};
    new Headers(init?.headers ?? {}).forEach((v, k) => {
      headers[k.toLowerCase()] = v;
    });
    const call: Call = {
      url: String(input),
      method: init?.method ?? 'GET',
      headers,
      body: init?.body,
      credentials: init?.credentials,
    };
    calls.push(call);
    const handler = handlers.shift();
    if (!handler) throw new Error(`unexpected fetch: ${call.method} ${call.url}`);
    return handler(call);
  }) as typeof fetch;
  return { fetchImpl, calls };
}

function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json', ...headers },
  });
}

function problem(status: number, code: string, extra: Record<string, unknown> = {}): Response {
  return json(
    status,
    {
      type: `urn:feedstock:error:${code}`,
      title: code,
      status,
      detail: `detail for ${code}`,
      instance: 'req_test',
      code,
      request_id: 'req_test',
      ...extra,
    },
    { 'content-type': 'application/problem+json' },
  );
}

test('buildQueryString 跳过空值，数组重复键，保留 q 与分页', () => {
  const qs = buildQueryString({
    q: '收入 周报',
    search_mode: 'hybrid',
    tag: ['a', 'b'],
    page: 2,
    page_size: 20,
    empty: '',
    none: undefined,
    nope: null,
    flag: true,
  });
  const params = new URLSearchParams(qs);
  assert.equal(params.get('q'), '收入 周报');
  assert.equal(params.get('search_mode'), 'hybrid');
  assert.deepEqual(params.getAll('tag'), ['a', 'b']);
  assert.equal(params.get('page'), '2');
  assert.equal(params.get('page_size'), '20');
  assert.equal(params.get('flag'), 'true');
  assert.equal(params.has('empty'), false);
  assert.equal(params.has('none'), false);
  assert.equal(params.has('nope'), false);
  assert.equal(buildQueryString({}), '');
});

test('TokenStore 只在内存保存 token，不触碰 localStorage/sessionStorage', () => {
  const store = new TokenStore();
  store.set('tok-1', 1800, 1_000_000);
  assert.equal(store.get(1_000_000), 'tok-1');
  assert.equal(store.get(1_000_000 + 1_800_000), null);
  assert.equal(store.isExpiring(1_000_000 + 1_750_000, 60_000), true);
  assert.equal(store.isExpiring(1_000_000 + 1_700_000, 60_000), false);
  store.clear();
  assert.equal(store.get(1_000_000), null);
  assert.equal((globalThis as Record<string, unknown>).localStorage, undefined);
  assert.equal((globalThis as Record<string, unknown>).sessionStorage, undefined);
});

test('login 提交 JSON、带 cookie，不附带 Authorization', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { password_change_required: true, user: { user_id: 'u1', username: 'bob' } }),
  ]);
  const api = new ApiClient({ fetchImpl });
  const res = await api.login('bob', 'init-pass-1');
  assert.equal(res.password_change_required, true);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/v1/auth/login');
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].headers['content-type'], 'application/json');
  assert.equal(calls[0].headers['authorization'], undefined);
  assert.equal(calls[0].credentials, 'include');
  assert.deepEqual(JSON.parse(String(calls[0].body)), { username: 'bob', password: 'init-pass-1' });
});

test('业务请求附带 Bearer token 与 cookie，query 数组重复编码，204 返回 undefined', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { schema_version: '1', items: [], page: 1, page_size: 20, total: 0 }),
    () => new Response(null, { status: 204 }),
  ]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('access-abc', 1800);
  await api.post('/search', { query: { q: '回款', tag: ['财务', '周报'], page: 1 } });
  assert.equal(calls[0].url, '/api/v1/search?q=%E5%9B%9E%E6%AC%BE&tag=%E8%B4%A2%E5%8A%A1&tag=%E5%91%A8%E6%8A%A5&page=1');
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].headers['authorization'], 'Bearer access-abc');
  assert.equal(calls[0].credentials, 'include');
  assert.equal(calls[0].headers['content-type'], undefined);

  const out = await api.post('/pats/revoke', { query: { pat_id: 'p1' } });
  assert.equal(out, undefined);
  assert.equal(calls[1].url, '/api/v1/pats/revoke?pat_id=p1');
  assert.equal(calls[1].method, 'POST');
});

test('extendPat 使用 pat_id 查询参数与 extend_days JSON 请求体', async () => {
  const pat = {
    pat_id: 'p1',
    name: 'connector',
    created_at: '2026-12-01T00:00:00Z',
    expires_at: '2027-01-01T00:00:00Z',
  };
  const { fetchImpl, calls } = makeFetch([() => json(200, pat)]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('access-abc', 1800);
  const out = await api.extendPat('p1', 30);
  assert.equal(calls[0].url, '/api/v1/pats/extend?pat_id=p1');
  assert.equal(calls[0].method, 'POST');
  assert.deepEqual(JSON.parse(String(calls[0].body)), { extend_days: 30 });
  assert.deepEqual(out, pat);
});

test('problem+json 解析为 ApiError，保留 code/status/request_id/errors', async () => {
  const res = problem(422, 'validation.failed', {
    errors: [
      { field: 'new_password', message: 'too weak', code: 'password_policy' },
      { field: 'username', message: 'required' },
    ],
  });
  const err = await readProblem(res);
  assert.equal(err.status, 422);
  assert.equal(err.code, 'validation.failed');
  assert.equal(err.requestId, 'req_test');
  assert.equal(err.fieldErrors.length, 2);
  assert.equal(fieldMessage(err, 'new_password'), 'too weak');
  assert.equal(fieldMessage(err, 'username'), 'required');
  assert.equal(fieldMessage(err, 'other'), undefined);
  assert.match(describeError(err), /提交的内容不合法/);
});

test('readProblem 对非 JSON 响应也能降级为 ApiError', async () => {
  const res = new Response('<html>bad gateway</html>', {
    status: 502,
    headers: { 'content-type': 'text/html', 'x-request-id': 'req_hdr' },
  });
  const err = await readProblem(res);
  assert.equal(err.status, 502);
  assert.equal(err.requestId, 'req_hdr');
  assert.equal(typeof err.code, 'string');
  assert.equal(describeError(err).length > 0, true);
});

test('parseProblem 对未知 code 使用 detail/title 回退', () => {
  const err = parseProblem(
    { type: 'urn:feedstock:error:custom.thing', title: 'Custom', status: 418, detail: '详细说明', code: 'custom.thing' },
    418,
  );
  assert.equal(err.code, 'custom.thing');
  assert.match(describeError(err), /详细说明/);
});

test('错误码映射为面向用户的中文提示', () => {
  const cases: Array<[string, RegExp]> = [
    ['auth.invalid_credentials', /用户名或密码错误/],
    ['auth.account_disabled', /账号已停用/],
    ['access.denied', /无权限/],
    ['resource.not_found', /不存在|不可见/],
    ['connector.offline', /连接器离线/],
    ['ticket.expired', /过期/],
    ['ticket.used', /已被使用/],
    ['service.unavailable', /暂时不可用/],
    ['auth.forbidden', /管理员/],
    ['grant.invalid_state', /状态/],
  ];
  for (const [code, pattern] of cases) {
    const err = new ApiError({ status: 400, code, title: code, detail: '' });
    assert.match(describeError(err), pattern, code);
  }
});

test('网络错误映射为 NetworkError 并给出离线提示', async () => {
  const fetchImpl = (async () => {
    throw new TypeError('Failed to fetch');
  }) as typeof fetch;
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok', 1800);
  await assert.rejects(
    () => api.post('/pats/list'),
    (err: unknown) => {
      assert.equal(err instanceof NetworkError, true);
      assert.equal((err as NetworkError).code, 'network.error');
      assert.match(describeError(err), /无法连接中心服务/);
      return true;
    },
  );
});

test('401 时自动 refresh 并重试一次，新 token 生效', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => problem(401, 'auth.token_expired'),
    () => json(200, { access_token: 'access-new', token_type: 'Bearer', expires_in: 1800 }),
    () => json(200, [{ pat_id: 'p1', name: 'cli' }]),
  ]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('access-old', 1800);
  const out = await api.post<Array<{ pat_id: string }>>('/pats/list');
  assert.equal(out.length, 1);
  assert.equal(calls.length, 3);
  assert.equal(calls[0].url, '/api/v1/pats/list');
  assert.equal(calls[0].headers['authorization'], 'Bearer access-old');
  // refresh：form-urlencoded，不带 Bearer，带 cookie
  assert.equal(calls[1].url, '/api/v1/oauth/token');
  assert.equal(calls[1].method, 'POST');
  assert.equal(calls[1].headers['content-type'], 'application/x-www-form-urlencoded');
  assert.equal(calls[1].headers['authorization'], undefined);
  assert.equal(calls[1].credentials, 'include');
  assert.equal(String(calls[1].body), 'grant_type=refresh_token&client_id=feedstock-web');
  // 重试携带新 token
  assert.equal(calls[2].headers['authorization'], 'Bearer access-new');
  assert.equal(calls[2].url, '/api/v1/pats/list');
});

test('并发 401 只触发一次 refresh，所有请求用新 token 重试', async () => {
  let refreshCalls = 0;
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const auth = new Headers(init?.headers ?? {}).get('authorization');
    if (url.endsWith('/oauth/token')) {
      refreshCalls += 1;
      await new Promise((r) => setTimeout(r, 10));
      return json(200, { access_token: 'access-new', token_type: 'Bearer', expires_in: 1800 });
    }
    if (auth === 'Bearer access-new') {
      return json(200, { ok: true, url });
    }
    return problem(401, 'auth.token_expired');
  }) as typeof fetch;
  const api = new ApiClient({ fetchImpl });
  api.setSession('access-old', 1800);
  const [a, b, c] = await Promise.all([
    api.post<{ ok: boolean }>('/pats/list'),
    api.post<{ ok: boolean }>('/connectors/list'),
    api.post<{ ok: boolean }>('/groups/list'),
  ]);
  assert.equal(a.ok, true);
  assert.equal(b.ok, true);
  assert.equal(c.ok, true);
  assert.equal(refreshCalls, 1);
});

test('token 临近过期时主动 refresh 后再发请求', async () => {
  let now = 1_000_000;
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { access_token: 'fresh', token_type: 'Bearer', expires_in: 1800 }),
    () => json(200, []),
  ]);
  const api = new ApiClient({ fetchImpl, now: () => now });
  api.setSession('stale', 30); // 30 秒后过期，小于 60 秒 skew
  await api.post('/pats/list');
  assert.equal(calls.length, 2);
  assert.equal(calls[0].url, '/api/v1/oauth/token');
  assert.equal(calls[1].headers['authorization'], 'Bearer fresh');
  assert.equal(api.tokenStore.get(now), 'fresh');
});

test('refresh 失败（401）清空会话并触发 onSessionExpired，抛出 session.expired', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => problem(401, 'auth.token_expired'),
    () => problem(401, 'auth.token_invalid'),
  ]);
  const events: string[] = [];
  const api = new ApiClient({ fetchImpl, onSessionExpired: (r) => events.push(r) });
  api.setSession('access-old', 1800);
  await assert.rejects(
    () => api.post('/pats/list'),
    (err: unknown) => {
      assert.equal(err instanceof ApiError, true);
      assert.equal((err as ApiError).code, 'session.expired');
      return true;
    },
  );
  assert.deepEqual(events, ['refresh_failed']);
  assert.equal(api.tokenStore.get(Date.now()), null);
  assert.equal(calls.length, 2);
});

test('refresh 返回 403 account_disabled 时通知 disabled 并清理会话', async () => {
  const { fetchImpl } = makeFetch([() => problem(401, 'auth.token_expired'), () => problem(403, 'auth.account_disabled')]);
  const events: string[] = [];
  const api = new ApiClient({ fetchImpl, onSessionExpired: (r) => events.push(r) });
  api.setSession('access-old', 1800);
  await assert.rejects(() => api.post('/pats/list'), /./);
  assert.deepEqual(events, ['disabled']);
  assert.equal(api.tokenStore.get(Date.now()), null);
});

test('请求返回 403 account_disabled / password_change_required 时清理并通知', async () => {
  for (const [code, reason] of [
    ['auth.account_disabled', 'disabled'],
    ['auth.password_change_required', 'password_change_required'],
  ] as const) {
    const { fetchImpl } = makeFetch([() => problem(403, code)]);
    const events: string[] = [];
    const api = new ApiClient({ fetchImpl, onSessionExpired: (r) => events.push(r) });
    api.setSession('tok', 1800);
    await assert.rejects(
      () => api.post('/pats/list'),
      (err: unknown) => (err as ApiError).code === code,
    );
    assert.deepEqual(events, [reason]);
    assert.equal(api.tokenStore.get(Date.now()), null);
  }
});

test('普通 403（auth.forbidden / access.denied）不清理会话、不触发 refresh', async () => {
  const { fetchImpl, calls } = makeFetch([() => problem(403, 'auth.forbidden')]);
  const events: string[] = [];
  const api = new ApiClient({ fetchImpl, onSessionExpired: (r) => events.push(r) });
  api.setSession('tok', 1800);
  await assert.rejects(
    () => api.post('/users/list'),
    (err: unknown) => (err as ApiError).code === 'auth.forbidden',
  );
  assert.deepEqual(events, []);
  assert.equal(calls.length, 1);
  assert.equal(api.tokenStore.get(Date.now()), 'tok');
});

test('refresh 网络错误抛 NetworkError 且不清空 token', async () => {
  const fetchImpl = (async (input: RequestInfo | URL) => {
    if (String(input).endsWith('/oauth/token')) throw new TypeError('Failed to fetch');
    return problem(401, 'auth.token_expired');
  }) as typeof fetch;
  const events: string[] = [];
  const api = new ApiClient({ fetchImpl, onSessionExpired: (r) => events.push(r) });
  api.setSession('tok', 1800);
  await assert.rejects(
    () => api.post('/pats/list'),
    (err: unknown) => err instanceof NetworkError,
  );
  assert.deepEqual(events, []);
  assert.equal(api.tokenStore.get(Date.now()), 'tok');
});

test('exchangeAuthorizationCode 用 form 提交并只把 access token 放内存', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { access_token: 'access-code', token_type: 'Bearer', expires_in: 1800 }),
  ]);
  const api = new ApiClient({ fetchImpl });
  await api.exchangeAuthorizationCode('the-code', 'the-verifier', 'https://localhost:8443/oauth/callback');
  assert.equal(calls[0].url, '/api/v1/oauth/token');
  assert.equal(calls[0].headers['content-type'], 'application/x-www-form-urlencoded');
  assert.equal(calls[0].headers['authorization'], undefined);
  const form = new URLSearchParams(String(calls[0].body));
  assert.equal(form.get('grant_type'), 'authorization_code');
  assert.equal(form.get('code'), 'the-code');
  assert.equal(form.get('client_id'), 'feedstock-web');
  assert.equal(form.get('redirect_uri'), 'https://localhost:8443/oauth/callback');
  assert.equal(form.get('code_verifier'), 'the-verifier');
  assert.equal(api.tokenStore.get(Date.now()), 'access-code');
});

test('me(cookieOnly) 不附带 Bearer；me() 附带 Bearer', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { user_id: 'u1', username: 'bob', display_name: 'Bob', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false }),
    () => json(200, { user_id: 'u1', username: 'bob', display_name: 'Bob', enabled: true, created_at: '2026-01-01T00:00:00Z', is_admin: false }),
  ]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok', 1800);
  await api.me({ cookieOnly: true });
  assert.equal(calls[0].url, '/api/v1/auth/me');
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].headers['authorization'], undefined);
  assert.equal(calls[0].credentials, 'include');
  await api.me();
  assert.equal(calls[1].headers['authorization'], 'Bearer tok');
});

test('logout 调用 /auth/logout 并清理本地会话（即使服务端返回错误也清理）', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => new Response(null, { status: 204 }),
    () => problem(401, 'auth.login_required'),
  ]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok', 1800);
  await api.logout();
  assert.equal(calls[0].url, '/api/v1/auth/logout');
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].credentials, 'include');
  assert.equal(api.tokenStore.get(Date.now()), null);

  api.setSession('tok2', 1800);
  await api.logout(); // 服务端已登出/过期也不应抛错
  assert.equal(api.tokenStore.get(Date.now()), null);
});

test('changePassword 使用 cookie 会话，不依赖 access token（即使内存有 token 也不附带 Bearer）；改密后由 AuthProvider 重新登录', async () => {
  const { fetchImpl, calls } = makeFetch([() => new Response(null, { status: 204 })]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok-should-not-be-sent', 1800);
  await api.changePassword('old-password-1', 'new-password-1');
  assert.equal(calls[0].url, '/api/v1/auth/password');
  assert.equal(calls[0].headers['authorization'], undefined);
  assert.equal(calls[0].credentials, 'include');
  assert.deepEqual(JSON.parse(String(calls[0].body)), {
    current_password: 'old-password-1',
    new_password: 'new-password-1',
  });
});

test('api 不把 token 写入 URL 或响应以外的持久化位置', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(200, { access_token: 'secret-access-token', token_type: 'Bearer', expires_in: 1800 }),
    () => json(200, []),
  ]);
  const api = new ApiClient({ fetchImpl });
  await api.exchangeAuthorizationCode('c', 'v', 'https://localhost:8443/oauth/callback');
  await api.post('/pats/list');
  for (const call of calls) {
    assert.equal(call.url.includes('secret-access-token'), false);
  }
  assert.equal((globalThis as Record<string, unknown>).localStorage, undefined);
  assert.equal((globalThis as Record<string, unknown>).sessionStorage, undefined);
});

test('createConnector 可选名称：有名称时发送 {name}，空/缺省时不发送 body', async () => {
  const { fetchImpl, calls } = makeFetch([
    () => json(201, { connector: { connector_id: 'c1', name: '财务连接器' }, credential: 'fsc_x' }),
    () => json(201, { connector: { connector_id: 'c2' }, credential: 'fsc_y' }),
  ]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok', 1800);
  const named = await api.createConnector('  财务连接器  ');
  assert.equal(named.connector.name, '财务连接器');
  assert.equal(calls[0].url, '/api/v1/connectors/create');
  assert.deepEqual(JSON.parse(String(calls[0].body)), { name: '财务连接器' });
  const unnamed = await api.createConnector('   ');
  assert.equal(unnamed.connector.name, undefined);
  assert.equal(calls[1].url, '/api/v1/connectors/create');
  assert.equal(calls[1].body, undefined);
});

test('queryAudit 透传 actor_username 与高级 actor_id/resource_type/resource_id 过滤', async () => {
  const { fetchImpl, calls } = makeFetch([() => json(200, { items: [], page: 1, page_size: 50, total: 0 })]);
  const api = new ApiClient({ fetchImpl });
  api.setSession('tok', 1800);
  await api.queryAudit({
    actor_username: 'alice',
    actor_id: 'u-1',
    resource_type: 'file',
    resource_id: 'f-1',
    page: 2,
    page_size: 50,
  });
  const url = new URL(calls[0].url, 'http://x');
  assert.equal(url.pathname, '/api/v1/audit/query');
  assert.equal(url.searchParams.get('actor_username'), 'alice');
  assert.equal(url.searchParams.get('actor_id'), 'u-1');
  assert.equal(url.searchParams.get('resource_type'), 'file');
  assert.equal(url.searchParams.get('resource_id'), 'f-1');
  assert.equal(url.searchParams.get('page'), '2');
});
