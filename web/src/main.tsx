import { Component, type ErrorInfo, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import './styles.css';

class ErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error): { error: Error } {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    // 仅记录错误消息与组件栈，不记录任何 token / 响应体
    console.error('[feedstock-web] 页面渲染异常', error.message, info.componentStack);
  }

  render() {
    if (this.state.error) {
      return (
        <div className="splash" data-testid="fatal-error">
          <div className="offline-card">
            <div className="state-icon state-icon-error" aria-hidden="true">
              !
            </div>
            <h1>页面出现异常</h1>
            <p>界面渲染遇到未预期错误。请刷新页面重试；若问题持续，请联系管理员并提供发生时间。</p>
            <div className="offline-actions">
              <button type="button" className="btn btn-primary" onClick={() => window.location.reload()}>
                刷新页面
              </button>
              <button type="button" className="btn btn-secondary" onClick={() => window.location.assign('/login')}>
                前往登录页
              </button>
            </div>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

const container = document.getElementById('root');
if (!container) throw new Error('缺少 #root 挂载点');
createRoot(container).render(
  <ErrorBoundary>
    <App />
  </ErrorBoundary>,
);
