'use strict';
// 02 PAT 与连接器管理：PAT 创建（只显示一次）/列表不显示明文/撤销后 API 失效；
// 连接器创建/重置/撤销（凭据只显示一次）、普通用户只看到自己的、管理员看到全部但不能看明文、普通用户直接 API 403。
const { test, expect } = require('@playwright/test');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let alice;
let bob;
let admin;

test.beforeAll(async () => {
  state = env.loadState();
  setup = env.loadSetup();
  alice = env.stateUser(state, 'alice');
  bob = env.stateUser(state, 'bob');
  admin = env.stateAdmin(state);
});

test('PAT：创建时明文只显示一次、列表不显示明文、撤销后立即失效', async ({ browser }) => {
  test.setTimeout(120_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, alice.username, alice.password);
  await page.getByTestId('nav-pats').click();
  await page.getByTestId('pats-page').waitFor();

  const name1 = `web-e2e-pat-${setup.runId}-a`;
  const name2 = `web-e2e-pat-${setup.runId}-b`;

  // 创建 PAT 1：明文只显示一次
  await page.getByTestId('pat-name').fill(name1);
  await page.getByTestId('pat-days').fill('30');
  await page.getByTestId('pat-create-submit').click();
  await page.getByTestId('pat-secret-modal').waitFor({ timeout: 12_000 });
  const token1 = (await page.getByTestId('secret-value').first().innerText()).trim();
  expect(token1.startsWith('fspat_')).toBe(true);
  await ui.shot(page, 'pat-01-secret-once');
  await page.getByTestId('pat-secret-close').click();
  await page.getByTestId('pat-secret-modal').waitFor({ state: 'detached' });
  await page.waitForTimeout(400);
  expect(await page.locator('body').innerText()).not.toContain(token1);
  expect(await page.locator('body').innerText()).not.toContain('fspat_');
  await expect(page.locator(`[data-testid="pat-row"][data-pat-name="${name1}"]`)).toBeVisible();
  await expect(page.locator(`[data-testid="pat-row"][data-pat-name="${name1}"]`).getByTestId('pat-status')).toContainText('有效');
  await ui.shot(page, 'pat-02-list');

  // 创建第二个命名 PAT（期限 7 天）
  await page.getByTestId('pat-name').fill(name2);
  await page.getByTestId('pat-days').fill('7');
  await page.getByTestId('pat-create-submit').click();
  await page.getByTestId('pat-secret-modal').waitFor({ timeout: 12_000 });
  const token2 = (await page.getByTestId('secret-value').first().innerText()).trim();
  expect(token2.startsWith('fspat_')).toBe(true);
  expect(token2).not.toBe(token1);
  await page.getByTestId('pat-secret-close').click();
  await page.getByTestId('pat-secret-modal').waitFor({ state: 'detached' });
  await expect(page.locator(`[data-testid="pat-row"][data-pat-name="${name2}"]`)).toBeVisible();

  // 列表/存储/URL 不含明文
  const storage = await page.evaluate(() => ({ local: Object.keys(localStorage), session: Object.keys(sessionStorage) }));
  expect(storage.local).toEqual([]);
  expect(storage.session).toEqual([]);
  expect(page.url()).not.toContain(token1);

  // PAT 1 可用（API）
  const before = await api.apiPost(state.base_url, token1, '/pats/list');
  expect(before.status).toBe(200);
  expect(Array.isArray(before.body)).toBe(true);

  // PAT 1 未过期，页面原地延期；API 返回的到期时间后移，token 仍可用。
  const beforeList = await api.apiPost(state.base_url, token1, '/pats/list');
  expect(beforeList.status).toBe(200);
  const beforePat = beforeList.body.find((p) => p.name === name1);
  expect(beforePat).toBeTruthy();
  const beforeExp = Date.parse(beforePat.expires_at);
  const row1 = page.locator(`[data-testid="pat-row"][data-pat-name="${name1}"]`);
  await row1.getByTestId('pat-extend-btn').click();
  await page.getByTestId('pat-extend-dialog').waitFor();
  await page.getByTestId('pat-extend-days').fill('15');
  await page.getByTestId('pat-extend-submit').click();
  await page.getByTestId('pat-extend-dialog').waitFor({ state: 'detached', timeout: 12_000 });
  await ui.waitToast(page, '已延期');
  const afterList = await api.apiPost(state.base_url, token1, '/pats/list');
  expect(afterList.status).toBe(200);
  const afterPat = afterList.body.find((p) => p.name === name1);
  expect(afterPat).toBeTruthy();
  expect(Date.parse(afterPat.expires_at)).toBeGreaterThan(beforeExp);
  await expect(row1.getByTestId('pat-status')).toContainText('有效');

  // 撤销 PAT 1 → 列表消失、API 立即失效
  await row1.getByTestId('pat-revoke-btn').click();
  await page.getByTestId('pat-revoke-dialog').waitFor();
  await ui.shot(page, 'pat-03-revoke-confirm');
  await page.getByTestId('confirm-btn').click();
  await page.getByTestId('pat-revoke-dialog').waitFor({ state: 'detached', timeout: 12_000 });
  await ui.waitToast(page, '已撤销');
  await expect(page.locator(`[data-testid="pat-row"][data-pat-name="${name1}"]`)).toHaveCount(0);
  const after = await api.apiPost(state.base_url, token1, '/pats/list');
  expect([401, 403]).toContain(after.status);
  expect(['auth.token_invalid', 'auth.token_expired', 'auth.login_required']).toContain(after.body?.code);

  // 清理：撤销第二个 PAT
  const row2 = page.locator(`[data-testid="pat-row"][data-pat-name="${name2}"]`);
  await row2.getByTestId('pat-revoke-btn').click();
  await page.getByTestId('pat-revoke-dialog').waitFor();
  await page.getByTestId('confirm-btn').click();
  await page.getByTestId('pat-revoke-dialog').waitFor({ state: 'detached', timeout: 12_000 });
  await expect(page.locator(`[data-testid="pat-row"][data-pat-name="${name2}"]`)).toHaveCount(0);

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});

test('连接器管理：凭据创建/重置/撤销只显示一次，普通用户只见自己的，管理员可见全部但不能看明文', async ({ browser }) => {
  test.setTimeout(150_000);
  const testConnectorId = setup.connector.connector_id;
  const stateAliceConnector = setup.stateConnectorIds?.alice;
  const stateBobConnector = setup.stateConnectorIds?.bob;

  // ---- alice 视角 ----
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const alicePage = await aliceCtx.newPage();
  const aliceErrors = ui.trackConsole(alicePage);
  await ui.login(alicePage, alice.username, alice.password);
  await alicePage.getByTestId('nav-connectors').click();
  await alicePage.getByTestId('connectors-page').waitFor();
  await alicePage.getByTestId('connector-list').waitFor({ timeout: 12_000 });

  // 测试连接器（owner alice）显示为在线；主卡片以名称+所有者展示，连接器 ID 收进技术详情
  const testCard = alicePage.locator(`[data-testid="connector-card"][data-connector-id="${testConnectorId}"]`);
  await testCard.waitFor({ timeout: 12_000 });
  await expect(testCard.getByTestId('connector-online-badge')).toContainText('在线');
  await expect(testCard.getByTestId('connector-name')).toHaveText(setup.connector.name);
  await expect(testCard).toContainText(alice.display_name);
  expect(await testCard.innerText()).not.toContain(testConnectorId);
  await expect(testCard.getByTestId('connector-fetch-url')).toContainText(`https://127.0.0.1:${setup.connector.port}/v1/files/content`);
  await expect(testCard.getByTestId('connector-version')).not.toContainText('—');
  // 技术详情折叠：展开后才显示连接器原始 ID 与复制入口
  await testCard.getByTestId('connector-technical-details-toggle').click();
  await expect(testCard.getByTestId('connector-technical-details')).toContainText(testConnectorId);
  // 不能看到 bob 的连接器
  if (stateBobConnector) {
    await expect(alicePage.locator(`[data-testid="connector-card"][data-connector-id="${stateBobConnector}"]`)).toHaveCount(0);
  }

  // 创建一次性连接器（可选名称；预填默认名可改；凭据只显示一次）
  const beforeIds = await alicePage.locator('[data-testid="connector-card"]').evaluateAll((els) => els.map((e) => e.getAttribute('data-connector-id')));
  await alicePage.getByTestId('connector-create-btn').click();
  await alicePage.getByTestId('connector-create-modal').waitFor({ timeout: 12_000 });
  const defaultName = await alicePage.getByTestId('connector-create-name').inputValue();
  expect(defaultName.trim().length).toBeGreaterThan(0);
  expect(defaultName).toContain(alice.display_name);
  const newConnectorName = `WebE2E 新连接器 ${setup.runId}`;
  await alicePage.getByTestId('connector-create-name').fill(newConnectorName);
  await ui.shot(alicePage, 'connector-00-create-name');
  await alicePage.getByTestId('connector-create-submit').click();
  await alicePage.getByTestId('connector-credential-modal').waitFor({ timeout: 12_000 });
  await expect(alicePage.getByTestId('connector-credential-modal')).toContainText(newConnectorName);
  const credential1 = (await alicePage.getByTestId('secret-value').first().innerText()).trim();
  expect(credential1.startsWith('fsc_')).toBe(true);
  await ui.shot(alicePage, 'connector-01-secret-once');
  await alicePage.getByTestId('connector-secret-close').click();
  await alicePage.getByTestId('connector-credential-modal').waitFor({ state: 'detached' });
  await alicePage.waitForTimeout(500);
  expect(await alicePage.locator('body').innerText()).not.toContain(credential1);
  const afterIds = await alicePage.locator('[data-testid="connector-card"]').evaluateAll((els) => els.map((e) => e.getAttribute('data-connector-id')));
  const newId = afterIds.find((id) => !beforeIds.includes(id));
  expect(newId, '创建后列表应新增连接器').toBeTruthy();
  const newCard = alicePage.locator(`[data-testid="connector-card"][data-connector-id="${newId}"]`);
  await newCard.waitFor();
  await expect(newCard.getByTestId('connector-online-badge')).toContainText('离线');
  await expect(newCard.getByTestId('connector-fetch-url')).toContainText('尚未上报');
  // 新卡片以名称展示，不把 UUID 铺在主区域；展开技术详情才显示连接器 ID
  await expect(newCard.getByTestId('connector-name')).toHaveText(newConnectorName);
  expect(await newCard.innerText()).not.toContain(newId);
  await newCard.getByTestId('connector-technical-details-toggle').click();
  await expect(newCard.getByTestId('connector-technical-details')).toContainText(newId);

  // 重置凭据：确认弹窗以名称指代连接器；新明文只显示一次且与旧值不同
  await newCard.getByTestId('connector-reset-btn').click();
  await alicePage.getByTestId('connector-confirm-dialog').waitFor();
  await expect(alicePage.getByTestId('connector-confirm-dialog')).toContainText(newConnectorName);
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('connector-credential-modal').waitFor({ timeout: 12_000 });
  const credential2 = (await alicePage.getByTestId('secret-value').first().innerText()).trim();
  expect(credential2.startsWith('fsc_')).toBe(true);
  expect(credential2).not.toBe(credential1);
  await alicePage.getByTestId('connector-secret-close').click();
  await alicePage.getByTestId('connector-credential-modal').waitFor({ state: 'detached' });
  await alicePage.waitForTimeout(400);
  expect(await alicePage.locator('body').innerText()).not.toContain(credential2);

  // 撤销凭据：状态显示为已撤销/离线
  await newCard.getByTestId('connector-revoke-btn').click();
  await alicePage.getByTestId('connector-confirm-dialog').waitFor();
  await alicePage.getByTestId('confirm-btn').click();
  await alicePage.getByTestId('connector-confirm-dialog').waitFor({ state: 'detached', timeout: 12_000 });
  await ui.waitToast(alicePage, '凭据已撤销');
  await alicePage.waitForTimeout(500);
  await expect(newCard.getByTestId('connector-revoked-badge')).toBeVisible();
  await expect(newCard.getByTestId('connector-online-badge')).toContainText('离线');
  await expect(newCard.getByTestId('connector-offline-note')).toContainText('凭据已撤销');
  await ui.shot(alicePage, 'connector-02-alice-list');

  // ---- bob 视角：只看到自己的连接器，没有管理入口 ----
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobPage = await bobCtx.newPage();
  const bobErrors = ui.trackConsole(bobPage);
  await ui.login(bobPage, bob.username, bob.password);
  await bobPage.getByTestId('nav-connectors').click();
  await bobPage.getByTestId('connectors-page').waitFor();
  await bobPage.getByTestId('connector-list').waitFor({ timeout: 12_000 });
  const bobCardIds = await bobPage.locator('[data-testid="connector-card"]').evaluateAll((els) => els.map((e) => e.getAttribute('data-connector-id')));
  expect(bobCardIds).not.toContain(testConnectorId);
  expect(bobCardIds).not.toContain(newId);
  if (stateAliceConnector) expect(bobCardIds).not.toContain(stateAliceConnector);
  const bobToken = await api.loginAs(state, 'bob');
  const bobConnectorsApi = await api.apiPost(state.base_url, bobToken.accessToken, '/connectors/list');
  expect(bobConnectorsApi.status).toBe(200);
  for (const c of bobConnectorsApi.body) {
    expect(c.owner.user_id).toBe(bobToken.user.user_id);
  }
  expect(bobConnectorsApi.body.map((c) => c.connector_id)).not.toContain(testConnectorId);
  expect(bobCardIds.length).toBe(bobConnectorsApi.body.filter((c) => c.owner.user_id === bobToken.user.user_id).length);
  await ui.shot(bobPage, 'connector-03-bob-list');

  // 普通用户直接调用管理端点 → 403
  const usersApi = await api.apiPost(state.base_url, bobToken.accessToken, '/users/list');
  expect(usersApi.status).toBe(403);
  expect(usersApi.body?.code).toBe('auth.forbidden');

  // ---- admin 视角：可见全部（含 alice/bob 的与新建的），但不显示任何凭据明文 ----
  const adminCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const adminPage = await adminCtx.newPage();
  const adminErrors = ui.trackConsole(adminPage);
  await ui.login(adminPage, admin.username, admin.password);
  await adminPage.getByTestId('nav-connectors').click();
  await adminPage.getByTestId('connectors-page').waitFor();
  await adminPage.getByTestId('connector-list').waitFor({ timeout: 12_000 });
  const adminIds = await adminPage.locator('[data-testid="connector-card"]').evaluateAll((els) => els.map((e) => e.getAttribute('data-connector-id')));
  expect(adminIds).toContain(testConnectorId);
  expect(adminIds).toContain(newId);
  if (stateAliceConnector) expect(adminIds).toContain(stateAliceConnector);
  if (stateBobConnector) expect(adminIds).toContain(stateBobConnector);
  const adminBody = await adminPage.locator('body').innerText();
  expect(adminBody).not.toMatch(/fsc_[A-Za-z0-9_-]{16,}/);
  await ui.shot(adminPage, 'connector-04-admin-all');

  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  expect(adminErrors, `admin 页控制台错误：${adminErrors.join(' | ')}`).toEqual([]);
  await adminCtx.close();
  await bobCtx.close();
  await aliceCtx.close();
});
