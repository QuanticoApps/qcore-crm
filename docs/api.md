# Use the API

## Set it up with the API

What you do on [the screens](screens.md) can be scripted. Sign in, keep the token, and call the API:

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

Under **Setup > Keys and AI assistants**, choose **+ New key**. The key is shown once. Use it in place of the sign-in token:

```sh
curl -s -H "Authorization: Bearer $KEY" $ORG/data/contacts/records
```

A key lasts until you remove it. It can read, change and delete your data and set-up, but cannot change your password or make other keys. Treat it like a password.

## AI assistants

See [Connect an AI agent](agents.md). You need a key and the address shown under **Setup**; `./keygen.sh you@example.com` makes a key from the command line.

## The calls

Paths below start with `/v1/t/{organisation}`.

| Do | Call |
|---|---|
| Objects | `GET /metadata/objects`, `POST /admin/objects`, `DELETE /admin/objects/{object}` |
| Fields | `GET /metadata/objects/{object}/fields`, `POST /admin/objects/{object}/fields`, `PATCH` or `DELETE .../fields/{field}` |
| Rules | `GET` or `POST /admin/objects/{object}/rules`, `PATCH` or `DELETE .../rules/{id}` |
| Rows | `GET` or `POST /data/{object}/records`, `GET`, `PATCH` or `DELETE .../records/{id}` |
| A row's emails | `GET /data/{object}/records/{id}/emails` |
| Unfiled emails | `GET /emails/unfiled`, `DELETE /emails/unfiled/{id}`, `DELETE /emails/unfiled` (all of them) |
| Put an email on a contact or account | `POST /emails/{id}/attach` |
| Which emails a mailbox brings in | `PATCH /google/{mailbox}` with `{"keep_unmatched":true}` or `false` |
| Skipped by sync | `GET /google/skipped`, `POST /google/skipped/{email}/add`, `DELETE /google/skipped/{email}` |
| AI assistants | `POST /mcp` |

`{object}` is `accounts`, `contacts`, `tasks` or the name of a custom object.

**Sort rows:** add `?sort_by=field&sort_dir=asc` (or `desc`) to `GET /data/{object}/records`. Any field of the object works, and so do `id`, `created_at`, `updated_at`, `created_by` and `updated_by`. The whole list is sorted before it is cut into pages. Text ignores capitals, a link sorts by the linked row's name, and rows with no value come last either way. Without it, or with a field the object does not have, the newest rows come first.

**Filter rows:** add `?filter=field:value` to `GET /data/{object}/records`, as many times as you like; a row must pass them all. Text matches when it contains the value, whatever the case. Choices, links (give the linked row's id), dates, numbers, `true`/`false` and `id` must equal it. For a `datetime`, a day (`?filter=due_date:2026-12-31`) finds every row on that day, with a time or without, and a time finds that moment. An empty value (`?filter=phone:`) finds the rows without one. `?not=field:value` leaves out the rows that filter would find: `?not=type:Email` on tasks lists everything but the emails. `?on=<id>` keeps the rows linked to that contact or account, including an email on several contacts whose `contact_id` names another one.

**Emails:** from version 12 every email is a row on `tasks` with `type` `Email`, so a program that lists tasks now gets the emails too: add `?not=type:Email` to leave them out, or `?filter=type:Email` for the emails alone. The subject is its `name`, and the preview, or the full text if the mailbox keeps it, its `description`. `email_from` and `email_to` (addresses with commas between) are read-only. It comes in `Completed`, with `completed_at` the time it was sent; `email_at` keeps that time if someone opens it again. `contact_id` is the first contact it matched and `resolved_contact_ids` lists them all. Setting `contact_id` or `account_id` moves the email. Its `type` cannot be changed, and deleting the row erases the email. Rules and required fields on tasks do not hold back an email that comes in, or one being attached; they do hold when its row is saved with `PATCH`. The email calls above answer in the form they always had, and an email's `id` there is its task's `id`. The update turned the emails already here into tasks with the ids they had.

**Export:** `GET /export` gives a file with `"format":"crm-export/2"`. Up to version 11 the emails were in a list of their own, `emails`; they are now rows of `tasks`.

**Unfiled emails** are with people who match no contact or account; a mailbox brings them in only when [told to](gmail.md#which-emails-come-in). `GET /emails/unfiled` gives them newest first and takes `?search=`, `?page=` and `?page_size=` (up to 100). `person` is the outside address, and `same_person` counts that person's unfiled emails. To file one:

```sh
curl -s -H "$AUTH" $ORG/emails/$EMAIL_ID/attach -d '{"contact_id":"cont…","same_person":true}'
```

Give `contact_id`, `account_id` or both; a contact alone brings its own account. `same_person` also files that person's other unfiled emails. The answer says how many were `attached`. The same call moves an email that is already filed: it leaves the contact and account it was on. Adding a contact with the person's address files all their unfiled email by itself. Deleting an unfiled email erases it from the CRM for good.

**Field types:** `varchar`, `text`, `int`, `float`, `currency`, `bool`, `date`, `datetime`, `email`, `phone`, `url`, `enum` (with `options`), `link` (with `link_entity`).

**Times:** `created_at`, `updated_at` and the other times the API and the export give are in UTC (`2026-12-23T19:14:00Z`), whatever time zone is chosen under **Setup**. That choice changes the screens only. A `date` is a day with no zone (`2026-12-31`). A `datetime` is either a time that names its zone, with `Z` or an offset such as `-05:00` (`2026-12-31T22:00:00Z`), or a day alone (`2026-12-31`) when it has no time. You get back the form that was saved, so a program that reads one must expect both.

**Due dates:** a task's `due_date` was a `date` up to version 8 and is a `datetime` from version 9. Days sent and stored before stay as they are. The type changes when the screens are first opened after the update.

**Tasks:** from version 11 a task has a `type`, `Email`, `Event` or `Task` (the default), and its `status` is `Open` (the default) or `Completed`, beside any choices the owner added. Moving a task to `Completed` sets `completed_at` to that moment; any other status clears it. It is read-only: sending another value is refused. The update changed earlier tasks: `Done` became `Completed`, with no `completed_at` as the time was never kept, and `In Progress` became `Open`. Sending either old word is now refused with 400. Rules that name `Done` name `Completed` now. A rule that names `In Progress` is turned off, and its name says so, because it would otherwise hold for every open task.

**Whose day:** sorting and filtering by a `datetime` count days in UTC. Add `&zone=America/New_York` to count them in another zone. A day with no time comes before the times of that day.

**Field settings:** `is_required`, `default_value`, `options`, `min_value`, `max_value`, `max_length`, `pattern`.

**Rules:** `conditions` compare a field with `EQUALS`, `NOT_EQUALS`, `IN`, `NOT_IN` (these two take `values`), `IS_EMPTY`, `IS_NOT_EMPTY`, `GREATER_THAN`, `LESS_THAN`, `GREATER_EQUAL`, `LESS_EQUAL`, `CHANGED`, `CHANGED_TO`, `CHANGED_FROM`, `IS_TRUE`, `IS_FALSE`, `CONTAINS`, `STARTS_WITH` or `ENDS_WITH`. Join them with `condition_logic` `AND` or `OR`; no conditions means always. `actions` are `REQUIRE_VALUE`, `BLOCK_SAVE`, `LOCK_FIELDS` or `ENFORCE_VALUE` (with `field_name` and `value`). A day alone as the value for a `datetime` holds for any time on that day, counted in UTC or in the `zone` beside the value. Turn one off with `"enabled": false`.
