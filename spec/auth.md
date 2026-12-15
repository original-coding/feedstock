# 认证、会话与凭据使用约定

> 状态：草案，待评审 · 2026-12-15

本文补充 OpenAPI 的安全模型。cookie 名称、客户端 ID 和具体端点属于本轮草案默认值。

## 1. 主体与请求头

| 主体 | 使用方式 | 说明 |
| --- | --- | --- |
| 网页用户 access token | `Authorization: Bearer <JWT>` | OAuth2 Authorization Code + PKCE 签发；约 30 分钟 |
| 用户 PAT | `Authorization: Bearer <PAT>` | CLI/数据接入使用；与网页用户权限等同，当前不区分 scope |
| 连接器凭据 | `X-Feedstock-Connector-Token: <credential>` | 状态上报、接入提交、ticket 核销；不能用于用户操作 |
| ticket | 连接器取数接口的 `Authorization: Bearer <ticket>` | 仅用于连接器取数；不能访问中心 API |
| 网页登录会话 | `feedstock_session` cookie | 用于登录、改密、OAuth 授权；不能作为 API 通用用户凭据 |

服务端按接口要求验证主体。连接器接入提交需要同时有用户 PAT 和连接器凭据；连接器心跳、ticket 核销只需要连接器凭据。

## 2. 网页登录与 OAuth2

除 `/oauth/authorize` 按 OAuth2 标准使用浏览器 GET 跳转外，本契约的业务端点使用 POST；路径不含变量，ID 和过滤条件通过查询参数传递。

### 2.1 流程

1. 用户通过 `POST /auth/login` 提交用户名和密码，服务端建立 `feedstock_session`。
2. 如果响应 `password_change_required: true`，用户必须先调用 `POST /auth/password` 修改密码；修改完成前不能授权。
3. SPA 使用 PKCE S256 调用 `GET /oauth/authorize`：
   - `response_type=code`
   - `client_id=feedstock-web`
   - `redirect_uri` 为同源 SPA 回调地址（草案为 `/oauth/callback`）
   - `code_challenge` 与 `code_challenge_method=S256`
   - `state`
4. 授权成功后，浏览器被重定向到 `redirect_uri?code=...&state=...`。
5. SPA 调用 `POST /oauth/token`，用 `code` 和 `code_verifier` 换取 access token；refresh token 由服务端写入 HttpOnly cookie，不出现在响应体中。
6. 刷新时 SPA 调用 `POST /oauth/token`，使用 `grant_type=refresh_token`；refresh token 从 cookie 读取并轮换。

`/oauth/authorize` 要求有效登录会话且已完成强制改密；缺少会话时返回 `401 auth.login_required`，由 SPA 引导重新登录。当前不把它作为未登录用户的自动登录入口。

### 2.2 Token 生命周期

- access token：JWT，约 30 分钟。claims 至少包含 `iss`、`sub`、`aud`、`iat`、`exp`、`jti`；不包含权限声明或密级。
- refresh token：不透明随机 token，约 8 小时；服务端只保存可验证哈希；每次刷新轮换，旧 token 失效。
- 登录会话：用于登录和授权，建议约 8 小时；退出、改密、停用或刷新令牌失效时结束。
- 停用用户时立即撤销其网页登录会话、refresh token 和全部 PAT；access token 仍可能在内网有效期内被用于解析，但服务端每次请求检查当前用户状态，停用立即生效。
- 客户端不能信任 JWT 中的角色；角色、可见性和授权状态都由服务端按当前数据裁决。

### 2.3 Cookie（草案）

| cookie | 属性 | 用途 |
| --- | --- | --- |
| `feedstock_session` | HttpOnly、Secure、SameSite=Strict；Path=/api/v1 | 登录会话 |
| `feedstock_refresh` | HttpOnly、Secure、SameSite=Strict；Path=/api/v1 | refresh token |

cookie 写入/刷新接口和带 cookie 的状态变更接口应做 Origin/CSRF 校验。SPA 不使用 localStorage/sessionStorage 保存 token。

### 2.4 密码

- 密码仅允许 ASCII 字符，至少 8 位，且同时包含字母和数字。
- 首次登录和管理员重置后必须改密；改密需要当前密码和新密码。
- MVP 不做登录失败锁定；登录成功和失败都记录日志/审计，不记录密码。

## 3. PAT

- 用户可在 Web/API 创建多个命名 PAT；默认有效期 30 天，可单独设置。
- 创建响应中的明文只返回一次；服务端只保存哈希。
- PAT 与网页会话权限等同；撤销、过期或用户停用后立即失效。
- PAT 使用 `Authorization: Bearer <PAT>`；不提供额外 scope。

## 4. 连接器凭据

- 每个连接器有独立凭据；创建或重置时只显示一次；可撤销。
- 连接器凭据通过 `X-Feedstock-Connector-Token` 传递，只在状态上报、接入提交和 ticket 核销等连接器接口验证。
- 接入提交同时需要用户 PAT；连接器凭据不能代替用户身份。
- 连接器凭据不能用于用户 API，也不能作为取数 ticket 的替代。

## 5. ticket

- 用户向中心请求取数后，中心签发一次性 ticket，有效期 5 分钟，绑定用户、连接器、文件 ID、文件 hash 和 `fetch_raw` 动作。
- ticket 只在连接器取数接口的 `Authorization: Bearer <ticket>` 中使用；中心不把 ticket 放入 URL。
- 连接器在返回数据前调用中心核销；中心重新检查用户、授权、可见性和 hash。核销成功后 ticket 立即失效。
- 中心只审计 ticket 的签发和核销，不记录下载是否完成；连接器不回传下载结果。
