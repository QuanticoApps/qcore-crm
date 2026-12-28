"""Stands in for what the CRM talks to on Railway: python3 fake_railway.py <port> <folder>
GET /versions is GitHub's public list of versions: the file "versions" in the
folder, or a refusal when there is none: GitHub's limit, used up for an hour.
GET /branch is what git is told of the public repository: its main line is at the
change in the file "head", or a refusal when there is none.
GET /file/<change> is that change's versions.txt: the file "number".
Each GET is noted in the file "asked".
POST is Railway's API. It takes the token rail-token, as a project token when a
file "project-token" is there and as a workspace token otherwise. The token
elsewhere-token is a project token of another project. A deploy adds
the version asked for to the file "deploys", unless the file "refuse" gives a
reason not to. How a deploy stands is read from the file "status"."""
import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

FOLDER = sys.argv[2]


def read(name):
    path = os.path.join(FOLDER, name)
    if not os.path.exists(path):
        return ""
    with open(path) as file:
        return file.read()


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body, headers={}):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        for name, value in headers.items():
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(body.encode())

    def do_GET(self):
        with open(os.path.join(FOLDER, "asked"), "a") as record:
            record.write(self.path + "\n")
        body = read("versions")
        if self.path.startswith("/branch"):
            head = read("head").strip()
            body = head and "001e# service=git-upload-pack\n00000032%s HEAD\n003d%s refs/heads/main\n0000" % (head, head)
        elif self.path.startswith("/file/"):
            body = read("number")
        if body:
            return self.reply(200, body)
        self.reply(403, "{}", {"X-RateLimit-Limit": "60", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": str(int(time.time()) + 3600)})

    def do_POST(self):
        asked = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
        query, given = asked["query"], asked.get("variables") or {}
        if self.headers.get("Project-Access-Token") == "elsewhere-token" and "projectToken" in query:
            return self.reply(200, '{"data":{"projectToken":{"projectId":"p2","environmentId":"e2"}}}')
        project = os.path.exists(os.path.join(FOLDER, "project-token"))
        token = self.headers.get("Project-Access-Token") if project else self.headers.get("Authorization")
        if token != ("rail-token" if project else "Bearer rail-token"):
            return self.say("Not Authorized")
        if "projectToken" in query:
            return self.reply(200, '{"data":{"projectToken":{"projectId":"p1","environmentId":"e1"}}}')
        if "serviceInstanceDeployV2" in query:
            if (given["service"], given["environment"]) != ("s1", "e1"):
                return self.say("Service not found")
            if read("refuse"):
                return self.say(read("refuse"))
            with open(os.path.join(FOLDER, "deploys"), "a") as record:
                record.write(given["sha"] + "\n")
            return self.reply(200, '{"data":{"serviceInstanceDeployV2":"d2"}}')
        if "serviceInstance(" in query:
            return self.reply(200, '{"data":{"serviceInstance":{"id":"i1"}}}')
        return self.reply(200, json.dumps({"data": {"deployment": {"status": read("status").strip()}}}))

    def say(self, message):
        self.reply(200, json.dumps({"errors": [{"message": message}], "data": None}))

    def log_message(self, *args):
        pass


HTTPServer(("", int(sys.argv[1])), Handler).serve_forever()
