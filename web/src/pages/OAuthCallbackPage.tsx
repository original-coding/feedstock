import { useEffect, useRef, useState } from 'react';
import { useAuth } from '../auth/AuthProvider';
import { describeError } from '../lib/problem';
import { useRouter } from '../router/router';
import { InlineAlert, Loading } from '../components/ui';

export function OAuthCallbackPage() {
  const { handleOAuthCallback } = useAuth();
  const { navigate } = useRouter();
  const [error, setError] = useState<string | null>(null);
  const startedRef = useRef(false);

  useEffect(() => {
    if (startedRef.current) return;
    startedRef.current = true;
    (async () => {
      try {
        await handleOAuthCallback(window.location.search);
        // 成功后清理 URL 中的 code/state，并进入发现页
        navigate('/discover', { replace: true });
      } catch (err) {
        // 失败后不保留 URL 中的授权码/state
        try {
          window.history.replaceState(null, '', '/oauth/callback');
        } catch {
          // 忽略
        }
        setError(describeError(err));
      }
    })();
  }, [handleOAuthCallback, navigate]);

  return (
    <div className="auth-layout">
      <div className="auth-card" data-testid="oauth-callback">
        <div className="auth-brand">
          <span className="brand-mark" aria-hidden="true">
            ▤
          </span>
          <div>
            <div className="auth-brand-name">feedstock</div>
            <div className="auth-brand-sub">数据目录 · 正在登录</div>
          </div>
        </div>
        {error ? (
          <>
            <h1>登录未完成</h1>
            <InlineAlert kind="error" testId="oauth-error">
              {error}
            </InlineAlert>
            <p className="auth-desc">授权码可能已过期或已被使用。请返回登录页重新登录。</p>
            <button
              type="button"
              className="btn btn-primary btn-block"
              onClick={() => navigate('/login', { replace: true })}
              data-testid="oauth-retry-login"
            >
              返回登录页
            </button>
          </>
        ) : (
          <>
            <h1>正在完成登录…</h1>
            <Loading label="正在校验 state 并换取访问令牌（PKCE S256）…" />
            <p className="auth-desc">访问令牌只保存在页面内存中；刷新凭证由 HttpOnly Cookie 承载。</p>
          </>
        )}
      </div>
    </div>
  );
}
