'use strict';
// 01 认证与会话：未登录跳转、首次登录强制改密、密码策略错误、PKCE S256、刷新保持登录、登出、
// 管理员重置密码后强制改密、停用用户立即失效、admin 保护、无 token 持久化/泄漏。
const { test, expect } = require('@playwright/test');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let newUserPassword;

test.beforeAll(() => {
  state = env.loadState();
  setup = env.loadSetup();
});

test('未登录跳转登录、首次登录强制改密、密码策略错误、PKCE S256、刷新保持、登出与无 token 泄漏', async ({ browser }) => {
  test.setTimeout(120_000);
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await context.newPage();
  const errors = ui.trackConsole(page);
  const newuser = setup.users.newuser;
  newUserPassword = `NewPass-${setup.runId}-1`;

  // 1) 未登录访问受保护路由 → /login
  await ui.goto(page, '/discover', { waitUntil: 'domcontentloaded' });
  await page.waitForURL('**/login', { timeout: 20_000 });
  await page.getByTestId('login-form').waitFor();
  await ui.shot(page, 'auth-01-login');

  // 2) 首次登录：初始密码 → 强制改密页
  let authorizeUrl = '';
  page.on('request', (req) => {
    if (req.url().includes('/oauth/authorize')) authorizeUrl = req.url();
  });
  await ui.submitLogin(page, newuser.username, newuser.initial_password);
  await page.waitForURL('**/change-password', { timeout: 20_000 });
  await page.getByTestId('forced-password-notice').waitFor();
  await expect(page.getByTestId('forced-password-notice')).toContainText('WebE2E 新用户');
  await ui.shot(page, 'auth-02-forced-change');

  // 3) 密码策略错误提示
  await ui.fillChangePassword(page, newuser.initial_password, 'short', 'short');
  await page.getByTestId('change-password-submit').click();
  await expect(page.getByTestId('error-new-password')).toContainText('8 位');
  await ui.fillChangePassword(page, newuser.initial_password, 'abcdefgh', 'abcdefgh');
  await page.getByTestId('change-password-submit').click();
  await expect(page.getByTestId('error-new-password')).toContainText('字母和数字');

  // 两次不一致
  await ui.fillChangePassword(page, newuser.initial_password, newUserPassword, `${newUserPassword}x`);
  await page.getByTestId('change-password-submit').click();
  await expect(page.getByTestId('error-confirm-password')).toContainText('不一致');

  // 4) 正确改密 → PKCE S256 → /discover
  await ui.fillChangePassword(page, newuser.initial_password, newUserPassword);
  await page.getByTestId('change-password-submit').click();
  await page.waitForURL('**/discover', { timeout: 25_000 });
  await page.getByTestId('discover-page').waitFor();
  await expect(page.getByTestId('current-user-name')).toContainText('WebE2E 新用户');
  await expect(page.getByTestId('nav-users')).toHaveCount(0);
  expect(page.url()).not.toContain('/oauth/callback');
  expect(page.url()).not.toContain('access_token');

  // PKCE S256 参数（authorize 请求）：verifier 不得出现在 URL 中
  expect(authorizeUrl).not.toBe('');
  const authUrl = new URL(authorizeUrl);
  expect(authUrl.searchParams.get('response_type')).toBe('code');
  expect(authUrl.searchParams.get('client_id')).toBe('feedstock-web');
  expect(authUrl.searchParams.get('code_challenge_method')).toBe('S256');
  expect((authUrl.searchParams.get('code_challenge') || '').length).toBeGreaterThanOrEqual(43);
  expect((authUrl.searchParams.get('state') || '').length).toBeGreaterThanOrEqual(16);
  expect(authUrl.searchParams.get('redirect_uri')).toMatch(/\/oauth\/callback$/);
  expect(authUrl.searchParams.has('code_verifier')).toBe(false);
  await ui.shot(page, 'auth-03-discover-after-pkce');

  // 5) 无 token 持久化/泄漏：localStorage 为空；sessionStorage 仅 PKCE 且已清理；document.cookie 不含 refresh/access
  const storage = await page.evaluate(() => ({
    local: Object.keys(localStorage),
    session: Object.keys(sessionStorage),
    sessionValues: Object.values(sessionStorage),
    cookie: document.cookie,
  }));
  expect(storage.local).toEqual([]);
  expect(storage.session).toEqual([]);
  expect(storage.sessionValues.join('')).not.toMatch(/at_|fspat_|fst_|verifier|access/i);
  expect(storage.cookie).not.toContain('feedstock_refresh');
  expect(storage.cookie).not.toContain('feedstock_session');
  expect(storage.cookie).not.toContain('access');

  // 6) 刷新页面仍保持登录（refresh cookie 轮换 + 内存 token 重建）
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByTestId('discover-page').waitFor({ timeout: 20_000 });
  await expect(page.getByTestId('current-user-name')).toContainText('WebE2E 新用户');
  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);

  // 7) 登出 → /login；再访问受保护路由仍回 /login
  await page.getByTestId('logout-btn').click();
  await page.waitForURL('**/login', { timeout: 20_000 });
  await page.getByTestId('login-form').waitFor();
  await ui.goto(page, '/discover', { waitUntil: 'domcontentloaded' });
  await page.waitForURL('**/login', { timeout: 20_000 });
  await expect(page.getByTestId('login-form')).toBeVisible();

  // 登录失败提示（旧密码已失效）
  await ui.submitLogin(page, newuser.username, newuser.initial_password);
  await expect(page.getByTestId('login-error')).toContainText('用户名或密码错误');
  await page.getByTestId('login-password').fill(newUserPassword);
  await page.getByTestId('login-submit').click();
  await page.waitForURL('**/discover', { timeout: 25_000 });
  await page.getByTestId('discover-page').waitFor();
  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ui.shot(page, 'auth-04-relogin');
  await context.close();
});

test('管理员重置密码后强制改密、停用用户立即失效（页面后续请求/刷新回登录、PAT 失效）与重新启用', async ({ browser }) => {
  test.setTimeout(150_000);
  const state2 = env.loadState();
  const newuser = setup.users.newuser;
  const blkuser = setup.users.blkuser;
  const admin = env.stateAdmin(state2);

  const adminCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const adminPage = await adminCtx.newPage();
  const adminErrors = ui.trackConsole(adminPage);
  await ui.login(adminPage, admin.username, admin.password);
  await expect(adminPage.getByTestId('admin-badge')).toBeVisible();
  await adminPage.getByTestId('nav-users').click();
  await adminPage.getByTestId('users-page').waitFor();
  await adminPage.getByTestId('users-table').waitFor();

  // admin 保护：预置 admin 行显示受保护且无停用按钮
  const adminRow = adminPage.locator('[data-testid="user-row"][data-username="admin"]');
  await adminRow.waitFor();
  await expect(adminRow.getByTestId('user-protected')).toBeVisible();
  await expect(adminRow.getByTestId('user-toggle-btn')).toHaveCount(0);

  // 1) 管理员在界面重置 newuser 密码（新初始密码只显示一次）
  const newRow = adminPage.locator(`[data-testid="user-row"][data-username="${newuser.username}"]`);
  await newRow.waitFor();
  await newRow.getByTestId('user-reset-btn').click();
  await adminPage.getByTestId('user-confirm-dialog').waitFor();
  await adminPage.getByTestId('confirm-btn').click();
  await adminPage.getByTestId('user-secret-modal').waitFor({ timeout: 12_000 });
  const resetPassword = (await adminPage.getByTestId('secret-value').first().innerText()).trim();
  expect(resetPassword.length).toBeGreaterThanOrEqual(8);
  expect(resetPassword).not.toBe(newUserPassword);
  await ui.shot(adminPage, 'auth-05-admin-reset-secret');
  await adminPage.getByTestId('user-secret-close').click();
  await adminPage.getByTestId('user-secret-modal').waitFor({ state: 'detached' });
  await expect(adminPage.locator('body')).not.toContainText(resetPassword);

  // 2) 用户用新初始密码登录 → 强制改密 → 发现页
  const userCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const userPage = await userCtx.newPage();
  const userErrors = ui.trackConsole(userPage);
  await ui.goto(userPage, '/login', { waitUntil: 'domcontentloaded' });
  await userPage.getByTestId('login-form').waitFor();
  // 旧密码已失效
  await ui.submitLogin(userPage, newuser.username, newUserPassword);
  await expect(userPage.getByTestId('login-error')).toContainText('用户名或密码错误');
  await userPage.getByTestId('login-password').fill(resetPassword);
  await userPage.getByTestId('login-submit').click();
  await userPage.waitForURL('**/change-password', { timeout: 20_000 });
  await userPage.getByTestId('forced-password-notice').waitFor();
  const resetFinalPassword = `ResetPass-${setup.runId}-2`;
  await ui.changePasswordAndWait(userPage, resetPassword, resetFinalPassword, { username: newuser.username });
  await expect(userPage.getByTestId('current-user-name')).toContainText('WebE2E 新用户');
  await ui.shot(userPage, 'auth-06-after-reset-change');

  // 3) 停用用户：先让 blkuser 登录并创建 PAT/access token，供停用后 API 断言
  const blkPassword = `BlkPass-${setup.runId}-1`;
  const blkCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const blkPage = await blkCtx.newPage();
  await ui.login(blkPage, blkuser.username, blkuser.initial_password, { expectForcedChange: true });
  await ui.changePasswordAndWait(blkPage, blkuser.initial_password, blkPassword, { username: blkuser.username });
  await blkPage.getByTestId('discover-page').waitFor();
  const blkSession = await api.pkceLogin(state2.base_url, blkuser.username, blkPassword);
  const patRes = await api.apiPost(state2.base_url, blkSession.accessToken, '/pats/create', {
    body: { name: `web-e2e-blk-${setup.runId}`, expires_in_days: 1 },
  });
  expect(patRes.status).toBe(201);
  const blkPat = patRes.body.token;

  // 管理员在界面停用 blkuser
  const blkRow = adminPage.locator(`[data-testid="user-row"][data-username="${blkuser.username}"]`);
  await blkRow.waitFor();
  await blkRow.getByTestId('user-toggle-btn').click();
  await adminPage.getByTestId('user-confirm-dialog').waitFor();
  await adminPage.getByTestId('confirm-btn').click();
  await adminPage.getByTestId('user-confirm-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(adminPage, '已停用用户');
  await expect(blkRow).toHaveAttribute('data-enabled', 'false');
  await ui.shot(adminPage, 'auth-07-user-disabled');

  // 已登录页面后续 API 被拒：触发检索 → 会话失效 → 回登录页 + 提示账号已停用
  await blkPage.getByTestId('search-q').fill('web-e2e');
  await blkPage.getByTestId('search-submit').click();
  await blkPage.waitForURL('**/login', { timeout: 20_000 });
  await ui.waitToast(blkPage, '账号已停用');
  await ui.shot(blkPage, 'auth-08-disabled-redirect');
  // 刷新后仍回登录页
  await ui.goto(blkPage, '/discover', { waitUntil: 'domcontentloaded' });
  await blkPage.waitForURL('**/login', { timeout: 20_000 });

  // 停用后 API 立即失效：access token 与 PAT 均被拒
  const meAfter = await api.apiPost(state2.base_url, blkSession.accessToken, '/auth/me');
  expect([401, 403]).toContain(meAfter.status);
  expect(['auth.account_disabled', 'auth.token_invalid', 'auth.token_expired']).toContain(meAfter.body?.code);
  const patAfter = await api.apiPost(state2.base_url, blkPat, '/pats/list');
  expect([401, 403]).toContain(patAfter.status);
  expect(['auth.account_disabled', 'auth.token_invalid', 'auth.token_expired']).toContain(patAfter.body?.code);

  // 4) 重新启用后可再次登录（原密码仍有效，不再强制改密）
  await blkRow.getByTestId('user-toggle-btn').click();
  await adminPage.getByTestId('user-confirm-dialog').waitFor();
  await adminPage.getByTestId('confirm-btn').click();
  await adminPage.getByTestId('user-confirm-dialog').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(adminPage, '已启用用户');
  await expect(blkRow).toHaveAttribute('data-enabled', 'true');
  const blkCtx2 = await browser.newContext({ ignoreHTTPSErrors: true });
  const blkPage2 = await blkCtx2.newPage();
  await ui.login(blkPage2, blkuser.username, blkPassword);
  await expect(blkPage2.getByTestId('current-user-name')).toContainText('WebE2E 停用用户');

  expect(adminErrors, `管理员页控制台错误：${adminErrors.join(' | ')}`).toEqual([]);
  expect(userErrors, `用户页控制台错误：${userErrors.join(' | ')}`).toEqual([]);
  await blkCtx2.close();
  await blkCtx.close();
  await userCtx.close();
  await adminCtx.close();
});
