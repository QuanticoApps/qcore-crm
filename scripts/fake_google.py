#!/usr/bin/env python3
"""A stand-in for Google, for tests: one mailbox with one new email, one sent and one older.
A test makes more arrive with POST /arrive?count=N, and makes Google forget every place in the
mailbox's history before now, as it does after about a week, with POST /forget."""
import base64
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlencode, urlparse

ME = "sam@ourco.com"
SCOPE = "https://www.googleapis.com/auth/gmail.readonly"


def header(name, value):
    return {"name": name, "value": value}


ANSWERS = {
    "/gmail/v1/users/me/profile": {"emailAddress": ME, "historyId": "100"},
    "/gmail/v1/users/me/history": {
        "historyId": "101",
        "history": [{"id": "101", "messagesAdded": [{"message": {"id": "m1"}}, {"message": {"id": "m2"}}]}],
    },
    "/gmail/v1/users/me/messages": {"messages": [{"id": "m1"}, {"id": "m0"}]},
    "/gmail/v1/users/me/messages/m0": {
        "id": "m0",
        "internalDate": "1790000000000",
        "payload": {
            "mimeType": "text/plain",
            "headers": [
                header("Message-ID", "<m0@mail.example>"),
                header("From", "Ada Lovelace <ada@engines.example>"),
                header("To", ME),
                header("Subject", "From before you connected"),
            ],
            "body": {"data": base64.urlsafe_b64encode(b"Nice to meet you last month.").decode()},
        },
    },
    "/gmail/v1/users/me/messages/m1": {
        "id": "m1",
        "internalDate": "1797000000000",
        "payload": {
            "mimeType": "text/plain",
            "headers": [
                header("Message-ID", "<m1@mail.example>"),
                header("From", "Ada Lovelace <ada@engines.example>"),
                header("To", ME),
                header("Subject", "Pricing question"),
            ],
            "body": {"data": base64.urlsafe_b64encode(b"Can you send the price list?").decode()},
        },
    },
    "/gmail/v1/users/me/messages/m2": {
        "id": "m2",
        "internalDate": "1797000100000",
        "payload": {
            "mimeType": "text/plain",
            "headers": [
                header("Message-ID", "<m2@mail.example>"),
                header("From", ME),
                header("To", "Grace Hopper <grace@navy.example>"),
                header("Subject", "Following up"),
            ],
            "body": {"data": base64.urlsafe_b64encode(b"Good to meet you.").decode()},
        },
    },
}


ARRIVED = []  # (message id, place in the history, seconds), oldest first
FORGOT = [0]  # places before this one are no longer kept


def arrive(count):
    for _ in range(count):
        n = len(ARRIVED) + 1
        key, now = "a%d" % n, int(time.time())
        ARRIVED.append((key, 101 + n, now))
        ANSWERS["/gmail/v1/users/me/messages/" + key] = {
            "id": key,
            "internalDate": str(now * 1000),
            "payload": {
                "mimeType": "text/plain",
                "headers": [
                    header("Message-ID", "<%s@mail.example>" % key),
                    header("From", "Ada Lovelace <ada@engines.example>"),
                    header("To", ME),
                    header("Subject", "While you were away %d" % n),
                ],
                "body": {"data": base64.urlsafe_b64encode(b"Are you there?").decode()},
            },
        }


def mailbox(path, query):
    """What Gmail answers once more email has arrived; None leaves it to ANSWERS."""
    latest = str(101 + len(ARRIVED))
    if not ARRIVED:
        return None
    if path.endswith("/profile"):
        return 200, {"emailAddress": ME, "historyId": latest}
    if path.endswith("/history"):
        since = int(query["startHistoryId"][0])
        if since < FORGOT[0]:
            return 404, {}
        return 200, {"historyId": latest, "history": [
            {"id": str(place), "messagesAdded": [{"message": {"id": key}}]} for key, place, _ in ARRIVED if place > since][:500]}
    if path.endswith("/messages"):
        since = int(query.get("q", ["after:0"])[0].split(":")[1])
        every = [(key, at) for key, _, at in reversed(ARRIVED)]
        every += [(m, int(ANSWERS["/gmail/v1/users/me/messages/" + m]["internalDate"]) // 1000) for m in ("m2", "m1", "m0")]
        found = [key for key, at in every if at > since]
        start, size = int(query.get("pageToken", ["0"])[0]), int(query.get("maxResults", ["100"])[0])
        page = {"messages": [{"id": key} for key in found[start:start + size]]}
        if len(found) > start + size:
            page["nextPageToken"] = str(start + size)
        return 200, page
    return None


GRANTED = {}  # each lasting sign-in -> the app (client_id) it was given to
LIFE = int(sys.argv[2]) if len(sys.argv) > 2 else 3600  # seconds a sign-in lasts before it must be renewed


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        url = urlparse(self.path)
        if url.path == "/auth":  # consent: approve at once and send the browser back
            query = parse_qs(url.query)
            self.send_response(302)
            back = urlencode({"code": "c", "state": query["state"][0]})
            self.send_header("Location", query["redirect_uri"][0] + "?" + back)
            self.end_headers()
        elif mailbox(url.path, parse_qs(url.query)):
            self.reply(*mailbox(url.path, parse_qs(url.query)))
        elif url.path in ANSWERS:
            self.reply(200, ANSWERS[url.path])
        else:
            self.reply(404, {})

    def do_POST(self):
        form = parse_qs(self.rfile.read(int(self.headers.get("Content-Length", 0))).decode())
        url = urlparse(self.path)
        if url.path == "/arrive":
            arrive(int(parse_qs(url.query)["count"][0]))
        if url.path == "/forget":
            FORGOT[0] = 101 + len(ARRIVED)
        if url.path != "/token":  # revoke, arrive, forget
            return self.reply(200, {})
        app = form.get("client_id", [""])[0]
        if form.get("grant_type") == ["refresh_token"]:
            # Like Google, a sign-in is renewed only for the app it was given to.
            if GRANTED.get(form.get("refresh_token", [""])[0]) != app:
                return self.reply(400, {"error": "invalid_grant"})
            return self.reply(200, {"access_token": "at", "expires_in": LIFE, "scope": SCOPE})
        lasting = "fake-refresh-secret-%d" % len(GRANTED)
        GRANTED[lasting] = app
        self.reply(200, {"access_token": "at", "refresh_token": lasting, "expires_in": LIFE, "scope": SCOPE})

    def log_message(self, *args):
        pass


HTTPServer(("", int(sys.argv[1])), Handler).serve_forever()
