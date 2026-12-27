"""Stands in for what the CRM talks to on Railway: python3 fake_railway.py <port> <folder>
GET /versions is GitHub's public list of versions: the file "versions" in the
folder, or a refusal when there is none.
POST is Railway's API. It takes the token rail-token, as a project token when a
file "project-token" is there and as a workspace token otherwise. The token
elsewhere-token is a project token of another project. A deploy adds
the version asked for to the file "deploys", unless the file "refuse" gives a
reason not to. How a deploy stands is read from the file "status"."""
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

FOLDER = sys.argv[2]


def read(name):
    path = os.path.join(FOLDER, name)
    if not os.path.exists(path):
        return ""
    with open(path) as file:
        return file.read()


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body.encode())

    def do_GET(self):
        versions = read("versions")
        self.reply(200 if versions else 403, versions or "{}")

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
