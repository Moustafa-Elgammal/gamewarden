"""Page server for E2E~/unity/webgl.sh, run in the `web` container.

Serves the WebGL build and plays the game's web backend at /ticket: it asks the ticket minter
(the test script on the host, which signs studio requests) for a fresh relay ticket for alice.
The page and /ticket share an origin, as a web game and its backend usually do, so no CORS.

    python -I server.py <build dir> <port> <ticket minter URL>
"""
import functools
import http.server
import sys
import urllib.request

ROOT, PORT, MINTER = sys.argv[1], int(sys.argv[2]), sys.argv[3]


class Handler(http.server.SimpleHTTPRequestHandler):
    extensions_map = {
        **http.server.SimpleHTTPRequestHandler.extensions_map,
        ".wasm": "application/wasm",
        ".js": "application/javascript",
        ".data": "application/octet-stream",
    }

    def do_GET(self):
        if self.path.split("?")[0] != "/ticket":
            return super().do_GET()
        with urllib.request.urlopen(MINTER, timeout=30) as r:
            body = r.read()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def end_headers(self):
        self.send_header("Cache-Control", "no-store")
        super().end_headers()

    def log_message(self, fmt, *args):
        # Never log the ticket: only the path and status of each request.
        sys.stderr.write("web: %s %s\n" % (self.command, self.path.split("?")[0]))


http.server.ThreadingHTTPServer(("0.0.0.0", PORT), functools.partial(Handler, directory=ROOT)).serve_forever()
