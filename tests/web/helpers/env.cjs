'use strict';
// 测试环境与产物路径：state 来自 T09 后端 E2E（tmp/e2e/e2e-state.json），setup 来自 global-setup。
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const REPO_ROOT = process.env.E2E_REPO_ROOT || path.resolve(__dirname, '../../..');

// 主工作区与 worktrees 目录：从 git common dir 推导，避免硬编码绝对路径（T07 B7）。
// 主工作区运行时 MAIN_REPO === REPO_ROOT；worktree 运行时指向主仓库根。
function resolveMainRepo(root) {
  try {
    const common = execFileSync('git', ['rev-parse', '--git-common-dir'], {
      cwd: root,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    }).trim();
    if (common) return path.resolve(root, path.dirname(common));
  } catch {
    // 非 git 环境/缺少 git：退回当前仓库根
  }
  return root;
}
const MAIN_REPO = resolveMainRepo(REPO_ROOT);
const WORKTREES_DIR = path.join(MAIN_REPO, '.worktrees');
const OUT_DIR = process.env.E2E_OUT_DIR || path.join(REPO_ROOT, '.browser-tmp', 'out');
const SCREENSHOT_DIR = path.join(OUT_DIR, 'screenshots');
const SETUP_FILE = path.join(OUT_DIR, 'web-e2e-setup.json');
const STATE_FILE = process.env.E2E_STATE || path.join(REPO_ROOT, 'tmp', 'e2e', 'e2e-state.json');
const BASE_URL = process.env.E2E_BASE_URL || '';

function readJson(file, label) {
  if (!fs.existsSync(file)) {
    throw new Error(`缺少 ${label}：${file}`);
  }
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch (err) {
    throw new Error(`解析 ${label} 失败（${file}）：${err.message}`);
  }
}

function loadState() {
  const state = readJson(STATE_FILE, 'e2e-state.json');
  if (!state.base_url) throw new Error('e2e-state.json 缺少 base_url');
  if (!state.admin || !state.admin.username || !state.admin.password) {
    throw new Error('e2e-state.json 缺少 admin 账号/当前密码');
  }
  if (!state.users) throw new Error('e2e-state.json 缺少 users');
  return state;
}

function loadSetup() {
  return readJson(SETUP_FILE, 'web-e2e-setup.json（请通过 tests/web/run.sh 运行，让 global-setup 准备测试数据）');
}

function stateUser(state, key) {
  const users = state.users;
  let u;
  if (Array.isArray(users)) {
    u = users.find((x) => x && (x.key === key || x.username === key || x.name === key));
  } else if (users && typeof users === 'object') {
    u = users[key];
  }
  if (!u) throw new Error(`e2e-state.json 缺少用户 ${key}`);
  if (!u.username || !u.password) throw new Error(`e2e-state.json 用户 ${key} 缺少 username/password`);
  return { user_id: u.user_id, username: u.username, display_name: u.display_name || u.username, password: u.password };
}

function stateAdmin(state) {
  return { username: state.admin.username, password: state.admin.password, user_id: state.admin.user_id };
}

function stateProject(state, key) {
  const projects = state.projects;
  let p;
  if (Array.isArray(projects)) {
    p = projects.find((x) => x && (x.key === key || x.project_name === key));
  } else if (projects && typeof projects === 'object') {
    p = projects[key];
  }
  if (!p) throw new Error(`e2e-state.json 缺少项目 ${key}`);
  return p;
}

function stateConnector(state, key) {
  const connectors = state.connectors;
  let c;
  if (Array.isArray(connectors)) {
    c = connectors.find((x) => x && (x.key === key || x.owner === key || x.owner_username === key));
  } else if (connectors && typeof connectors === 'object') {
    c = connectors[key];
  }
  if (!c || !c.connector_id) throw new Error(`e2e-state.json 缺少连接器 ${key}`);
  return c;
}

function originOf(url) {
  return new URL(url).origin;
}

function ensureDir(dir) {
  fs.mkdirSync(dir, { recursive: true });
  return dir;
}

async function shot(page, name) {
  ensureDir(SCREENSHOT_DIR);
  const file = path.join(SCREENSHOT_DIR, `${name}.png`);
  await page.screenshot({ path: file, fullPage: true });
  return file;
}

/** 解析 CLI 中的 --flag value；未给出返回 fallback。 */
function argValue(argv, flag, fallback) {
  const i = argv.indexOf(flag);
  if (i >= 0 && i + 1 < argv.length) return argv[i + 1];
  return fallback;
}

module.exports = {
  REPO_ROOT,
  MAIN_REPO,
  WORKTREES_DIR,
  OUT_DIR,
  SCREENSHOT_DIR,
  SETUP_FILE,
  STATE_FILE,
  BASE_URL,
  readJson,
  loadState,
  loadSetup,
  stateAdmin,
  stateUser,
  stateProject,
  stateConnector,
  originOf,
  ensureDir,
  shot,
  argValue,
};
