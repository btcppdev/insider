#!/usr/bin/env python3
"""Serve the standalone signup storyboard on loopback, without application APIs."""
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import unquote, urlsplit
import argparse

PREVIEW = Path(__file__).resolve().parent
STATIC = PREVIEW.parents[2] / "internal/insider/web/static"


class PreviewHandler(SimpleHTTPRequestHandler):
    def translate_path(self, path):
        path = unquote(urlsplit(path).path)
        root = STATIC if path.startswith("/static/") else PREVIEW
        relative = path[len("/static/"):] if root == STATIC else path.lstrip("/")
        target = (root / (relative or "index.html")).resolve()
        if not target.is_relative_to(root):
            return str(PREVIEW / "not-found")
        return str(target)

    def end_headers(self):
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'; font-src 'self'; connect-src 'none'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
        super().end_headers()

    def list_directory(self, path):
        self.send_error(404)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8904)
    args = parser.parse_args()
    server = ThreadingHTTPServer(("127.0.0.1", args.port), PreviewHandler)
    print(f"Signup flow review: http://127.0.0.1:{args.port}/", flush=True)
    server.serve_forever()
