import type { ReactNode } from 'react';
import { Link, useRouter } from '../router/router';
import { useAuth } from '../auth/AuthProvider';
import { Badge } from './ui';

interface NavItem {
  to: string;
  label: string;
  testId: string;
  adminOnly?: boolean;
  group: 'data' | 'collab' | 'admin';
}

const NAV_ITEMS: NavItem[] = [
  { to: '/discover', label: '发现', testId: 'nav-discover', group: 'data' },
  { to: '/manage', label: '管理', testId: 'nav-manage', group: 'data' },
  { to: '/todos', label: '待办', testId: 'nav-todos', group: 'collab' },
  { to: '/grants', label: '授权', testId: 'nav-grants', group: 'collab' },
  { to: '/connectors', label: '连接器', testId: 'nav-connectors', group: 'admin' },
  { to: '/pats', label: 'PAT', testId: 'nav-pats', group: 'admin' },
  { to: '/groups', label: '用户组', testId: 'nav-groups', group: 'admin' },
  { to: '/users', label: '用户', testId: 'nav-users', adminOnly: true, group: 'admin' },
  { to: '/audit', label: '审计', testId: 'nav-audit', group: 'admin' },
];

export function Layout({ children }: { children: ReactNode }) {
  const { user, isAdmin, logout } = useAuth();
  const { path } = useRouter();
  const visible = NAV_ITEMS.filter((item) => !item.adminOnly || isAdmin);

  const isActive = (to: string) => path === to || path.startsWith(`${to}/`);

  return (
    <div className="app-shell">
      <header className="app-header">
        <div className="header-inner">
          <Link to="/discover" className="brand" data-testid="brand">
            <span className="brand-mark" aria-hidden="true">
              ▤
            </span>
            <span className="brand-name">feedstock</span>
            <span className="brand-sub">数据目录</span>
          </Link>
          <nav className="main-nav" aria-label="主导航">
            {visible.map((item, idx) => {
              const prev = visible[idx - 1];
              const showDivider = prev && prev.group !== item.group;
              return (
                <span key={item.to} className="nav-item-wrap">
                  {showDivider ? <span className="nav-divider" aria-hidden="true" /> : null}
                  <Link
                    to={item.to}
                    className={`nav-link ${isActive(item.to) ? 'active' : ''}`}
                    aria-current={isActive(item.to) ? 'page' : undefined}
                    data-testid={item.testId}
                  >
                    {item.label}
                  </Link>
                </span>
              );
            })}
          </nav>
          <div className="user-area">
            {user ? (
              <>
                <div className="user-ident" data-testid="current-user">
                  <span className="user-avatar" aria-hidden="true">
                    {(user.display_name || user.username).slice(0, 1).toUpperCase()}
                  </span>
                  <span className="user-text">
                    <span className="user-name" data-testid="current-user-name">
                      {user.display_name}
                    </span>
                    <span className="user-meta">
                      @{user.username}
                      {isAdmin ? (
                        <Badge tone="purple" testId="admin-badge">
                          管理员
                        </Badge>
                      ) : null}
                    </span>
                  </span>
                </div>
                <Link to="/change-password" className="btn btn-ghost btn-sm" data-testid="nav-change-password">
                  修改密码
                </Link>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => void logout()} data-testid="logout-btn">
                  退出登录
                </button>
              </>
            ) : null}
          </div>
        </div>
      </header>
      <main className="app-main">{children}</main>
      <footer className="app-footer">
        <span>feedstock MVP · 原始数据不出域 · 中心只索引描述符</span>
        <span>发现 · 申请 · 审批 · 直连取数 · 审计</span>
      </footer>
    </div>
  );
}
