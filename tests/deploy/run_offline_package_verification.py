#!/usr/bin/env python3
"""Linux 离线运维安装/更新包端到端验证。

流程：
  1. 用 scripts/package-center-offline.sh 与 scripts/package-connector-container.sh 从 HEAD 生成离线包；
  2. 解压并在临时安装目录安装中心（离线镜像、自签部署 CA、启用连接器证书签发）；
  3. 创建数据源用户 alice，安装容器化连接器（setup 在一次性容器内执行、自动签发证书、host 网络）；
  4. 验证连接器 online、ingest、中心检索、ticket 与直连下载 hash；
  5. 对同一安装目录重跑两个安装脚本（升级路径），验证中心/连接器持久化数据保留且服务仍可用；
  6. 默认清理临时容器、项目镜像、数据目录与工作目录。

本脚本不触碰开发栈（feedstock）、人工验收环境（feedstock-demo）；失败/清理信息不打印密码、PAT、
连接器凭据、ticket、私钥或原文。
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import shutil
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "e2e"))

import deploy_helpers as H  # noqa: E402
from e2e_common import Client, FatalError, expect, expect_eq, expect_status  # noqa: E402

RESERVED_PORTS = {8443, 8543, 9043, 9143, 9243, 9443, 9543, 9643, 9943}


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def ok(msg: str) -> None:
    print(f"  ok  {msg}", flush=True)


def run(cmd: list[str], *, cwd: Path = ROOT, timeout: float = 900, check: bool = True) -> subprocess.CompletedProcess:
    proc = subprocess.run(cmd, cwd=str(cwd), env=docker_env(), capture_output=True, text=True, timeout=timeout)
    if check and proc.returncode != 0:
        tail = "\n".join((proc.stdout + "\n" + proc.stderr).strip().splitlines()[-20:])
        raise FatalError(f"命令失败（rc={proc.returncode}）: {' '.join(cmd[:4])} ...\n{tail}")
    return proc


def docker_env() -> dict[str, str]:
    env = os.environ.copy()
    if not env.get("DOCKER_CONFIG"):
        env["DOCKER_CONFIG"] = str(ROOT / "tmp" / "docker-config")
    return env


def last_line(text: str) -> str:
    lines = [ln.strip() for ln in (text or "").splitlines() if ln.strip()]
    return lines[-1] if lines else ""


def data_marker(base: Path, rels: list[str]) -> dict[str, tuple[int, str]]:
    out: dict[str, tuple[int, str]] = {}
    for rel in rels:
        p = base / rel
        out[rel] = (H.mode_of(p), H.sha256_file(p))
    return out


def container_mounts(project: str, service: str) -> list[str]:
    proc = run([
        "docker", "ps", "-q",
        "--filter", f"label=com.docker.compose.project={project}",
        "--filter", f"label=com.docker.compose.service={service}",
    ])
    cid = last_line(proc.stdout)
    expect(bool(cid), f"未找到容器 {project}/{service}")
    proc = run(["docker", "inspect", "-f", "{{range .Mounts}}{{.Destination}} {{end}}", cid])
    return [m for m in proc.stdout.split() if m]


def host_arch() -> str:
    machine = platform.machine().lower()
    if machine in ("x86_64", "amd64"):
        return "amd64"
    if machine in ("aarch64", "arm64"):
        return "arm64"
    return machine


def package_tar(out_dir: Path, pattern: str) -> Path:
    tars = sorted(out_dir.glob(pattern))
    if not tars:
        raise FatalError(f"未找到发布包: {out_dir}/{pattern}")
    return tars[-1]


def existing_package(out_dir: Path, prefix: str, version: str) -> Path:
    name = f"{prefix}-{version}-linux-{host_arch()}.tar.gz"
    path = out_dir / name
    if not path.is_file():
        raise FatalError(f"未找到当前 HEAD 版本 {version} 的已有包: {path}；请先运行对应打包脚本，或去掉 --no-build")
    return path


def extract(tar_path: Path, dest: Path) -> Path:
    dest.mkdir(parents=True, exist_ok=True)
    run(["tar", "-xzf", str(tar_path), "-C", str(dest)])
    dirs = [p for p in dest.iterdir() if p.is_dir()]
    if len(dirs) != 1:
        raise FatalError(f"发布包顶层目录数量异常: {dest}")
    return dirs[0]


def wait_online(client: Client, connector_id: str, timeout: float = 30) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        r = client.call("POST", "/connectors/list")
        if r.status == 200 and isinstance(r.data, list):
            for item in r.data:
                if isinstance(item, dict) and item.get("connector_id") == connector_id and item.get("online"):
                    return
        time.sleep(1)
    raise FatalError("连接器未在预期时间内 online")


def search_project(client: Client, name: str) -> dict:
    r = client.call("POST", "/search", query={"q": name, "search_mode": "keyword"})
    expect_status(r, 200, label="search")
    for item in (r.data or {}).get("items", []):
        if isinstance(item, dict) and item.get("project_name") == name:
            return item
    raise AssertionError(f"检索未命中项目: {name}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Linux 离线安装/更新包端到端验证")
    parser.add_argument("--keep-work", action="store_true", help="保留临时安装目录与栈用于排查")
    parser.add_argument("--reuse-images", action="store_true", help="打包时复用本机已有同名镜像")
    parser.add_argument("--no-build", "--reuse-packages", dest="no_build", action="store_true",
                        help="跳过打包/镜像构建，复用 tmp 下与当前 HEAD 版本匹配的已有离线包")
    parser.add_argument("--center-package", type=Path, default=None,
                        help="配合 --no-build 指定已有中心离线包")
    parser.add_argument("--connector-package", type=Path, default=None,
                        help="配合 --no-build 指定已有连接器容器包")
    parser.add_argument("--center-port", type=int, default=9153)
    parser.add_argument("--connector-port", type=int, default=9654)
    parser.add_argument("--work-dir", type=Path, default=None)
    args = parser.parse_args()

    if not args.no_build and (args.center_package is not None or args.connector_package is not None):
        raise FatalError("--center-package/--connector-package 需要配合 --no-build 使用")
    if args.center_port in RESERVED_PORTS or args.connector_port in RESERVED_PORTS:
        raise FatalError("中心/连接器端口为保留端口，请改用其他端口")
    if args.center_port == args.connector_port:
        raise FatalError("中心端口与连接器端口不能相同")
    if not H.port_is_free(args.center_port) or not H.port_is_free(args.connector_port):
        raise FatalError("目标端口已被占用，请改用空闲端口")

    work = args.work_dir if args.work_dir else ROOT / "tmp" / "offline-e2e" / f"run-{uuid.uuid4().hex[:10]}"
    work = work.resolve()
    if work.exists() and any(work.iterdir()):
        raise FatalError(f"工作目录非空: {work}")
    work.mkdir(parents=True, exist_ok=True)
    center_src_dir = work / "center-package"
    connector_src_dir = work / "connector-package"
    center_install = work / "install" / "center"
    connector_install = work / "install" / "connector"
    center_project = "feedstock-offline-eval-center"
    connector_project = "feedstock-offline-eval-connector"

    project_images: list[str] = []
    canonical_images: list[str] = []
    success = False
    head_version = run(["git", "rev-parse", "--short=9", "HEAD"]).stdout.strip()
    expect(bool(head_version), "无法解析当前 HEAD 版本")
    try:
        if args.no_build:
            log(f"复用已有离线包（--no-build，HEAD {head_version}）")
            center_tar = args.center_package.resolve() if args.center_package is not None else existing_package(
                ROOT / "tmp" / "center-package-offline", "feedstock-center", head_version)
            connector_tar = args.connector_package.resolve() if args.connector_package is not None else existing_package(
                ROOT / "tmp" / "connector-container-package", "feedstock-connector", head_version)
            expect(center_tar.is_file(), f"中心离线包不存在: {center_tar}")
            expect(connector_tar.is_file(), f"连接器容器包不存在: {connector_tar}")
        else:
            log("构建中心与连接器离线发布包（HEAD 已提交快照）")
            if not args.reuse_images:
                run(["bash", "scripts/package-center-offline.sh", "--out-dir", str(center_src_dir)])
                run(["bash", "scripts/package-connector-container.sh", "--out-dir", str(connector_src_dir)])
            else:
                run(["bash", "scripts/package-center-offline.sh", "--out-dir", str(center_src_dir), "--reuse-images"])
                run(["bash", "scripts/package-connector-container.sh", "--out-dir", str(connector_src_dir), "--reuse-images"])
            center_tar = package_tar(center_src_dir, "feedstock-center-*-linux-*.tar.gz")
            connector_tar = package_tar(connector_src_dir, "feedstock-connector-*-linux-*.tar.gz")
        center_pkg = extract(center_tar, work / "extract" / "center")
        connector_pkg = extract(connector_tar, work / "extract" / "connector")
        expect((center_pkg / "images" / "manifest.env").is_file(), "中心离线包缺少 images/manifest.env")
        expect((connector_pkg / "images" / "manifest.env").is_file(), "连接器容器包缺少 images/manifest.env")
        center_version = H.load_env_file(center_pkg / "RELEASE-INFO").get("version", "")
        connector_version = H.load_env_file(connector_pkg / "RELEASE-INFO").get("version", "")
        expect(bool(center_version) and bool(connector_version), "发布包 RELEASE-INFO 缺少 version")
        expect_eq(center_version, head_version, "中心离线包版本与当前 HEAD 匹配")
        expect_eq(connector_version, head_version, "连接器容器包版本与当前 HEAD 匹配")
        canonical_images = [
            f"feedstock-center:{center_version}",
            f"feedstock-embedding:{center_version}",
            f"feedstock-connector:{connector_version}",
        ]
        project_images = [
            f"{center_project}-center:{center_version}",
            f"{center_project}-embedding:{center_version}",
            f"{connector_project}-connector:{connector_version}",
        ]
        ok(f"离线包就绪：中心 {center_tar.name}，连接器 {connector_tar.name}")

        log("安装中心（离线镜像、自签部署 CA、启用连接器证书签发）")
        run(["bash", str(center_pkg / "scripts" / "install-center.sh"), "--non-interactive",
             "--install-dir", str(center_install), "--host", "127.0.0.1", "--port", str(args.center_port),
             "--project-name", center_project, "--tls-mode", "self-signed", "--issuance", "on"])
        run(["bash", str(center_install / "center.sh"), "status"])
        center_mounts = container_mounts(center_project, "center")
        expect("/data" in center_mounts, "中心容器未挂载运行时数据目录 /data")
        expect("/app" not in center_mounts, "中心容器不应挂载 app/（应用代码与静态资源应在镜像内）")
        ca_path = center_install / "app" / "tmp" / "certs" / "ca.crt"
        ca_fp = H.cert_fingerprint(ca_path)
        center_url = f"https://127.0.0.1:{args.center_port}"
        initial_admin_pw = last_line(run(["bash", str(center_install / "center.sh"), "read-password"]).stdout)
        expect(bool(initial_admin_pw), "未读到中心初始密码")

        log("初始化管理员与数据源用户 alice")
        admin = Client(center_url, center_url, ca=str(ca_path), name="offline-admin")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": initial_admin_pw}, origin=True)
        expect_status(r, 200, label="admin initial login")
        expect_eq((r.data or {}).get("password_change_required"), True, "admin password_change_required")
        admin_new_pw = "AdminNew-" + uuid.uuid4().hex[:12] + "9"
        r = admin.call("POST", "/auth/password", json_body={"current_password": initial_admin_pw, "new_password": admin_new_pw}, origin=True)
        expect_status(r, 204, label="admin change password")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": admin_new_pw}, origin=True)
        expect_status(r, 200, label="admin login after change")
        r = admin.call("POST", "/users/create", json_body={"username": "alice", "display_name": "资源所有者 Alice"})
        expect_status(r, 201, label="create alice")
        alice_initial_pw = (r.data or {}).get("initial_password", "")
        expect(bool(alice_initial_pw), "创建 alice 未返回初始密码")
        expect_status(admin.call("POST", "/auth/me"), 200, label="admin me")
        ok("中心与管理员、alice 就绪")

        log("安装容器化连接器（setup 在一次性容器内执行，自动签发证书）")
        (connector_install / "data").mkdir(parents=True, exist_ok=True)
        alice_pw_file = connector_install / "data" / "alice.pw"
        alice_new_file = connector_install / "data" / "alice-new.pw"
        alice_new_pw = "AliceNew-" + uuid.uuid4().hex[:12] + "7"
        alice_pw_file.write_text(alice_initial_pw + "\n", encoding="utf-8")
        alice_new_file.write_text(alice_new_pw + "\n", encoding="utf-8")
        os.chmod(alice_pw_file, 0o600)
        os.chmod(alice_new_file, 0o600)
        conn_url = f"https://127.0.0.1:{args.connector_port}"
        run(["bash", str(connector_pkg / "scripts" / "install-connector.sh"), "--non-interactive",
             "--install-dir", str(connector_install), "--port", str(args.connector_port),
             "--project-name", connector_project, "--", "--non-interactive",
             "--center-url", center_url, "--ca-fingerprint", ca_fp,
             "--username", "alice", "--password-file", "/data/alice.pw",
             "--new-password-file", "/data/alice-new.pw",
             "--public-fetch-url", f"{conn_url}/v1/files/content"])
        run(["bash", str(connector_install / "connector.sh"), "status"])
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "连接器容器只应挂载运行时数据目录 /data")
        connector_cfg = json.loads((connector_install / "data" / "connector.json").read_text(encoding="utf-8"))
        connector_id = connector_cfg["connector_id"]
        pat = (connector_install / "data" / "secrets" / "pat.txt").read_text(encoding="utf-8").strip()
        expect(bool(connector_id) and bool(pat), "连接器配置或 PAT 未生成")
        alice = Client(center_url, center_url, ca=str(ca_path), name="offline-alice-pat")
        alice.bearer = pat
        wait_online(alice, connector_id)
        ok(f"连接器 online: {connector_id}")

        log("验证 ingest → 检索 → ticket → 直连下载 hash")
        fixture = connector_install / "data" / "fixture" / "hello.txt"
        fixture.parent.mkdir(parents=True, exist_ok=True)
        fixture.write_text("feedstock offline package e2e " + uuid.uuid4().hex + "\n", encoding="utf-8")
        fixture_hash = H.sha256_file(fixture)
        project_name = "离线安装包验证项目-" + uuid.uuid4().hex[:8]
        request_path = work / "ingest-request.json"
        request_path.write_text(json.dumps({
            "schema_version": "1",
            "project": {"name": project_name, "summary": "离线安装/更新包端到端验证项目。", "tags": ["离线安装", "容器"]},
            "files": [{
                "path": "fixture/hello.txt", "local_disk_path": "/data/fixture/hello.txt",
                "summary": "离线安装包验证夹具。", "content_hash": fixture_hash, "classification": "L1",
            }],
        }, ensure_ascii=False), encoding="utf-8")
        ingest = run(["bash", str(connector_install / "connector.sh"), "ingest", "--request", str(request_path)])
        ingest_json = json.loads(last_line(ingest.stdout))
        expect_eq(ingest_json.get("status"), "created", "ingest status")
        project_id = ingest_json.get("project_id")
        expect(bool(project_id), "ingest 未返回 project_id")
        card = search_project(alice, project_name)
        expect_eq(card.get("project_id"), project_id, "search project_id")
        detail = alice.call("POST", "/projects/detail", query={"project_id": project_id})
        expect_status(detail, 200, label="project detail")
        files = (detail.data or {}).get("files") or []
        expect(len(files) >= 1, "项目详情无文件")
        file_id = files[0]["file_id"]
        expect_eq(files[0].get("content_hash"), fixture_hash, "file content_hash")
        ticket_r = alice.call("POST", "/files/fetch-ticket", query={"file_id": file_id})
        expect_status(ticket_r, 200, label="fetch-ticket")
        ticket_data = ticket_r.data or {}
        ticket = ticket_data.get("ticket", "")
        expect(bool(ticket), "ticket 为空")
        url = ticket_data["connector_url"] + "?" + urllib.parse.urlencode({"file_id": file_id})
        req = urllib.request.Request(url, method="POST")
        req.add_header("Authorization", "Bearer " + ticket)
        ctx = ssl.create_default_context(cafile=str(ca_path))
        with urllib.request.urlopen(req, context=ctx, timeout=30) as resp:
            content = resp.read()
            expect_eq(resp.status, 200, "connector download status")
            expect_eq(hashlib.sha256(content).hexdigest(), fixture_hash, "download hash")
            expect_eq(resp.headers.get("X-Feedstock-Content-Hash"), fixture_hash, "download header hash")
        ok("ingest、检索、ticket 与下载校验通过")

        log("升级路径：同目录重跑两个安装脚本并验证持久化数据")
        center_marker_rels = ["data/postgres/PG_VERSION", "data/center/admin-initial-password"]
        connector_marker_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt", "data/secrets/tls.crt",
            "data/storage/blobs/sha256/" + fixture_hash,
        ]
        center_before = data_marker(center_install, center_marker_rels)
        connector_before = data_marker(connector_install, connector_marker_rels)
        run(["bash", str(center_pkg / "scripts" / "install-center.sh"), "--non-interactive",
             "--install-dir", str(center_install), "--host", "127.0.0.1", "--port", str(args.center_port),
             "--project-name", center_project, "--tls-mode", "self-signed", "--issuance", "on", "--no-build"])
        run(["bash", str(connector_pkg / "scripts" / "install-connector.sh"), "--non-interactive",
             "--install-dir", str(connector_install), "--port", str(args.connector_port),
             "--project-name", connector_project])
        expect_eq(data_marker(center_install, center_marker_rels), center_before, "中心 data/ 升级保留")
        expect_eq(data_marker(connector_install, connector_marker_rels), connector_before, "连接器 data/ 升级保留")
        wait_online(alice, connector_id)
        search_project(alice, project_name)
        ok("升级后 data/、连接器身份与检索仍可用")

        success = True
        print("\n离线安装/更新包验证通过", flush=True)
        return 0
    finally:
        if not args.keep_work and not success:
            log("验证失败，尝试清理临时资源")
        if not args.keep_work:
            if (connector_install / "connector.sh").is_file():
                run(["bash", str(connector_install / "connector.sh"), "down", "--volumes"], check=False)
            if (center_install / "center.sh").is_file():
                run(["bash", str(center_install / "center.sh"), "down", "--volumes"], check=False)
            for image in project_images:
                run(["docker", "image", "rm", "-f", image], check=False)
            if not args.no_build:
                for image in canonical_images:
                    run(["docker", "image", "rm", image], check=False)
            shutil.rmtree(work, ignore_errors=True)
            log("临时资源已清理")
        else:
            print(f"保留工作目录: {work}", flush=True)
            print(f"中心安装目录: {center_install}", flush=True)
            print(f"连接器安装目录: {connector_install}", flush=True)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except AssertionError as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        sys.exit(1)
    except FatalError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        sys.exit(1)
