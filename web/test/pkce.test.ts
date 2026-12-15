import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  PKCE_STORAGE_KEY,
  base64UrlEncode,
  buildAuthorizeUrl,
  callbackRedirectUri,
  createPkcePair,
  generateState,
  generateVerifier,
  parseCallbackParams,
  readPkce,
  storePkce,
  takePkce,
  verifyPkceS256,
} from '../src/lib/pkce';

// RFC 7636 附录 B 的已知向量：verifier -> S256 challenge。
const RFC7636_VERIFIER = 'dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk';
const RFC7636_CHALLENGE = 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM';

test('S256 challenge 与 RFC 7636 附录 B 向量一致', async () => {
  assert.equal(await verifyPkceS256(RFC7636_VERIFIER, RFC7636_CHALLENGE), true);
  assert.equal(await verifyPkceS256(RFC7636_VERIFIER, `${RFC7636_CHALLENGE}x`), false);
});

test('base64url 编码不含 + / = 且可解码回原字节', () => {
  const bytes = new Uint8Array([0xfb, 0xff, 0xfe, 0x00, 0x01]);
  const encoded = base64UrlEncode(bytes);
  assert.match(encoded, /^[A-Za-z0-9_-]+$/);
  assert.equal(encoded, '-__-AAE');
});

test('生成的 verifier 满足 PKCE 长度/字符集要求，state 随机且足够长', () => {
  const v1 = generateVerifier();
  const v2 = generateVerifier();
  assert.match(v1, /^[A-Za-z0-9_-]{43,128}$/);
  assert.notEqual(v1, v2);
  const s1 = generateState();
  const s2 = generateState();
  assert.match(s1, /^[A-Za-z0-9_-]{24,}$/);
  assert.notEqual(s1, s2);
});

test('createPkcePair 生成 verifier/challenge/state，challenge 由 verifier 派生', async () => {
  const pair = await createPkcePair();
  assert.match(pair.verifier, /^[A-Za-z0-9_-]{43,128}$/);
  assert.match(pair.state, /^[A-Za-z0-9_-]{24,}$/);
  assert.equal(await verifyPkceS256(pair.verifier, pair.challenge), true);
  assert.notEqual(pair.verifier, pair.challenge);
});

test('授权 URL 指向中心 /api/v1/oauth/authorize 并携带全部必需参数', async () => {
  const pair = await createPkcePair();
  const redirectUri = callbackRedirectUri('https://localhost:8443');
  assert.equal(redirectUri, 'https://localhost:8443/oauth/callback');
  const url = new URL(
    buildAuthorizeUrl({
      origin: 'https://localhost:8443',
      redirectUri,
      challenge: pair.challenge,
      state: pair.state,
    }),
  );
  assert.equal(url.origin, 'https://localhost:8443');
  assert.equal(url.pathname, '/api/v1/oauth/authorize');
  assert.equal(url.searchParams.get('response_type'), 'code');
  assert.equal(url.searchParams.get('client_id'), 'feedstock-web');
  assert.equal(url.searchParams.get('redirect_uri'), redirectUri);
  assert.equal(url.searchParams.get('code_challenge'), pair.challenge);
  assert.equal(url.searchParams.get('code_challenge_method'), 'S256');
  assert.equal(url.searchParams.get('state'), pair.state);
  // verifier 绝不能出现在授权 URL 中
  assert.equal(url.searchParams.has('code_verifier'), false);
  assert.equal(url.toString().includes(pair.verifier), false);
});

test('parseCallbackParams 提取 code/state/error', () => {
  assert.deepEqual(parseCallbackParams('?code=abc&state=xyz'), {
    code: 'abc',
    state: 'xyz',
    error: undefined,
    errorDescription: undefined,
  });
  const denied = parseCallbackParams('?error=access_denied&error_description=user%20denied&state=s');
  assert.equal(denied.code, undefined);
  assert.equal(denied.error, 'access_denied');
  assert.equal(denied.errorDescription, 'user denied');
  assert.equal(denied.state, 's');
});

test('sessionStorage 只保存 PKCE verifier/state，读取后立即删除', () => {
  const map = new Map<string, string>();
  const storage = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
    removeItem: (k: string) => void map.delete(k),
    clear: () => map.clear(),
    key: (i: number) => [...map.keys()][i] ?? null,
    get length() {
      return map.size;
    },
  } as Storage;

  storePkce(storage, { verifier: 'v', state: 's' });
  assert.deepEqual([...map.keys()], [PKCE_STORAGE_KEY]);
  const stored = JSON.parse(map.get(PKCE_STORAGE_KEY) ?? '{}');
  assert.deepEqual(Object.keys(stored).sort(), ['state', 'verifier']);
  assert.equal(stored.verifier, 'v');
  assert.equal(stored.state, 's');

  assert.deepEqual(readPkce(storage), { verifier: 'v', state: 's' });
  assert.deepEqual(takePkce(storage), { verifier: 'v', state: 's' });
  assert.equal(map.has(PKCE_STORAGE_KEY), false);
  assert.equal(takePkce(storage), null);
});

test('takePkce 对损坏/缺失数据返回 null 并清理', () => {
  const map = new Map<string, string>([[PKCE_STORAGE_KEY, '{not json']]);
  const storage = {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => void map.set(k, v),
    removeItem: (k: string) => void map.delete(k),
    clear: () => map.clear(),
    key: () => null,
    get length() {
      return map.size;
    },
  } as Storage;
  assert.equal(takePkce(storage), null);
  assert.equal(map.has(PKCE_STORAGE_KEY), false);
});
