"""本地更新模拟服务器：配合 HOLDEXAR_UPDATE_URL=http://127.0.0.1:<port> 验证在线检查、下载与换装流程。

支持 Range 断点探测与可选限速（--rate-kbps），便于真实观察前端下载进度条与校验态切换。
"""

from __future__ import annotations

import argparse
import os
import re
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

RANGE_RE = re.compile(r"^bytes=(\d+)-(\d*)$")


def make_handler(serve_dir: Path, rate_bps: int):
    class UpdateHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args) -> None:
            print(f"[mock-update] {self.address_string()} - {fmt % args}", flush=True)

        def _resolve_file(self) -> Path | None:
            rel = self.path.split("?", 1)[0].lstrip("/")
            if not rel or "/" in rel or "\\" in rel or ".." in rel:
                return None
            target = (serve_dir / rel).resolve()
            if target.parent != serve_dir.resolve() or not target.is_file():
                return None
            return target

        def _send_file(self, send_body: bool) -> None:
            target = self._resolve_file()
            if target is None:
                body = b'{"error":"not_found"}'
                self.send_response(404)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Connection", "close")
                self.end_headers()
                if send_body:
                    self.wfile.write(body)
                return

            total = target.stat().st_size
            ctype = "application/json; charset=utf-8" if target.suffix.lower() == ".json" else "application/zip"
            start, end = 0, total - 1
            status = 200
            range_hdr = self.headers.get("Range", "").strip()
            if range_hdr and total > 0:
                m = RANGE_RE.match(range_hdr)
                if m:
                    start = int(m.group(1))
                    end = int(m.group(2)) if m.group(2) else total - 1
                    if start >= total or end < start:
                        self.send_response(416)
                        self.send_header("Content-Range", f"bytes */{total}")
                        self.send_header("Content-Length", "0")
                        self.send_header("Connection", "close")
                        self.end_headers()
                        return
                    end = min(end, total - 1)
                    status = 206

            length = max(0, end - start + 1) if total > 0 else 0
            self.send_response(status)
            self.send_header("Content-Type", ctype)
            self.send_header("Accept-Ranges", "bytes")
            self.send_header("Content-Length", str(length))
            if status == 206:
                self.send_header("Content-Range", f"bytes {start}-{end}/{total}")
            self.send_header("Connection", "close")
            self.end_headers()
            if not send_body or length == 0:
                return

            chunk_size = 64 * 1024
            throttle = rate_bps > 0 and target.suffix.lower() == ".zip" and length > 1
            sent = 0
            started = time.monotonic()
            with target.open("rb") as fh:
                fh.seek(start)
                while sent < length:
                    to_read = min(chunk_size, length - sent)
                    data = fh.read(to_read)
                    if not data:
                        break
                    try:
                        self.wfile.write(data)
                        self.wfile.flush()
                    except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
                        return
                    sent += len(data)
                    if throttle:
                        expected_elapsed = sent / rate_bps
                        sleep_sec = expected_elapsed - (time.monotonic() - started)
                        if sleep_sec > 0:
                            time.sleep(sleep_sec)

        def do_HEAD(self) -> None:
            self._send_file(send_body=False)

        def do_GET(self) -> None:
            self._send_file(send_body=True)

    return UpdateHandler


def main() -> None:
    parser = argparse.ArgumentParser(description="Holdexar 本地模拟更新源服务器")
    parser.add_argument("--dir", required=True, help="包含 latest.json 与 Holdexar-win64-v*.zip 的目录")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=18999)
    parser.add_argument("--rate-kbps", type=int, default=0, help="zip 限速（KB/s），0 表示不限速")
    args = parser.parse_args()

    serve_dir = Path(args.dir).resolve()
    if not serve_dir.is_dir():
        raise SystemExit(f"目录不存在：{serve_dir}")

    server = ThreadingHTTPServer((args.host, args.port), make_handler(serve_dir, args.rate_kbps * 1024))
    actual_port = server.server_address[1]
    print(f"MOCK_UPDATE_READY http://{args.host}:{actual_port} dir={serve_dir} rate_kbps={args.rate_kbps}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
