#!/usr/bin/env bash
# End to end over HTTP: set up fields and rules as docs/api.md shows, then run
# Gmail sync against the stand-in in fake_google.py. Needs go, curl, python3.
set -euo pipefail
cd "$(dirname "$0")/.."

PORT="${PORT:-8123}"
FAKE_PORT=$((PORT + 1))
LIST_PORT=$((PORT + 2))
WORK="$(mktemp -d -t crm-verify.XXXXXX)"
PIDS=()
trap 'for pid in "${PIDS[@]:-}"; do kill "$pid" 2>/dev/null || true; done; rm -rf "${WORK:?}"' EXIT

fail() { echo "FAIL: $*"; exit 1; }
json() { python3 -c 'import json,sys; v=json.load(sys.stdin)
for k in sys.argv[1].split("."): v=v[int(k)] if isinstance(v,list) else v[k]
print(v)' "$1"; }

# The Deploy on Railway button is in the README and in a guide: one address.
[ "$(grep -rhoE 'https://railway\.com/(deploy|template|new/template)/[^) ]+' README.md docs | sort -u | wc -l)" -le 1 ] ||
  fail "the README and docs/railway.md give different addresses for the Railway button"

go build -o "$WORK/server" ./cmd/qcore
python3 scripts/fake_google.py "$FAKE_PORT" &
PIDS+=($!)
# Signups for release emails go to this stand-in, never to the real list.
python3 scripts/fake_list.py "$LIST_PORT" "$WORK/list" &
PIDS+=($!)
B="http://localhost:$PORT"
serve() {
  QCORE_VERSION_ID=abc1234 QCORE_VERSION_DATE=2026-01-02T03:04:05Z QCORE_VERSION_TITLE="A change's title" \
    QCORE_GOOGLE_ENDPOINT="http://127.0.0.1:$FAKE_PORT" QCORE_RELEASE_EMAILS="http://127.0.0.1:$LIST_PORT" \
    "$WORK/server" -datadir "$WORK/data" -addr ":$PORT" -public-url "$B" -open-signup >>"$WORK/server.log" 2>&1 &
  SERVER=$!
  PIDS+=("$SERVER")
  for _ in $(seq 1 50); do curl -sf "$B/health" >/dev/null 2>&1 && break; sleep 0.1; done
  curl -sf "$B/health" >/dev/null || fail "server did not start"
}
serve
curl -sf "$B/" | grep -q '<title>CRM</title>' && echo "screens served"

SESSION=$(curl -sf "$B/v1/auth/register" -d '{"email":"sam@ourco.com","password":"correct-horse-battery-9","org_name":"Demo"}')
AUTH="Authorization: Bearer $(echo "$SESSION" | json access_token)"
ORG="$B/v1/t/$(echo "$SESSION" | json tenant_id)"
call() { curl -sf -H "$AUTH" "$@"; }
status() { curl -s -o "$WORK/body" -w '%{http_code}' -H "$AUTH" "$@"; }
call -X POST "$ORG/setup/crm" >/dev/null && echo "accounts, contacts and tasks installed"

echo "== sample rows =="
SAMPLES=$(call "$ORG/data/accounts/records?page_size=100")
[ "$(echo "$SAMPLES" | json total)" = 9 ] || fail "an empty CRM does not start with nine sample accounts"
for type in Customer Prospect Partner; do
  [ "$(echo "$SAMPLES" | grep -o "\"type\":\"$type\"" | wc -l)" -eq 3 ] || fail "not three sample accounts of type $type"
done
[ "$(call "$ORG/data/contacts/records" | json total)" = 6 ] || fail "an empty CRM does not start with six sample contacts"
[ "$(call "$ORG/data/tasks/records" | json total)" = 5 ] || fail "an empty CRM does not start with five sample tasks"
call -X POST "$ORG/setup/crm" >/dev/null
[ "$(call "$ORG/data/accounts/records" | json total)" = 9 ] || fail "setting up again added sample rows again"
echo "nine sample accounts, three of each type, six contacts and five tasks, once"
[ "$(call "$ORG/data/accounts/records?filter=industry:Legal" | json total)" = 1 ] || fail "filter on industry did not find one account"
[ "$(call "$ORG/data/accounts/records?filter=type:Partner&filter=industry:" | json total)" = 0 ] || fail "two filters did not narrow the list"
[ "$(status "$ORG/data/accounts/records?filter=nope:1")" = 400 ] || fail "a filter on an unknown field was taken"
echo "a list filters by field"

echo "== custom object, field and rule =="
call "$ORG/admin/objects" -d '{"name":"projects","label":"Project"}' >/dev/null
call "$ORG/admin/objects/c_projects/fields" -d '{"name":"budget","label":"Budget","type":"currency","min_value":0}' >/dev/null && echo "field added"
call "$ORG/admin/objects/c_projects/rules" -d '{"name":"Large projects stop","conditions":[{"field_name":"c_budget","operator":"GREATER_THAN","value":10000}],"actions":[{"type":"BLOCK_SAVE","error_message":"Too large"}]}' >/dev/null && echo "rule added"
[ "$(status "$ORG/data/c_projects/records" -d '{"name":"Small","c_budget":500}')" = 201 ] || fail "small project refused"
[ "$(status "$ORG/data/c_projects/records" -d '{"name":"Big","c_budget":50000}')" = 422 ] || fail "rule did not refuse"
grep -q 'Too large' "$WORK/body" && echo "rule refuses with its message"

echo "== rows: edit, stamps and delete =="
ROW=$(call "$ORG/data/accounts/records" -d '{"name":"Temp","created_by":"mallory"}')
ROW_ID=$(echo "$ROW" | json id)
[ "$(echo "$ROW" | json fields.created_by)" = "sam@ourco.com" ] || fail "created_by can be forged"
CREATED=$(echo "$ROW" | json fields.created_at)
EDITED=$(call -X PATCH "$ORG/data/accounts/records/$ROW_ID" -d '{"name":"Temp 2","created_at":"1970-01-01T00:00:00Z"}')
[ "$(echo "$EDITED" | json fields.created_at)" = "$CREATED" ] || fail "created_at moved"
call -X DELETE "$ORG/data/accounts/records/$ROW_ID" >/dev/null
[ "$(status "$ORG/data/accounts/records/$ROW_ID")" = 404 ] || fail "deleted row still there"
echo "edit keeps the stamps, delete deletes"

echo "== tasks =="
TASK=$(call "$ORG/data/tasks/records" -d '{"name":"Call back"}')
[ "$(echo "$TASK" | json fields.status)" = "Open" ] || fail "a new task does not start Open"
[ "$(status "$ORG/data/tasks/records" -d '{"name":"Bad","status":"Someday"}')" = 400 ] || fail "an unknown task status was taken"
echo "tasks are built in and start Open"

echo "== key and AI assistant =="
KEY=$(call "$B/v1/auth/keys" -d '{"name":"script"}' | json key)
keyed() { curl -sf -H "Authorization: Bearer $KEY" "$@"; }
keyed "$ORG/data/c_projects/records" | grep -q Small && echo "a key reads rows"
[ "$(call "$B/v1/version" | json title)" = "A change's title" ] || fail "version not shown"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$B/v1/version")" = 401 ] || fail "version shown without signing in"
echo "version shown to the owner only"

echo "== update: asked under Account, done by the checker =="
tool() { "$WORK/server" "$@" -datadir "$WORK/data"; }
[ "$(call "$B/v1/version" | json checker)" = False ] || fail "a checker is seen before one ran"
[ "$(status "$B/v1/update" -d '{"what":"update"}')" = 409 ] || fail "an update was taken with no checker to do it"
printf 'looked=yes\nnewer_id=def5678\nnewer_date=2026-02-03T04:05:06Z\nnewer_title=A newer change\n' | tool update-report
[ "$(call "$B/v1/version" | json newer.title)" = "A newer change" ] || fail "the newer version is not shown"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $KEY" "$B/v1/update" -d '{"what":"update"}')" = 403 ] || fail "a key started an update"
[ -z "$(tool update-wanted)" ] || fail "something is wanted before the owner asked"
[ "$(status "$B/v1/update" -d '{"what":"reboot"}')" = 400 ] || fail "an update request can say something else"
[ "$(call "$B/v1/update" -d '{"what":"update"}' | json asked)" = update ] || fail "the owner's press was not taken"
[ "$(tool update-wanted)" = update ] || fail "the checker is not told of the press"
printf 'result=failed\nmessage=Not updated: it did not build.\ndone=yes\n' | tool update-report
[ -z "$(tool update-wanted)" ] || fail "a finished update is still wanted"
[ "$(call "$B/v1/version" | json result.message)" = "Not updated: it did not build." ] || fail "how the update ended is not shown"
echo "the owner asks, a key cannot, the checker is told and reports back"
printf 'looked=yes\n' | tool update-report
[ "$(call "$B/v1/version" | json sure)" = True ] || fail "a look that worked does not count"
printf 'look=failed\nnewer=known\n' | tool update-report
[ "$(call "$B/v1/version" | json sure)" = False ] || fail "the newest version is claimed after a look that failed"
[ -n "$(call "$B/v1/version" | json look_failed)" ] || fail "a look that failed is not told"
echo "a look that failed is told, and nothing is claimed"
keyed "$ORG/mcp" -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_rows","arguments":{"tab":"c_projects"}}}' | grep -q Small && echo "assistant reads rows"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $KEY" "$B/v1/auth/keys")" = 403 ] || fail "a key manages keys"

echo "== release emails =="
asks() { call -X POST "$B/v1/release-emails/signed-in" | json ask; }
[ "$(asks) $(asks) $(asks) $(asks)" = "True False False True" ] || fail "not asked at the 1st and 4th sign-in only"
[ ! -e "$WORK/list" ] || fail "something was sent before Sign up was pressed"
[ "$(status "$B/v1/release-emails" -d '{"email":"not an address"}')" = 400 ] || fail "a bad address was taken"
[ "$(call "$B/v1/release-emails" -d '{"email":"news@example.com"}' | json email)" = news@example.com ] || fail "sign-up not confirmed"
[ "$(cat "$WORK/list")" = "q2_q2_email0=news%40example.com" ] || fail "the list got something other than the address: $(cat "$WORK/list")"
[ "$(asks) $(asks) $(asks)" = "False False False" ] || fail "asked again after signing up"
echo "asked every third sign-in until signed up, and only the address is sent"

echo "== password reset =="
"$WORK/server" reset-password -datadir "$WORK/data" sam@ourco.com >"$WORK/reset"
TEMP=$(sed -n 's/^Temporary password: //p' "$WORK/reset")
[ "$(status "$ORG/data/accounts/records")" = 401 ] || fail "old sign-in survived the reset"
SESSION=$(curl -sf "$B/v1/auth/login" -d "{\"email\":\"sam@ourco.com\",\"password\":\"$TEMP\"}")
AUTH="Authorization: Bearer $(echo "$SESSION" | json access_token)"
echo "reset signs in with the temporary password"

echo "== held-back routes are gone =="
for path in /mcp /v1/tenants; do
  [ "$(status "$B$path")" = 404 ] || fail "$path answers"
done
for path in sql events subscriptions snapshot keys data/communications/records; do
  [ "$(status "$ORG/$path")" = 404 ] || fail "$path answers"
done
[ "$(curl -s -o /dev/null -w '%{http_code}' "$ORG/data/accounts/records")" = 401 ] || fail "open without sign-in"
echo "nothing else answers, and nothing answers without sign-in"

echo "== Gmail =="
ADA=$(call "$ORG/data/contacts/records" -d '{"first_name":"Ada","last_name":"Lovelace","email":"ada@engines.example"}' | json id)
# No Google app yet: connecting is refused until the keys are typed in.
[ "$(status -X POST "$ORG/google/connect")" = 503 ] || fail "connected without Google keys"
call -X PUT "$ORG/google/keys" -d '{"client_id":"id","client_secret":"typed-secret"}' >/dev/null
call "$ORG/google" | grep -q '"keys":"screen"' || fail "typed keys not in use"
call "$ORG/google" | grep -q 'typed-secret' && fail "the secret came back"
echo "google keys saved from the screen"
LINK=$(call -X POST "$ORG/google/connect" | json url)
curl -sfL "$LINK" | grep -q 'sam@ourco.com is connected' && echo "gmail connected"
# The first check only bookmarks Gmail; the next one reads the new mail.
call -X POST "$ORG/google/sync" >/dev/null
call -X POST "$ORG/google/sync" >/dev/null
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'Pricing question' && echo "email on the contact"
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'From before you connected' && fail "older email came in unasked"
call "$ORG/google/skipped" | grep -q '"skipped":\[\]' && echo "nobody skipped"
call "$ORG/google/older/sam@ourco.com" -d '{"days":90}' | grep -q '"state":"running"' || fail "older email did not start"
call -X POST "$ORG/google/sync" | grep -q '"seen":2,"filed":1,"state":"done"' || fail "older email did not finish"
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'From before you connected' && echo "older email on the contact"
call "$ORG/google/older/sam@ourco.com" -d '{"days":0}' >/dev/null
call -X POST "$ORG/google/sync" | grep -q '"seen":2,"filed":0,"state":"done"' && echo "asked again, nothing filed twice"
# Off for a while: the server stops, email arrives, and the server comes back.
off_while() {
  kill "$SERVER"; wait "$SERVER" 2>/dev/null || true
  "$@"
  serve
}
arrive() { curl -sf -X POST "http://127.0.0.1:$FAKE_PORT/arrive?count=$1" -d '' >/dev/null; }
long_stop() { arrive 150; curl -sf -X POST "http://127.0.0.1:$FAKE_PORT/forget" -d '' >/dev/null; }
filed() { call "$ORG/export" | grep -o '"subject":"While you were away' | wc -l; }
caught_up() { for _ in 1 2 3; do call -X POST "$ORG/google/sync" >/dev/null; done; }
off_while arrive 150
caught_up
[ "$(filed)" = 150 ] || fail "after a short stop $(filed) of 150 emails were filed"
off_while long_stop
call -X POST "$ORG/google/sync" | grep -q '"left":[1-9]' || fail "the emails left to read are not shown"
caught_up
[ "$(filed)" = 300 ] || fail "after a long stop $(filed) of 300 emails were filed"
call "$ORG/google" | grep -q '"left":0' || fail "still catching up at the end"
echo "every email from a short stop and a long one is filed, once"
call -X DELETE "$ORG/google/sam@ourco.com" | grep -q '"deleted":true' && echo "gmail disconnected"

echo "== export =="
keyed -D "$WORK/export.head" -o "$WORK/export.json" "$ORG/export"
grep -qi 'content-disposition: attachment; filename=".*-export-.*\.json"' "$WORK/export.head" || fail "export has no file name"
python3 - "$WORK/export.json" <<'PY' || fail "export is not whole"
import json, sys
data = json.load(open(sys.argv[1]))
rows = {o["name"]: o["rows"] for o in data["objects"]}
assert any(r["fields"].get("email") == "ada@engines.example" for r in rows["contacts"]), "contact missing"
assert any(o["rules"] for o in data["objects"]), "rules missing"
assert any(e["fields"]["subject"] == "Pricing question" for e in data["emails"]), "filed email missing"
PY
grep -q -e "$KEY" -e "$TEMP" -e 'typed-secret' -e 'password_hash' -e 'refresh_token' "$WORK/export.json" && fail "a secret is in the export"
curl -sf -o "$WORK/export.form" "$ORG/export" --data-urlencode "access_token=$(echo "$SESSION" | json access_token)"
cmp -s <(grep -v exported_at "$WORK/export.json") <(grep -v exported_at "$WORK/export.form") || fail "the screen's export differs"
[ "$(curl -s -o /dev/null -w '%{http_code}' -X POST "$ORG/export")" = 401 ] || fail "export open without sign-in"
echo "export holds rows, rules and filed emails, and no secrets"

echo "== deleting erases =="
call "$ORG/admin/objects" -d '{"name":"zebras","label":"Zebra"}' >/dev/null
call "$ORG/admin/objects/tasks/fields" -d '{"name":"zebra_id","label":"Zebra","type":"link","link_entity":"c_zebras"}' >/dev/null
call "$ORG/admin/objects/accounts/fields" -d '{"name":"quagga","label":"Quagga","type":"varchar"}' >/dev/null
MARTY=$(call "$ORG/data/c_zebras/records" -d '{"name":"Marty Zebrowski"}' | json id)
[ "$(status "$ORG/data/tasks/records" -d "{\"name\":\"Feed\",\"c_zebra_id\":\"$MARTY\"}")" = 201 ] || fail "task with a link not saved: $(cat "$WORK/body")"
[ "$(status "$ORG/data/accounts/records" -d '{"name":"Stripes Ltd","c_quagga":"Quokka gold"}')" = 201 ] || fail "account with the new field not saved: $(cat "$WORK/body")"
call "$ORG/export" > "$WORK/before.json"
grep -q 'Marty Zebrowski' "$WORK/before.json" && grep -q 'Quokka gold' "$WORK/before.json" || fail "export lacks the rows to be erased"
[ "$(status -X DELETE "$ORG/admin/objects/accounts/fields/c_quagga")" = 204 ] || fail "field not deleted"
[ "$(status -X DELETE "$ORG/admin/objects/c_zebras")" = 204 ] || fail "object not deleted"
call "$ORG/export" > "$WORK/after.json"
grep -qi -e zebra -e quagga -e quokka -e "$MARTY" "$WORK/after.json" && fail "a deleted object or field is still in the export"
grep -q '"Feed"' "$WORK/after.json" || fail "the task that pointed at the deleted object is gone"
call "$ORG/admin/objects" -d '{"name":"zebras","label":"Zebra"}' >/dev/null
call "$ORG/admin/objects/accounts/fields" -d '{"name":"quagga","label":"Quagga","type":"varchar"}' >/dev/null
[ "$(call "$ORG/data/c_zebras/records" | json total)" = 0 ] || fail "an object made again is not empty"
call "$ORG/data/accounts/records?filter=name:Stripes" | grep -qi quokka && fail "a field made again shows the old value"
echo "a deleted object and a deleted field leave nothing, and start empty when made again"

echo "ALL CHECKS PASSED"
