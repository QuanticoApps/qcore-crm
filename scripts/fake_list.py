"""Stands in for the release-email list. Every POST is written, as it came, as
one line of the file named second; the answer is the real list's thank-you mark."""
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        with open(sys.argv[2], "a") as record:
            record.write(body + "\n")
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'<body id="stage" class="thankyou ">')

    def log_message(self, *args):
        pass


HTTPServer(("", int(sys.argv[1])), Handler).serve_forever()
