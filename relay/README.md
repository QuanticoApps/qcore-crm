# Gmail sign-in relay

One small program at one fixed address, so that people can connect Gmail to their CRM without making a Google app of their own.

Google only returns a sign-in to an address registered on the Google app. Every CRM lives at a different address, so they share this one: the CRM sends the browser here, Google returns here, and the relay hands the sign-in back to the CRM that asked.

It is not switched on anywhere yet. A CRM uses a relay only when it is given one (`QCORE_GOOGLE_RELAY`, see [Gmail sync](../docs/gmail.md)).

## What it holds and what it does not

- It holds the shared Google app's client ID and secret. A CRM never gets the secret.
- It stores nothing. A sign-in passes through its memory on the way to the CRM, and is kept only there.
- It logs nothing.
- A CRM asks it again each time a sign-in needs renewing, about once an hour per mailbox. If the relay is down, new mail waits and then catches up.

## Who can use it

- A CRM on the person's own computer (`localhost`), always.
- A CRM at any other address only if that address is in `ALLOWED_ORIGINS`. Otherwise a stranger could put up a page that collects sign-ins under this app's name.
- Before Google, the relay shows a page naming the CRM the sign-in is going to. Google's answer is refused in a browser that did not see that page.

## The steps of one sign-in

1. `GET /start?return=<the CRM's /public/google/callback>&state=…&challenge=…`: the relay checks the address, shows the page, and links on to Google.
2. `GET /callback`: Google returns. The relay sends the browser to the CRM with a sealed code only the relay can open.
3. `POST /token {code, verifier}`: the CRM's server trades the sealed code for the sign-in. Only the CRM that started it knows the verifier.
4. `POST /refresh {refresh_token}`: the CRM's server renews the sign-in.

## Settings

| Name | What it is |
|---|---|
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | The shared Google app. Secrets: never in a file in git. |
| `RELAY_URL` | The relay's own address, such as `https://connect.example.com`. The Google app's redirect URI is this plus `/callback`. |
| `ALLOWED_ORIGINS` | CRM addresses that may connect, separated by commas. |
| `GOOGLE_ENDPOINT` | A stand-in for Google, for tests and local runs only. |

## Run the tests

```sh
node --test
```

They run the relay against a stand-in Google. Nothing leaves the computer.

## Run it on this computer

With no Cloudflare tool, against the stand-in Google the CRM's own checks use:

```sh
python3 ../scripts/fake_google.py 8124 &
GOOGLE_CLIENT_ID=id GOOGLE_CLIENT_SECRET=secret GOOGLE_ENDPOINT=http://127.0.0.1:8124 node dev.mjs 8787
```

Or as Cloudflare runs it: put the three settings above in a file named `.dev.vars`, then `npx wrangler dev`.

## Putting it on Cloudflare

Not done, and not to be done without the publisher: it needs their Cloudflare account, a fixed address, and a Google app whose redirect URI is that address plus `/callback`. Then `npx wrangler deploy`, and the two secrets with `npx wrangler secret put`.
