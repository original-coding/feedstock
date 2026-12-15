// 认证状态机：登录 → 强制改密 → PKCE S256 授权码 → 内存 access token + HttpOnly refresh cookie。
// 约束：access token 只在 ApiClient.tokenStore 内存中；sessionStorage 仅存 PKCE verifier/state（见 pkce.ts）。
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { ApiClient, type SessionExpiredReason } from '../lib/api';
import { ApiError, NetworkError, describeError } from '../lib/problem';
import {
  buildAuthorizeUrl,
  callbackRedirectUri,
  createPkcePair,
  parseCallbackParams,
  storePkce,
  takePkce,
} from '../lib/pkce';
import { isAdminUser } from '../lib/format';
import { useRouter } from '../router/router';
import { useToast } from '../components/Toast';
import type { LoginResponse, User } from '../types';

export type AuthStatus = 'loading' | 'anonymous' | 'authenticated' | 'password_change' | 'offline';

interface AuthContextValue {
  api: ApiClient;
  status: AuthStatus;
  user: User | null;
  /** 强制改密场景下的用户（登录响应或 cookie 会话探测得到）。 */
  pendingUser: User | null;
  isAdmin: boolean;
  bootstrapError: string | null;
  login: (username: string, password: string) => Promise<LoginResponse>;
  beginPkceLogin: () => Promise<void>;
  handleOAuthCallback: (search: string) => Promise<void>;
  changePassword: (currentPassword: string, newPassword: string) => Promise<void>;
  logout: () => Promise<void>;
  refreshUser: () => Promise<void>;
  retryBootstrap: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

function getSessionStorage(): Storage {
  try {
    const storage = window.sessionStorage;
    if (!storage) throw new Error('no storage');
    return storage;
  } catch {
    throw new Error('浏览器禁用了 sessionStorage，无法完成安全登录（PKCE 需要临时保存校验数据）');
  }
}

// 无敏感信息的登录态提示 cookie：仅用于避免匿名首次访问时产生无意义的 refresh 401 与浏览器控制台报错。
// 真正的认证仍完全由 HttpOnly 的 feedstock_refresh / feedstock_session cookie 与服务端裁决决定。
const SESSION_HINT_COOKIE = 'feedstock_web_hint';

function hasSessionHint(): boolean {
  try {
    return document.cookie.split('; ').some((part) => part.startsWith(`${SESSION_HINT_COOKIE}=`));
  } catch {
    return false;
  }
}

function setSessionHint(): void {
  try {
    const secure = window.location.protocol === 'https:' ? '; Secure' : '';
    document.cookie = `${SESSION_HINT_COOKIE}=1; Path=/; Max-Age=28800; SameSite=Strict${secure}`;
  } catch {
    // 忽略：提示 cookie 仅影响启动时是否尝试 refresh，不影响安全性
  }
}

function clearSessionHint(): void {
  try {
    document.cookie = `${SESSION_HINT_COOKIE}=; Path=/; Max-Age=0; SameSite=Strict`;
  } catch {
    // 忽略
  }
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const { navigate } = useRouter();
  const { notify } = useToast();
  const apiRef = useRef<ApiClient | null>(null);
  if (!apiRef.current) apiRef.current = new ApiClient();
  const api = apiRef.current;

  const [status, setStatus] = useState<AuthStatus>('loading');
  const [user, setUser] = useState<User | null>(null);
  const [pendingUser, setPendingUser] = useState<User | null>(null);
  const [bootstrapError, setBootstrapError] = useState<string | null>(null);
  const bootstrappingRef = useRef(false);

  const beginPkceLogin = useCallback(async () => {
    const storage = getSessionStorage();
    const pair = await createPkcePair();
    storePkce(storage, { verifier: pair.verifier, state: pair.state });
    const origin = window.location.origin;
    const url = buildAuthorizeUrl({
      origin,
      redirectUri: callbackRedirectUri(origin),
      challenge: pair.challenge,
      state: pair.state,
    });
    // 整页跳转到中心授权端点；session cookie 随同源请求发送。
    window.location.assign(url);
  }, []);

  const runBootstrap = useCallback(async () => {
    bootstrappingRef.current = true;
    setStatus('loading');
    setBootstrapError(null);
    try {
      const currentPath = window.location.pathname;
      if (currentPath === '/login' || currentPath === '/oauth/callback') {
        setUser(null);
        setStatus('anonymous');
        return;
      }
      // 强制改密页在刷新后没有 refresh cookie（尚未完成 PKCE）：先探测登录会话 cookie。
      if (currentPath === '/change-password') {
        try {
          const cookieUser = await api.me({ cookieOnly: true });
          setPendingUser(cookieUser);
          setUser(null);
          setStatus('password_change');
          return;
        } catch {
          // 没有可用登录会话：继续尝试 refresh / 回登录页
        }
      }
      // 没有登录态提示 cookie：说明本浏览器尚未完成登录，直接回登录页，避免无意义的 refresh 401。
      if (!hasSessionHint()) {
        setUser(null);
        setPendingUser(null);
        setStatus('anonymous');
        return;
      }
      const refreshed = await api.refresh();
      if (refreshed) {
        try {
          const me = await api.me();
          setUser(me);
          setPendingUser(null);
          setStatus('authenticated');
          return;
        } catch (err) {
          if (err instanceof ApiError && err.code === 'auth.account_disabled') {
            setBootstrapError(describeError(err));
            setStatus('offline');
            return;
          }
          throw err;
        }
      }
      clearSessionHint();
      setUser(null);
      setPendingUser(null);
      setStatus('anonymous');
    } catch (err) {
      if (err instanceof NetworkError || (err instanceof ApiError && err.status >= 500)) {
        setBootstrapError(describeError(err));
        setStatus('offline');
        return;
      }
      setUser(null);
      setPendingUser(null);
      setStatus('anonymous');
    } finally {
      bootstrappingRef.current = false;
    }
  }, [api]);

  useEffect(() => {
    void runBootstrap();
    // 仅在挂载时执行一次；后续由事件驱动
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleSessionExpired = useCallback(
    (reason: SessionExpiredReason) => {
      if (bootstrappingRef.current) return;
      const message =
        reason === 'disabled'
          ? '账号已停用，请联系管理员'
          : reason === 'password_change_required'
            ? '请重新登录并修改密码'
            : '会话已失效，请重新登录';
      notify(message, 'error', { persist: true });
      clearSessionHint();
      setUser(null);
      setPendingUser(null);
      setStatus('anonymous');
    },
    [notify],
  );

  useEffect(() => {
    api.onSessionExpired = handleSessionExpired;
    return () => {
      if (api.onSessionExpired === handleSessionExpired) api.onSessionExpired = undefined;
    };
  }, [api, handleSessionExpired]);

  const login = useCallback(
    async (username: string, password: string): Promise<LoginResponse> => {
      const response = await api.login(username.trim(), password);
      setSessionHint();
      if (response.password_change_required) {
        setPendingUser(response.user);
        setUser(null);
        setStatus('password_change');
        navigate('/change-password', { replace: true });
        return response;
      }
      setPendingUser(null);
      await beginPkceLogin();
      return response;
    },
    [api, beginPkceLogin, navigate],
  );

  const handleOAuthCallback = useCallback(
    async (search: string): Promise<void> => {
      const params = parseCallbackParams(search);
      // 无论成功失败都消费一次性 PKCE 数据，避免残留
      const stored = takePkce(getSessionStorage());
      if (params.error) {
        throw new Error(
          params.error === 'access_denied'
            ? '授权被拒绝，请重新登录'
            : `登录授权失败：${params.errorDescription || params.error}`,
        );
      }
      if (!params.code || !params.state || !stored || stored.state !== params.state) {
        throw new Error('登录回调校验失败（state 不匹配或 PKCE 数据已失效），请重新登录');
      }
      try {
        await api.exchangeAuthorizationCode(
          params.code,
          stored.verifier,
          callbackRedirectUri(window.location.origin),
        );
        const me = await api.me();
        setSessionHint();
        setUser(me);
        setPendingUser(null);
        setStatus('authenticated');
      } catch (err) {
        api.clearSession();
        clearSessionHint();
        throw err;
      }
    },
    [api],
  );

  const changePassword = useCallback(
    async (currentPassword: string, newPassword: string): Promise<void> => {
      const username = pendingUser?.username ?? user?.username;
      await api.changePassword(currentPassword, newPassword);
      // 改密结束全部登录会话并撤销全部 refresh token（服务端同时过期两个 cookie，T07 A4）。
      api.clearSession();
      clearSessionHint();
      setUser(null);
      setPendingUser(null);
      if (!username) {
        setStatus('anonymous');
        notify('密码已修改，请使用新密码重新登录', 'info');
        navigate('/login', { replace: true });
        return;
      }
      try {
        // 用新密码重新 POST /auth/login 建立新 session，再继续 PKCE 获取新的 access/refresh
        // （强制改密与账号页主动改密走同一路径，成功后回到应用）。
        const response = await api.login(username, newPassword);
        setSessionHint();
        if (response.password_change_required) {
          setPendingUser(response.user);
          setStatus('password_change');
          navigate('/change-password', { replace: true });
          return;
        }
        setPendingUser(null);
        await beginPkceLogin();
      } catch (err) {
        // 重新登录失败：清空本地态并回登录页，由用户用新密码手动登录。
        clearSessionHint();
        setUser(null);
        setPendingUser(null);
        setStatus('anonymous');
        notify('密码已修改，但自动重新登录失败；请使用新密码重新登录', 'error', { persist: true });
        navigate('/login', { replace: true });
      }
    },
    [api, beginPkceLogin, navigate, notify, pendingUser, user],
  );

  const logout = useCallback(async (): Promise<void> => {
    try {
      await api.logout();
    } finally {
      clearSessionHint();
      setUser(null);
      setPendingUser(null);
      setStatus('anonymous');
      notify('已退出登录', 'info');
      navigate('/login', { replace: true });
    }
  }, [api, navigate, notify]);

  const refreshUser = useCallback(async (): Promise<void> => {
    const me = await api.me();
    setUser(me);
  }, [api]);

  const isAdmin = isAdminUser(user);

  const value = useMemo<AuthContextValue>(
    () => ({
      api,
      status,
      user,
      pendingUser,
      isAdmin,
      bootstrapError,
      login,
      beginPkceLogin,
      handleOAuthCallback,
      changePassword,
      logout,
      refreshUser,
      retryBootstrap: runBootstrap,
    }),
    [
      api,
      status,
      user,
      pendingUser,
      isAdmin,
      bootstrapError,
      login,
      beginPkceLogin,
      handleOAuthCallback,
      changePassword,
      logout,
      refreshUser,
      runBootstrap,
    ],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
