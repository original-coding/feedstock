#!/usr/bin/env python3
"""部署验证（tests/deploy）离线辅助函数：env 解析、证书/指纹校验、脱敏与敏感扫描。

只依赖 Python 3 标准库与 openssl 命令行；不访问网络、不打印秘密。
供 `tests/deploy/run_deploy_verification.py` 使用。
"""
from __future__ import annotations

import hashlib
import ipaddress
import os
import re
import socket
import subprocess
import zipfile
from pathlib import Path

HEX64_RE = re.compile(r"^[a-f0-9]{64}$")

# 独立包/Windows 包内容由这些仓库路径决定；任一路径与包内 BUILD-INFO commit 不一致即视为旧包。
CONNECTOR_PACKAGE_INPUT_PATHS = (
    "src/connector",
    "scripts/install-connector-standalone.sh",
    "scripts/install-connector.sh",
    "scripts/connector-control.sh",
    "scripts/connector-cli.sh",
    "scripts/connector-cli-install.sh",
    "scripts/connector-ca-trust.sh",
    "scripts/package-connector.sh",
    "docs/connector.md",
    "docs/connector-setup.md",
    "docs/connector-container.md",
    "docs/mcp.md",
)

# 容器离线包由 git 已提交快照构建；这些路径决定包内容与镜像。
CONTAINER_PACKAGE_INPUT_PATHS = (
    "src/connector",
    "docker/connector.Dockerfile",
    "docker/connector-entrypoint.sh",
    "docker/connector-compose.yaml",
    "scripts/install-connector.sh",
    "scripts/connector-control.sh",
    "scripts/connector-cli.sh",
    "scripts/connector-cli-install.sh",
    "scripts/connector-ca-trust.sh",
    "scripts/package-connector-container.sh",
    "scripts/connector-container-package-files.txt",
    "docs/connector.md",
    "docs/connector-setup.md",
    "docs/connector-container.md",
    "docs/mcp.md",
    "docs/center-install.md",
)

# 兜底模式（不依赖已知秘密字面量）。与 tests/e2e/logscan.py 保持一致并补充私钥标记。
TOKEN_PATTERNS = {
    "pattern:fspat": re.compile(r"fspat_[A-Za-z0-9_-]{16,}"),
    "pattern:fsc": re.compile(r"fsc_[A-Za-z0-9_-]{16,}"),
    "pattern:fst": re.compile(r"fst_[A-Za-z0-9_-]{16,}"),
    "pattern:jwt": re.compile(r"eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}"),
    "pattern:private_key": re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----"),
}
PATTERNS_DEFAULT = tuple(TOKEN_PATTERNS)
# connector.json 合法包含连接器凭据（fsc_），但不允许 PAT/ticket/JWT/私钥/密码/原文标记。
PATTERNS_CONNECTOR_JSON = ("pattern:fspat", "pattern:fst", "pattern:jwt", "pattern:private_key")

CATEGORY_LABELS = {
    "jwt_secret": "JWT_SECRET",
    "db_passwords": "数据库口令",
    "passwords": "账号密码（初始/当前）",
    "pats": "PAT 明文",
    "connector_credentials": "连接器凭据明文",
    "tickets": "ticket 明文",
    "raw_markers": "原文样本标记",
    "pattern:fspat": "fspat_ 前缀",
    "pattern:fsc": "fsc_ 前缀",
    "pattern:fst": "fst_ 前缀",
    "pattern:jwt": "JWT 三段模式",
    "pattern:private_key": "私钥 PEM 标记",
}


# ---------------------------------------------------------------------------
# env 文件解析（与 scripts/install-center.sh 的 env_quote/env_unquote 对齐）
# ---------------------------------------------------------------------------
def env_unquote(raw: str) -> str:
    v = raw
    if len(v) >= 2 and v.startswith('"') and v.endswith('"'):
        v = v[1:-1]
        out: list[str] = []
        i = 0
        while i < len(v):
            c = v[i]
            if c == "\\" and i + 1 < len(v):
                n = v[i + 1]
                if n in ("\\", '"'):
                    out.append(n)
                    i += 2
                    continue
            if c == "$" and i + 1 < len(v) and v[i + 1] == "$":
                out.append("$")
                i += 2
                continue
            out.append(c)
            i += 1
        return "".join(out)
    return v


def load_env_file(path: Path | str) -> dict[str, str]:
    out: dict[str, str] = {}
    p = Path(path)
    if not p.is_file():
        return out
    # install.env 可能由 PowerShell 写入并带 UTF-8 BOM；统一按 utf-8-sig 读取。
    for line in p.read_text(encoding="utf-8-sig", errors="replace").splitlines():
        if not line or line.startswith("#"):
            continue
        if "=" not in line:
            continue
        key, value = line.split("=", 1)
        if re.match(r"^[A-Za-z_][A-Za-z0-9_]*$", key):
            out[key] = env_unquote(value)
    return out


def env_get(path: Path | str, key: str, default: str = "") -> str:
    return load_env_file(path).get(key, default)


# ---------------------------------------------------------------------------
# 哈希 / 子进程 / 证书
# ---------------------------------------------------------------------------
def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path | str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def run_capture(args: list[str], *, input_bytes: bytes | None = None, cwd: str | None = None,
                env: dict | None = None, timeout: float = 120) -> subprocess.CompletedProcess:
    return subprocess.run(
        args,
        input=input_bytes,
        cwd=cwd,
        env=env,
        capture_output=True,
        timeout=timeout,
    )


def _openssl(args: list[str], *, input_bytes: bytes | None = None, cwd: str | None = None) -> subprocess.CompletedProcess:
    return run_capture(["openssl", *args], input_bytes=input_bytes, cwd=cwd, timeout=60)


def cert_fingerprint(path: Path | str) -> str:
    proc = _openssl(["x509", "-in", str(path), "-outform", "DER"])
    if proc.returncode != 0:
        raise ValueError("无法解析证书 PEM（openssl x509 失败）")
    return sha256_bytes(proc.stdout)


def cert_fingerprint_pem(pem_bytes: bytes) -> str:
    proc = _openssl(["x509", "-outform", "DER"], input_bytes=pem_bytes)
    if proc.returncode != 0:
        raise ValueError("无法解析证书 PEM（openssl x509 失败）")
    return sha256_bytes(proc.stdout)


def cert_text(path: Path | str, extra: list[str]) -> str:
    proc = _openssl(["x509", "-in", str(path), "-noout", *extra])
    if proc.returncode != 0:
        raise ValueError("openssl x509 读取失败")
    return proc.stdout.decode("utf-8", "replace")


def cert_subject(path: Path | str) -> str:
    return cert_text(path, ["-subject"])


def cert_issuer(path: Path | str) -> str:
    return cert_text(path, ["-issuer"])


def cert_dates(path: Path | str) -> str:
    return cert_text(path, ["-dates"])


def cert_ext(path: Path | str, ext: str) -> str:
    return cert_text(path, ["-ext", ext])


def cert_is_ca(path: Path | str) -> bool:
    return "CA:TRUE" in cert_ext(path, "basicConstraints")


def cert_san(path: Path | str) -> tuple[set[str], set[str]]:
    """返回 (dns 集合, ip 集合)；IP 使用规范化字符串（IPv6 压缩小写）。"""
    text = cert_ext(path, "subjectAltName")
    dns: set[str] = set()
    ips: set[str] = set()
    for m in re.finditer(r"DNS:([^,\s]+)", text):
        dns.add(m.group(1).lower().rstrip("."))
    for m in re.finditer(r"IP Address:([^,\s]+)", text):
        raw = m.group(1)
        try:
            ips.add(str(ipaddress.ip_address(raw)))
        except ValueError:
            ips.add(raw.lower())
    return dns, ips


def cert_has_eku(path: Path | str, eku: str = "serverAuth") -> bool:
    text = cert_ext(path, "extendedKeyUsage")
    return eku in text or "TLS Web Server Authentication" in text


def verify_cert_chain(ca: Path | str, cert: Path | str, *, hostname: str | None = None,
                      ip: str | None = None) -> tuple[bool, str]:
    args = ["verify", "-CAfile", str(ca)]
    if hostname:
        args += ["-verify_hostname", hostname]
    if ip:
        args += ["-verify_ip", ip]
    args.append(str(cert))
    proc = _openssl(args)
    out = (proc.stdout + proc.stderr).decode("utf-8", "replace").strip()
    return proc.returncode == 0 and "OK" in out, out


def key_matches_cert(cert: Path | str, key: Path | str) -> bool:
    a = _openssl(["x509", "-in", str(cert), "-pubkey", "-noout"])
    b = _openssl(["pkey", "-in", str(key), "-pubout"])
    if a.returncode != 0 or b.returncode != 0:
        return False
    return a.stdout.strip() == b.stdout.strip()


def cert_valid_now(path: Path | str, seconds: int = 0) -> bool:
    proc = _openssl(["x509", "-in", str(path), "-noout", "-checkend", str(seconds)])
    return proc.returncode == 0


def spki_public_key(key_path: Path | str) -> str:
    proc = _openssl(["pkey", "-in", str(key_path), "-pubout"])
    if proc.returncode != 0:
        raise ValueError("无法从私钥导出 SPKI 公钥")
    return proc.stdout.decode("ascii")


# ---------------------------------------------------------------------------
# 脱敏 / 敏感扫描（只输出类别与计数，从不返回值）
# ---------------------------------------------------------------------------
def _secret_values(extra_values: list[str] | set[str] | tuple[str, ...]) -> list[str]:
    return sorted({str(v) for v in extra_values if isinstance(v, str) and len(v) >= 6}, key=len, reverse=True)


def redact(text: str, extra_values: list[str] | set[str] | tuple[str, ...] = ()) -> str:
    """把已知秘密字面量与 token/私钥模式替换为占位符，避免诊断输出泄露。"""
    if not text:
        return text
    out = str(text)
    for v in _secret_values(extra_values):
        if v in out:
            out = out.replace(v, "<redacted>")
    for name, rx in TOKEN_PATTERNS.items():
        if name == "pattern:private_key":
            out = rx.sub("-----BEGIN <redacted> PRIVATE KEY-----", out)
        else:
            out = rx.sub("<redacted-token>", out)
    return out


def scan_text(text: str, secrets: dict[str, list[str]], pattern_names: tuple[str, ...] = PATTERNS_DEFAULT) -> dict[str, int]:
    counts: dict[str, int] = {}
    for cat, values in secrets.items():
        n = 0
        for v in values:
            if isinstance(v, str) and len(v) >= 6:
                n += text.count(v)
        if n:
            counts[cat] = counts.get(cat, 0) + n
    for name in pattern_names:
        rx = TOKEN_PATTERNS.get(name)
        if rx is None:
            continue
        n = len(rx.findall(text))
        if n:
            counts[name] = counts.get(name, 0) + n
    return counts


def format_scan_counts(counts: dict[str, int]) -> list[str]:
    lines = []
    for cat in sorted(counts):
        if counts[cat] > 0:
            label = CATEGORY_LABELS.get(cat, cat)
            lines.append(f"  [HIT] {cat}（{label}）: {counts[cat]} 处")
    return lines


# ---------------------------------------------------------------------------
# 端口 / 文件 / zip
# ---------------------------------------------------------------------------
def port_is_free(port: int, hosts: tuple[str, ...] = ("127.0.0.1", "::1")) -> bool:
    for host in hosts:
        try:
            with socket.create_connection((host, port), timeout=0.5):
                return False
        except OSError:
            continue
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    try:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        s.bind(("0.0.0.0", port))
        return True
    except OSError:
        return False
    finally:
        s.close()


def mode_of(path: Path | str) -> int:
    return os.stat(path).st_mode & 0o777


def inspect_zip(path: Path | str, required: list[str]) -> dict:
    """只读检查 Windows zip：完整性、顶层目录、必需条目、编码与禁止项（不执行其中任何内容）。"""
    p = Path(path)
    with zipfile.ZipFile(p) as zf:
        bad = zf.testzip()
        if bad:
            raise ValueError(f"zip 损坏: {bad}")
        names = zf.namelist()
    tops = {n.split("/")[0] for n in names if n}
    if len(tops) != 1:
        raise ValueError(f"zip 顶层目录不唯一: {sorted(tops)}")
    root = next(iter(tops))
    missing = [f"{root}/{item}" for item in required if f"{root}/{item}" not in names]
    if missing:
        raise ValueError(f"Windows 包缺少条目: {missing}")
    forbidden = [
        n for n in names
        if any(seg in {"node_modules", "test", "tests", "secrets", "src", "skills"} for seg in n.split("/"))
        or n.endswith(".test.js")
    ]
    if forbidden:
        raise ValueError(f"Windows 包包含禁止内容: {forbidden[:5]}")
    return {
        "entries": len(names),
        "root": root,
        "size_bytes": p.stat().st_size,
        "sha256": sha256_file(p),
        "names": sorted(n for n in names if n and not n.endswith("/")),
    }


def valid_package_commit(commit: str) -> bool:
    return bool(re.match(r"^[0-9a-f]{40}$", (commit or "").lower()))


# ---------------------------------------------------------------------------
# CLI ca / 系统信任测试辅助（fake root 与 fake 命令，不触碰宿主信任）
# ---------------------------------------------------------------------------
CA_DOWNLOAD_JSON_FIELDS = ["ca_file", "sha256", "source", "bytes"]
CA_TRUST_JSON_FIELDS = [
    "ca_file", "ca_fingerprint", "platform", "trusted", "action", "store", "manual_command", "message",
]
FAKE_TRUST_OS_RELEASE = 'PRETTY_NAME="Fake Trust Test OS"\nID=ubuntu\nID_LIKE=debian\n'


def make_fake_trust_root(base: Path | str, ca_path: Path | str | None, *, trusted: bool,
                         os_id: str = "ubuntu") -> Path:
    """在测试工作目录构造 fake 系统根：`/etc/os-release`、CA bundle 与锚目录（不写真实 `/etc`）。

    trusted=True 时 bundle 含部署 CA（`openssl verify` 判定已信任）；False 时 bundle 为空。
    配合 `CONNECTOR_CA_TRUST_ROOT` 让辅助库/安装器/CLI 在隔离根上检查信任，不改宿主信任。
    """
    root = Path(base)
    (root / "etc" / "ssl" / "certs").mkdir(parents=True, exist_ok=True)
    (root / "usr" / "local" / "share" / "ca-certificates").mkdir(parents=True, exist_ok=True)
    (root / "etc" / "os-release").write_text(
        FAKE_TRUST_OS_RELEASE.replace("ubuntu", os_id), encoding="utf-8"
    )
    bundle = root / "etc" / "ssl" / "certs" / "ca-certificates.crt"
    if trusted and ca_path is not None:
        bundle.write_bytes(Path(ca_path).read_bytes())
    else:
        bundle.write_text("", encoding="utf-8")
    return root


def make_fake_sudo(bin_dir: Path | str) -> Path:
    """在 fake PATH 目录写一个必定失败的 `sudo`（非免密 sudo 场景，不触达真实提权）。"""
    d = Path(bin_dir)
    d.mkdir(parents=True, exist_ok=True)
    sudo = d / "sudo"
    sudo.write_text("#!/usr/bin/env bash\necho 'sudo: a password is required' >&2\nexit 1\n", encoding="utf-8")
    os.chmod(sudo, 0o755)
    return sudo


def assert_ca_download_json(data: dict, *, label: str, ca_file: Path | str, sha256: str, source: str,
                            bytes_: int) -> None:
    fields = list(data.keys())
    if fields != CA_DOWNLOAD_JSON_FIELDS:
        raise AssertionError(f"{label} ca download --json 字段/顺序不一致: {fields}")
    if data.get("ca_file") != str(ca_file):
        raise AssertionError(f"{label} ca_file 不一致: {data.get('ca_file')!r}")
    if data.get("sha256") != sha256:
        raise AssertionError(f"{label} sha256 与 CA 指纹不一致")
    if data.get("source") != source:
        raise AssertionError(f"{label} source 期望 {source}，实际 {data.get('source')!r}")
    if data.get("bytes") != bytes_:
        raise AssertionError(f"{label} bytes 期望 {bytes_}，实际 {data.get('bytes')!r}")


def assert_ca_trust_json(data: dict, *, label: str, ca_file: Path | str, ca_fingerprint: str,
                         trusted: bool, action: str, store: str | None = None,
                         manual_required: bool = False, message_contains: tuple[str, ...] = ()) -> None:
    fields = list(data.keys())
    if fields != CA_TRUST_JSON_FIELDS:
        raise AssertionError(f"{label} ca trust --json 字段/顺序不一致: {fields}")
    if data.get("ca_file") != str(ca_file):
        raise AssertionError(f"{label} ca_file 不一致: {data.get('ca_file')!r}")
    if data.get("ca_fingerprint") != ca_fingerprint:
        raise AssertionError(f"{label} ca_fingerprint 与 CA 指纹不一致")
    if data.get("platform") != "linux":
        raise AssertionError(f"{label} platform 期望 linux，实际 {data.get('platform')!r}")
    if data.get("trusted") is not trusted:
        raise AssertionError(f"{label} trusted 期望 {trusted}，实际 {data.get('trusted')!r}")
    if data.get("action") != action:
        raise AssertionError(f"{label} action 期望 {action}，实际 {data.get('action')!r}")
    if store is not None and data.get("store") != store:
        raise AssertionError(f"{label} store 期望 {store!r}，实际 {data.get('store')!r}")
    manual = data.get("manual_command")
    if manual_required and not (isinstance(manual, str) and len(manual) > 0):
        raise AssertionError(f"{label} manual_command 应给出非空手工命令")
    if not manual_required and action == "already_trusted" and manual is not None:
        raise AssertionError(f"{label} already_trusted 时 manual_command 应为 null")
    message = data.get("message") or ""
    if not isinstance(message, str) or not message:
        raise AssertionError(f"{label} message 为空")
    for token in message_contains:
        if token not in message:
            raise AssertionError(f"{label} message 缺少 {token!r}")
