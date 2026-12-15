import { useState, type FormEvent } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { ApiError, describeError, fieldMessage } from '../lib/problem';
import {
  PASSWORD_HINT,
  validatePassword,
  validatePasswordChange,
} from '../lib/validation';
import { InlineAlert } from '../components/ui';
import { Link } from '../router/router';

export function ChangePasswordPage() {
  const { status, pendingUser, user, changePassword, logout } = useAuth();
  const forced = status === 'password_change';
  const targetUser = pendingUser ?? user;

  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [busy, setBusy] = useState(false);
  const [redirecting, setRedirecting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [currentError, setCurrentError] = useState<string | undefined>();
  const [nextError, setNextError] = useState<string | undefined>();
  const [confirmError, setConfirmError] = useState<string | undefined>();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setCurrentError(undefined);
    setNextError(undefined);
    setConfirmError(undefined);
    const errs = validatePasswordChange(current, next, confirm);
    setCurrentError(errs.current);
    setNextError(errs.new_password);
    setConfirmError(errs.confirm);
    if (errs.current || errs.new_password || errs.confirm) return;

    setBusy(true);
    try {
      await changePassword(current, next);
      setRedirecting(true);
      // changePassword 成功后 AuthProvider 会用新密码重新登录并触发 PKCE 整页跳转
    } catch (err) {
      if (err instanceof ApiError && err.code === 'auth.invalid_credentials') {
        setCurrentError('当前密码不正确，请重新输入');
        setError('当前密码不正确，请重新输入');
      } else {
        setError(describeError(err));
        const cErr = fieldMessage(err, 'current_password');
        const nErr = fieldMessage(err, 'new_password');
        if (cErr) setCurrentError(cErr);
        if (nErr) setNextError(nErr);
      }
      setBusy(false);
    }
  };

  const nextMsg = validatePassword(next);

  return (
    <div className="auth-layout">
      <div className="auth-card auth-card-wide">
        <div className="auth-brand">
          <span className="brand-mark" aria-hidden="true">
            ▤
          </span>
          <div>
            <div className="auth-brand-name">feedstock</div>
            <div className="auth-brand-sub">数据目录 · 账号安全</div>
          </div>
        </div>
        <h1>{forced ? '修改初始密码' : '修改密码'}</h1>
        {forced ? (
          <InlineAlert kind="warning" testId="forced-password-notice">
            {targetUser ? `${targetUser.display_name}（${targetUser.username}），` : ''}
            你正在使用初始密码或管理员重置后的密码。为保护账号与数据安全，必须先修改密码才能继续使用系统。
          </InlineAlert>
        ) : (
          <p className="auth-desc">修改密码后当前登录会话与全部 refresh token 会被撤销；系统将用新密码自动重新登录，并重新走 PKCE 授权回到应用。</p>
        )}
        {redirecting ? (
          <InlineAlert kind="info" testId="change-password-redirecting">
            密码已修改，正在重新登录并进入数据目录…
          </InlineAlert>
        ) : null}
        {error ? (
          <InlineAlert kind="error" testId="change-password-error">
            {error}
          </InlineAlert>
        ) : null}
        <form className="form" onSubmit={(e) => void submit(e)} noValidate data-testid="change-password-form">
          <div className={`field ${currentError ? 'has-error' : ''}`}>
            <label className="field-label" htmlFor="current-password">
              当前密码<span className="required-mark">*</span>
            </label>
            <input
              id="current-password"
              className="input"
              type="password"
              autoComplete="current-password"
              placeholder={forced ? '请输入初始密码 / 管理员重置后的密码' : '请输入当前密码'}
              value={current}
              onChange={(e) => setCurrent(e.target.value)}
              disabled={busy}
              data-testid="current-password"
            />
            {currentError ? (
              <div className="field-error" data-testid="error-current-password">
                {currentError}
              </div>
            ) : null}
          </div>
          <div className={`field ${nextError || (next && nextMsg) ? 'has-error' : ''}`}>
            <label className="field-label" htmlFor="new-password">
              新密码<span className="required-mark">*</span>
            </label>
            <input
              id="new-password"
              className="input"
              type="password"
              autoComplete="new-password"
              placeholder="请输入新密码"
              value={next}
              onChange={(e) => setNext(e.target.value)}
              disabled={busy}
              data-testid="new-password"
            />
            {nextError || (next && nextMsg) ? (
              <div className="field-error" data-testid="error-new-password">
                {nextError ?? nextMsg}
              </div>
            ) : (
              <div className="field-hint" data-testid="password-policy">
                密码要求：{PASSWORD_HINT}。
              </div>
            )}
          </div>
          <div className={`field ${confirmError ? 'has-error' : ''}`}>
            <label className="field-label" htmlFor="confirm-password">
              确认新密码<span className="required-mark">*</span>
            </label>
            <input
              id="confirm-password"
              className="input"
              type="password"
              autoComplete="new-password"
              placeholder="请再次输入新密码"
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
              disabled={busy}
              data-testid="confirm-password"
            />
            {confirmError ? (
              <div className="field-error" data-testid="error-confirm-password">
                {confirmError}
              </div>
            ) : null}
          </div>
          <button
            type="submit"
            className="btn btn-primary btn-block"
            disabled={busy}
            data-testid="change-password-submit"
          >
            {busy ? (redirecting ? '正在重新登录…' : '提交中…') : forced ? '修改密码并继续' : '修改密码'}
          </button>
        </form>
        <div className="auth-footnote auth-footnote-row">
          {forced ? (
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => void logout()} data-testid="change-password-logout">
              退出登录
            </button>
          ) : (
            <Link to="/discover" className="btn btn-ghost btn-sm">
              返回数据目录
            </Link>
          )}
          <span>密码仅允许 ASCII 可打印字符；忘记密码请联系管理员重置。</span>
        </div>
      </div>
    </div>
  );
}
