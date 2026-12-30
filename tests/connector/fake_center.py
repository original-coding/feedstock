#!/usr/bin/env python3
"""Minimal HTTPS fake feedstock center for connector installer tests.

Implements only the endpoints used by connector setup/CA/heartbeat/status:
  GET  /api/v1/ca
  GET  /api/v1/health
  POST /api/v1/auth/login, /api/v1/auth/me
  POST /api/v1/pats/create
  POST /api/v1/connectors/create, /api/v1/connectors/detail
  POST /api/v1/connectors/certificate/issue
  POST /api/v1/connector/heartbeat

Generates a deployment CA (also used as TLS root) and a server certificate for
127.0.0.1/localhost/::1; writes <workdir>/center.json with the URL, CA file and
CA SHA-256 fingerprint, then serves until SIGTERM/SIGINT.
"""

from __future__ import annotations

import argparse
import datetime as dt
import ipaddress
import json
import os
import secrets
import signal
import ssl
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID


def now_utc() -> dt.datetime:
    return dt.datetime.now(dt.timezone.utc)


def ca_pem(cert: x509.Certificate) -> str:
    return cert.public_bytes(serialization.Encoding.PEM).decode("ascii")


def cert_fingerprint(cert: x509.Certificate) -> str:
    return cert.fingerprint(hashes.SHA256()).hex()


def build_ca() -> tuple[rsa.RSAPrivateKey, x509.Certificate]:
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "Feedstock Test Deployment CA")])
    now = now_utc()
    cert = (
        x509.CertificateBuilder()
        .subject_name(name)
        .issuer_name(name)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - dt.timedelta(minutes=5))
        .not_valid_after(now + dt.timedelta(days=365))
        .add_extension(x509.BasicConstraints(ca=True, path_length=None), critical=True)
        .add_extension(
            x509.KeyUsage(
                digital_signature=True, content_commitment=False, key_encipherment=False,
                data_encipherment=False, key_agreement=False, key_cert_sign=True,
                crl_sign=True, encipher_only=False, decipher_only=False,
            ),
            critical=True,
        )
        .add_extension(x509.SubjectKeyIdentifier.from_public_key(key.public_key()), critical=False)
        .sign(key, hashes.SHA256())
    )
    return key, cert


def build_server_cert(ca_key: rsa.RSAPrivateKey, ca_cert: x509.Certificate) -> tuple[rsa.RSAPrivateKey, x509.Certificate]:
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "localhost")])
    now = now_utc()
    san = x509.SubjectAlternativeName([
        x509.DNSName("localhost"),
        x509.IPAddress(ipaddress.ip_address("127.0.0.1")),
        x509.IPAddress(ipaddress.ip_address("::1")),
    ])
    cert = (
        x509.CertificateBuilder()
        .subject_name(name)
        .issuer_name(ca_cert.subject)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - dt.timedelta(minutes=5))
        .not_valid_after(now + dt.timedelta(days=30))
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .add_extension(san, critical=False)
        .add_extension(x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), critical=False)
        .add_extension(
            x509.KeyUsage(
                digital_signature=True, content_commitment=False, key_encipherment=True,
                data_encipherment=False, key_agreement=False, key_cert_sign=False,
                crl_sign=False, encipher_only=False, decipher_only=False,
            ),
            critical=True,
        )
        .add_extension(x509.SubjectKeyIdentifier.from_public_key(key.public_key()), critical=False)
        .add_extension(x509.AuthorityKeyIdentifier.from_issuer_public_key(ca_key.public_key()), critical=False)
        .sign(ca_key, hashes.SHA256())
    )
    return key, cert


def issue_leaf(
    ca_key: rsa.RSAPrivateKey, ca_cert: x509.Certificate, public_key_pem: str, sans: list[str]
) -> x509.Certificate:
    pub = serialization.load_pem_public_key(public_key_pem.encode("ascii"))
    names: list[x509.GeneralName] = []
    for raw in sans:
        if raw.startswith("dns:"):
            names.append(x509.DNSName(raw[4:]))
        elif raw.startswith("ip:"):
            names.append(x509.IPAddress(ipaddress.ip_address(raw[3:])))
        else:
            raise ValueError(f"unsupported SAN entry: {raw}")
    now = now_utc()
    not_after = (now + dt.timedelta(hours=24)).replace(microsecond=0)
    builder = (
        x509.CertificateBuilder()
        .subject_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "feedstock-connector")]))
        .issuer_name(ca_cert.subject)
        .public_key(pub)
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - dt.timedelta(minutes=1))
        .not_valid_after(not_after)
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .add_extension(x509.SubjectAlternativeName(names), critical=False)
        .add_extension(x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), critical=False)
        .add_extension(
            x509.KeyUsage(
                digital_signature=True, content_commitment=False, key_encipherment=True,
                data_encipherment=False, key_agreement=False, key_cert_sign=False,
                crl_sign=False, encipher_only=False, decipher_only=False,
            ),
            critical=True,
        )
        .add_extension(x509.SubjectKeyIdentifier.from_public_key(pub), critical=False)
        .add_extension(x509.AuthorityKeyIdentifier.from_issuer_public_key(ca_key.public_key()), critical=False)
    )
    return builder.sign(ca_key, hashes.SHA256())


class State:
    def __init__(self, args: argparse.Namespace, ca_key, ca_cert, ca_file: str, ca_fp: str):
        self.lock = threading.Lock()
        self.ca_key = ca_key
        self.ca_cert = ca_cert
        self.ca_pem = ca_pem(ca_cert)
        self.ca_file = ca_file
        self.ca_fp = ca_fp
        self.users: dict[str, dict] = {}
        self.pats: dict[str, str] = {}
        self.sessions: dict[str, str] = {}
        self.connectors: dict[str, dict] = {}
        self.add_user(args.username, args.password, "Alice", False)
        self.add_user("bob", "BobPassw0rd!", "Bob", False)
        self.add_user("admin", "AdminPassw0rd!", "Admin", True)

    def add_user(self, username: str, password: str, display: str, is_admin: bool) -> None:
        self.users[username] = {
            "user_id": str(uuid.uuid5(uuid.NAMESPACE_DNS, "user:" + username)),
            "username": username,
            "display_name": display,
            "password": password,
            "is_admin": is_admin,
            "enabled": True,
        }

    def user_public(self, user: dict) -> dict:
        return {
            "user_id": user["user_id"],
            "username": user["username"],
            "display_name": user["display_name"],
            "is_admin": user["is_admin"],
            "enabled": user["enabled"],
        }

    def auth(self, headers) -> tuple[dict | None, str]:
        auth = headers.get("Authorization", "")
        if auth.startswith("Bearer "):
            username = self.pats.get(auth[7:])
            if not username:
                return None, "auth.token_invalid"
            user = self.users.get(username)
            return (user, "") if user and user["enabled"] else (None, "auth.account_disabled")
        cookie = headers.get("Cookie", "")
        for part in cookie.split(";"):
            part = part.strip()
            if part.startswith("feedstock_session="):
                username = self.sessions.get(part.split("=", 1)[1])
                if not username:
                    return None, "auth.token_invalid"
                user = self.users.get(username)
                return (user, "") if user and user["enabled"] else (None, "auth.account_disabled")
        return None, "auth.login_required"


def make_handler(state: State):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        server_version = "FeedstockFakeCenter/1.0"

        def log_message(self, fmt, *args):  # keep test logs quiet
            return

        def _send(self, status: int, body: bytes = b"", content_type: str = "application/json", headers: dict | None = None) -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            for key, value in (headers or {}).items():
                self.send_header(key, value)
            self.end_headers()
            if body:
                self.wfile.write(body)

        def _problem(self, status: int, code: str, detail: str) -> None:
            payload = {"type": "urn:feedstock:error:" + code, "title": code, "status": status, "code": code, "detail": detail}
            self._send(status, json.dumps(payload).encode("utf-8"), "application/problem+json")

        def _json(self, status: int, payload: dict, headers: dict | None = None) -> None:
            self._send(status, json.dumps(payload).encode("utf-8"), "application/json", headers)

        def _read_json(self) -> dict:
            length = int(self.headers.get("Content-Length", "0") or "0")
            if length <= 0:
                return {}
            raw = self.rfile.read(length)
            try:
                return json.loads(raw.decode("utf-8"))
            except Exception:
                return {}

        def do_GET(self):
            parsed = urlparse(self.path)
            if parsed.path == "/api/v1/ca":
                self._send(200, state.ca_pem.encode("ascii"), "application/x-pem-file", {"X-Feedstock-CA-SHA256": state.ca_fp})
                return
            if parsed.path == "/api/v1/health":
                self._json(200, {"status": "ok"})
                return
            self._problem(404, "resource.not_found", "not found")

        def do_POST(self):
            parsed = urlparse(self.path)
            query = parse_qs(parsed.query)
            if parsed.path == "/api/v1/connector/heartbeat":
                token = self.headers.get("X-Feedstock-Connector-Token", "")
                with state.lock:
                    for connector in state.connectors.values():
                        if connector["credential"] == token:
                            connector["last_seen"] = now_utc()
                            break
                self._send(204)
                return
            if parsed.path == "/api/v1/auth/login":
                body = self._read_json()
                user = state.users.get(str(body.get("username", "")))
                if not user or user["password"] != body.get("password") or not user["enabled"]:
                    self._problem(401, "auth.invalid_credentials", "invalid credentials")
                    return
                session = secrets.token_hex(16)
                with state.lock:
                    state.sessions[session] = user["username"]
                self._json(
                    200,
                    {"password_change_required": False, "user": state.user_public(user)},
                    {"Set-Cookie": "feedstock_session=" + session + "; Path=/; HttpOnly"},
                )
                return
            user, reason = state.auth(self.headers)
            if user is None:
                status = 403 if reason in ("auth.account_disabled", "auth.password_change_required") else 401
                self._problem(status, reason, "authentication failed")
                return
            if parsed.path == "/api/v1/auth/me":
                self._json(200, state.user_public(user))
                return
            if parsed.path == "/api/v1/pats/create":
                body = self._read_json()
                token = "fspat_" + secrets.token_hex(16)
                pat_id = str(uuid.uuid4())
                with state.lock:
                    state.pats[token] = user["username"]
                self._json(201, {
                    "pat": {"pat_id": pat_id, "name": body.get("name", "pat"), "expires_at": (now_utc() + dt.timedelta(days=30)).strftime("%Y-%m-%dT%H:%M:%SZ")},
                    "token": token,
                })
                return
            if parsed.path == "/api/v1/connectors/create":
                connector_id = str(uuid.uuid4())
                credential = "fsc_" + secrets.token_hex(16)
                with state.lock:
                    state.connectors[connector_id] = {
                        "connector_id": connector_id,
                        "owner_user_id": user["user_id"],
                        "credential": credential,
                        "last_seen": None,
                    }
                self._json(201, {
                    "connector": {
                        "connector_id": connector_id,
                        "owner": {"user_id": user["user_id"], "display_name": user["display_name"]},
                        "online": False,
                    },
                    "credential": credential,
                })
                return
            if parsed.path == "/api/v1/connectors/detail":
                connector_id = (query.get("connector_id") or [""])[0]
                with state.lock:
                    connector = state.connectors.get(connector_id)
                if connector is None:
                    self._problem(404, "resource.not_found", "connector not found")
                    return
                owner = None
                for candidate in state.users.values():
                    if candidate["user_id"] == connector["owner_user_id"]:
                        owner = candidate
                        break
                if owner is None or (owner["user_id"] != user["user_id"] and not user["is_admin"]):
                    self._problem(404, "resource.not_found", "connector not found")
                    return
                online = connector.get("last_seen") is not None and (now_utc() - connector["last_seen"]).total_seconds() < 60
                self._json(200, {
                    "connector_id": connector["connector_id"],
                    "owner": {"user_id": owner["user_id"], "display_name": owner["display_name"]},
                    "online": online,
                })
                return
            if parsed.path == "/api/v1/connectors/certificate/issue":
                connector_id = (query.get("connector_id") or [""])[0]
                with state.lock:
                    connector = state.connectors.get(connector_id)
                if connector is None or connector["owner_user_id"] != user["user_id"]:
                    self._problem(404, "resource.not_found", "connector not found")
                    return
                body = self._read_json()
                if body.get("schema_version") != "1" or not body.get("public_key_pem"):
                    self._problem(400, "validation.failed", "invalid request")
                    return
                try:
                    leaf = issue_leaf(state.ca_key, state.ca_cert, body["public_key_pem"], list(body.get("subject_alt_names") or []))
                except Exception:
                    self._problem(400, "validation.failed", "invalid public key or SAN")
                    return
                not_after = getattr(leaf, "not_valid_after_utc", None)
                if not_after is None:
                    not_after = leaf.not_valid_after.replace(tzinfo=dt.timezone.utc)
                self._json(200, {
                    "schema_version": "1",
                    "certificate_pem": ca_pem(leaf),
                    "ca_certificate_pem": state.ca_pem,
                    "fingerprint_sha256": cert_fingerprint(leaf),
                    "expires_at": not_after.strftime("%Y-%m-%dT%H:%M:%SZ"),
                })
                return
            self._problem(404, "resource.not_found", "not found")

    return Handler


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--workdir", required=True, type=Path)
    parser.add_argument("--port", type=int, default=0)
    parser.add_argument("--username", default="alice")
    parser.add_argument("--password", default="AlicePassw0rd!")
    args = parser.parse_args(argv)

    workdir: Path = args.workdir
    workdir.mkdir(parents=True, exist_ok=True)
    ca_key, ca_cert = build_ca()
    server_key, server_cert = build_server_cert(ca_key, ca_cert)
    ca_file = workdir / "ca.pem"
    ca_file.write_text(ca_pem(ca_cert), encoding="ascii")
    ca_fp = cert_fingerprint(ca_cert)
    server_cert_file = workdir / "server.crt"
    server_key_file = workdir / "server.key"
    server_cert_file.write_text(ca_pem(server_cert), encoding="ascii")
    server_key_file.write_bytes(
        server_key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.TraditionalOpenSSL, serialization.NoEncryption())
    )
    os.chmod(server_key_file, 0o600)

    state = State(args, ca_key, ca_cert, str(ca_file), ca_fp)
    handler = make_handler(state)
    server = ThreadingHTTPServer(("127.0.0.1", args.port), handler)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    context.load_cert_chain(str(server_cert_file), str(server_key_file))
    server.socket = context.wrap_socket(server.socket, server_side=True)
    port = server.server_address[1]
    info = {
        "url": f"https://127.0.0.1:{port}",
        "port": port,
        "ca_file": str(ca_file),
        "ca_fingerprint": ca_fp,
        "username": args.username,
    }
    tmp = workdir / "center.json.tmp"
    tmp.write_text(json.dumps(info), encoding="utf-8")
    os.replace(tmp, workdir / "center.json")

    stop = threading.Event()

    def handle_signal(signum, frame):
        stop.set()

    signal.signal(signal.SIGTERM, handle_signal)
    signal.signal(signal.SIGINT, handle_signal)
    thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.2}, daemon=True)
    thread.start()
    try:
        while not stop.is_set():
            stop.wait(0.2)
    finally:
        server.shutdown()
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
