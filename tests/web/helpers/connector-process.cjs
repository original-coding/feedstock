'use strict';
// Web E2E 连接器进程的识别与停止：
//  - Linux/WSL 通过 /proc/<pid>/cmdline 确认进程确实是本次测试启动的 `feedstock-connector serve --config <config>`，
//    避免 PID 复用后误杀无关进程；无法读取 cmdline（非 Linux/权限）时退化为按 PID 停止；
//  - 先 SIGTERM 等 Go serve 优雅退出，超时后才 SIGKILL；退出后返回原因供日志记录。
const fs = require('node:fs');
const path = require('node:path');

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function readCmdline(pid) {
  try {
    const raw = fs.readFileSync(`/proc/${pid}/cmdline`, 'utf8');
    return raw.split('\0').filter(Boolean);
  } catch {
    return null;
  }
}

/**
 * 判断 pid 是否为目标连接器进程。
 * @returns {boolean|null} true=匹配；false=不匹配（PID 已复用或已非目标进程）；null=无法判断（非 Linux 或进程不可读）。
 */
function isConnectorProcess(pid, { configPath, binary } = {}) {
  const argv = readCmdline(pid);
  if (argv === null) return null;
  if (argv.length === 0) return false;
  if (!argv.includes('serve')) return false;
  if (configPath && !argv.includes(configPath)) return false;
  if (binary && path.basename(argv[0] || '') !== path.basename(binary)) return false;
  return true;
}

/**
 * 停止测试连接器进程（SIGTERM → 等待优雅退出 → 超时 SIGKILL）。
 * 若 PID 已不是目标连接器（例如已被回收复用），不发送任何信号。
 */
async function stopConnectorProcess(pid, { configPath, binary, timeoutMs = 10000 } = {}) {
  if (!pid) return { stopped: false, reason: 'no-pid' };
  if (isConnectorProcess(pid, { configPath, binary }) === false) {
    return { stopped: false, reason: 'not-connector' };
  }
  try {
    process.kill(pid, 'SIGTERM');
  } catch {
    return { stopped: true, reason: 'already-exited' };
  }
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    await sleep(100);
    try {
      process.kill(pid, 0);
    } catch {
      return { stopped: true, reason: 'terminated' };
    }
    if (isConnectorProcess(pid, { configPath, binary }) === false) {
      // 原进程已退出、PID 已被复用（或进程已变为不可识别）：不再触碰。
      return { stopped: true, reason: 'replaced' };
    }
  }
  if (isConnectorProcess(pid, { configPath, binary }) === false) {
    return { stopped: true, reason: 'replaced' };
  }
  try {
    process.kill(pid, 'SIGKILL');
  } catch {
    return { stopped: true, reason: 'terminated' };
  }
  return { stopped: true, reason: 'killed' };
}

module.exports = {
  isConnectorProcess,
  stopConnectorProcess,
};
