'use strict';
// 06 用户/用户组管理与审计/错误状态：
//  - admin 创建用户（初始密码只显示一次）、改显示名；admin 创建用户组、加成员（输入框按名称/用户名/用户 ID 搜索，
//    无匹配回退全部候选并滚动选择）；组 owner（charlie）同样可搜索候选并管理成员；非 owner 无法查看成员/添加成员（UI 与 API 403）；
//  - 审计范围：admin 全部、alice（资源所有者）相关、bob（普通用户）自己的操作与参与授权；查询过滤与字段展示；
//    不显示敏感信息；q 不进入审计；
//  - 错误/空/离线：普通用户 /users 无权限页、中心不可用（网络失败）错误态与重试、离线启动态恢复。
const { test, expect } = require('@playwright/test');
const env = require('../helpers/env.cjs');
const ui = require('../helpers/ui.cjs');
const api = require('../helpers/api.cjs');

test.describe.configure({ mode: 'serial' });

let state;
let setup;
let admin;
let alice;
let bob;
let charlie;
let adminUserId;

test.beforeAll(async () => {
  state = env.loadState();
  setup = env.loadSetup();
  admin = env.stateAdmin(state);
  alice = env.stateUser(state, 'alice');
  bob = env.stateUser(state, 'bob');
  charlie = env.stateUser(state, 'charlie');
  const adminSession = await api.loginAs(state, 'admin');
  adminUserId = adminSession.user.user_id;
});

test('用户与用户组管理：创建用户/改显示名、创建组/加成员、组 owner 管理成员、非 owner 边界', async ({ browser }) => {
  test.setTimeout(200_000);
  const adminCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const charlieCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const adminPage = await adminCtx.newPage();
  const bobPage = await bobCtx.newPage();
  const charliePage = await charlieCtx.newPage();
  const adminErrors = ui.trackConsole(adminPage);
  const bobErrors = ui.trackConsole(bobPage);
  const charlieErrors = ui.trackConsole(charliePage);

  await ui.login(adminPage, admin.username, admin.password);
  await ui.login(bobPage, bob.username, bob.password);
  await ui.login(charliePage, charlie.username, charlie.password);

  // ---- admin 创建用户（初始密码只显示一次）----
  await adminPage.getByTestId('nav-users').click();
  await adminPage.getByTestId('users-page').waitFor();
  await adminPage.getByTestId('users-table').waitFor({ timeout: 15000 });
  const newUsername = `we2e-${setup.runId}-ui`;
  await adminPage.getByTestId('user-create-btn').click();
  await adminPage.getByTestId('create-user-modal').waitFor();
  await adminPage.getByTestId('new-username').fill(newUsername);
  await adminPage.getByTestId('new-display-name').fill('WebE2E 界面用户');
  await ui.shot(adminPage, 'users-01-create-modal');
  await adminPage.getByTestId('create-user-submit').click();
  await adminPage.getByTestId('user-secret-modal').waitFor({ timeout: 15000 });
  const initialPassword = (await adminPage.getByTestId('secret-value').first().innerText()).trim();
  expect(initialPassword.length).toBeGreaterThanOrEqual(8);
  await ui.shot(adminPage, 'users-02-initial-password');
  await adminPage.getByTestId('user-secret-close').click();
  await adminPage.getByTestId('user-secret-modal').waitFor({ state: 'detached' });
  await adminPage.waitForTimeout(400);
  expect(await adminPage.locator('body').innerText()).not.toContain(initialPassword);

  const newRow = adminPage.locator(`[data-testid="user-row"][data-username="${newUsername}"]`);
  await newRow.waitFor({ timeout: 12000 });
  await expect(newRow).toContainText('WebE2E 界面用户');
  await expect(newRow.getByTestId('user-enabled-badge')).toContainText('启用');

  // 改显示名
  await newRow.getByTestId('user-edit-btn').click();
  await adminPage.getByTestId('edit-user-modal').waitFor();
  await adminPage.getByTestId('edit-display-name').fill('WebE2E 界面用户改');
  await adminPage.getByTestId('edit-user-submit').click();
  await adminPage.getByTestId('edit-user-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(adminPage, '已修改');
  await expect(newRow).toContainText('WebE2E 界面用户改', { timeout: 12000 });

  // ---- admin 创建用户组（owner=charlie）并添加 bob ----
  const groupName = `WebE2E组-${setup.runId}`;
  await adminPage.getByTestId('nav-groups').click();
  await adminPage.getByTestId('groups-page').waitFor();
  await adminPage.getByTestId('group-list').waitFor({ timeout: 15000 });
  await adminPage.getByTestId('group-create-btn').click();
  await adminPage.getByTestId('create-group-modal').waitFor();
  await adminPage.getByTestId('new-group-name').fill(groupName);
  await adminPage.getByTestId('new-group-owner').selectOption(charlie.user_id);
  await ui.shot(adminPage, 'users-03-group-create');
  await adminPage.getByTestId('create-group-submit').click();
  await adminPage.getByTestId('create-group-modal').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(adminPage, '已创建');
  const groupCard = adminPage.locator('[data-testid="group-card"]').filter({ hasText: groupName });
  await groupCard.waitFor({ timeout: 15000 });
  await expect(groupCard.getByTestId('group-owner-badge')).toContainText(charlie.display_name);
  // 管理员不是该组负责人：不显示“我是负责人”
  await expect(groupCard).not.toContainText('我是负责人');

  // 展开成员（创建后默认已展开）
  if ((await groupCard.getByTestId('group-members').count()) === 0) {
    await groupCard.getByTestId('group-members-btn').click();
  }
  const adminAddInput = groupCard.getByTestId('group-add-input');
  await adminAddInput.waitFor({ timeout: 12000 });
  // 1) 无匹配：回退展示全部可添加用户（可滚动下拉），仍可从候选中选择 bob。
  await adminAddInput.fill('不存在的候选人-xyz');
  await groupCard.getByTestId('group-add-no-match').waitFor({ timeout: 12000 });
  await expect(groupCard.getByTestId('group-add-option').filter({ hasText: bob.username })).toBeVisible();
  // 系统管理员不得出现在候选中（输入 admin 搜索或回退全部候选都不出现）。
  const adminCandidateOption = groupCard.locator(`[data-testid="group-add-option"][data-user-id="${adminUserId}"]`);
  await expect(adminCandidateOption).toHaveCount(0);
  await adminAddInput.fill(admin.username);
  await adminPage.waitForTimeout(300);
  await expect(adminCandidateOption).toHaveCount(0);
  const dropdownOverflow = await groupCard.getByTestId('group-add-dropdown').evaluate((el) => getComputedStyle(el).overflowY);
  expect(dropdownOverflow).toBe('auto');
  // 2) 按显示名匹配：仅显示匹配项，点击选中后回显到输入框。
  await adminAddInput.fill(bob.display_name);
  await expect(groupCard.getByTestId('group-add-no-match')).toHaveCount(0);
  await groupCard.getByTestId('group-add-option').filter({ hasText: bob.username }).click();
  await expect(adminAddInput).toHaveValue(`${bob.display_name}（@${bob.username}）`);
  await groupCard.getByTestId('group-add-member-btn').click();
  await ui.waitToast(adminPage, '已添加组成员');
  const bobMemberRow = groupCard.locator('[data-testid="group-member-row"]').filter({ hasText: bob.username });
  await bobMemberRow.waitFor({ timeout: 12000 });
  await ui.shot(adminPage, 'users-04-group-members');

  // ---- 非 owner（bob）查看成员受限、API 403 ----
  await bobPage.getByTestId('nav-groups').click();
  await bobPage.getByTestId('groups-page').waitFor();
  const bobGroupCard = bobPage.locator('[data-testid="group-card"]').filter({ hasText: groupName });
  await bobGroupCard.waitFor({ timeout: 15000 });
  await bobGroupCard.getByTestId('group-members-btn').click();
  await expect(bobGroupCard.getByTestId('group-members-restricted')).toContainText('仅管理员或组负责人');
  await expect(bobGroupCard.getByTestId('group-add-input')).toHaveCount(0);
  await expect(bobGroupCard.getByTestId('group-edit-btn')).toHaveCount(0);
  const bobToken = await api.loginAs(state, 'bob');
  const bobAddApi = await api.apiPost(state.base_url, bobToken.accessToken, '/groups/members/add', {
    query: { group_id: (await api.apiPost(state.base_url, bobToken.accessToken, '/groups/list')).body.find((g) => g.name === groupName).group_id },
    body: { user_id: bob.user_id },
  });
  expect(bobAddApi.status).toBe(403);
  expect(bobAddApi.body?.code).toBe('access.denied');

  // ---- 组 owner charlie 管理成员：查看、移除 bob、用 UUID 再添加 bob；不能编辑组名/owner（admin only）----
  await charliePage.getByTestId('nav-groups').click();
  await charliePage.getByTestId('groups-page').waitFor();
  const charlieGroupCard = charliePage.locator('[data-testid="group-card"]').filter({ hasText: groupName });
  await charlieGroupCard.waitFor({ timeout: 15000 });
  await expect(charlieGroupCard).toContainText('我是负责人');
  await expect(charlieGroupCard.getByTestId('group-edit-btn')).toHaveCount(0);
  await charlieGroupCard.getByTestId('group-members-btn').click();
  const charlieBobRow = charlieGroupCard.locator('[data-testid="group-member-row"]').filter({ hasText: bob.username });
  await charlieBobRow.waitFor({ timeout: 12000 });
  await charlieBobRow.getByTestId('group-member-remove-btn').click();
  await charliePage.getByTestId('group-remove-dialog').waitFor();
  await charliePage.getByTestId('confirm-btn').click();
  await charliePage.getByTestId('group-remove-dialog').waitFor({ state: 'detached', timeout: 15000 });
  await ui.waitToast(charliePage, '移出'); // UI 文案：已将 <显示名> 移出「组名」
  await expect
    .poll(async () => charlieGroupCard.locator('[data-testid="group-member-row"]').filter({ hasText: bob.username }).count(), {
      timeout: 12000,
      message: '移除后成员行应消失',
    })
    .toBe(0);

  // 组 owner 同样通过候选下拉按用户 ID 匹配并重新添加 bob（候选来自 /groups/members/candidates）
  const charlieAddInput = charlieGroupCard.getByTestId('group-add-input');
  await charlieAddInput.waitFor({ timeout: 12000 });
  await charlieAddInput.fill(bob.user_id);
  await charlieGroupCard.getByTestId('group-add-option').filter({ hasText: bob.username }).click();
  await expect(charlieAddInput).toHaveValue(`${bob.display_name}（@${bob.username}）`);
  await charlieGroupCard.getByTestId('group-add-member-btn').click();
  await ui.waitToast(charliePage, '已添加组成员');
  await charlieGroupCard.locator('[data-testid="group-member-row"]').filter({ hasText: bob.username }).waitFor({ timeout: 12000 });
  await ui.shot(charliePage, 'users-05-group-owner-manage');

  expect(adminErrors, `admin 页控制台错误：${adminErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  expect(charlieErrors, `charlie 页控制台错误：${charlieErrors.join(' | ')}`).toEqual([]);
  await charlieCtx.close();
  await bobCtx.close();
  await adminCtx.close();
});

test('审计：范围（admin/所有者/普通用户）、过滤分页表格、字段完整、不记录 q、不含敏感信息', async ({ browser }) => {
  test.setTimeout(220_000);
  const adminCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true });
  const adminPage = await adminCtx.newPage();
  const alicePage = await aliceCtx.newPage();
  const bobPage = await bobCtx.newPage();
  const adminErrors = ui.trackConsole(adminPage);
  const aliceErrors = ui.trackConsole(alicePage);
  const bobErrors = ui.trackConsole(bobPage);

  await ui.login(adminPage, admin.username, admin.password);
  await ui.login(alicePage, alice.username, alice.password);
  await ui.login(bobPage, bob.username, bob.password);

  async function openAudit(page) {
    await page.getByTestId('nav-audit').click();
    await page.getByTestId('audit-page').waitFor();
    await page.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  }
  async function queryAudit(page, { action, pageSize } = {}) {
    if (action !== undefined) await page.getByTestId('audit-action').selectOption(action);
    if (pageSize !== undefined) await page.getByTestId('audit-page-size').selectOption(String(pageSize));
    await page.getByTestId('audit-submit').click();
    await page.waitForTimeout(350);
    await page.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
    await page.waitForTimeout(200);
  }
  async function auditRows(page) {
    return page.locator('[data-testid="audit-row"]').evaluateAll((els) =>
      els.map((e) => ({
        action: e.getAttribute('data-action'),
        decision: e.getAttribute('data-decision'),
        text: e.textContent || '',
        actorUsername: (e.querySelector('[data-testid="audit-actor-username"]')?.textContent || '').trim(),
        cells: [...e.querySelectorAll('td')].map((td) => td.textContent || ''),
      })),
    );
  }

  // ---- admin：全部范围 ----
  await openAudit(adminPage);
  await expect(adminPage.getByTestId('audit-table')).toBeVisible({ timeout: 15000 });
  const headers = await adminPage.locator('[data-testid="audit-table"] thead th').allInnerTexts();
  for (const h of ['发生时间', '动作', '操作者', '来源网络', '资源', '决策', '原因', '请求 ID', '事件 ID']) {
    expect(headers).toContain(h);
  }
  // 过滤 user.create：应包含 admin 创建测试用户（含本 spec 界面创建）
  await queryAudit(adminPage, { action: 'user.create', pageSize: 50 });
  let rows = await auditRows(adminPage);
  expect(rows.length).toBeGreaterThanOrEqual(2);
  expect(rows.every((r) => r.action === 'user.create')).toBe(true);
  expect(rows.every((r) => r.decision === 'recorded')).toBe(true);
  expect(rows.every((r) => r.text.includes(adminUserId))).toBe(true);
  // 操作者列同时显示用户名（不只是 ID）。
  expect(rows.every((r) => r.actorUsername === admin.username)).toBe(true);
  // 全部约定字段：9 列且请求 ID / 事件 ID 非空；发生时间精确到秒；来源网络仅展示 TCP 对端 IP（不含端口）。
  for (const r of rows) {
    expect(r.cells.length).toBe(9);
    expect(r.cells[0].trim()).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
    expect(r.cells[3].trim()).toMatch(/^(\d{1,3}(\.\d{1,3}){3}|[0-9a-fA-F:]+)$/);
    expect(r.cells[7].trim().length).toBeGreaterThan(0);
    expect(r.cells[8].trim().length).toBeGreaterThan(0);
    expect(r.cells[6].trim().length).toBeGreaterThan(0);
  }
  await ui.shot(adminPage, 'audit-01-admin-user-create');

  // 过滤 search.execute：不得记录 q（runId）
  await queryAudit(adminPage, { action: 'search.execute', pageSize: 50 });
  rows = await auditRows(adminPage);
  expect(rows.length).toBeGreaterThan(0);
  expect(rows.every((r) => r.action === 'search.execute')).toBe(true);
  for (const r of rows) {
    // 操作者用户名本身含 runId；只检查其余列，避免把行为主体误判为检索词 q。
    const nonActorCells = r.cells.filter((_, index) => index !== 2);
    expect(nonActorCells.join(' ')).not.toContain(setup.runId);
    expect(r.cells[3].trim()).not.toBe('—');
  }
  // 用户组操作：操作者显示用户名，资源列显示组名（不是只有组 ID）。
  const groupName = `WebE2E组-${setup.runId}`;
  await queryAudit(adminPage, { action: 'group.member_add', pageSize: 50 });
  rows = await auditRows(adminPage);
  const groupRows = rows.filter((r) => r.text.includes(groupName));
  expect(groupRows.length).toBeGreaterThan(0);
  for (const r of groupRows) {
    expect([admin.username, charlie.username]).toContain(r.actorUsername);
    expect(r.cells[4]).toContain(`组名：${groupName}`);
  }

  // 分页控件：至少展示页码；若有多页则翻页
  await adminPage.getByTestId('audit-pagination').waitFor();
  const info1 = await adminPage.getByTestId('audit-pagination').innerText();
  expect(info1).toMatch(/第 \d+ \/ \d+ 页/);
  await ui.shot(adminPage, 'audit-02-admin-search-filter');

  // 敏感信息扫描（admin 全量视图）
  await adminPage.getByTestId('audit-reset').click();
  await adminPage.waitForTimeout(800);
  await adminPage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  const adminAuditText = await adminPage.getByTestId('audit-page').innerText();
  const secrets = [
    admin.password,
    alice.password,
    bob.password,
    charlie.password,
    setup.users.newuser.initial_password,
    setup.users.blkuser.initial_password,
    'fspat_',
    'fsc_',
    'fst_',
    '本周回款 88 万元',
    'Bearer ',
    'access_token',
    'refresh_token',
  ];
  for (const s of secrets) {
    expect(adminAuditText, `审计页不应包含敏感内容：${s.slice(0, 6)}…`).not.toContain(s);
  }

  // ---- alice（资源所有者）：看不到无关的用户管理；可见自己资源上的操作记录 ----
  await openAudit(alicePage);
  await queryAudit(alicePage, { action: 'user.create' });
  await expect(alicePage.getByTestId('audit-empty')).toBeVisible({ timeout: 12000 });
  await ui.shot(alicePage, 'audit-03-alice-scope-empty');

  await queryAudit(alicePage, { action: 'project.update' });
  rows = await auditRows(alicePage);
  expect(rows.length).toBeGreaterThan(0);
  expect(rows.every((r) => r.action === 'project.update')).toBe(true);
  expect(rows.some((r) => r.text.includes(alice.user_id))).toBe(true);

  // 资源所有者可见自己资源上的取数签发（bob 下载 P1 文件 → ticket.issue）
  await queryAudit(alicePage, { action: 'ticket.issue' });
  rows = await auditRows(alicePage);
  expect(rows.length).toBeGreaterThan(0);
  const bobTicketRow = rows.find((r) => r.text.includes(bob.user_id) && r.text.includes('收入/周报.md'));
  expect(bobTicketRow).toBeTruthy();
  // 非管理员 owner 也能看到可见事件中操作者的用户名（无需 /users/list）。
  expect(bobTicketRow.actorUsername).toBe(bob.username);

  // ---- bob（普通用户/受益人）：看不到 admin 的用户管理；可见自己的申请/操作与参与授权的审批 ----
  await openAudit(bobPage);
  await queryAudit(bobPage, { action: 'user.create' });
  await expect(bobPage.getByTestId('audit-empty')).toBeVisible({ timeout: 12000 });

  await queryAudit(bobPage, { action: 'grant.request' });
  rows = await auditRows(bobPage);
  expect(rows.length).toBeGreaterThan(0);
  expect(rows.every((r) => r.action === 'grant.request')).toBe(true);
  expect(rows.some((r) => r.text.includes(bob.user_id))).toBe(true);

  await queryAudit(bobPage, { action: 'grant.approve' });
  rows = await auditRows(bobPage);
  expect(rows.length).toBeGreaterThan(0);
  expect(rows.some((r) => r.text.includes(alice.user_id))).toBe(true);
  expect(rows.some((r) => r.actorUsername === alice.username)).toBe(true);
  await ui.shot(bobPage, 'audit-04-bob-scope');

  // 普通用户全量视图也不含敏感信息
  await bobPage.getByTestId('audit-reset').click();
  await bobPage.waitForTimeout(800);
  await bobPage.waitForFunction(() => !document.querySelector('[data-testid="loading"]'), null, { timeout: 20000 });
  const bobAuditText = await bobPage.getByTestId('audit-page').innerText();
  for (const s of [admin.password, alice.password, bob.password, 'fspat_', 'fsc_', 'fst_', '收入周报：本周回款 88 万元']) {
    expect(bobAuditText, `bob 审计页不应包含敏感内容：${s.slice(0, 6)}…`).not.toContain(s);
  }

  expect(adminErrors, `admin 页控制台错误：${adminErrors.join(' | ')}`).toEqual([]);
  expect(aliceErrors, `alice 页控制台错误：${aliceErrors.join(' | ')}`).toEqual([]);
  expect(bobErrors, `bob 页控制台错误：${bobErrors.join(' | ')}`).toEqual([]);
  await bobCtx.close();
  await aliceCtx.close();
  await adminCtx.close();
});

test('错误/无权限/中心不可用：普通用户 /users 无权限页、检索网络失败重试、离线启动态与恢复', async ({ browser }) => {
  test.setTimeout(180_000);
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  const errors = ui.trackConsole(page);
  await ui.login(page, bob.username, bob.password);

  // 普通用户直接访问 /users → 无权限页（不调用管理 API）
  await ui.goto(page, '/users', { waitUntil: 'domcontentloaded' });
  await page.getByTestId('forbidden-state').waitFor({ timeout: 15000 });
  await expect(page.getByTestId('forbidden-state')).toContainText('无权限');
  await ui.shot(page, 'errors-01-forbidden-users');

  // 检索时中心不可用（模拟网络失败）：错误态 + 重试恢复
  await ui.goto(page, '/discover', { waitUntil: 'domcontentloaded' });
  await page.getByTestId('discover-page').waitFor({ timeout: 20000 });
  await page.route('**/api/v1/search*', (route) => route.abort('failed'));
  await page.getByTestId('search-submit').click();
  await page.getByTestId('discover-error').waitFor({ timeout: 15000 });
  await expect(page.getByTestId('discover-error')).toContainText('无法连接中心服务');
  await ui.shot(page, 'errors-02-search-network-failed');
  await page.unroute('**/api/v1/search*');
  await page.getByTestId('retry-btn').click();
  await page.getByTestId('project-card').first().waitFor({ timeout: 15000 });
  await expect(page.getByTestId('discover-error')).toHaveCount(0);

  // 启动/刷新时中心不可用（refresh 网络失败）→ 离线态 → 重试恢复
  await page.route('**/api/v1/oauth/token*', (route) => route.abort('failed'));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByTestId('offline-screen').waitFor({ timeout: 15000 });
  await expect(page.getByTestId('offline-screen')).toContainText('无法连接中心服务');
  await ui.shot(page, 'errors-03-offline-screen');
  await page.unroute('**/api/v1/oauth/token*');
  await page.getByTestId('offline-retry').click();
  await page.getByTestId('discover-page').waitFor({ timeout: 20000 });
  await page.getByTestId('project-card').first().waitFor({ timeout: 15000 });
  await expect(page.getByTestId('current-user-name')).toContainText(bob.display_name);

  expect(errors, `控制台/页面错误：${errors.join(' | ')}`).toEqual([]);
  await ctx.close();
});
