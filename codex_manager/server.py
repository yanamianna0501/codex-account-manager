"""Same-origin, loopback-only HTTP transport. No directory listings or CORS."""
import json
import os
import re
import socket
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, unquote, urlsplit

from .codex_rpc import RpcError
from .config_toml import Conflict
from .paths import AppPaths, Forbidden, validate_slot
from .service import Service

STATIC = Path(__file__).resolve().parent.parent / "static"
MIME = {".js": "text/javascript", ".html": "text/html", ".css": "text/css", ".svg": "image/svg+xml"}
MAX_BODY = 2 * 1024 * 1024


def flag(body, name, default):
    value = body.get(name, default)
    if type(value) is not bool:
        raise ValueError("开关参数应为布尔值")
    return value


class Server(ThreadingHTTPServer):
    daemon_threads = False
    request_queue_size = 64

    def __init__(self, address, service=None):
        if address[0] != "127.0.0.1":
            raise ValueError("仅支持绑定 127.0.0.1")
        super().__init__(address, Handler)
        self.service = service or Service(AppPaths.from_env())

    def server_close(self):
        super().server_close()
        if hasattr(self, "service"):
            self.service.close()


class Handler(BaseHTTPRequestHandler):
    server_version = "CodexManager"
    sys_version = ""

    def setup(self):
        super().setup()
        self.connection.settimeout(15)

    def log_message(self, *args):
        pass  # Avoid logging identifiers, request bodies and login sessions.

    def send(self, status, data, mime="application/json"):
        if not isinstance(data, bytes):
            data = json.dumps(data, ensure_ascii=False, allow_nan=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", mime + "; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store, no-cache, must-revalidate")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Cross-Origin-Resource-Policy", "same-origin")
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Content-Security-Policy", "default-src 'self'; object-src 'none'; "
                         "base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    def authorize(self):
        port = self.server.server_port
        suffix = f":{port}" if port != 80 else ""
        host = self.headers.get("Host", "").lower()
        origins = self.headers.get_all("Origin") or []
        if (len(self.headers.get_all("Host") or []) != 1
                or host not in ("127.0.0.1" + suffix, "localhost" + suffix)):
            raise Forbidden("仅允许本机访问，Host 无效")
        if (self.command not in ("HEAD", "GET") or origins) and origins != ["http://" + host]:
            raise Forbidden("拒绝跨站请求，Origin 无效")
        if self.headers.get("Sec-Fetch-Site") in ("cross-site", "same-site"):
            raise Forbidden("拒绝跨站请求")

    def body(self):
        if self.headers.get("Transfer-Encoding") or len(self.headers.get_all("Content-Length") or []) > 1:
            raise ValueError("无效请求长度")
        size = int(self.headers.get("Content-Length", 0))
        if not 0 <= size <= MAX_BODY:
            raise ValueError("请求过大，最多 2 MiB")
        if not size:
            return {}
        if self.headers.get_content_type() != "application/json":
            raise ValueError("请使用 JSON 请求")
        data = json.loads(self.rfile.read(size).decode())
        if not isinstance(data, dict):
            raise ValueError("需要 JSON 对象")
        return data

    def api(self, method, path, query, body):
        svc = self.server.service
        state = svc.state
        if method == "GET" and path == "/api/health":
            return dict(ok=True, pid=os.getpid(), service="codex-account-manager")
        if method == "GET" and path == "/api/overview":
            return svc.overview(parse_qs(query).get("refresh") == ["1"])
        if path == "/api/auto-balance":
            if method == "GET":
                return svc.auto_balance()
            if method == "PUT":
                run_now = flag(body, "runNow", False)
                settings = {k: v for k, v in body.items() if k != "runNow"}
                return svc.update_auto_balance(settings, run_now=run_now)
        if method == "POST" and path == "/api/auto-balance/run":
            return svc.run_auto_balance(refresh=True)
        if method == "POST" and path == "/api/config/batch-quick/preview":
            return svc.batch_quick(body.get("slots"), body.get("changes"), preview=True)
        if method == "POST" and path == "/api/config/batch-quick":
            if "revisions" in body and not isinstance(body["revisions"], dict):
                raise ValueError("配置版本应为槽位与 SHA-256 的映射")
            return svc.batch_quick(body.get("slots"), body.get("changes"), body.get("revisions"))
        if method == "POST" and path == "/api/slots":
            return state.init_slot(body.get("slot"), flag(body, "fast", False),
                                   body.get("model", "gpt-6.3-astra"), body.get("effort", "max"),
                                   flag(body, "linkShared", True))
        if method == "PUT" and path == "/api/priority":
            return state.save_priority(body.get("slots"))
        if method == "POST" and path == "/api/routing/auto":
            return state.reset_auto(flag(body, "clearCooldowns", True))
        match = re.fullmatch(r"/api/login-sessions/([\w-]+)(/cancel)?", path)
        if match:
            if method == "GET" and not match[2]:
                return svc.logins.get_session(match[1])
            if method == "POST" and match[2]:
                return svc.logins.cancel_session(match[1])
        match = re.fullmatch(r"/api/slots/([^/]+)(?:/(.*))?", path)
        if not match:
            raise FileNotFoundError
        slot, action = validate_slot(match[1]), match[2]
        if method == "DELETE" and action is None:
            return svc.delete_slot(slot, body.get("confirmSlot"),
                                   delete_backups=flag(body, "deleteBackups", False),
                                   auto_logout=flag(body, "autoLogout", False))
        if method == "POST":
            if action == "rename":
                return svc.rename_slot(slot, body.get("newSlot"))
            if action == "activate-default":
                return svc.activate_default(slot, body.get("mode", "swap"),
                                            flag(body, "restartDaemon", False))
            if action == "login/start":
                return svc.login(slot, body.get("mode", "chatgpt"))
            if action == "logout":
                return svc.logout(slot)
            if action == "refresh":
                return svc.overview(True, slot, automatic=flag(body, "automatic", False))
            if action == "pin":
                return state.pin_slot(slot)
            if action in ("enable", "disable"):
                return state.set_disabled(slot, action == "disable")
            if action == "cooldown/clear":
                return state.clear_cooldown(slot)
        with svc.lock, state.locked():
            return self.config_api(svc, slot, action, method, body)

    def config_api(self, svc, slot, action, method, body):
        if method == "GET" and action == "config":
            return svc.config.get(slot)
        revision = body.get("revision")
        if method == "PUT" and action == "config/quick":
            result = svc.config.update_quick_config(slot, body.get("changes"), revision)
        elif method == "PUT" and action == "config/raw":
            result = svc.config.update_raw_config(slot, body.get("raw"), revision)
        elif method == "POST" and action == "config/restore":
            result = svc.config.restore_backup(slot, body.get("filename"), revision)
        else:
            raise FileNotFoundError
        svc.invalidate(slot)
        return result

    def dispatch(self):
        try:
            self.authorize()
            url = urlsplit(self.path)
            path = unquote(url.path)
            method = "GET" if self.command == "HEAD" else self.command
            if path.startswith("/api/"):
                result = self.api(method, path, url.query, {} if method == "GET" else self.body())
                if path == "/api/config/batch-quick" and not result["updated"]:
                    return self.send(400, result)
                return self.send(200, {"ok": True} if result is None else result)
            if path == "/":
                path = "/index.html"
            if method != "GET" or not re.fullmatch(r"/(index\.html|styles\.css|mark\.svg|js/[a-z0-9_-]+\.js)", path):
                raise FileNotFoundError
            file = STATIC / path[1:]
            if file.is_symlink() or not file.resolve().is_relative_to(STATIC):
                raise Forbidden("资源路径无效")
            return self.send(200, file.read_bytes(), MIME[file.suffix])
        except Forbidden as exc:
            status, message = 403, str(exc)
        except FileNotFoundError:
            status, message = 404, "资源、槽位或登录会话不存在"
        except (FileExistsError, Conflict) as exc:
            status, message = 409, str(exc)
        except (ValueError, RecursionError) as exc:
            status, message = 400, str(exc)
        except (TimeoutError, socket.timeout):
            status, message = 504, "操作超时"
        except RpcError as exc:
            status, message = 502, str(exc)
        except (ConnectionResetError, BrokenPipeError):
            return
        except OSError:
            status, message = 500, "请检查文件权限、符号链接和 CODEX_BIN"
        except Exception:
            status, message = 500, "内部错误，请检查本地服务"
        self.send(status, {"error": message})

    do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = dispatch
