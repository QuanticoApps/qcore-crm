// The sign-in relay: one fixed address that Google returns to, for every CRM
// install that connects Gmail through the project's shared Google app.
//
// It holds the Google app's secret. A CRM never does. A sign-in passes
// through and is handed to the CRM that asked for it; nothing is stored and
// nothing is logged.
//
//   GET  /start     the CRM sends the browser here; a page names the CRM, then Google
//   GET  /callback  Google returns here; the browser is sent back to the CRM
//   POST /token     the CRM's server trades what the browser brought for the sign-in
//   POST /refresh   the CRM's server renews a sign-in

const CALLBACK_PATH = "/public/google/callback"; // where a CRM takes a sign-in
const SCOPE = "https://www.googleapis.com/auth/gmail.readonly";
const START_SECONDS = 600; // to get through Google's screens
const HANDOVER_SECONDS = 120; // for the CRM to collect the sign-in
const MAX_BODY = 8192;
const COOKIE = "relay_nonce";

export default {
  async fetch(request, env) {
    try {
      return await route(request, env);
    } catch {
      // The cause could quote a sign-in, so it is neither shown nor logged.
      return page(500, "The relay failed", "Start again from your CRM.");
    }
  },
};

async function route(request, env) {
  const url = new URL(request.url);
  const at = request.method + " " + url.pathname;
  if (at === "GET /") return page(200, "Gmail sign-in relay", "This address connects Gmail to a CRM. Start from the Gmail tab of your CRM.");
  if (!env.GOOGLE_CLIENT_ID || !env.GOOGLE_CLIENT_SECRET) return page(503, "The relay is not set up", "It has no Google app yet.");
  if (at === "GET /start") return start(url, request, env);
  if (at === "GET /callback") return callback(url, request, env);
  if (at === "POST /token") return token(request, env);
  if (at === "POST /refresh") return refresh(request, env);
  return page(404, "Not found", "Start from the Gmail tab of your CRM.");
}

// --- addresses --------------------------------------------------------------

// google is Google's, or one stand-in host for tests and local runs.
function google(env) {
  if (env.GOOGLE_ENDPOINT) {
    const base = env.GOOGLE_ENDPOINT.replace(/\/$/, "");
    return { auth: base + "/auth", token: base + "/token" };
  }
  return { auth: "https://accounts.google.com/o/oauth2/v2/auth", token: "https://oauth2.googleapis.com/token" };
}

// redirectURI is the one address registered on the Google app.
function redirectURI(request, env) {
  const own = env.RELAY_URL ? env.RELAY_URL.replace(/\/$/, "") : new URL(request.url).origin;
  return own + "/callback";
}

const LOCAL = new Set(["localhost", "127.0.0.1", "[::1]"]);

// returnAddress is the CRM address a sign-in may be sent back to, or null.
// A CRM on the person's own computer is always allowed: nobody else can
// stand there. Any other address must be listed in ALLOWED_ORIGINS, so a
// stranger's page cannot collect sign-ins under this app's name.
export function returnAddress(text, env) {
  let url;
  try {
    url = new URL(text);
  } catch {
    return null;
  }
  if (url.pathname !== CALLBACK_PATH || url.search || url.hash || url.username || url.password) return null;
  if (url.protocol !== "http:" && url.protocol !== "https:") return null;
  if (LOCAL.has(url.hostname)) return url;
  if (url.protocol !== "https:") return null;
  const listed = (env.ALLOWED_ORIGINS || "").split(/[\s,]+/).filter(Boolean).some(entry => {
    try {
      return new URL(entry).origin === url.origin;
    } catch {
      return false;
    }
  });
  return listed ? url : null;
}

// --- sealing ----------------------------------------------------------------

// What travels through the browser is sealed with a key made from the Google
// secret: only this relay can read or make it.

const encoder = new TextEncoder();
const b64 = bytes => btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const unb64 = text => Uint8Array.from(atob(text.replace(/-/g, "+").replace(/_/g, "/")), c => c.charCodeAt(0));
const sha256 = async text => new Uint8Array(await crypto.subtle.digest("SHA-256", encoder.encode(text)));

async function sealKey(env) {
  return crypto.subtle.importKey("raw", await sha256("qcore relay seal v1\0" + env.GOOGLE_CLIENT_SECRET), "AES-GCM", false, ["encrypt", "decrypt"]);
}

async function seal(env, kind, payload, seconds) {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const body = encoder.encode(JSON.stringify({ ...payload, kind, exp: Math.floor(Date.now() / 1000) + seconds }));
  const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv }, await sealKey(env), body));
  const out = new Uint8Array(iv.length + sealed.length);
  out.set(iv);
  out.set(sealed, iv.length);
  return b64(out);
}

// unseal gives the payload, or null for anything forged, of another kind, or expired.
async function unseal(env, kind, text) {
  try {
    const bytes = unb64(text || "");
    const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv: bytes.slice(0, 12) }, await sealKey(env), bytes.slice(12));
    const payload = JSON.parse(new TextDecoder().decode(plain));
    return payload.kind === kind && payload.exp >= Math.floor(Date.now() / 1000) ? payload : null;
  } catch {
    return null;
  }
}

// --- the browser's path -----------------------------------------------------

const STATE = /^[A-Za-z0-9_-]{16,200}$/;
const CHALLENGE = /^[A-Za-z0-9_-]{43}$/; // SHA-256 of the CRM's verifier, base64url

async function start(url, request, env) {
  const back = returnAddress(url.searchParams.get("return"), env);
  const state = url.searchParams.get("state") || "", challenge = url.searchParams.get("challenge") || "";
  if (!back) {
    return page(400, "This CRM's address is not registered", "Only a CRM on your own computer, or one whose address the publisher has listed, can connect Gmail this way. " +
      "You can still connect with your own Google app: the Gmail tab of your CRM shows how.");
  }
  if (!STATE.test(state) || !CHALLENGE.test(challenge)) return page(400, "This link is not complete", "Start again from the Gmail tab of your CRM.");

  const nonce = b64(crypto.getRandomValues(new Uint8Array(16)));
  const sealed = await seal(env, "start", { back: back.href, state, challenge, nonce }, START_SECONDS);
  const onward = google(env).auth + "?" + new URLSearchParams({
    client_id: env.GOOGLE_CLIENT_ID, redirect_uri: redirectURI(request, env), response_type: "code",
    scope: SCOPE, access_type: "offline", prompt: "consent", state: sealed,
  });
  const cancel = back.href + "?" + new URLSearchParams({ error: "access_denied", state });
  const secure = redirectURI(request, env).startsWith("https:") ? "; Secure" : "";
  return page(200, "Connect Gmail to your CRM",
    "You are about to let the CRM at this address read your Gmail:",
    { address: back.origin, note: "Only continue if this is your own CRM. If someone sent you a link to this page, close it.",
      links: [["Continue to Google", onward, "go"], ["Cancel", cancel, ""]] },
    { "Set-Cookie": `${COOKIE}=${nonce}; Path=/callback; Max-Age=${START_SECONDS}; HttpOnly; SameSite=Lax${secure}` });
}

async function callback(url, request, env) {
  const asked = await unseal(env, "start", url.searchParams.get("state"));
  const nonce = (request.headers.get("Cookie") || "").split(/;\s*/).map(c => c.split("=")).find(c => c[0] === COOKIE)?.[1];
  // The cookie shows this browser saw the page that names the CRM.
  if (!asked || !nonce || nonce !== asked.nonce) return page(400, "This sign-in link expired", "Start again from the Gmail tab of your CRM.");
  const back = returnAddress(asked.back, env); // the list may have changed since
  if (!back) return page(400, "This CRM's address is not registered", "Start again from the Gmail tab of your CRM.");

  const code = url.searchParams.get("code");
  const answer = code
    ? { state: asked.state, code: await seal(env, "handover", { code, challenge: asked.challenge }, HANDOVER_SECONDS) }
    : { state: asked.state, error: "access_denied" };
  return new Response(null, { status: 302, headers: { ...SAFE, Location: back.href + "?" + new URLSearchParams(answer),
    "Set-Cookie": `${COOKIE}=; Path=/callback; Max-Age=0` } });
}

// --- the CRM server's path --------------------------------------------------

async function body(request) {
  const text = await request.text();
  if (text.length > MAX_BODY) return null;
  try {
    const parsed = JSON.parse(text);
    return parsed && typeof parsed === "object" ? parsed : null;
  } catch {
    return null;
  }
}

// token trades what the browser brought to the CRM for the sign-in itself.
// Only the CRM that started it knows the verifier.
async function token(request, env) {
  const asked = await body(request);
  const handover = asked && await unseal(env, "handover", asked.code);
  if (!handover || typeof asked.verifier !== "string" || b64(await sha256(asked.verifier)) !== handover.challenge) {
    return json(400, { error: "invalid_grant" });
  }
  return askGoogle(env, { grant_type: "authorization_code", code: handover.code, redirect_uri: redirectURI(request, env) });
}

async function refresh(request, env) {
  const asked = await body(request);
  if (!asked || typeof asked.refresh_token !== "string" || !asked.refresh_token) return json(400, { error: "invalid_request" });
  return askGoogle(env, { grant_type: "refresh_token", refresh_token: asked.refresh_token });
}

// askGoogle adds the app's keys and passes Google's answer on: the sign-in,
// or Google's own error word. Nothing of it is kept here.
async function askGoogle(env, form) {
  let response, answer;
  try {
    response = await fetch(google(env).token, {
      method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ ...form, client_id: env.GOOGLE_CLIENT_ID, client_secret: env.GOOGLE_CLIENT_SECRET }),
    });
    answer = await response.json();
  } catch {
    return json(502, { error: "google_unreachable" });
  }
  if (!response.ok || !answer.access_token) {
    return json(response.ok ? 502 : response.status, { error: typeof answer.error === "string" ? answer.error : "google_refused" });
  }
  const { access_token, refresh_token, expires_in, scope } = answer;
  return json(200, { access_token, refresh_token, expires_in, scope });
}

// --- answers ----------------------------------------------------------------

const SAFE = {
  "Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff",
  "X-Frame-Options": "DENY", "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'",
};

const json = (status, value) => new Response(JSON.stringify(value), { status, headers: { ...SAFE, "Content-Type": "application/json" } });

const escape = text => String(text).replace(/[&<>"']/g, c => "&#" + c.charCodeAt(0) + ";");

function page(status, title, text, more = {}, headers = {}) {
  const links = (more.links || []).map(([label, href, kind]) => `<a class="${kind}" href="${escape(href)}">${escape(label)}</a>`).join(" ");
  const html = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>${escape(title)}</title>
<style>
  body { font:16px/1.5 system-ui, sans-serif; color:#1c2330; max-width:520px; margin:12vh auto; padding:0 20px; }
  h1 { font-size:22px; }
  .address { font:600 18px ui-monospace, monospace; background:#f1f3f5; border-radius:6px; padding:10px 12px; overflow-wrap:anywhere; }
  a { color:#15724a; margin-right:14px; }
  a.go { background:#15724a; color:#fff; padding:8px 14px; border-radius:4px; text-decoration:none; }
</style>
<h1>${escape(title)}</h1>
<p>${escape(text)}</p>
${more.address ? `<p class="address">${escape(more.address)}</p>` : ""}
${more.note ? `<p>${escape(more.note)}</p>` : ""}
${links ? `<p>${links}</p>` : ""}
</html>`;
  return new Response(html, { status, headers: { ...SAFE, "Content-Type": "text/html; charset=utf-8", ...headers } });
}
