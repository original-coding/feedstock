import type { ReactNode } from 'react';
import {
  CheckCircle,
  FileText,
  Folder,
  Key,
  LogOut,
  Lock,
  Plug,
  Search,
  Shield,
  ShieldCheck,
  User,
  Users,
  type LucideIcon,
} from 'lucide-react';
import { Link, useRouter } from '../router/router';
import { useAuth } from '../auth/AuthProvider';
import { Badge, BrandMark } from './ui';

interface NavItem {
  to: string;
  label: string;
  testId: string;
  adminOnly?: boolean;
  group: 'data' | 'collab' | 'system';
  icon: LucideIcon;
}

const GROUP_LABELS: Record<NavItem['group'], string> = {
  data: '数据',
  collab: '协作',
  system: '系统',
};

const NAV_ITEMS: NavItem[] = [
  { to: '/discover', label: '发现', testId: 'nav-discover', group: 'data', icon: Search },
  { to: '/manage', label: '管理', testId: 'nav-manage', group: 'data', icon: Folder },
  { to: '/todos', label: '待办', testId: 'nav-todos', group: 'collab', icon: CheckCircle },
  { to: '/grants', label: '授权', testId: 'nav-grants', group: 'collab', icon: Shield },
  { to: '/connectors', label: '连接器', testId: 'nav-connectors', group: 'system', icon: Plug },
  { to: '/pats', label: '个人令牌', testId: 'nav-pats', group: 'system', icon: Key },
  { to: '/groups', label: '用户组', testId: 'nav-groups', group: 'system', icon: Users },
  { to: '/users', label: '用户', testId: 'nav-users', adminOnly: true, group: 'system', icon: User },
  { to: '/audit', label: '审计', testId: 'nav-audit', group: 'system', icon: FileText },
];

const PAGE_TITLES: Record<string, string> = {
  '/discover': '发现',
  '/manage': '数据管理',
  '/todos': '待办',
  '/grants': '授权',
  '/connectors': '连接器',
  '/pats': '个人令牌',
  '/groups': '用户组',
  '/users': '用户',
  '/audit': '审计',
};

export function Layout({ children }: { children: ReactNode }) {
  const { user, isAdmin, logout } = useAuth();
  const { path } = useRouter();
  const visible = NAV_ITEMS.filter((item) => !item.adminOnly || isAdmin);
  const pageTitle = PAGE_TITLES[path] ?? '工作台';

  const isActive = (to: string) => path === to || path.startsWith(`${to}/`);

  return (
    <div className="app-shell">
      <aside className="app-sidebar">
        <Link to="/discover" className="sidebar-brand" data-testid="brand">
          <BrandMark />
          <span className="sidebar-brand-text">
            <span className="brand-name">feedstock</span>
            <span className="brand-sub">数据目录</span>
          </span>
          </Link>

        <nav className="sidebar-nav" aria-label="主导航">
            {visible.map((item, idx) => {
              const prev = visible[idx - 1];
            const Icon = item.icon;
              return (
              <div key={item.to} className="sidebar-nav-group">
                {!prev || prev.group !== item.group ? (
                  <div className="sidebar-section-title">{GROUP_LABELS[item.group]}</div>
                ) : null}
                  <Link
                    to={item.to}
                  className={`side-nav-item ${isActive(item.to) ? 'active' : ''}`}
                    aria-current={isActive(item.to) ? 'page' : undefined}
                    data-testid={item.testId}
                  >
                  <Icon size={17} strokeWidth={1.8} aria-hidden="true" />
                  <span>{item.label}</span>
                  </Link>
              </div>
              );
            })}
          </nav>

        <div className="sidebar-footer">
            {user ? (
              <>
              <div className="sidebar-user" data-testid="current-user">
                <span className="sidebar-avatar" aria-hidden="true">
                    {(user.display_name || user.username).slice(0, 1).toUpperCase()}
                  </span>
                <span className="sidebar-user-text">
                  <span className="sidebar-user-name" data-testid="current-user-name">
                      {user.display_name}
                    </span>
                  <span className="sidebar-user-meta">
                    <span>@{user.username}</span>
                      {isAdmin ? (
                        <Badge tone="purple" testId="admin-badge">
                          管理员
                        </Badge>
                      ) : null}
                    </span>
                  </span>
                </div>
              <div className="sidebar-user-actions">
                <Link to="/change-password" className="btn btn-ghost btn-sm" data-testid="nav-change-password">
                  <Lock size={14} aria-hidden="true" />
                  修改密码
                </Link>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => void logout()} data-testid="logout-btn">
                  <LogOut size={14} aria-hidden="true" />
                  退出
                </button>
              </div>
              </>
            ) : null}
          </div>
      </aside>

      <div className="app-body">
        <header className="app-topbar">
          <span className="topbar-title">{pageTitle}</span>
          <span className="topbar-meta">
            <ShieldCheck size={15} aria-hidden="true" />
            原始数据不出域
          </span>
      </header>
      <main className="app-main">{children}</main>
      </div>
    </div>
  );
}
