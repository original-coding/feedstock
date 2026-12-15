// PKCE S256、OAuth 授权 URL 与 sessionStorage 中的 verifier/state 管理。
// 约束：sessionStorage 只允许保存 PKCE verifier 与 state；access/refresh token 绝不落入任何持久存储。

export const CLIENT_ID = 'feedstock-web';
export const OAUTH_CALLBACK_PATH = '/oauth/callback';
export const PKCE_STORAGE_KEY = 'feedstock.pkce';

export interface PkcePair {
  verifier: string;
  challenge: string;
  state: string;
}

export interface CallbackParams {
  code?: string;
  state?: string;
  error?: string;
  errorDescription?: string;
}

export interface StoredPkce {
  verifier: string;
  state: string;
}

function defaultRandomBytes(length: number): Uint8Array {
  const bytes = new Uint8Array(length);
  globalThis.crypto.getRandomValues(bytes);
  return bytes;
}

export function base64UrlEncode(bytes: Uint8Array): string {
  let binary = '';
  for (const b of bytes) binary += String.fromCharCode(b);
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

async function sha256Base64Url(text: string): Promise<string> {
  const digest = await globalThis.crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return base64UrlEncode(new Uint8Array(digest));
}

/** RFC 7636：code_verifier 为 43..128 位 URL 安全字符；32 随机字节 base64url 后为 43 位。 */
export function generateVerifier(randomBytes: (length: number) => Uint8Array = defaultRandomBytes): string {
  return base64UrlEncode(randomBytes(32));
}

export function generateState(randomBytes: (length: number) => Uint8Array = defaultRandomBytes): string {
  return base64UrlEncode(randomBytes(24));
}

/** 校验 S256 challenge；用于单元测试与自检，运行时只生成不校验。 */
export async function verifyPkceS256(verifier: string, challenge: string): Promise<boolean> {
  return (await sha256Base64Url(verifier)) === challenge;
}

export async function createPkcePair(
  randomBytes: (length: number) => Uint8Array = defaultRandomBytes,
): Promise<PkcePair> {
  const verifier = generateVerifier(randomBytes);
  const challenge = await sha256Base64Url(verifier);
  const state = generateState(randomBytes);
  return { verifier, challenge, state };
}

export function callbackRedirectUri(origin: string): string {
  return `${origin.replace(/\/+$/, '')}${OAUTH_CALLBACK_PATH}`;
}

/** 构造中心授权端点 URL。verifier 绝不出现在 URL 中；code_challenge 为 S256 摘要。 */
export function buildAuthorizeUrl(input: {
  origin: string;
  redirectUri: string;
  challenge: string;
  state: string;
}): string {
  const url = new URL('/api/v1/oauth/authorize', input.origin);
  url.searchParams.set('response_type', 'code');
  url.searchParams.set('client_id', CLIENT_ID);
  url.searchParams.set('redirect_uri', input.redirectUri);
  url.searchParams.set('code_challenge', input.challenge);
  url.searchParams.set('code_challenge_method', 'S256');
  url.searchParams.set('state', input.state);
  return url.toString();
}

export function parseCallbackParams(search: string): CallbackParams {
  const params = new URLSearchParams(search);
  return {
    code: params.get('code') ?? undefined,
    state: params.get('state') ?? undefined,
    error: params.get('error') ?? undefined,
    errorDescription: params.get('error_description') ?? undefined,
  };
}

export function storePkce(storage: Storage, pkce: StoredPkce): void {
  // 只写入 verifier 与 state 两个字段。
  storage.setItem(PKCE_STORAGE_KEY, JSON.stringify({ verifier: pkce.verifier, state: pkce.state }));
}

function parseStored(raw: string | null): StoredPkce | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as Partial<StoredPkce> | null;
    if (parsed && typeof parsed.verifier === 'string' && typeof parsed.state === 'string') {
      return { verifier: parsed.verifier, state: parsed.state };
    }
  } catch {
    // 损坏的数据按不存在处理
  }
  return null;
}

export function readPkce(storage: Storage): StoredPkce | null {
  return parseStored(storage.getItem(PKCE_STORAGE_KEY));
}

/** 读取并清除 PKCE 一次性数据（回调页使用）。 */
export function takePkce(storage: Storage): StoredPkce | null {
  const value = parseStored(storage.getItem(PKCE_STORAGE_KEY));
  storage.removeItem(PKCE_STORAGE_KEY);
  return value;
}
