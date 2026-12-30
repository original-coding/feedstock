import { useEffect, useState, type ReactNode } from 'react';
import { Database } from 'lucide-react';
import { Link } from '../router/router';

export function BrandMark() {
  return (
    <span className="brand-mark" aria-hidden="true">
      <Database size={16} strokeWidth={2.1} />
    </span>
  );
}

export type BadgeTone =
  | 'neutral'
  | 'green'
  | 'blue'
  | 'amber'
  | 'red'
  | 'purple'
  | 'teal'
  | 'gray';

export function Badge({
  tone = 'neutral',
  children,
  title,
  testId,
}: {
  tone?: BadgeTone;
  children: ReactNode;
  title?: string;
  testId?: string;
}) {
  return (
    <span className={`badge badge-${tone}`} title={title} data-testid={testId}>
      {children}
    </span>
  );
}

export function PageHeader({
  title,
  description,
  actions,
  testId,
}: {
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  testId?: string;
}) {
  return (
    <div className="page-header" data-testid={testId}>
      <div>
        <h1>{title}</h1>
        {description ? <p className="page-description">{description}</p> : null}
      </div>
      {actions ? <div className="page-actions">{actions}</div> : null}
    </div>
  );
}

export function InlineAlert({
  kind = 'info',
  children,
  testId,
  onClose,
}: {
  kind?: 'error' | 'success' | 'info' | 'warning';
  children: ReactNode;
  testId?: string;
  onClose?: () => void;
}) {
  return (
    <div className={`alert alert-${kind}`} role={kind === 'error' ? 'alert' : 'status'} data-testid={testId}>
      <div className="alert-body">{children}</div>
      {onClose ? (
        <button type="button" className="alert-close" aria-label="关闭" onClick={onClose}>
          ×
        </button>
      ) : null}
    </div>
  );
}

export function Loading({ label = '加载中…' }: { label?: string }) {
  return (
    <div className="state-block" data-testid="loading" role="status">
      <span className="spinner" aria-hidden="true" />
      <span>{label}</span>
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
  testId,
}: {
  title: string;
  description?: ReactNode;
  action?: ReactNode;
  testId?: string;
}) {
  return (
    <div className="state-block empty-state" data-testid={testId ?? 'empty-state'}>
      <div className="state-icon" aria-hidden="true">
        ◌
      </div>
      <h3>{title}</h3>
      {description ? <p>{description}</p> : null}
      {action ? <div className="state-action">{action}</div> : null}
    </div>
  );
}

export function ErrorState({
  title = '加载失败',
  message,
  onRetry,
  testId,
}: {
  title?: string;
  message: string;
  onRetry?: () => void;
  testId?: string;
}) {
  return (
    <div className="state-block error-state" role="alert" data-testid={testId ?? 'error-state'}>
      <div className="state-icon state-icon-error" aria-hidden="true">
        !
      </div>
      <h3>{title}</h3>
      <p>{message}</p>
      {onRetry ? (
        <div className="state-action">
          <button type="button" className="btn btn-secondary" onClick={onRetry} data-testid="retry-btn">
            重试
          </button>
        </div>
      ) : null}
    </div>
  );
}

export function ForbiddenState({
  title = '无权限访问',
  description = '当前账号没有访问该页面的权限。如需访问，请联系系统管理员。',
}: {
  title?: string;
  description?: string;
}) {
  return (
    <div className="state-block forbidden-state" data-testid="forbidden-state">
      <div className="state-icon state-icon-error" aria-hidden="true">
        ⛔
      </div>
      <h3>{title}</h3>
      <p>{description}</p>
      <div className="state-action">
        <Link to="/discover" className="btn btn-secondary">
          返回发现
        </Link>
      </div>
    </div>
  );
}

export function Field({
  label,
  htmlFor,
  error,
  hint,
  required,
  children,
  className,
}: {
  label: ReactNode;
  htmlFor?: string;
  error?: string;
  hint?: ReactNode;
  required?: boolean;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={`field ${error ? 'has-error' : ''} ${className ?? ''}`}>
      <label htmlFor={htmlFor} className="field-label">
        {label}
        {required ? <span className="required-mark">*</span> : null}
      </label>
      {children}
      {error ? (
        <div className="field-error" data-testid={htmlFor ? `error-${htmlFor}` : undefined}>
          {error}
        </div>
      ) : hint ? (
        <div className="field-hint">{hint}</div>
      ) : null}
    </div>
  );
}

export function Modal({
  title,
  subtitle,
  onClose,
  children,
  footer,
  size = 'md',
  testId,
  busy,
}: {
  title: string;
  subtitle?: ReactNode;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  size?: 'sm' | 'md' | 'lg' | 'xl';
  testId?: string;
  busy?: boolean;
}) {
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose, busy]);

  return (
    <div
      className="modal-overlay"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !busy) onClose();
      }}
    >
      <div
        className={`modal modal-${size}`}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        data-testid={testId ?? 'modal'}
      >
        <div className="modal-header">
          <div>
            <h2>{title}</h2>
            {subtitle ? <p className="modal-subtitle">{subtitle}</p> : null}
          </div>
          <button type="button" className="icon-btn" aria-label="关闭" onClick={onClose} disabled={busy}>
            ×
          </button>
        </div>
        <div className="modal-body">{children}</div>
        {footer ? <div className="modal-footer">{footer}</div> : null}
      </div>
    </div>
  );
}

export function ConfirmDialog({
  title,
  message,
  children,
  confirmLabel = '确认',
  cancelLabel = '取消',
  tone = 'primary',
  busy = false,
  error,
  onConfirm,
  onCancel,
  testId,
}: {
  title: string;
  message?: ReactNode;
  children?: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: 'primary' | 'danger';
  busy?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
  testId?: string;
}) {
  return (
    <Modal
      title={title}
      onClose={onCancel}
      size="sm"
      busy={busy}
      testId={testId ?? 'confirm-dialog'}
      footer={
        <>
          <button type="button" className="btn btn-secondary" onClick={onCancel} disabled={busy} data-testid="cancel-btn">
            {cancelLabel}
          </button>
          <button
            type="button"
            className={`btn ${tone === 'danger' ? 'btn-danger' : 'btn-primary'}`}
            onClick={onConfirm}
            disabled={busy}
            data-testid="confirm-btn"
          >
            {busy ? '处理中…' : confirmLabel}
          </button>
        </>
      }
    >
      {message ? <div className="confirm-message">{message}</div> : null}
      {children}
      {error ? (
        <InlineAlert kind="error" testId="confirm-error">
          {error}
        </InlineAlert>
      ) : null}
    </Modal>
  );
}

/** 折叠的技术详情：原始 ID / 协议字段 / SHA-256 等默认收起，不占据主流程视觉。 */
export function TechDetails({
  summary = '技术详情',
  children,
  testId,
  toggleTestId,
  defaultOpen = false,
}: {
  summary?: ReactNode;
  children: ReactNode;
  testId?: string;
  toggleTestId?: string;
  defaultOpen?: boolean;
}) {
  return (
    <details className="tech-details" data-testid={testId} open={defaultOpen || undefined}>
      <summary
        className="tech-details-summary"
        data-testid={toggleTestId ?? (testId ? `${testId}-toggle` : undefined)}
      >
        {summary}
      </summary>
      <div className="tech-details-body">{children}</div>
    </details>
  );
}

export function CopyButton({
  value,
  label = '复制',
  testId,
}: {
  value: string;
  label?: string;
  testId?: string;
}) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };
  return (
    <button type="button" className="copy-btn" onClick={copy} data-testid={testId}>
      {copied ? '已复制' : label}
    </button>
  );
}

/** 技术字段行：标签 + 等宽值 + 可选复制按钮（用于技术详情内）。 */
export function TechField({
  label,
  value,
  testId,
  copyValue,
}: {
  label: ReactNode;
  value: ReactNode;
  testId?: string;
  copyValue?: string;
}) {
  return (
    <div className="tech-field" data-testid={testId}>
      <span className="tech-label">{label}</span>
      <code className="tech-value mono">{value}</code>
      {copyValue ? <CopyButton value={copyValue} testId={testId ? `${testId}-copy` : undefined} /> : null}
    </div>
  );
}

/** 一次性明文展示（PAT / 连接器凭据 / 初始密码 / 重置密码）；关闭后不再保留。 */
export function OneTimeSecret({
  title,
  value,
  hint,
  onDismiss,
  dismissLabel = '我已保存，关闭',
  testId = 'one-time-secret',
  hideActions = false,
}: {
  title: string;
  value: string;
  hint?: ReactNode;
  onDismiss: () => void;
  dismissLabel?: string;
  testId?: string;
  /** 弹窗底部已有确认按钮时隐藏内部按钮，避免重复。 */
  hideActions?: boolean;
}) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };
  return (
    <div className="one-time-secret" data-testid={testId}>
      <div className="one-time-title">⚠ {title}</div>
      <div className="one-time-value-row">
        <code className="one-time-value" data-testid="secret-value">
          {value}
        </code>
        <button type="button" className="btn btn-secondary btn-sm" onClick={copy} data-testid="copy-secret-btn">
          {copied ? '已复制' : '复制'}
        </button>
      </div>
      <p className="one-time-hint">
        {hint ?? '该明文只显示这一次，关闭后无法再次查看，请立即保存到安全位置。'}
      </p>
      {hideActions ? null : (
        <div className="one-time-actions">
          <button type="button" className="btn btn-primary btn-sm" onClick={onDismiss} data-testid="dismiss-secret-btn">
            {dismissLabel}
          </button>
        </div>
      )}
    </div>
  );
}

export function Pagination({
  page,
  pageSize,
  total,
  onChange,
  testId = 'pagination',
}: {
  page: number;
  pageSize: number;
  total: number;
  onChange: (page: number) => void;
  testId?: string;
}) {
  const totalPages = Math.max(1, Math.ceil(total / Math.max(1, pageSize)));
  const safePage = Math.min(Math.max(1, page), totalPages);
  return (
    <div className="pagination" data-testid={testId}>
      <span className="pagination-info" data-testid="page-info">
        第 {safePage} / {totalPages} 页 · 共 {total} 项
      </span>
      <div className="pagination-buttons">
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() => onChange(safePage - 1)}
          disabled={safePage <= 1}
          data-testid="prev-page"
        >
          上一页
        </button>
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() => onChange(safePage + 1)}
          disabled={safePage >= totalPages}
          data-testid="next-page"
        >
          下一页
        </button>
      </div>
    </div>
  );
}

export function BusyButton({
  busy,
  children,
  busyLabel,
  ...rest
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { busy?: boolean; busyLabel?: string }) {
  return (
    <button type="button" {...rest} disabled={rest.disabled || busy}>
      {busy ? (busyLabel ?? '处理中…') : children}
    </button>
  );
}
