// RFC 9457 problem+json 解析与面向用户的中文错误提示。
// 客户端只依据 code/status 判断；detail 仅作辅助展示。

export interface ProblemFieldError {
  field: string;
  message: string;
  code?: string;
}

export interface ProblemBody {
  type?: string;
  title?: string;
  status?: number;
  detail?: string;
  instance?: string;
  code?: string;
  request_id?: string;
  errors?: ProblemFieldError[];
}

export const NETWORK_ERROR_CODE = 'network.error';
export const SESSION_EXPIRED_CODE = 'session.expired';
export const HASH_MISMATCH_CODE = 'hash.mismatch';

/** 稳定错误码 → 面向用户的中文提示。服务端 detail 不作为主提示，避免泄露/生硬英文。 */
export const ERROR_MESSAGES: Record<string, string> = {
  'auth.login_required': '请先登录后再操作',
  'auth.invalid_credentials': '用户名或密码错误，请重新输入',
  'auth.password_change_required': '请先修改初始密码后再继续',
  'auth.token_invalid': '登录状态已失效，请重新登录',
  'auth.token_expired': '登录状态已过期，请重新登录',
  'auth.account_disabled': '账号已停用，请联系管理员',
  'pat.expired': '个人令牌已过期，不能延期；请新建个人令牌',
  'auth.forbidden': '无权限执行该操作（需要管理员）',
  'access.denied': '无权限执行该操作',
  'resource.not_found': '资源不存在或当前不可见',
  'validation.failed': '提交的内容不合法，请检查后重试',
  'version.unsupported': '客户端与中心版本不兼容，请刷新页面或联系管理员',
  'connector.credential_invalid': '连接器凭据无效或已撤销',
  'connector.offline': '连接器离线，暂时无法取数或更新；请稍后重试',
  'connector.conflict': '该项目正在处理中，请稍后重试',
  'ingest.empty_files': '文件列表不能为空',
  'ingest.invalid_snapshot': '快照内容不合法',
  'ingest.hash_mismatch': '内容或快照 hash 校验失败',
  'ingest.classification_change': '已有文件不能修改密级',
  'ingest.unsupported_classification': '密级不受支持或高于项目最高密级',
  'grant.invalid_state': '授权状态已变化，请刷新后重试',
  'grant.expired': '授权或申请已过期，请刷新后重试',
  'ticket.invalid': '取数凭证无效或已失效，请重新下载',
  'ticket.expired': '取数凭证已过期，请重新下载',
  'ticket.used': '取数凭证已被使用，请重新下载',
  'service.unavailable': '服务暂时不可用，请稍后重试',
  'internal.error': '服务内部错误，请稍后重试',
  [NETWORK_ERROR_CODE]: '无法连接中心服务，请检查网络、测试 CA 信任（Windows 需安装 docker/certs/test-ca.crt 并重启浏览器）或端口转发后重试',
  [SESSION_EXPIRED_CODE]: '登录状态已失效，请重新登录',
  [HASH_MISMATCH_CODE]: '文件完整性校验失败：SHA-256 与中心记录不一致，未保存文件',
};

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly title: string;
  readonly detail: string;
  readonly requestId?: string;
  readonly fieldErrors: ProblemFieldError[];
  readonly raw?: ProblemBody;

  constructor(init: {
    status: number;
    code: string;
    title?: string;
    detail?: string;
    requestId?: string;
    fieldErrors?: ProblemFieldError[];
    raw?: ProblemBody;
  }) {
    super(init.detail || init.title || init.code);
    this.name = 'ApiError';
    this.status = init.status;
    this.code = init.code;
    this.title = init.title ?? init.code;
    this.detail = init.detail ?? '';
    this.requestId = init.requestId;
    this.fieldErrors = init.fieldErrors ?? [];
    this.raw = init.raw;
  }
}

/** 客户端侧网络错误（fetch 抛出、DNS/TLS/断网等）。 */
export class NetworkError extends ApiError {
  constructor(detail = '无法连接中心服务，请检查网络、测试 CA 信任（Windows 需安装 docker/certs/test-ca.crt 并重启浏览器）或端口转发后重试') {
    super({ status: 0, code: NETWORK_ERROR_CODE, title: 'Network error', detail });
    this.name = 'NetworkError';
  }
}

export function parseProblem(body: unknown, status: number, fallbackRequestId?: string): ApiError {
  const raw = body && typeof body === 'object' ? (body as ProblemBody) : undefined;
  const code =
    typeof raw?.code === 'string' && raw.code.length > 0
      ? raw.code
      : status === 401
        ? 'auth.login_required'
        : `http.${status}`;
  const requestId = raw?.request_id ?? raw?.instance ?? fallbackRequestId;
  return new ApiError({
    status: typeof raw?.status === 'number' ? raw.status : status,
    code,
    title: typeof raw?.title === 'string' ? raw.title : `HTTP ${status}`,
    detail: typeof raw?.detail === 'string' ? raw.detail : '',
    requestId,
    fieldErrors: Array.isArray(raw?.errors) ? raw.errors : [],
    raw,
  });
}

export async function readProblem(response: Response): Promise<ApiError> {
  const fallbackRequestId = response.headers.get('x-request-id') ?? undefined;
  let body: unknown;
  try {
    const text = await response.text();
    body = text ? JSON.parse(text) : undefined;
  } catch {
    body = undefined;
  }
  return parseProblem(body, response.status, fallbackRequestId);
}

/** 把任意异常转换为面向用户的中文提示。 */
export function describeError(err: unknown): string {
  if (err instanceof ApiError) {
    const mapped = ERROR_MESSAGES[err.code];
    if (mapped) {
      if (err.code === 'validation.failed' && err.fieldErrors.length > 0) {
        return `${mapped}：${err.fieldErrors.map((e) => e.message).join('；')}`;
      }
      return mapped;
    }
    // 未知错误码：优先服务端 detail（契约要求不含敏感信息），再退 title/HTTP 状态。
    if (err.detail) return err.detail;
    if (err.title) return err.title;
    return err.status > 0 ? `请求失败（HTTP ${err.status}）` : '请求失败，请稍后重试';
  }
  if (err instanceof Error) {
    if (/failed to fetch|networkerror|load failed|network request failed/i.test(err.message)) {
      return ERROR_MESSAGES[NETWORK_ERROR_CODE];
    }
    return err.message || '请求失败，请稍后重试';
  }
  return typeof err === 'string' && err ? err : '请求失败，请稍后重试';
}

export function fieldMessage(err: unknown, field: string): string | undefined {
  if (err instanceof ApiError) {
    return err.fieldErrors.find((e) => e.field === field || e.field.startsWith(`${field}.`))?.message;
  }
  return undefined;
}

export function isApiError(err: unknown, code?: string): err is ApiError {
  return err instanceof ApiError && (code === undefined || err.code === code);
}
