// 中心 API 客户端：access token 仅存在于内存（TokenStore）；refresh token 仅在 HttpOnly cookie。
// 自动刷新：token 临近过期或请求返回 401 时用 refresh_token 单飞刷新并重试一次。

import { CLIENT_ID } from './pkce';
import {
  ApiError,
  NetworkError,
  SESSION_EXPIRED_CODE,
  readProblem,
} from './problem';
import type {
  AuditFilters,
  AuditPage,
  Connector,
  ConnectorCreateResponse,
  ConnectorCredentialResetResponse,
  FileDetail,
  Grant,
  GrantCreateRequest,
  GrantFilters,
  Group,
  LoginResponse,
  PasswordResetResponse,
  Pat,
  PatCreateResponse,
  ProjectDetail,
  SearchFilters,
  SearchPage,
  Ticket,
  TokenResponse,
  User,
  UserCreateResponse,
  UserRef,
} from '../types';

export type QueryValue =
  | string
  | number
  | boolean
  | null
  | undefined
  | ReadonlyArray<string | number | boolean | null | undefined>;

/** 生成查询串：跳过空值；数组按键重复编码（如 tag=a&tag=b）。 */
export function buildQueryString(query?: Record<string, QueryValue>): string {
  if (!query) return '';
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === '') continue;
    if (Array.isArray(value)) {
      for (const item of value) {
        if (item === undefined || item === null || item === '') continue;
        params.append(key, String(item));
      }
    } else {
      params.append(key, String(value));
    }
  }
  const qs = params.toString();
  return qs ? `?${qs}` : '';
}

/** 仅内存的 access token 存储；不读写 localStorage/sessionStorage。 */
export class TokenStore {
  private token: string | null = null;
  private expiresAtMs = 0;

  set(accessToken: string, expiresInSec: number, now = Date.now()): void {
    this.token = accessToken;
    this.expiresAtMs = now + Math.max(0, expiresInSec) * 1000;
  }

  clear(): void {
    this.token = null;
    this.expiresAtMs = 0;
  }

  /** 返回当前仍有效的 token；过期返回 null。 */
  get(now = Date.now()): string | null {
    if (!this.token || now >= this.expiresAtMs) return null;
    return this.token;
  }

  isExpiring(now = Date.now(), skewMs = 60_000): boolean {
    if (!this.token) return true;
    return this.expiresAtMs - now <= skewMs;
  }

  get expiresAt(): number {
    return this.expiresAtMs;
  }
}

export type SessionExpiredReason = 'refresh_failed' | 'disabled' | 'password_change_required';

export type AuthMode = boolean | 'optional';

export interface RequestOptions {
  query?: Record<string, QueryValue>;
  body?: unknown;
  /** true（默认）：必须带 Bearer，必要时自动 refresh；'optional'：有有效 token 就带，但不主动 refresh；false：不带。 */
  auth?: AuthMode;
  retryOnAuthError?: boolean;
}

export interface ApiClientOptions {
  baseUrl?: string;
  fetchImpl?: typeof fetch;
  now?: () => number;
  refreshSkewMs?: number;
  onSessionExpired?: (reason: SessionExpiredReason) => void;
}

const DEFAULT_BASE_URL = '/api/v1';

export class ApiClient {
  readonly tokenStore = new TokenStore();
  onSessionExpired?: (reason: SessionExpiredReason) => void;

  private readonly baseUrl: string;
  private readonly fetchImpl: typeof fetch;
  private readonly now: () => number;
  private readonly refreshSkewMs: number;
  private refreshPromise: Promise<boolean> | null = null;

  constructor(options: ApiClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? DEFAULT_BASE_URL).replace(/\/+$/, '');
    this.fetchImpl = options.fetchImpl ?? ((input, init) => globalThis.fetch(input, init));
    this.now = options.now ?? (() => Date.now());
    this.refreshSkewMs = options.refreshSkewMs ?? 60_000;
    this.onSessionExpired = options.onSessionExpired;
  }

  setSession(accessToken: string, expiresInSec: number): void {
    this.tokenStore.set(accessToken, expiresInSec, this.now());
  }

  clearSession(): void {
    this.tokenStore.clear();
  }

  // ---- 认证相关端点 ----

  async login(username: string, password: string): Promise<LoginResponse> {
    return this.request<LoginResponse>('/auth/login', {
      body: { username, password },
      auth: false,
    });
  }

  /** 当前用户。cookieOnly=true 时只用登录会话 cookie（用于强制改密页/启动探测），不尝试 refresh。 */
  async me(options: { cookieOnly?: boolean } = {}): Promise<User> {
    return this.request<User>('/auth/me', { auth: options.cookieOnly ? false : true });
  }

  async changePassword(currentPassword: string, newPassword: string): Promise<void> {
    // 只用登录会话 cookie（不附带 Bearer）：服务端撤销全部 session/refresh 并清除 cookie；
    // 成功后由 AuthProvider 用新密码重新 POST /auth/login 建立新会话，再继续 PKCE。
    await this.request<void>('/auth/password', {
      body: { current_password: currentPassword, new_password: newPassword },
      auth: false,
    });
  }

  async logout(): Promise<void> {
    try {
      await this.request<void>('/auth/logout', { auth: 'optional' });
    } catch {
      // 本地登出不应因服务端会话已失效而失败
    } finally {
      this.clearSession();
    }
  }

  async exchangeAuthorizationCode(code: string, codeVerifier: string, redirectUri: string): Promise<void> {
    const form = new URLSearchParams({
      grant_type: 'authorization_code',
      code,
      client_id: CLIENT_ID,
      redirect_uri: redirectUri,
      code_verifier: codeVerifier,
    });
    const data = await this.formTokenRequest(form);
    this.setSession(data.access_token, data.expires_in);
  }

  /** 用 HttpOnly refresh cookie 换新 access token；单飞（并发调用共享同一次刷新）。 */
  async refresh(): Promise<boolean> {
    if (!this.refreshPromise) {
      this.refreshPromise = this.doRefresh().finally(() => {
        this.refreshPromise = null;
      });
    }
    return this.refreshPromise;
  }

  private async doRefresh(): Promise<boolean> {
    const form = new URLSearchParams({ grant_type: 'refresh_token', client_id: CLIENT_ID });
    let response: Response;
    try {
      response = await this.fetchImpl(`${this.baseUrl}/oauth/token`, {
        method: 'POST',
        credentials: 'include',
        headers: {
          'Content-Type': 'application/x-www-form-urlencoded',
          Accept: 'application/json',
        },
        body: form.toString(),
      });
    } catch {
      throw new NetworkError();
    }
    if (response.ok) {
      const data = (await response.json().catch(() => null)) as Partial<TokenResponse> | null;
      if (!data || typeof data.access_token !== 'string' || !data.access_token) {
        throw new ApiError({ status: response.status, code: 'internal.error', detail: 'token 响应格式不合法' });
      }
      this.setSession(data.access_token, typeof data.expires_in === 'number' ? data.expires_in : 1800);
      return true;
    }
    const err = await readProblem(response);
    if (err.code === 'auth.account_disabled') {
      this.clearSession();
      this.onSessionExpired?.('disabled');
      return false;
    }
    if (err.code === 'auth.password_change_required') {
      this.clearSession();
      this.onSessionExpired?.('password_change_required');
      return false;
    }
    if (
      response.status === 401 ||
      err.code === 'auth.login_required' ||
      err.code === 'auth.token_invalid' ||
      err.code === 'auth.token_expired'
    ) {
      this.clearSession();
      this.onSessionExpired?.('refresh_failed');
      return false;
    }
    // 503/500 等暂时性错误：抛出，由页面展示“服务暂时不可用”，不误判为登出。
    throw err;
  }

  private async formTokenRequest(form: URLSearchParams): Promise<TokenResponse> {
    let response: Response;
    try {
      response = await this.fetchImpl(`${this.baseUrl}/oauth/token`, {
        method: 'POST',
        credentials: 'include',
        headers: {
          'Content-Type': 'application/x-www-form-urlencoded',
          Accept: 'application/json',
        },
        body: form.toString(),
      });
    } catch {
      throw new NetworkError();
    }
    if (response.ok) {
      const data = (await response.json().catch(() => null)) as Partial<TokenResponse> | null;
      if (!data || typeof data.access_token !== 'string' || !data.access_token) {
        throw new ApiError({ status: response.status, code: 'internal.error', detail: 'token 响应格式不合法' });
      }
      return {
        access_token: data.access_token,
        token_type: 'Bearer',
        expires_in: typeof data.expires_in === 'number' ? data.expires_in : 1800,
      };
    }
    throw await readProblem(response);
  }

  // ---- 通用请求 ----

  /** 发起业务 POST 请求；默认要求 Bearer 并自动 refresh。 */
  async post<T = unknown>(path: string, options: Omit<RequestOptions, 'method'> = {}): Promise<T> {
    return this.request<T>(path, options);
  }

  async request<T = unknown>(path: string, options: RequestOptions = {}): Promise<T> {
    const authMode: AuthMode = options.auth ?? true;
    const retryOnAuthError = options.retryOnAuthError ?? true;

    if (authMode === true) {
      const now = this.now();
      const current = this.tokenStore.get(now);
      if (!current || this.tokenStore.isExpiring(now, this.refreshSkewMs)) {
        const refreshed = await this.refresh();
        if (!refreshed) {
          throw new ApiError({
            status: 401,
            code: SESSION_EXPIRED_CODE,
            title: 'Session expired',
            detail: '登录状态已失效，请重新登录',
          });
        }
      }
    }

    const token = authMode === false ? null : this.tokenStore.get(this.now());
    try {
      return await this.doRequest<T>(path, options, token);
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      if (err.code === 'auth.account_disabled') {
        this.clearSession();
        this.onSessionExpired?.('disabled');
        throw err;
      }
      if (err.code === 'auth.password_change_required') {
        this.clearSession();
        this.onSessionExpired?.('password_change_required');
        throw err;
      }
      const tokenRejected =
        err.status === 401 &&
        (err.code === 'auth.token_invalid' || err.code === 'auth.token_expired' || err.code === 'auth.login_required');
      if (authMode !== false && retryOnAuthError && tokenRejected) {
        // 401：access token 过期/失效 → 单飞 refresh 后重试一次。
        const refreshed = await this.refresh();
        if (!refreshed) {
          throw new ApiError({
            status: 401,
            code: SESSION_EXPIRED_CODE,
            title: 'Session expired',
            detail: '登录状态已失效，请重新登录',
          });
        }
        try {
          return await this.doRequest<T>(path, options, this.tokenStore.get(this.now()));
        } catch (retryErr) {
          if (retryErr instanceof ApiError && retryErr.status === 401) {
            this.clearSession();
            this.onSessionExpired?.('refresh_failed');
            throw new ApiError({
              status: 401,
              code: SESSION_EXPIRED_CODE,
              title: 'Session expired',
              detail: '登录状态已失效，请重新登录',
            });
          }
          throw retryErr;
        }
      }
      throw err;
    }
  }

  private async doRequest<T>(path: string, options: RequestOptions, token: string | null): Promise<T> {
    const url = `${this.baseUrl}${path}${buildQueryString(options.query)}`;
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (token) headers.Authorization = `Bearer ${token}`;
    const hasBody = options.body !== undefined;
    if (hasBody) headers['Content-Type'] = 'application/json';
    let response: Response;
    try {
      response = await this.fetchImpl(url, {
        method: 'POST',
        credentials: 'include',
        headers,
        body: hasBody ? JSON.stringify(options.body) : undefined,
      });
    } catch {
      throw new NetworkError();
    }
    if (response.status === 204) return undefined as T;
    if (response.ok) {
      const text = await response.text();
      if (!text) return undefined as T;
      try {
        return JSON.parse(text) as T;
      } catch {
        throw new ApiError({ status: response.status, code: 'invalid.response', detail: '服务端响应格式不合法' });
      }
    }
    throw await readProblem(response);
  }

  // ---- 业务端点封装（薄封装，便于页面复用） ----

  async listPats(): Promise<Pat[]> {
    return this.post<Pat[]>('/pats/list');
  }
  async createPat(name: string, expiresInDays?: number): Promise<PatCreateResponse> {
    return this.post<PatCreateResponse>('/pats/create', {
      body: expiresInDays === undefined ? { name } : { name, expires_in_days: expiresInDays },
    });
  }
  async extendPat(patId: string, extendDays: number): Promise<Pat> {
    return this.post<Pat>('/pats/extend', { query: { pat_id: patId }, body: { extend_days: extendDays } });
  }
  async revokePat(patId: string): Promise<void> {
    await this.post<void>('/pats/revoke', { query: { pat_id: patId } });
  }

  async listUsers(): Promise<User[]> {
    return this.post<User[]>('/users/list');
  }
  async listGrantSubjectCandidates(): Promise<User[]> {
    return this.post<User[]>('/grants/subject-candidates');
  }
  async createUser(username: string, displayName: string): Promise<UserCreateResponse> {
    return this.post<UserCreateResponse>('/users/create', { body: { username, display_name: displayName } });
  }
  async getUser(userId: string): Promise<User> {
    return this.post<User>('/users/detail', { query: { user_id: userId } });
  }
  async updateUser(userId: string, patch: { display_name?: string; enabled?: boolean }): Promise<User> {
    return this.post<User>('/users/update', { query: { user_id: userId }, body: patch });
  }
  async resetUserPassword(userId: string): Promise<PasswordResetResponse> {
    return this.post<PasswordResetResponse>('/users/password-reset', { query: { user_id: userId } });
  }

  async listGroups(): Promise<Group[]> {
    return this.post<Group[]>('/groups/list');
  }
  async createGroup(name: string, ownerId: string): Promise<Group> {
    return this.post<Group>('/groups/create', { body: { name, owner_id: ownerId } });
  }
  async getGroup(groupId: string): Promise<Group> {
    return this.post<Group>('/groups/detail', { query: { group_id: groupId } });
  }
  async updateGroup(groupId: string, patch: { name?: string; owner_id?: string }): Promise<Group> {
    return this.post<Group>('/groups/update', { query: { group_id: groupId }, body: patch });
  }
  async listGroupMembers(groupId: string): Promise<User[]> {
    return this.post<User[]>('/groups/members/list', { query: { group_id: groupId } });
  }
  async listGroupMemberCandidates(groupId: string): Promise<User[]> {
    return this.post<User[]>('/groups/members/candidates', { query: { group_id: groupId } });
  }
  async addGroupMember(groupId: string, userId: string): Promise<void> {
    await this.post<void>('/groups/members/add', { query: { group_id: groupId }, body: { user_id: userId } });
  }
  async removeGroupMember(groupId: string, userId: string): Promise<void> {
    await this.post<void>('/groups/members/remove', { query: { group_id: groupId, user_id: userId } });
  }

  async listConnectors(): Promise<Connector[]> {
    return this.post<Connector[]>('/connectors/list');
  }
  /** 创建连接器；可选名称（空/未提供时不发送名称，由中心保存为未命名连接器）。 */
  async createConnector(name?: string): Promise<ConnectorCreateResponse> {
    const trimmed = name?.trim();
    return this.post<ConnectorCreateResponse>('/connectors/create', trimmed ? { body: { name: trimmed } } : {});
  }
  async getConnector(connectorId: string): Promise<Connector> {
    return this.post<Connector>('/connectors/detail', { query: { connector_id: connectorId } });
  }
  async resetConnectorCredential(connectorId: string): Promise<ConnectorCredentialResetResponse> {
    return this.post<ConnectorCredentialResetResponse>('/connectors/credential/reset', {
      query: { connector_id: connectorId },
    });
  }
  async revokeConnectorCredential(connectorId: string): Promise<void> {
    await this.post<void>('/connectors/credential/revoke', { query: { connector_id: connectorId } });
  }

  async getProject(projectId: string): Promise<ProjectDetail> {
    return this.post<ProjectDetail>('/projects/detail', { query: { project_id: projectId } });
  }
  async updateProject(
    projectId: string,
    patch: { project_summary?: string; tags?: string[]; discoverability?: string },
  ): Promise<ProjectDetail> {
    return this.post<ProjectDetail>('/projects/update', { query: { project_id: projectId }, body: patch });
  }
  async deleteProject(projectId: string): Promise<void> {
    await this.post<void>('/projects/delete', { query: { project_id: projectId } });
  }
  async updateFile(
    fileId: string,
    patch: { summary?: string; discoverability?: string },
  ): Promise<FileDetail> {
    return this.post<FileDetail>('/files/update', { query: { file_id: fileId }, body: patch });
  }

  async search(filters: SearchFilters): Promise<SearchPage> {
    return this.post<SearchPage>('/search', { query: filters as Record<string, QueryValue> });
  }

  async listGrants(filters: GrantFilters = {}): Promise<Grant[]> {
    return this.post<Grant[]>('/grants/list', { query: filters as Record<string, QueryValue> });
  }
  async createGrant(body: GrantCreateRequest): Promise<Grant> {
    return this.post<Grant>('/grants/create', { body });
  }
  async approveGrant(grantId: string, reason?: string): Promise<Grant> {
    return this.post<Grant>('/grants/approve', {
      query: { grant_id: grantId },
      body: reason ? { reason } : undefined,
    });
  }
  async rejectGrant(grantId: string, reason?: string): Promise<Grant> {
    return this.post<Grant>('/grants/reject', {
      query: { grant_id: grantId },
      body: reason ? { reason } : undefined,
    });
  }
  async revokeGrant(grantId: string): Promise<Grant> {
    return this.post<Grant>('/grants/revoke', { query: { grant_id: grantId } });
  }

  async requestFetchTicket(fileId: string): Promise<Ticket> {
    return this.post<Ticket>('/files/fetch-ticket', { query: { file_id: fileId } });
  }

  async queryAudit(filters: AuditFilters): Promise<AuditPage> {
    return this.post<AuditPage>('/audit/query', { query: filters as Record<string, QueryValue> });
  }
}

/** 供页面展示 owner 等引用的简单查询。 */
export function ownerIdOf(owner: UserRef | undefined | null): string | undefined {
  return owner?.user_id;
}
