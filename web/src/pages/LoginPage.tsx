import { useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { describeError, fieldMessage } from '../lib/problem';
import { InlineAlert } from '../components/ui';

export function LoginPage() {
  const { login } = useAuth();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [redirecting, setRedirecting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [usernameError, setUsernameError] = useState<string | undefined>();
  const [passwordError, setPasswordError] = useState<string | undefined>();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setUsernameError(undefined);
    setPasswordError(undefined);
    const u = username.trim();
    if (!u) {
      setUsernameError('请输入用户名');
      return;
    }
    if (!password) {
      setPasswordError('请输入密码');
      return;
    }
    if (password.length < 8) {
      setPasswordError('密码至少 8 位');
      return;
    }
    setBusy(true);
    try {
      const response = await login(u, password);
      if (!response.password_change_required) {
        // 登录成功后由 AuthProvider 触发 PKCE 整页跳转
        setRedirecting(true);
      }
      // 需要改密时 AuthProvider 会导航到 /change-password
    } catch (err) {
      setError(describeError(err));
      const uErr = fieldMessage(err, 'username');
      const pErr = fieldMessage(err, 'password');
      if (uErr) setUsernameError(uErr);
      if (pErr) setPasswordError(pErr);
      setBusy(false);
    }
  };

  return (
    <div className="auth-layout">
      <div className="auth-card">
        <div className="auth-brand">
          <span className="brand-mark" aria-hidden="true">
            ▤
          </span>
          <div>
            <div className="auth-brand-name">feedstock</div>
            <div className="auth-brand-sub">数据目录 · 管理与发现</div>
          </div>
        </div>
        <h1>登录</h1>
        <p className="auth-desc">
          使用管理员创建的账号登录。登录通过 OAuth2 Authorization Code + PKCE（S256）完成；访问令牌仅保存在内存中，刷新凭证使用 HttpOnly Cookie。
        </p>
        {redirecting ? (
          <InlineAlert kind="info" testId="login-redirecting">
            登录成功，正在跳转授权并进入数据目录…
          </InlineAlert>
        ) : null}
        {error ? (
          <InlineAlert kind="error" testId="login-error">
            {error}
          </InlineAlert>
        ) : null}
        <form className="form" onSubmit={(e) => void submit(e)} noValidate data-testid="login-form">
          <div className={`field ${usernameError ? 'has-error' : ''}`}>
            <label className="field-label" htmlFor="login-username">
              用户名
            </label>
            <input
              id="login-username"
              className="input"
              type="text"
              autoComplete="username"
              autoFocus
              placeholder="例如：alice"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              disabled={busy}
              data-testid="login-username"
            />
            {usernameError ? (
              <div className="field-error" data-testid="error-login-username">
                {usernameError}
              </div>
            ) : null}
          </div>
          <div className={`field ${passwordError ? 'has-error' : ''}`}>
            <label className="field-label" htmlFor="login-password">
              密码
            </label>
            <input
              id="login-password"
              className="input"
              type="password"
              autoComplete="current-password"
              placeholder="请输入密码"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              disabled={busy}
              data-testid="login-password"
            />
            {passwordError ? (
              <div className="field-error" data-testid="error-login-password">
                {passwordError}
              </div>
            ) : null}
          </div>
          <button type="submit" className="btn btn-primary btn-block" disabled={busy} data-testid="login-submit">
            {busy ? (redirecting ? '正在进入…' : '登录中…') : '登录'}
          </button>
        </form>
        <div className="auth-footnote">
          <p>首次登录或管理员重置密码后，必须先修改初始密码才能进入系统。</p>
          <p>账号不开放自注册；如需账号、重置密码或停用账号，请联系系统管理员。</p>
        </div>
      </div>
    </div>
  );
}
