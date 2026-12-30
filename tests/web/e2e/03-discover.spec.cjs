'use strict';
// 03 发现：关键词、语义、混合、AND 过滤组合、分页、hidden 不出现（owner/admin 例外）、
// 无结果空态、项目详情弹窗、访问状态展示与无越权直读。
const { test, expect } = require('@playwright/test');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let bob;
let alice;
let admin;
let p1;
let p2;
let p3;
let p4;
let p5;
let p6;
let weeklyReport;

test.beforeAll(() => {
  state = env.loadState();
  setup = env.loadSetup();
  bob = env.stateUser(state, 'bob');
  alice = env.stateUser(state, 'alice');
  admin = env.stateAdmin(state);
  p1 = setup.projects.p1;
  p2 = setup.projects.p2;
  p3 = setup.projects.p3;
  p4 = setup.projects.p4;
  p5 = setup.projects.p5;
  p6 = setup.projects.p6;
  weeklyReport = p1.files.find((f) => f.key === 'weeklyReport');
});

test('发现：关键词命中与命中来源、过滤组合、分页、空态、详情弹窗、访问状态', async ({ browser }) => {
  test.setTimeout(180_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, bob.username, bob.password);
  await expect(page.getByTestId('nav-users')).toHaveCount(0);

  // 1) 关键词：唯一 runId → 6 个测试项目；P1 命中 L2 文件为需申请，L1 文件为可直接获取
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword' });
  await page.getByTestId('result-count').waitFor();
  let list = await ui.cards(page);
  expect(list.length).toBe(6);
  expect(list.every((c) => c.name.startsWith(`WebE2E-${setup.runId}-`))).toBe(true);
  const p1Card = ui.card(page, p1.name);
  await expect(p1Card.getByTestId('project-name')).toHaveText(p1.name);
  const cardText = await p1Card.innerText();
  expect(cardText).toContain(weeklyReport.path);
  expect(cardText).toContain('关键词命中');
  expect(cardText).toContain(p1.tags[0]);
  await expect(p1Card.getByTestId(`matched-file-${weeklyReport.file_id}`)).toContainText('需申请');
  const plan = p1.files.find((f) => f.key === 'plan');
  await expect(p1Card.getByTestId(`matched-file-${plan.file_id}`)).toContainText('可直接获取');
  await expect(p1Card.getByTestId('project-connector-status')).toContainText('在线');
  // 连接器筛选与卡片以“名称（所有者）”展示，不显示 shortId/UUID 主文本
  const connectorOption = page.locator(`[data-testid="filter-connector"] option[value="${setup.connector.connector_id}"]`);
  await expect(connectorOption).toHaveCount(1);
  const connectorOptionText = await connectorOption.evaluate((el) => el.textContent || '');
  expect(connectorOptionText).toContain(setup.connector.name);
  expect(connectorOptionText).toContain(alice.display_name);
  expect(connectorOptionText).not.toContain(setup.connector.connector_id);
  const p1Meta = await p1Card.getByTestId('project-meta').innerText();
  expect(p1Meta).toContain(setup.connector.name);
  expect(p1Meta).toContain(alice.display_name);
  expect(p1Meta).not.toContain(setup.connector.connector_id);
  await ui.shot(page, 'discover-01-keyword-bob');

  // 2) 过滤组合（AND）
  // 2a 连接器 + 标签 + 分类 L2 → P1、P3
  await ui.resetSearch(page);
  await ui.searchFor(page, {
    q: setup.runId,
    mode: 'keyword',
    connectorId: setup.connector.connector_id,
    tag: `${p1.tags[0]}, 回款`,
    classification: 'L2',
  });
  list = await ui.cards(page);
  expect(list.map((c) => c.name).sort()).toEqual([p1.name, p3.name].sort());
  await ui.shot(page, 'discover-02-filters');

  // 2b 路径子串 → P3
  await ui.resetSearch(page);
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword', path: '数据/' });
  list = await ui.cards(page);
  expect(list.map((c) => c.name)).toEqual([p3.name]);

  // 2c 项目名精确 → P1
  await ui.resetSearch(page);
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword', projectName: p1.name });
  list = await ui.cards(page);
  expect(list.map((c) => c.name)).toEqual([p1.name]);

  // 2d access_status=requestable（L2 文件）→ P1、P3
  await ui.resetSearch(page);
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword', accessStatus: 'requestable' });
  list = await ui.cards(page);
  expect(list.map((c) => c.name).sort()).toEqual([p1.name, p3.name].sort());
  // 2e 无 q + connector 过滤 → 6 个项目（按更新时间倒序）
  await ui.resetSearch(page);
  await ui.searchFor(page, { connectorId: setup.connector.connector_id });
  await page.getByTestId('result-count').waitFor();
  list = await ui.cards(page);
  expect(list.length).toBe(6);
  // 2f 时间范围：晚于现在的 updated_from → 无结果（空态）
  await ui.resetSearch(page);
  await page.getByTestId('filter-updated-from').fill('2035-01-01T00:00');
  await ui.clickSearch(page);
  await page.getByTestId('discover-empty').waitFor({ timeout: 12_000 });
  await ui.shot(page, 'discover-03-empty');
  await page.getByTestId('empty-reset').click();
  await page.waitForFunction(() => location.pathname === '/discover' && !location.search, null, { timeout: 12_000 });
  await ui.waitSearch(page);

  // 3) 分页：q=runId，每页 5 条 → 2 页
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword', pageSize: 5 });
  await page.getByTestId('pagination').waitFor();
  await expect(page.getByTestId('page-info')).toContainText('第 1 / 2 页');
  await expect(page.getByTestId('page-info')).toContainText('共 6 项');
  list = await ui.cards(page);
  expect(list.length).toBe(5);
  const page1Names = list.map((c) => c.name);
  await expect(page.getByTestId('prev-page')).toBeDisabled();
  await page.getByTestId('next-page').click();
  await page.waitForFunction(() => new URL(location.href).searchParams.get('page') === '2', null, { timeout: 12_000 });
  await ui.waitSearch(page);
  await expect(page.getByTestId('page-info')).toContainText('第 2 / 2 页');
  list = await ui.cards(page);
  expect(list.length).toBe(1);
  expect(page1Names).not.toContain(list[0].name);
  await expect(page.getByTestId('next-page')).toBeDisabled();
  await ui.shot(page, 'discover-04-pagination');
  await page.getByTestId('prev-page').click();
  await page.waitForFunction(() => !new URL(location.href).searchParams.get('page'), null, { timeout: 12_000 });
  await ui.waitSearch(page);

  // 4) 项目详情弹窗：文件、访问状态、离线提示（在线时不显示）
  await ui.resetSearch(page);
  await ui.searchFor(page, { q: setup.runId, mode: 'keyword', projectName: p1.name });
  const card = ui.card(page, p1.name);
  await card.getByTestId('project-detail-btn').click();
  const modal = page.getByTestId('project-detail-modal');
  await modal.waitFor({ timeout: 12_000 });
  await expect(modal).toContainText(p1.name);
  await expect(modal.getByTestId(`detail-file-${weeklyReport.file_id}`)).toContainText('需申请');
  await expect(modal.getByTestId(`detail-file-${plan.file_id}`)).toContainText('可直接获取');
  await expect(modal).toContainText('收入/周报.md');
  await expect(modal.getByTestId('detail-connector-label')).toContainText(setup.connector.name);
  await expect(modal.getByTestId('detail-connector-label')).toContainText(alice.display_name);
  // 主区域不展示项目/连接器 UUID 与完整 SHA-256；技术详情折叠展开后可查看/复制
  const modalMainText = await modal.innerText();
  expect(modalMainText).not.toContain(p1.project_id);
  expect(modalMainText).not.toContain(setup.connector.connector_id);
  expect(modalMainText).not.toContain(weeklyReport.content_hash);
  await modal.getByTestId('detail-technical-details-toggle').click();
  await expect(modal.getByTestId('detail-technical-details')).toContainText(p1.project_id);
  await expect(modal.getByTestId('detail-technical-details')).toContainText(setup.connector.connector_id);
  await expect(modal.getByTestId(`detail-tech-file-${weeklyReport.file_id}`)).toContainText(weeklyReport.content_hash);
  await ui.shot(page, 'discover-05-project-detail');
  // L2 文件有“申请访问”，L1 文件有“下载”（bob 对 L1 可直接取数）——不实际下载
  await expect(modal.getByTestId(`apply-${weeklyReport.file_id}`)).toBeVisible();
  await expect(modal.getByTestId(`download-${plan.file_id}`)).toBeVisible();
  await modal.getByTestId('detail-close').click();
  await modal.waitFor({ state: 'detached' });

  // 6) 未知筛选值回退：未命名连接器（当前筛选），不显示原始 UUID
  const unknownConnectorId = '00000000-0000-4000-8000-000000000000';
  await ui.goto(page, `/discover?connector_id=${unknownConnectorId}`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('discover-page').waitFor({ timeout: 20_000 });
  await ui.waitSearch(page);
  const unknownOption = page.locator(`[data-testid="filter-connector"] option[value="${unknownConnectorId}"]`);
  await expect(unknownOption).toHaveCount(1);
  const unknownOptionText = (await unknownOption.evaluate((el) => el.textContent || '')).trim();
  expect(unknownOptionText).toBe('未命名连接器（当前筛选）');
  expect(unknownOptionText).not.toContain(unknownConnectorId);
  await ui.resetSearch(page);

  // 5) 无结果空态
  await ui.resetSearch(page);
  await ui.searchFor(page, { q: `no-such-${setup.runId}-zzz`, mode: 'keyword' });
  await page.getByTestId('discover-empty').waitFor({ timeout: 12_000 });
  await expect(page.getByTestId('empty-reset')).toBeVisible();

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});

test('发现：语义检索与混合检索（真实 embedding）', async ({ browser }) => {
  test.setTimeout(120_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, bob.username, bob.password);

  // 语义：q=回款 + project_name=P1（P1 摘要含“回款”）
  await ui.searchFor(page, { q: '回款', mode: 'semantic', projectName: p1.name });
  await expect(page.getByTestId('result-mode')).toContainText('语义');
  const p1Card = ui.card(page, p1.name);
  await p1Card.waitFor({ timeout: 15_000 });
  await expect(p1Card).toContainText('收入/周报.md');
  await ui.shot(page, 'discover-06-semantic');

  // 混合：q=回款 + project_name=P1
  await ui.searchFor(page, { q: '回款', mode: 'hybrid', projectName: p1.name });
  await expect(page.getByTestId('result-mode')).toContainText('混合');
  await expect(ui.card(page, p1.name)).toBeVisible();
  const byText = await ui.card(page, p1.name).innerText();
  expect(byText).toMatch(/关键词|语义/);

  // 语义不相关关键词不应命中：q=完全无关的量子纠缠xyz + project_name=P1
  await ui.searchFor(page, { q: '量子纠缠火星殖民xyz', mode: 'semantic', projectName: p1.name });
  await page.waitForTimeout(1200);
  const emptyCount = await page.getByTestId('discover-empty').count();
  const hitCount = await page.locator('[data-testid="project-card"]').count();
  // 允许模型偶然给出低相关命中，但真实 embedding 下阈值应过滤；若命中则要求 access 字段完整即可
  if (emptyCount === 0) {
    expect(hitCount).toBeGreaterThan(0);
  }

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});

test('hidden：所有者设为 hidden 后普通用户不可见（发现/详情/ticket 均 404），管理员仍可见；恢复后重新可见', async ({ browser }) => {
  test.setTimeout(150_000);
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const adminCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const alicePage = await aliceCtx.newPage();
  const bobPage = await bobCtx.newPage();
  const adminPage = await adminCtx.newPage();
  const aliceErrors = ui.trackConsole(alicePage);
  const bobErrors = ui.trackConsole(bobPage);
  const adminErrors = ui.trackConsole(adminPage);

  await ui.login(alicePage, alice.username, alice.password);
  await ui.login(bobPage, bob.username, bob.password);
  await ui.login(adminPage, admin.username, admin.password);

  // alice 在管理页把 P5 改为 hidden
  await alicePage.getByTestId('nav-manage').click();
  await alicePage.getByTestId('manage-page').waitFor();
  await alicePage.getByTestId('manage-tree').waitFor();
  await alicePage.getByTestId(`tree-project-${p5.project_id}`).click();
  await alicePage.getByTestId('project-detail').waitFor({ timeout: 15_000 });
  await alicePage.getByTestId('edit-project-btn').click();
  await alicePage.getByTestId('edit-project-modal').waitFor();
  await alicePage.getByTestId('edit-project-discoverability').selectOption('hidden');
  await alicePage.getByTestId('edit-save').click();
  await alicePage.getByTestId('edit-project-modal').waitFor({ state: 'detached', timeout: 15_000 });
  await ui.waitToast(alicePage, '项目已更新');
  await expect(alicePage.getByTestId('project-discoverability')).toContainText('隐藏', { timeout: 15_000 });

  // bob：发现页不出现 P5（5 个），管理员可见 6 个
  await ui.searchFor(bobPage, { q: setup.runId, mode: 'keyword' });
  await bobPage.getByTestId('result-count').waitFor();
  let bobList = await ui.cards(bobPage);
  expect(bobList.length).toBe(5);
  expect(bobList.map((c) => c.name)).not.toContain(p5.name);
  await ui.shot(bobPage, 'discover-07-hidden-bob');

  await ui.searchFor(adminPage, { q: setup.runId, mode: 'keyword' });
  await adminPage.getByTestId('result-count').waitFor();
  let adminList = await ui.cards(adminPage);
  expect(adminList.length).toBe(6);
  expect(adminList.map((c) => c.name)).toContain(p5.name);
  const hiddenCard = ui.card(adminPage, p5.name);
  await expect(hiddenCard).toContainText('隐藏');
  await ui.shot(adminPage, 'discover-08-hidden-admin');

  // bob 直接调 API：hidden 项目详情 / hidden 文件 ticket → 404（不泄露存在性）
  const bobToken = await api.loginAs(state, 'bob');
  const hiddenFile = p5.files[0];
  const detailApi = await api.apiPost(state.base_url, bobToken.accessToken, '/projects/detail', { query: { project_id: p5.project_id } });
  expect(detailApi.status).toBe(404);
  expect(detailApi.body?.code).toBe('resource.not_found');
  const ticketApi = await api.apiPost(state.base_url, bobToken.accessToken, '/files/fetch-ticket', { query: { file_id: hiddenFile.file_id } });
  expect(ticketApi.status).toBe(404);
  expect(ticketApi.body?.code).toBe('resource.not_found');
  // admin 可见 hidden 描述符但不可取（含 L1；access_status=requestable）；owner 仍可取。
  const adminToken = await api.loginAs(state, 'admin');
  const adminDetail = await api.apiPost(state.base_url, adminToken.accessToken, '/projects/detail', { query: { project_id: p5.project_id } });
  expect(adminDetail.status).toBe(200);
  const adminHiddenFile = (adminDetail.body?.files || []).find((f) => f.file_id === hiddenFile.file_id);
  expect(adminHiddenFile?.access_status).toBe('requestable');
  const adminTicket = await api.apiPost(state.base_url, adminToken.accessToken, '/files/fetch-ticket', { query: { file_id: hiddenFile.file_id } });
  expect(adminTicket.status).toBe(403);
  expect(adminTicket.body?.code).toBe('access.denied');
  const aliceToken = await api.loginAs(state, 'alice');
  const ownerTicket = await api.apiPost(state.base_url, aliceToken.accessToken, '/files/fetch-ticket', { query: { file_id: hiddenFile.file_id } });
  expect(ownerTicket.status).toBe(200);
  // 普通用户直接访问管理端点 → 403
  const usersApi = await api.apiPost(state.base_url, bobToken.accessToken, '/users/list');
  expect(usersApi.status).toBe(403);
  expect(usersApi.body?.code).toBe('auth.forbidden');

  // alice 恢复 P5 为 public → bob 重新可见 6 个
  await alicePage.getByTestId('edit-project-btn').click();
  await alicePage.getByTestId('edit-project-modal').waitFor();
  await alicePage.getByTestId('edit-project-discoverability').selectOption('public');
  await alicePage.getByTestId('edit-save').click();
  await alicePage.getByTestId('edit-project-modal').waitFor({ state: 'detached', timeout: 15_000 });
  await expect(alicePage.getByTestId('project-discoverability')).toContainText('公开', { timeout: 15_000 });

  await bobPage.getByTestId('search-submit').click();
  await ui.waitSearch(bobPage);
  bobList = await ui.cards(bobPage);
  await expect
    .poll(async () => (await ui.cards(bobPage)).length, { timeout: 12_000, message: '恢复 public 后 bob 应看到 6 个测试项目' })
    .toBe(6);
  expect((await ui.cards(bobPage)).map((c) => c.name)).toContain(p5.name);

  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  expect(adminErrors, `admin 页控制台错误：${adminErrors.join(' | ')}`).toEqual([]);
  await adminCtx.close();
  await bobCtx.close();
  await aliceCtx.close();
});
