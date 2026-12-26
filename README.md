![Quantico Core: a free CRM backend with single-button deploy, which you can modify to fit your needs](docs/quantico-core.png)

# qcore-crm

A small CRM: accounts, contacts, a task list, custom objects, your own fields and validation rules, and Gmail sync.

Free for your own business use, source visible, under the PolyForm Internal Use License 1.0.0 (see LICENSE). It is not open source: you may not distribute it.

## Install

You need [Docker](https://docs.docker.com/get-docker/).

```sh
git clone <this repository> crm && cd crm
./install.sh
```

It asks for your email, and for a web address. Leave the address empty to use the CRM on this computer only. It prints a temporary password and where to sign in.

An empty CRM starts with sample rows, so there is something to click: three accounts of each type (Customer, Prospect, Partner), contacts linked to them, and a few tasks. Edit or delete them like any row; they never come back.

Stop it with `docker compose down`; your data stays. Start it again with `./start.sh`. It holds one account.

- [Host it on a server](docs/host.md)
- [Put it on Cloudflare](docs/cloudflare.md)
- [Put it on Railway](docs/railway.md), with no server of your own
- [Connect an AI agent](docs/agents.md), local or hosted

## The screens

They work like a spreadsheet: one tab per object along the top, click a cell to edit it.

- **Account**, then **New object**, makes a custom object. It gets its own tab. **Delete** beside an object you made, in the same place, erases it for good: its tab, its rows, and the links other tabs hold to it. You type the object's name to confirm. Use **Export all data** first if you want a copy.
- Click a column heading to sort the whole list by that field, across every page. Click it again to reverse it, and a third time to go back to newest first. An arrow in the heading shows which column and which way. Text sorts whatever its capitals, numbers and dates in order, linked rows by the name shown, and rows with no value come last. The sort stays with search, filters, paging and Refresh, and the browser remembers it for each tab.
- **Filter** shows only the rows where a field has a value, for example *Industry is Legal*. Each filter in use shows next to the button; click it to remove it.
- **Columns** chooses which of the tab's fields show as columns: show another one, hide any one, drag one to another place, or delete a field you added. A hidden field that must be filled in shows again while you add a row. It also adds a related list as a column: on Accounts, **Contacts** shows from the start, and its link in each row opens the Contacts tab filtered to that account's contacts.
- **Fields** lists that tab's fields. Make a new field, change a name, make one required, set choices or limits, or delete a field you added. Deleting a field erases its values on every row for good; hiding it under **Columns** keeps them.
- **Rules** lists that tab's validation rules. A rule is checked on every save, for example *if Type is Customer, Phone must be filled in*.
- **Account** changes your password, makes keys for programs, shows the address for AI assistants, and updates the CRM when a newer version is on GitHub.
- **Account**, then **Export all data**, downloads one JSON file with everything in the CRM: every object with its fields, rules and rows, and the emails filed on them. Passwords, keys and the Gmail connection are never in it. A program can fetch the same file with a key: `GET /v1/t/<your CRM>/export`.

## Forgot your password?

On the computer that runs the CRM, in this folder:

```sh
./reset-password.sh you@example.com
```

It prints a temporary password and signs you out everywhere. Sign in with it, then change it under **Account**. There is no reset by email. Without Docker, run `qcore reset-password -datadir <dir> you@example.com`.

Keys keep working after a reset. Remove them under **Account** if someone else may have had your password.

## Set it up with the API

The same setup can be scripted. Sign in, keep the token, and call the API:

```sh
B=http://localhost:8080
SESSION=$(curl -s $B/v1/auth/login -d '{"email":"you@example.com","password":"your password"}')
TOKEN=$(echo "$SESSION" | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')
ORG=$B/v1/t/$(echo "$SESSION" | python3 -c 'import json,sys; print(json.load(sys.stdin)["tenant_id"])')
AUTH="Authorization: Bearer $TOKEN"

# a custom object. Names you make start with "c_": this one comes back as c_projects
# (cProject and c_projects are taken as the same name), and built-in names never do.
# Custom names made before this rule are renamed the same way the next time the CRM is set up:
# opportunities becomes c_opportunities, with its rows, links and rules. The old address then answers 404.
curl -s -H "$AUTH" $ORG/admin/objects -d '{"name":"projects","label":"Project"}'

# a field on it
curl -s -H "$AUTH" $ORG/admin/objects/c_projects/fields \
  -d '{"name":"budget","label":"Budget","type":"currency","min_value":0}'

# a validation rule
curl -s -H "$AUTH" $ORG/admin/objects/c_projects/rules -d '{
  "name": "Large projects need a name",
  "conditions": [{"field_name":"c_budget","operator":"GREATER_THAN","value":10000}],
  "actions": [{"type":"REQUIRE_VALUE","fields":["name"],"error_message":"Name it"}]
}'

# a row
curl -s -H "$AUTH" $ORG/data/c_projects/records -d '{"name":"Refit","c_budget":500}'
```

A sign-in token lasts while you keep using it: 30 minutes idle, 24 hours at most. For anything that runs on its own, use a key.

## Keys for programs

Under **Account**, choose **+ New key**. The key is shown once. Use it in place of the sign-in token:

```sh
curl -s -H "Authorization: Bearer $KEY" $ORG/data/contacts/records
```

A key lasts until you remove it. It can read, change and delete your data and set-up, but cannot change your password or make other keys. Treat it like a password.

## AI assistants

See [Connect an AI agent](docs/agents.md). You need a key and the address shown under **Account**; `./keygen.sh you@example.com` makes a key from the command line.

Paths below start with `/v1/t/{organisation}`.

| Do | Call |
|---|---|
| Objects | `GET /metadata/objects`, `POST /admin/objects`, `DELETE /admin/objects/{object}` |
| Fields | `GET /metadata/objects/{object}/fields`, `POST /admin/objects/{object}/fields`, `PATCH` or `DELETE .../fields/{field}` |
| Rules | `GET` or `POST /admin/objects/{object}/rules`, `PATCH` or `DELETE .../rules/{id}` |
| Rows | `GET` or `POST /data/{object}/records`, `GET`, `PATCH` or `DELETE .../records/{id}` |
| A row's emails | `GET /data/{object}/records/{id}/emails` |
| Skipped by sync | `GET /google/skipped`, `POST /google/skipped/{email}/add`, `DELETE /google/skipped/{email}` |
| AI assistants | `POST /mcp` |

`{object}` is `accounts`, `contacts`, `tasks` or the name of a custom object.

**Sort rows:** add `?sort_by=field&sort_dir=asc` (or `desc`) to `GET /data/{object}/records`. Any field of the object works, and so do `id`, `created_at`, `updated_at`, `created_by` and `updated_by`. The whole list is sorted before it is cut into pages. Text ignores capitals, a link sorts by the linked row's name, and rows with no value come last either way. Without it, or with a field the object does not have, the newest rows come first.

**Filter rows:** add `?filter=field:value` to `GET /data/{object}/records`, as many times as you like; a row must pass them all. Text matches when it contains the value, whatever the case. Choices, links (give the linked row's id), dates, numbers, `true`/`false` and `id` must equal it. An empty value (`?filter=phone:`) finds the rows without one.

**Field types:** `varchar`, `text`, `int`, `float`, `currency`, `bool`, `date`, `datetime`, `email`, `phone`, `url`, `enum` (with `options`), `link` (with `link_entity`).

**Field settings:** `is_required`, `default_value`, `options`, `min_value`, `max_value`, `max_length`, `pattern`.

**Rules:** `conditions` compare a field with `EQUALS`, `NOT_EQUALS`, `IN`, `NOT_IN` (these two take `values`), `IS_EMPTY`, `IS_NOT_EMPTY`, `GREATER_THAN`, `LESS_THAN`, `GREATER_EQUAL`, `LESS_EQUAL`, `CHANGED`, `CHANGED_TO`, `CHANGED_FROM`, `IS_TRUE`, `IS_FALSE`, `CONTAINS`, `STARTS_WITH` or `ENDS_WITH`. Join them with `condition_logic` `AND` or `OR`; no conditions means always. `actions` are `REQUIRE_VALUE`, `BLOCK_SAVE`, `LOCK_FIELDS` or `ENFORCE_VALUE` (with `field_name` and `value`). Turn one off with `"enabled": false`.

## Gmail sync

Sync is off until you give the CRM your own Google app. The **Gmail** tab walks you through it and shows the exact redirect URI for your copy. In the [Google Cloud console](https://console.cloud.google.com/):

1. Create a project and turn on the **Gmail API**.
2. Set up the OAuth consent screen for External users and publish it, so its status is **In production**. Left in Testing, Google drops the mailbox after 7 days.
3. Create an **OAuth client ID** of type *Web application* with the redirect URI `http://localhost:8080/public/google/callback`.
4. Paste the client ID and secret into the **Gmail** tab and press **Save keys**. Nothing needs a restart.
5. Press **Connect Gmail** and sign in to Google with your own email. Google warns that it has not checked the app: it is yours, so choose to continue.

The keys are kept in the CRM's data folder, beside the mailbox's own sign-in, and the secret is never shown again. **Change keys** on the Gmail tab replaces them.

**With a sign-in relay.** If the publisher of this CRM runs a sign-in relay, you need no Google app of your own. Put its address in `.env` as `QCORE_GOOGLE_RELAY=https://…` and run `./start.sh` again. The **Gmail** tab then shows **Connect with Google**: it names your CRM on a page, takes you to Google to sign in with your own email, and comes back connected. The relay holds the shared Google app's secret; your CRM never does, and your mailbox's sign-in is kept only on your CRM. Your CRM asks the relay to renew it about once an hour, so if the relay is down, new mail waits and then catches up. A CRM on your own computer can use a relay as it is; a CRM at a web address must first be listed by the relay's publisher. Keys of your own, typed in or in `.env`, still work and win over the relay. A mailbox keeps the way it was connected: one connected through the relay stays on the relay after you add keys, and one connected with keys stays on those keys. If that way is taken away, the tab asks you to connect the mailbox again. The relay itself is in `relay/`; no relay is running yet.

You can instead put the keys in `.env` (made by `./install.sh`) and run `./start.sh` again. Keys in `.env` win, and the tab then has no key boxes.

What it does:

- Only reads Gmail. It never sends or changes mail.
- Copies new mail only, checked every five minutes.
- If the CRM was off, asleep or updating, it reads the mail that arrived meanwhile when it comes back, however long it was off, at about 3,600 emails an hour. After a stop of about a week or more, the **Gmail** tab says when the sync stopped and how many emails it has read since.
- Older mail comes in only when you ask: on the **Gmail** tab choose how far back (30 days, 90 days, a year, everything) and press **Bring in older email**. It works in the background at about 7,000 emails an hour, so a large mailbox takes hours; the tab shows how far it has got and has a **Stop** button. It keeps only mail with people already in the CRM, never adds people, and never files an email twice.
- Files mail on contacts you already have. Mail matching nobody is not stored.
- Keeps the subject and a 200-character preview. Full text is opt-in per mailbox.
- Disconnecting stops the sync but does not erase what was copied.
- If one of your rules refuses a person or company the sync wants to add, the **Gmail** tab lists them under **Not added** with the reason. Change the rule and press **Add**, or press **Dismiss**.

The sync rules are ported from open-crm; see THIRD_PARTY_NOTICES.md.

## What it does not do

- One account: there is no way to invite a teammate.
- No password reset by email.
- No import or export and no webhooks.

## Run the tests

```sh
go test ./...
scripts/verify.sh
```
