'use strict';
// Web E2E 使用的连接器 Go 二进制解析与构建：
//  - FEEDSTOCK_CONNECTOR_SERVER 显式指定可执行文件时优先使用（不构建、不检查源码新旧）；
//  - 否则使用仓库 tmp/connector-binaries/feedstock-connector（FEEDSTOCK_CONNECTOR_BIN_DIR 可改目录）；
//  - 二进制缺失，或连接器 Go 源码/构建脚本比二进制新时，调用 scripts/build-connector-binaries.sh 构建；
//  - WEB_E2E_SKIP_CONNECTOR_BUILD=1 跳过自动构建（已有二进制不落后于源码时直接复用；缺失/过期则报错，不静默用旧二进制）。
// 连接器以 `feedstock-connector serve --config <path>` 启动；旧 Node 连接器（server.js）不再使用。
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const env = require('./env.cjs');

const BIN_NAME = process.platform === 'win32' ? 'feedstock-connector.exe' : 'feedstock-connector';
const BUILD_SCRIPT = path.join(env.REPO_ROOT, 'scripts', 'build-connector-binaries.sh');
// 影响 feedstock-connector 二进制的源码/构建输入（不含 web/Web 产物，避免 Web 构建触发连接器重建）。
const SOURCE_TARGETS = [
  path.join('src', 'cmd', 'feedstock-connector'),
  path.join('src', 'internal'),
  path.join('src', 'core'),
  'go.mod',
  'go.sum',
  'scripts/build-connector-binaries.sh',
];

function binDir() {
  const raw = process.env.FEEDSTOCK_CONNECTOR_BIN_DIR || path.join('tmp', 'connector-binaries');
  return path.isAbsolute(raw) ? raw : path.resolve(env.REPO_ROOT, raw);
}

function defaultBinaryPath() {
  return path.join(binDir(), BIN_NAME);
}

function resolveExplicitPath(raw) {
  return path.isAbsolute(raw) ? raw : path.resolve(env.REPO_ROOT, raw);
}

function isExecutableFile(file) {
  try {
    if (!file || !fs.statSync(file).isFile()) return false;
    fs.accessSync(file, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

// 返回目标路径下最新文件的 mtime；便于判断二进制是否落后于源码。
function newestMtime(target) {
  let stat;
  try {
    stat = fs.statSync(target);
  } catch {
    return 0;
  }
  if (stat.isFile()) return stat.mtimeMs;
  if (!stat.isDirectory()) return 0;
  let entries;
  try {
    entries = fs.readdirSync(target, { withFileTypes: true });
  } catch {
    return 0;
  }
  let newest = 0;
  for (const entry of entries) {
    if (entry.name === 'node_modules' || entry.name === '.git') continue;
    const mtime = newestMtime(path.join(target, entry.name));
    if (mtime > newest) newest = mtime;
  }
  return newest;
}

function newestSourceMtime() {
  let newest = 0;
  for (const target of SOURCE_TARGETS) {
    const mtime = newestMtime(path.join(env.REPO_ROOT, target));
    if (mtime > newest) newest = mtime;
  }
  return newest;
}

function binaryNeedsBuild(binary) {
  if (!isExecutableFile(binary)) return { needed: true, reason: 'missing' };
  let binaryMtime = 0;
  try {
    binaryMtime = fs.statSync(binary).mtimeMs;
  } catch {
    return { needed: true, reason: 'missing' };
  }
  if (newestSourceMtime() > binaryMtime) return { needed: true, reason: 'stale' };
  return { needed: false, reason: '' };
}

function buildConnectorBinary() {
  if (!fs.existsSync(BUILD_SCRIPT)) {
    throw new Error(`缺少连接器构建脚本：${BUILD_SCRIPT}`);
  }
  const outDir = binDir();
  fs.mkdirSync(outDir, { recursive: true });
  console.error(`[web-e2e] 构建连接器 Go 二进制到 ${outDir} ...`);
  // 构建进度/错误输出到 stderr，stdout 只留给调用方解析二进制路径。
  const res = spawnSync('bash', [BUILD_SCRIPT, '--out-dir', outDir], {
    cwd: env.REPO_ROOT,
    env: process.env,
    stdio: ['ignore', 2, 2],
    encoding: 'utf8',
  });
  if (res.error) {
    throw new Error(`无法执行连接器构建脚本 ${BUILD_SCRIPT}：${res.error.message}`);
  }
  if (res.status !== 0) {
    throw new Error(`连接器 Go 二进制构建失败（${BUILD_SCRIPT} 退出码 ${res.status}）`);
  }
}

/**
 * 解析可用的 Go 连接器二进制路径；必要时自动构建。
 * @param {{forceBuild?: boolean}} [options] forceBuild 为 true 时忽略二进制新旧强制重建（显式覆盖与跳过构建仍优先）。
 */
function resolveConnectorBinary({ forceBuild = false } = {}) {
  const explicitRaw = process.env.FEEDSTOCK_CONNECTOR_SERVER;
  if (explicitRaw) {
    const explicit = resolveExplicitPath(explicitRaw);
    if (!isExecutableFile(explicit)) {
      throw new Error(
        `FEEDSTOCK_CONNECTOR_SERVER 指向的连接器 Go 可执行文件不存在或不可执行：${explicit}（应为 feedstock-connector 可执行文件，运行时附加 serve --config；不再支持 Node server.js）`,
      );
    }
    return explicit;
  }

  const candidate = defaultBinaryPath();
  const skipBuild = process.env.WEB_E2E_SKIP_CONNECTOR_BUILD === '1';
  const check = forceBuild ? { needed: true, reason: 'forced' } : binaryNeedsBuild(candidate);
  if (check.needed) {
    if (skipBuild) {
      const label = check.reason === 'missing' ? '不存在' : '不是最新';
      throw new Error(
        `WEB_E2E_SKIP_CONNECTOR_BUILD=1 跳过自动构建，但连接器 Go 二进制${label}：${candidate}；请先运行 bash scripts/build-connector-binaries.sh 或取消该变量`,
      );
    }
    if (check.reason === 'stale') {
      console.error('[web-e2e] 连接器 Go 源码/构建脚本比现有二进制新，重新构建');
    }
    buildConnectorBinary();
  }
  if (!isExecutableFile(candidate)) {
    throw new Error(`连接器 Go 二进制不可用：${candidate}（构建脚本已执行但产物缺失或不可执行）`);
  }
  return candidate;
}

module.exports = {
  BIN_DIR: binDir,
  BIN_NAME,
  defaultBinaryPath,
  buildConnectorBinary,
  resolveConnectorBinary,
};

if (require.main === module) {
  const args = process.argv.slice(2);
  try {
    if (args.includes('--help') || args.includes('-h')) {
      process.stdout.write(
        '用法: node tests/web/helpers/connector-binary.cjs [--build]\n' +
          '  输出连接器 Go 二进制绝对路径；缺失/过期时用 scripts/build-connector-binaries.sh 构建。\n' +
          '  --build  强制重建（FEEDSTOCK_CONNECTOR_SERVER 显式覆盖与 WEB_E2E_SKIP_CONNECTOR_BUILD=1 仍优先）。\n',
      );
      process.exit(0);
    }
    const binary = resolveConnectorBinary({ forceBuild: args.includes('--build') });
    process.stdout.write(`${binary}\n`);
  } catch (err) {
    console.error(`[web-e2e] ${err.message}`);
    process.exit(2);
  }
}
