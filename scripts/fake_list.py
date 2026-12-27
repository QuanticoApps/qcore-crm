"""Stands in for the release-email list and the sender of reset codes. A GET, which
asks whether a code could be sent, is answered 200. Every POST is written, as it came, as
one line of the file named second, and answered 200: the signup was kept."""
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        with open(sys.argv[2], "a") as record:
            record.write(body + "\n")
        self.send_response(200)
        self.end_headers()

    def do_GET(self):
        self.send_response(200)
        self.end_headers()

    def log_message(self, *args):
        pass


HTTPServer(("", int(sys.argv[1])), Handler).serve_forever()
