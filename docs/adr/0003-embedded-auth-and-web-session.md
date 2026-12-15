# 内嵌身份能力与 Web 会话模型

> 状态：已接受 · 2026-12-15

MVP 不引入独立身份服务（如 Keycloak 或其他外部 IdP）；中心内嵌 OAuth2 Authorization Code + PKCE 授权服务，使用成熟协议库实现协议，不自行实现协议状态机。Web 采用 React + TypeScript + Vite 单页应用，与中心同源部署；access token 只保存在内存，refresh token 使用 HttpOnly、Secure、SameSite cookie，不使用 localStorage/sessionStorage 保存 token。Web 也作为取数调用方，按同一套中心 API 签发 ticket 后直连连接器下载。

**后果**

- 当前版本没有 SSO、MFA 和外部身份源；后续接 SSO 时需要在中心内嵌实现与外部 IdP 之间划出迁移边界。
- 登录、刷新轮换、停用即时失效、XSS/CSRF 防护和浏览器 token 行为需要安全负向验收。
- Web 下载需要调用方本机信任连接器证书，并配置允许的 Web 来源。

**考虑过的替代方案**：使用独立 IdP；BFF 持有 token、浏览器只拿会话 cookie；token 放浏览器持久存储。前两者在当前范围内增加组件或规则解释成本，最后一种安全性更差。
