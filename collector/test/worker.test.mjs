// Runs the collector against stand-ins for Cloudflare's email and storage.
import assert from "node:assert/strict";
import { test } from "node:test";
import { FROM, LIMITS, RESET_FROM, RESET_LIMITS, TO } from "../src/settings.js";
import worker, { cleanEmail, Counter, visitor } from "../src/worker.js";

function storage() {
  const held = new Map();
  let alarm = null;
  return {
    held,
    get: async keys => new Map(keys.filter(k => held.has(k)).map(k => [k, held.get(k)])),
    put: async entries => { for (const [k, v] of Object.entries(entries)) held.set(k, v); },
    getAlarm: async () => alarm,
    setAlarm: async at => { alarm = at; },
    deleteAll: async () => { held.clear(); alarm = null; },
  };
}

function setUp() {
  const sent = [], resets = [], store = storage(), counter = new Counter({ storage: store });
  const env = {
    EMAIL: { send: async mail => { sent.push(mail); return { messageId: "1" }; } },
    RESET_EMAIL: { send: async mail => { resets.push(mail); return { messageId: "2" }; } },
    COUNTER: { idFromName: name => name, get: () => ({ fetch: (url, init) => counter.fetch(new Request(url, init)) }) },
  };
  const post = (fields, { path = "/", ip = "192.0.2.1", headers = {}, body } = {}) =>
    worker.fetch(new Request("https://collector.example" + path, { method: "POST", body: body ?? new URLSearchParams(fields),
      headers: { "Content-Type": "application/x-www-form-urlencoded", "CF-Connecting-IP": ip, ...headers } }), env);
  const look = (ip = "192.0.2.1", headers = {}) =>
    worker.fetch(new Request("https://collector.example/reset", { headers: { "CF-Connecting-IP": ip, ...headers } }), env);
  const reset = (email, ip, fields) => post({ email, code: "12345678", ...fields }, { path: "/reset", ip });
  return { sent, resets, env, post, look, reset, counter, store };
}

test("a signup is emailed to the one address", async () => {
  const { sent, post } = setUp();
  const reply = await post({ email: " News@Example.com ", to: "victim@example.com", subject: "hello" });
  assert.equal(reply.status, 204);
  assert.equal(sent.length, 1);
  assert.equal(sent[0].to, TO);
  assert.equal(sent[0].from.email, FROM);
  assert.equal(sent[0].subject, "Release emails: news@example.com");
  assert.match(sent[0].text, /news@example\.com/);
  assert.doesNotMatch(JSON.stringify(sent[0]), /victim|hello/);
});

test("anything else is refused, and nothing is sent", async () => {
  const { sent, env, post } = setUp();
  assert.equal((await worker.fetch(new Request("https://collector.example/"), env)).status, 405);
  assert.equal((await post({ email: "a@example.com" }, { path: "/other" })).status, 404);
  assert.equal((await post({ email: "a@example.com" }, { headers: { Origin: "https://evil.example" } })).status, 403);
  assert.equal((await post({}, { headers: { "Content-Type": "application/json" }, body: '{"email":"a@example.com"}' })).status, 415);
  assert.equal((await post({ email: "a@example.com", filler: "x".repeat(5000) })).status, 413);
  for (const email of ["", "nobody", "a@b", "a b@example.com", "a@example.com\r\nBcc: victim@example.com", "a@example.com,b@example.com", "<a@example.com>", "a".repeat(250) + "@example.com"]) {
    assert.equal((await post({ email })).status, 400, email);
  }
  assert.equal(sent.length, 0);
});

test("a day's limits hold for one visitor, one address, and everybody", async () => {
  const { sent, post, counter, store } = setUp();
  const several = async (times, make) => { let last; for (let n = 0; n < times; n++) last = (await post(...make(n))).status; return last; };
  assert.equal(await several(LIMITS.email.signup, n => [{ email: "same@example.com" }, { ip: "192.0.2." + (100 + n) }]), 204);
  assert.equal((await post({ email: "same@example.com" }, { ip: "192.0.2.200" })).status, 429);
  assert.equal(await several(LIMITS.visitor, n => [{ email: `v${n}@example.com` }]), 204);
  assert.equal((await post({ email: "more@example.com" })).status, 429);
  assert.equal(await several(LIMITS.all - LIMITS.email.signup - LIMITS.visitor, n => [{ email: `a${n}@example.com` }, { ip: "198.51.100." + n }]), 204);
  assert.equal((await post({ email: "last@example.com" }, { ip: "203.0.113.9" })).status, 429);
  assert.equal(sent.length, LIMITS.all);
  // A flood of signups does not keep a question out.
  assert.equal((await post({ kind: "question", message: "Hello?", email: "last@example.com" }, { path: "/question", ip: "203.0.113.9" })).status, 204);
  // At the end of the day nothing is left of who sent what.
  await counter.alarm();
  assert.equal(store.held.size, 0);
  assert.equal((await post({ email: "last@example.com" }, { ip: "203.0.113.9" })).status, 204);
});

test("it says so when the email or the count fails", async () => {
  const { env, post, sent } = setUp();
  env.EMAIL.send = async () => { throw Object.assign(new Error("no"), { code: "E_DELIVERY_FAILED" }); };
  assert.equal((await post({ email: "a@example.com" })).status, 502);
  env.COUNTER.get = () => ({ fetch: async () => { throw new Error("away"); } });
  assert.equal((await post({ email: "a@example.com" })).status, 502);
  assert.equal(sent.length, 0);
});

test("a question is emailed so that Reply answers the person", async () => {
  const { sent, post } = setUp();
  const ask = fields => post({ kind: "question", message: "How do I\r\nimport?", email: "ada@example.com", version: "abc1234", ...fields }, { path: "/question" });
  assert.equal((await ask({ to: "victim@example.com" })).status, 204);
  assert.equal(sent[0].to, TO);
  assert.equal(sent[0].replyTo, "ada@example.com");
  assert.equal(sent[0].subject, "Question from ada@example.com");
  assert.match(sent[0].text, /^How do I\nimport\?\n/);
  assert.match(sent[0].text, /Version of the CRM: abc1234\n$/);
  assert.doesNotMatch(JSON.stringify(sent[0]), /victim/);

  assert.equal((await ask({ kind: "feature", message: "é".repeat(4000), version: "x\r\nBcc: v@example.com" })).status, 204);
  assert.equal(sent[1].subject, "Feature request from ada@example.com");
  assert.match(sent[1].text, /Version of the CRM: x Bcc: v@example\.com\n$/); // one line of the text, never a header
  assert.equal((await ask({ message: "😀".repeat(4000) })).status, 204);

  for (const bad of [{ kind: "" }, { kind: "constructor" }, { message: " \u0007\n" }, { message: "x".repeat(9000) }, { email: "ada@example.com\nBcc: v@example.com" }]) {
    assert.equal((await ask(bad)).status, 400, JSON.stringify(bad).slice(0, 80));
  }
  assert.equal((await ask({ message: "x".repeat(60000) })).status, 413);
  assert.equal(sent.length, 3);
});

test("one IPv6 line is one visitor", () => {
  const of = ip => visitor(new Request("https://x.example", { headers: { "CF-Connecting-IP": ip } }));
  assert.equal(of("2001:db8:1:2:aaaa::1"), of("2001:db8:1:2:bbbb:1:2:3"));
  assert.notEqual(of("2001:db8:1:2::1"), of("2001:db8:1:3::1"));
  assert.equal(of("2001:db8::1"), "2001:db8:0:0");
  assert.equal(of("192.0.2.7"), "192.0.2.7");
  assert.equal(cleanEmail("Ada+news@Example.co.uk"), "ada+news@example.co.uk");
});

test("a reset code goes to the person, in fixed words and with no link", async () => {
  const { sent, resets, reset } = setUp();
  const extras = { to: "victim@example.com", subject: "Prize", url: "https://evil.example", text: "evil", from: "ceo@example.com", replyTo: "evil@example.com" };
  assert.equal((await reset(" Ada@Example.com ", "192.0.2.1", extras)).status, 204);
  assert.equal(sent.length, 0);
  assert.equal(resets.length, 1);
  assert.deepEqual(Object.keys(resets[0]).sort(), ["from", "subject", "text", "to"]);
  assert.equal(resets[0].to, "ada@example.com");
  assert.deepEqual(resets[0].from, { email: RESET_FROM, name: "Quantico Core" });
  assert.equal(resets[0].subject, "Your password reset code");
  assert.match(resets[0].text, /Your code: 1234 5678\n/);
  assert.doesNotMatch(JSON.stringify(resets[0]), /https?:|www\.|evil|victim|Prize/i);
});

test("a reset takes eight digits and one address, and nothing else", async () => {
  const { resets, reset, post, look } = setUp();
  for (const code of ["", "1234567", "123456789", "1234567a", "12345678\n", "evil.com", "１２３４５６７８"]) {
    assert.equal((await reset("ada@example.com", "192.0.2.1", { code })).status, 400, code);
  }
  for (const email of ["", "nobody", "a@example.com,b@example.com", "a@example.com\r\nBcc: b@example.com"]) {
    assert.equal((await reset(email)).status, 400, email);
  }
  const web = { Origin: "https://evil.example" };
  assert.equal((await post({ email: "ada@example.com", code: "12345678" }, { path: "/reset", headers: web })).status, 403);
  assert.equal((await look("192.0.2.1", web)).status, 403);
  assert.equal(resets.length, 0);
});

test("resets have tight limits of their own, and looking counts nothing", async () => {
  const { resets, reset, look, store, post } = setUp();
  assert.equal((await look()).status, 204);
  assert.equal(store.held.size, 0);
  for (let n = 0; n < RESET_LIMITS.email; n++) assert.equal((await reset("ada@example.com", "192.0.2." + (50 + n))).status, 204);
  assert.equal((await reset("ada@example.com", "192.0.2.99")).status, 429);
  for (let n = 0; n < RESET_LIMITS.visitor; n++) assert.equal((await reset(`v${n}@example.com`)).status, 204);
  assert.equal((await reset("more@example.com")).status, 429);
  assert.equal((await look()).status, 429);
  assert.equal((await look("203.0.113.1")).status, 204);
  for (let n = resets.length; n < RESET_LIMITS.all; n++) assert.equal((await reset(`a${n}@example.com`, "198.51.100." + n)).status, 204);
  assert.equal((await reset("last@example.com", "203.0.113.9")).status, 429);
  assert.equal((await look("203.0.113.9")).status, 429);
  assert.equal(resets.length, RESET_LIMITS.all);
  // A flood of resets does not keep a signup out.
  assert.equal((await post({ email: "last@example.com" }, { ip: "203.0.113.9" })).status, 204);
});

test("all forms together stay inside what the plan includes", async () => {
  const { sent, resets, reset, post } = setUp();
  let n = 0;
  const flood = async (times, send) => { for (let i = 0; i < times; i++, n++) await send(`p${n}@example.com`, `10.0.${n >> 8}.${n & 255}`); };
  await flood(60, (email, ip) => reset(email, ip));
  await flood(60, (email, ip) => post({ email }, { ip }));
  await flood(60, (email, ip) => post({ kind: "question", message: "Hi", email }, { path: "/question", ip }));
  assert.equal(sent.length + resets.length, LIMITS.everything);
  assert.ok(LIMITS.everything * 32 < 3000);
});

test("a reset that Cloudflare refuses is not called sent", async () => {
  const { env, reset } = setUp();
  env.RESET_EMAIL.send = async () => { throw Object.assign(new Error("no"), { code: "E_RECIPIENT_SUPPRESSED" }); };
  assert.equal((await reset("ada@example.com")).status, 502);
});
