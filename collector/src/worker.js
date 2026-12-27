// The collector: one fixed address that every copy of Quantico Core can post a
// form to. It emails signups and questions to the makers, and a password reset
// code to the person who asked for it. It keeps no copy.
//
//   POST /          email=…                               a signup for release emails
//   POST /question  kind=… message=… email=… version=…   a question or a feature request
//   POST /reset     email=… code=…                        a password reset code, to that email
//   GET  /reset                                           204 when a code could be sent now
//
// It answers 204 only when the email was accepted for sending.

import { FROM, LIMITS, RESET_FROM, RESET_LIMITS, TO } from "./settings.js";

const MAX_EMAIL = 254;
const MAX_MESSAGE = 8000; // a CRM stops at 4,000 characters, and some count double here
const MAX_VERSION = 100;

export default {
  async fetch(request, env) {
    try {
      return await take(request, env);
    } catch (error) {
      // One word, never what was sent.
      console.error("not taken:", error?.code || error?.name || "error");
      return answer(502, "It could not be passed on. Try again later, or write to " + TO + ".");
    }
  },
};

async function take(request, env) {
  const form = FORMS[new URL(request.url).pathname];
  const asks = request.method === "GET" && form?.canAsk;
  if (request.method !== "POST" && !asks) return answer(405, "This address takes forms from Quantico Core. To reach us, write to " + TO + ".", { Allow: form?.canAsk ? "GET, POST" : "POST" });
  if (!form) return answer(404, "There is no such form.");
  // A browser always says where a post comes from; a CRM's server never does.
  // So a stranger's web page cannot have its visitors use up the day's limit.
  if (request.headers.has("Origin") || request.headers.has("Sec-Fetch-Site")) return answer(403, "Only a CRM's server can post here.");
  if (asks) return await allowed(env, form.name, visitor(request)) ? new Response(null, { status: 204 }) : tooMany();
  if ((request.headers.get("Content-Type") || "").split(";")[0].trim().toLowerCase() !== "application/x-www-form-urlencoded") {
    return answer(415, "Send a form.");
  }
  const text = await read(request, form.maxBody);
  if (text === null) return answer(413, "That is too long.");
  const fields = new URLSearchParams(text);
  const email = cleanEmail(fields.get("email"));
  if (!email) return answer(400, "That is not an email address.");
  const mail = form.mail(email, fields);
  if (!mail) return answer(400, "Something is missing from the form.");

  if (!await allowed(env, form.name, visitor(request), email)) {
    return tooMany();
  }
  // Two permissions at Cloudflare: EMAIL reaches the makers only, whatever the
  // code says; RESET_EMAIL reaches anyone, and only the reset form uses it.
  if (form.name === "reset") await env.RESET_EMAIL.send({ to: email, from: { email: RESET_FROM, name: "Quantico Core" }, ...mail });
  else await env.EMAIL.send({ to: TO, from: { email: FROM, name: "Quantico Core" }, ...mail });
  return new Response(null, { status: 204 });
}

const tooMany = () => answer(429, "Too many today. Try again tomorrow, or write to " + TO + ".", { "Retry-After": "86400" });

// FORMS has, for each address, how big a form may be and the email it becomes.
// mail gives null for a form that is not filled in.
const FORMS = {
  "/": {
    name: "signup", maxBody: 2000, // bytes
    mail: email => ({
      subject: "Release emails: " + email,
      text: "Someone signed up for release emails.\n\nEmail: " + email + "\n",
    }),
  },
  "/question": {
    name: "question", maxBody: 50000,
    mail: (email, fields) => {
      const kind = KINDS[fields.get("kind")], message = cleanText(fields.get("message"));
      if (!kind || !message || message.length > MAX_MESSAGE) return null;
      const version = oneLine(fields.get("version")).slice(0, MAX_VERSION) || "unknown";
      return {
        replyTo: email, // so that Reply goes to the person who asked
        subject: kind + " from " + email,
        text: message + "\n\n---\n" + kind + " from " + email + ". Press Reply to answer.\nVersion of the CRM: " + version + "\n",
      };
    },
  },
  // Anyone can post here and name anyone, so the wording is fixed, there is no
  // link, and nothing of the request but eight digits is in the email.
  "/reset": {
    name: "reset", maxBody: 2000, canAsk: true,
    mail: (email, fields) => {
      const code = fields.get("code") || "";
      if (!/^[0-9]{8}$/.test(code)) return null;
      return {
        subject: "Your password reset code",
        text: "Someone asked to reset the password that goes with this email address, in a CRM made with Quantico Core.\n\n" +
          "Your code: " + code.slice(0, 4) + " " + code.slice(4) + "\n\n" +
          "Type it on the page where you asked for it. It works once, for 15 minutes.\n\n" +
          "If you did not ask for this, ignore it: without the code nothing changes. Never give the code to anyone. " +
          "We never ask for it, and this email never has a link in it.\n\n" +
          "Getting these again and again? Write to " + TO + ".\n",
      };
    },
  },
};

const KINDS = Object.assign(Object.create(null), { question: "Question", feature: "Feature request" });

// cleanEmail gives the address, or "" when it is not shaped like one. Only
// plain characters pass, so nothing can break out of an email's headers.
export function cleanEmail(typed) {
  const email = (typed || "").trim().toLowerCase();
  return email.length <= MAX_EMAIL && /^[a-z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(email) ? email : "";
}

// cleanText keeps line breaks and tabs, and drops every other control character.
const cleanText = typed => (typed || "").replace(/\r\n?/g, "\n").replace(/[^\P{Cc}\n\t]/gu, "").trim();
const oneLine = typed => cleanText(typed).replace(/\s+/g, " ");

// read gives the body as text, or null once it is over max bytes. It stops
// there, whatever length the sender claimed.
async function read(request, max) {
  if (!request.body) return "";
  const decoder = new TextDecoder();
  let size = 0, text = "";
  for await (const chunk of request.body) {
    size += chunk.length;
    if (size > max) return null;
    text += decoder.decode(chunk, { stream: true });
  }
  return text + decoder.decode();
}

// visitor is the sender's internet address. One line of IPv6 holds countless
// addresses, so only the part that names the line counts.
export function visitor(request) {
  const ip = request.headers.get("CF-Connecting-IP") || "unknown";
  if (!ip.includes(":") || ip.includes(".")) return ip;
  const [head, tail = ""] = ip.split("::");
  const left = head.split(":").filter(Boolean), right = tail.split(":").filter(Boolean);
  const zeros = ip.includes("::") ? Array(8 - left.length - right.length).fill("0") : [];
  return [...left, ...zeros, ...right].slice(0, 4).join(":");
}

// allowed counts one more of a form, and says whether every limit still held.
// With no email it only says whether there is room, and counts nothing.
async function allowed(env, form, visitor, email) {
  const reset = form === "reset", most = reset ? RESET_LIMITS : LIMITS;
  const limits = [["everything", LIMITS.everything], [form + " all", most.all], [form + " visitor " + visitor, most.visitor]];
  if (email) limits.push([form + " email " + email, reset ? most.email : most.email[form]]);
  const counter = env.COUNTER.get(env.COUNTER.idFromName("today"));
  const reply = await counter.fetch("https://counter/" + (email ? "" : "look"), { method: "POST", body: JSON.stringify(limits) });
  if (!reply.ok) throw new Error("counter");
  return (await reply.json()).allowed;
}

// Counter holds the day's counts, and nothing past the end of the day.
export class Counter {
  constructor(state) { this.storage = state.storage; }

  // fetch takes [key, max] pairs. When every one is still under its max, each
  // counts one up; when any is not, none does. At /look nothing is counted.
  async fetch(request) {
    const day = Math.floor(Date.now() / DAY);
    const limits = (await request.json()).map(([key, max]) => [day + " " + key, max]);
    const counts = await this.storage.get(limits.map(([key]) => key));
    if (limits.some(([key, max]) => (counts.get(key) || 0) >= max)) return Response.json({ allowed: false });
    if (new URL(request.url).pathname === "/look") return Response.json({ allowed: true });
    await this.storage.put(Object.fromEntries(limits.map(([key]) => [key, (counts.get(key) || 0) + 1])));
    if (await this.storage.getAlarm() === null) await this.storage.setAlarm((day + 1) * DAY);
    return Response.json({ allowed: true });
  }

  async alarm() { await this.storage.deleteAll(); }
}
const DAY = 86400000;

const answer = (status, text, headers = {}) =>
  new Response(text + "\n", { status, headers: { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", ...headers } });
