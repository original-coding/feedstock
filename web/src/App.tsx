import { useEffect, type ReactNode } from 'react';
import { RouterProvider, useRouter } from './router/router';
import { ToastProvider } from './components/Toast';
import { AuthProvider, useAuth } from './auth/AuthProvider';
import { DownloadProvider } from './components/DownloadProvider';
import { Layout } from './components/Layout';
import { ForbiddenState } from './components/ui';
import { LoginPage } from './pages/LoginPage';
import { ChangePasswordPage } from './pages/ChangePasswordPage';
import { OAuthCallbackPage } from './pages/OAuthCallbackPage';
import { DiscoverPage } from './pages/DiscoverPage';
import { ManagePage } from './pages/ManagePage';
import { TodosPage } from './pages/TodosPage';
import { GrantsPage } from './pages/GrantsPage';
import { PatsPage } from './pages/PatsPage';
import { ConnectorsPage } from './pages/ConnectorsPage';
import { UsersPage } from './pages/UsersPage';
import { GroupsPage } from './pages/GroupsPage';
import { AuditPage } from './pages/AuditPage';

const ROUTES = ['/discover', '/manage', '/todos', '/grants', '/pats', '/connectors', '/users', '/groups', '/audit'];

function normalizePath(raw: string): string {
  if (!raw || raw === '/') return '/';
  return raw.replace(/\/+$/, '') || '/';
}

function Splash({ label = '正在恢复会话…' }: { label?: string }) {
  return (
    <div className="splash" data-testid="splash" role="status">
      <div className="splash-brand">
        <span className="brand-mark" aria-hidden="true">
          ▤
        </span>
        <span className="splash-name">feedstock</span>
      </div>
      <div className="splash-loading">
        <span className="spinner" aria-hidden="true" />
        <span>{label}</span>
      </div>
    </div>
  );
}

function OfflineScreen({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <div className="splash" data-testid="offline-screen" role="alert">
      <div className="splash-brand">
        <span className="brand-mark" aria-hidden="true">
          ▤
        </span>
        <span className="splash-name">feedstock</span>
      </div>
      <div className="offline-card">
        <div className="state-icon state-icon-error" aria-hidden="true">
          !
        </div>
        <h1>无法连接中心服务</h1>
        <p>{message}</p>
        <p className="muted small">
          请确认中心服务已启动、网络可达；若你正在使用自签证书环境，请确认浏览器已信任组织 CA（或按部署文档导入 CA 后重启浏览器）。
        </p>
        <div className="offline-actions">
          <button type="button" className="btn btn-primary" onClick={onRetry} data-testid="offline-retry">
            重试连接
          </button>
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => {
              window.location.assign('/login');
            }}
          >
            前往登录页
          </button>
        </div>
      </div>
    </div>
  );
}

function AppRoutes() {
  const { status, isAdmin, bootstrapError, retryBootstrap } = useAuth();
  const { path: rawPath, navigate } = useRouter();
  const path = normalizePath(rawPath);

  useEffect(() => {
    if (status === 'loading' || status === 'offline') return;
    if (path === '/login') {
      if (status === 'authenticated') navigate('/discover', { replace: true });
      return;
    }
    if (path === '/oauth/callback') return;
    if (path === '/change-password') {
      if (status === 'authenticated' || status === 'password_change') return;
      navigate('/login', { replace: true });
      return;
    }
    if (path === '/' || !ROUTES.includes(path)) {
      navigate(status === 'authenticated' ? '/discover' : '/login', { replace: true });
      return;
    }
    if (status !== 'authenticated') navigate('/login', { replace: true });
  }, [status, path, navigate]);

  if (path === '/oauth/callback') return <OAuthCallbackPage />;
  if (status === 'loading') return <Splash />;
  if (status === 'offline') {
    return <OfflineScreen message={bootstrapError ?? '无法连接中心服务，请稍后重试'} onRetry={() => void retryBootstrap()} />;
  }
  if (path === '/login') {
    return status === 'authenticated' ? <Splash label="正在进入数据目录…" /> : <LoginPage />;
  }
  if (path === '/change-password') {
    if (status === 'authenticated' || status === 'password_change') return <ChangePasswordPage />;
    return <Splash label="正在跳转登录…" />;
  }
  if (status !== 'authenticated') return <Splash label="正在跳转登录…" />;
  if (path === '/' || !ROUTES.includes(path)) return <Splash label="正在跳转…" />;

  let page: ReactNode;
  switch (path) {
    case '/discover':
      page = <DiscoverPage />;
      break;
    case '/manage':
      page = <ManagePage />;
      break;
    case '/todos':
      page = <TodosPage />;
      break;
    case '/grants':
      page = <GrantsPage />;
      break;
    case '/pats':
      page = <PatsPage />;
      break;
    case '/connectors':
      page = <ConnectorsPage />;
      break;
    case '/groups':
      page = <GroupsPage />;
      break;
    case '/users':
      page = isAdmin ? (
        <UsersPage />
      ) : (
        <ForbiddenState
          title="无权限访问用户管理"
          description="用户管理仅系统管理员可访问。如需账号相关操作，请联系系统管理员。"
        />
      );
      break;
    case '/audit':
      page = <AuditPage />;
      break;
    default:
      page = <Splash label="正在跳转…" />;
  }
  return <Layout>{page}</Layout>;
}

export function App() {
  return (
    <RouterProvider>
      <ToastProvider>
        <AuthProvider>
          <DownloadProvider>
            <AppRoutes />
          </DownloadProvider>
        </AuthProvider>
      </ToastProvider>
    </RouterProvider>
  );
}
