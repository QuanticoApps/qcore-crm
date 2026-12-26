// Runs the relay against a stand-in Google: node --test
import assert from "node:assert/strict";
import { createHash, randomBytes } from "node:crypto";
import { createServer } from "node:http";
import { after, before, test } from "node:test";

import worker, { returnAddress } from "../src/worker.js";

const RELAY = "https://relay.test";
const CRM = "http://localhost:8080/public/google/callback";
const SECRET = "the-google-secret";

// The stand-in Google: its consent screen approves at once, and its token
// desk checks the app's keys like the real one.
let google, seen = [];
const env = { GOOGLE_CLIENT_ID: "shared-id", GOOGLE_CLIENT_SECRET: SECRET, RELAY_URL: RELAY, ALLOWED_ORIGINS: "https://crm.listed.example, https://other.example" };

before(async () => {
  google = createServer((request, response) => {
    let text = "";
    request.on("data", chunk => (text += chunk));
    request.on("end", () => {
      const form = new URLSearchParams(text);
      seen.push(form);
      const reply = (status, value) => { response.writeHead(status, { "Content-Type": "application/json" }); response.end(JSON.stringify(value)); };
      if (form.get("client_id") !== "shared-id" || form.get("client_secret") !== SECRET) return reply(401, { error: "invalid_client" });
      if (form.get("grant_type") === "authorization_code") {
        if (form.get("code") !== "google-code" || form.get("redirect_uri") !== RELAY + "/callback") return reply(400, { error: "invalid_grant" });
        return reply(200, { access_token: "ACCESS-1", refresh_token: "REFRESH-1", expires_in: 3600, scope: "https://www.googleapis.com/auth/gmail.readonly", id_token: "not-passed-on" });
      }
      if (form.get("refresh_token") !== "REFRESH-1") return reply(400, { error: "invalid_grant" });
      reply(200, { access_token: "ACCESS-2", expires_in: 3600, scope: "https://www.googleapis.com/auth/gmail.readonly" });
    });
  });
  await new Promise(done => google.listen(0, "127.0.0.1", done));
  env.GOOGLE_ENDPOINT = "http://127.0.0.1:" + google.address().port;
});
after(() => google.close());

const ask = (path, init) => worker.fetch(new Request(RELAY + path, init), env);
const post = (path, value) => ask(path, { method: "POST", body: JSON.stringify(value) });
const b64url = bytes => bytes.toString("base64url");

// A CRM's opening move: a state and a verifier only it knows.
function opening(back = CRM) {
  const verifier = b64url(randomBytes(32));
  const state = b64url(randomBytes(24));
  const challenge = b64url(createHash("sha256").update(verifier).digest());
  return { verifier, state, path: "/start?" + new URLSearchParams({ return: back, state, challenge }) };
}

// through walks the browser's path and gives what lands back on the CRM.
async function through(open) {
  const first = await ask(open.path);
  assert.equal(first.status, 200);
  const html = await first.text();
  const onward = new URL(html.match(/class="go" href="([^"]+)"/)[1].replaceAll("&#38;", "&"));
  const cookie = first.headers.get("Set-Cookie").split(";")[0];
  const back = await ask("/callback?" + new URLSearchParams({ code: "google-code", state: onward.searchParams.get("state") }), { headers: { Cookie: cookie } });
  assert.equal(back.status, 302);
  return { html, onward, cookie, landed: new URL(back.headers.get("Location")) };
}

test("a sign-in goes from the CRM, through Google, and back to the same CRM", async () => {
  const open = opening();
  const { html, onward, landed } = await through(open);

  assert.match(html, /http:\/\/localhost:8080/, "the page names the CRM");
  assert.equal(onward.origin + onward.pathname, env.GOOGLE_ENDPOINT + "/auth");
  assert.equal(onward.searchParams.get("client_id"), "shared-id");
  assert.equal(onward.searchParams.get("redirect_uri"), RELAY + "/callback");
  assert.equal(onward.searchParams.get("scope"), "https://www.googleapis.com/auth/gmail.readonly");
  assert.equal(onward.searchParams.get("access_type"), "offline");

  assert.equal(landed.origin + landed.pathname, CRM);
  assert.equal(landed.searchParams.get("state"), open.state);
  const code = landed.searchParams.get("code");
  assert.ok(!code.includes("google-code"), "Google's code is sealed in the browser");

  const handed = await post("/token", { code, verifier: open.verifier });
  assert.equal(handed.status, 200);
  assert.deepEqual(await handed.json(), { access_token: "ACCESS-1", refresh_token: "REFRESH-1", expires_in: 3600, scope: "https://www.googleapis.com/auth/gmail.readonly" });
});

test("only the CRM that started a sign-in can collect it", async () => {
  const open = opening();
  const { landed } = await through(open);
  const code = landed.searchParams.get("code");
  for (const wrong of [{ code, verifier: "someone-else" }, { code }, { code: "made-up", verifier: open.verifier }, { verifier: open.verifier }, "text"]) {
    const refused = await post("/token", wrong);
    assert.equal(refused.status, 400);
    assert.deepEqual(await refused.json(), { error: "invalid_grant" });
  }
});

test("a sign-in is renewed without the CRM holding the secret", async () => {
  const renewed = await post("/refresh", { refresh_token: "REFRESH-1" });
  assert.equal(renewed.status, 200);
  assert.deepEqual(await renewed.json(), { access_token: "ACCESS-2", expires_in: 3600, scope: "https://www.googleapis.com/auth/gmail.readonly" });

  const withdrawn = await post("/refresh", { refresh_token: "REVOKED" });
  assert.equal(withdrawn.status, 400);
  assert.deepEqual(await withdrawn.json(), { error: "invalid_grant" }, "Google's own word is passed on");
  assert.equal((await post("/refresh", {})).status, 400);
});

test("a sign-in goes only to a CRM on this computer or a listed address", () => {
  const allowed = text => returnAddress(text, env) !== null;
  for (const good of [
    "http://localhost:8080/public/google/callback", "http://localhost/public/google/callback",
    "http://127.0.0.1:8090/public/google/callback", "http://[::1]:8090/public/google/callback",
    "https://crm.listed.example/public/google/callback", "https://other.example/public/google/callback",
  ]) assert.ok(allowed(good), good);
  for (const bad of [
    "https://evil.example/public/google/callback", // not listed
    "http://crm.listed.example/public/google/callback", // listed, but not https
    "https://crm.listed.example.evil.example/public/google/callback",
    "https://crm.listed.example@evil.example/public/google/callback",
    "http://localhost.evil.example/public/google/callback",
    "http://localhost:8080/somewhere/else", "http://localhost:8080/public/google/callback?next=https://evil.example",
    "http://localhost:8080/public/google/callback#x", "javascript:alert(1)", "//evil.example/public/google/callback", "", null,
  ]) assert.ok(!allowed(bad), String(bad));
});

test("an unlisted address is told so, and sent nowhere", async () => {
  const refused = await ask(opening("https://evil.example/public/google/callback").path);
  assert.equal(refused.status, 400);
  const html = await refused.text();
  assert.match(html, /not registered/);
  assert.ok(!html.includes("href="), "no way onward");
});

test("the page that names the CRM cannot be skipped", async () => {
  const open = opening();
  const { onward, cookie } = await through(open);
  const state = onward.searchParams.get("state");
  // Someone sends the Google link straight to another browser: no cookie there.
  assert.equal((await ask("/callback?" + new URLSearchParams({ code: "google-code", state }))).status, 400);
  assert.equal((await ask("/callback?" + new URLSearchParams({ code: "google-code", state }), { headers: { Cookie: "relay_nonce=guessed" } })).status, 400);
  assert.equal((await ask("/callback?" + new URLSearchParams({ code: "google-code", state: "forged" }), { headers: { Cookie: cookie } })).status, 400);
});

test("saying no at Google goes back to the CRM with no sign-in", async () => {
  const open = opening();
  const first = await ask(open.path);
  const html = await first.text();
  const onward = new URL(html.match(/class="go" href="([^"]+)"/)[1].replaceAll("&#38;", "&"));
  const back = await ask("/callback?" + new URLSearchParams({ error: "access_denied", state: onward.searchParams.get("state") }),
    { headers: { Cookie: first.headers.get("Set-Cookie").split(";")[0] } });
  const landed = new URL(back.headers.get("Location"));
  assert.equal(landed.searchParams.get("error"), "access_denied");
  assert.equal(landed.searchParams.get("state"), open.state);
  assert.equal(landed.searchParams.get("code"), null);
});

test("a link from the page is good for ten minutes, a hand-over for two", async t => {
  t.mock.timers.enable({ apis: ["Date"] });
  const open = opening();
  const { onward, cookie, landed } = await through(open);
  t.mock.timers.tick(121_000);
  assert.equal((await post("/token", { code: landed.searchParams.get("code"), verifier: open.verifier })).status, 400);
  t.mock.timers.tick(480_000);
  assert.equal((await ask("/callback?" + new URLSearchParams({ code: "google-code", state: onward.searchParams.get("state") }), { headers: { Cookie: cookie } })).status, 400);
});

test("the secret and the sign-ins appear nowhere they should not", async t => {
  const logged = [];
  for (const method of ["log", "info", "warn", "error", "debug"]) t.mock.method(console, method, (...args) => logged.push(args.join(" ")));
  const open = opening();
  const first = await ask(open.path);
  const html = await first.text();
  const { landed } = await through(open);
  await post("/token", { code: landed.searchParams.get("code"), verifier: open.verifier });
  await post("/refresh", { refresh_token: "REFRESH-1" });
  await post("/refresh", { refresh_token: "REVOKED" });
  assert.deepEqual(logged, [], "nothing is logged");
  for (const shown of [html, landed.href, [...first.headers].join(" ")]) {
    for (const secret of [SECRET, "ACCESS-1", "REFRESH-1", "google-code"]) assert.ok(!shown.includes(secret), secret + " in " + shown.slice(0, 60));
  }
  for (const reply of [first, await post("/refresh", { refresh_token: "REFRESH-1" })]) {
    assert.equal(reply.headers.get("Cache-Control"), "no-store");
  }
});

test("a relay with no Google app says so, and other paths lead nowhere", async () => {
  const bare = await worker.fetch(new Request(RELAY + opening().path), {});
  assert.equal(bare.status, 503);
  assert.equal((await ask("/")).status, 200);
  assert.equal((await ask("/token")).status, 404, "GET is not POST");
  assert.equal((await ask("/anything")).status, 404);
  assert.equal((await ask("/token", { method: "POST", body: "x".repeat(9000) })).status, 400);
});
