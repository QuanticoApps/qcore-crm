#!/usr/bin/env bash
# End to end over HTTP: set up fields and rules as docs/api.md shows, then run
# Gmail sync against the stand-in in fake_google.py. Needs go, curl, python3.
set -euo pipefail
cd "$(dirname "$0")/.."

PORT="${PORT:-8123}"
FAKE_PORT=$((PORT + 1))
LIST_PORT=$((PORT + 2))
OTHER_PORT=$((PORT + 3))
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

# The panel behind the button at the top right is called Setup, everywhere a person is sent there.
! grep -rnE '\*\*Account( >|\*\*)|under Account\b' README.md docs cmd internal web ./*.sh || fail "the lines above call Setup by its old name"

scripts/check-version.sh

go build -o "$WORK/server" ./cmd/qcore
python3 scripts/fake_google.py "$FAKE_PORT" &
PIDS+=($!)
# Signups, questions and reset codes go to this stand-in, never to the makers.
python3 scripts/fake_list.py "$LIST_PORT" "$WORK/list" &
PIDS+=($!)
B="http://localhost:$PORT"
serve() {
  QCORE_VERSION_ID=abc1234 QCORE_VERSION_DATE=2026-01-02T03:04:05Z QCORE_VERSION_TITLE="A change's title" \
    QCORE_GOOGLE_ENDPOINT="http://127.0.0.1:$FAKE_PORT" QCORE_RELEASE_EMAILS="http://127.0.0.1:$LIST_PORT" \
    QCORE_QUESTIONS="http://127.0.0.1:$LIST_PORT/question" QCORE_RESET_EMAILS="http://127.0.0.1:$LIST_PORT/reset" \
    "$WORK/server" -datadir "$WORK/data" -addr ":$PORT" -public-url "$B" -open-signup >>"$WORK/server.log" 2>&1 &
  SERVER=$!
  PIDS+=("$SERVER")
  for _ in $(seq 1 50); do curl -sf "$B/health" >/dev/null 2>&1 && break; sleep 0.1; done
  curl -sf "$B/health" >/dev/null || fail "server did not start"
}
serve
# Kept in a file: grep -q stops reading at a match, and curl calls that a failure on a page this long.
curl -sf -o "$WORK/page" "$B/" || fail "the screens are not served"
grep -q '<title>CRM</title>' "$WORK/page" && echo "screens served"
grep -q 'id="accountbtn">Setup<' "$WORK/page" || fail "the button at the top right does not say Setup"

# The tab icon: the file itself, to a visitor who has not signed in, and named by the screens.
curl -sf -D "$WORK/icon.head" -o "$WORK/icon" "$B/favicon.ico" && cmp -s web/favicon.ico "$WORK/icon" ||
  fail "/favicon.ico does not answer with the bytes of web/favicon.ico"
grep -qi '^content-type: image/x-icon' "$WORK/icon.head" && grep -qi '^cache-control: public, max-age=86400' "$WORK/icon.head" ||
  fail "/favicon.ico is not sent as an icon the browser may keep"
grep -q '<link rel="icon" href="/favicon.ico">' "$WORK/page" || fail "the screens do not name their icon"
echo "the tab icon is served without signing in"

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
[ "$(echo "$TASK" | json fields.type)" = "Task" ] || fail "a new task is not of type Task"
[ "$(status "$ORG/data/tasks/records" -d '{"name":"Old word","status":"Done"}')" = 400 ] || fail "the old status Done was taken"
TASK_ID=$(echo "$TASK" | json id)
call -X PATCH "$ORG/data/tasks/records/$TASK_ID" -d '{"status":"Completed"}' | grep -q '"completed_at":"20' || fail "completing a task stamps no time"
[ "$(status -X PATCH "$ORG/data/tasks/records/$TASK_ID" -d '{"completed_at":"2020-01-01T00:00:00Z"}')" = 400 ] || fail "the completed time can be typed over"
call -X PATCH "$ORG/data/tasks/records/$TASK_ID" -d '{"status":"Open"}' | grep -q completed_at && fail "an open task keeps a completed time"
echo "tasks are built in, start as an Open Task, and are stamped when completed"
[ "$(call "$ORG/data/tasks/records" -d '{"name":"By noon","due_date":"2030-01-31T17:00:00Z"}' | json fields.due_date)" = "2030-01-31T17:00:00Z" ] || fail "a due date does not take a time"
[ "$(call "$ORG/data/tasks/records" -d '{"name":"That day","due_date":"2030-01-31"}' | json fields.due_date)" = "2030-01-31" ] || fail "a due date sent as a day does not stay one"
[ "$(call "$ORG/data/tasks/records?filter=due_date:2030-01-31" | json total)" = 2 ] || fail "a day does not find its tasks with and without a time"
echo "a due date is a day, or a day and a time"

echo "== key and AI assistant =="
KEY=$(call "$B/v1/auth/keys" -d '{"name":"script"}' | json key)
keyed() { curl -sf -H "Authorization: Bearer $KEY" "$@"; }
keyed "$ORG/data/c_projects/records" | grep -q Small && echo "a key reads rows"
[ "$(call "$B/v1/version" | json title)" = "A change's title" ] || fail "version not shown"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$B/v1/version")" = 401 ] || fail "version shown without signing in"
NUMBER=$(sed -n '1s/ .*//p' internal/modules/version/versions.txt)
[ "$(call "$B/v1/version" | json number)" = "$NUMBER" ] || fail "the version number is not $NUMBER"
echo "version shown to the owner only"

echo "== time zone =="
[ "$(call "$B/v1/auth/me" | json time_zone)" = America/New_York ] || fail "the time zone does not start as Eastern"
SEEN=$(call "$ORG/data/accounts/records?sort_by=name" | json records.0.fields.created_at)
[ "$(call "$B/v1/auth/time-zone" -d '{"zone":"America/Los_Angeles"}' | json zone)" = America/Los_Angeles ] || fail "time zone not saved"
[ "$(status "$B/v1/auth/time-zone" -d '{"zone":"Mars/Olympus"}')" = 400 ] || fail "a time zone that is not offered was taken"
[ "$(call "$ORG/data/accounts/records?sort_by=name" | json records.0.fields.created_at)" = "$SEEN" ] || fail "the time zone changed a time the API gives"
case "$SEEN" in *Z) ;; *) fail "a time the API gives is not in UTC: $SEEN" ;; esac
echo "a time zone is chosen, and the API still answers in UTC"

echo "== update: asked under Setup, done by the checker =="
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
printf 'looked=yes\nnewer=known\nlatest_id=fed9876\nlatest_title=The newest\n' | tool update-report
[ "$(call "$B/v1/version" | json sure) $(call "$B/v1/version" | json latest.title)" = "False The newest" ] || fail "a copy with changes of its own is called the newest"
echo "a copy with changes of its own does not claim to be the newest"
[ "$(call "$B/v1/version" | json auto)" = False ] || fail "the CRM updates itself before the owner said so"
printf 'looked=yes\nnewer_id=aaa1111\n' | tool update-report
[ -z "$(tool update-wanted)" ] || fail "an update was asked for with the switch off"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $KEY" "$B/v1/update/auto" -d '{"on":true}')" = 403 ] || fail "a key turned the switch on"
[ "$(call "$B/v1/update/auto" -d '{"on":true}' | json auto)" = True ] || fail "the switch does not turn on"
[ "$(call "$B/v1/version" | json asked)" = update ] || fail "the switch does not take the version already waiting"
printf 'newer=known\nnewer_id=aaa1111\n' | tool update-report
[ "$(tool update-wanted)" = update ] || fail "the CRM does not update itself with the switch on"
printf 'result=failed\nmessage=Not updated.\nnewer=known\nnewer_id=aaa1111\ndone=yes\n' | tool update-report
printf 'looked=yes\nnewer_id=aaa1111\n' | tool update-report
[ -z "$(tool update-wanted)" ] || fail "a version that failed is tried again by itself"
printf 'looked=yes\nnewer_id=bbb2222\n' | tool update-report
[ "$(tool update-wanted)" = update ] || fail "the next version is not tried"
printf 'result=ok\nmessage=Updated.\nnewer=known\ndone=yes\n' | tool update-report
[ "$(call "$B/v1/update/auto" -d '{"on":false}' | json auto)" = False ] || fail "the switch does not turn off"
echo "the CRM updates itself only when the owner says so, and tries each version once"
keyed "$ORG/mcp" -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_rows","arguments":{"tab":"c_projects"}}}' | grep -q Small && echo "assistant reads rows"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $KEY" "$B/v1/auth/keys")" = 403 ] || fail "a key manages keys"

echo "== release emails =="
asks() { call -X POST "$B/v1/release-emails/signed-in" | json ask; }
[ "$(asks) $(asks) $(asks) $(asks)" = "True False False True" ] || fail "not asked at the 1st and 4th sign-in only"
[ ! -e "$WORK/list" ] || fail "something was sent before Sign up was pressed"
[ "$(status "$B/v1/release-emails" -d '{"email":"not an address"}')" = 400 ] || fail "a bad address was taken"
[ "$(call "$B/v1/release-emails" -d '{"email":"news@example.com"}' | json email)" = news@example.com ] || fail "sign-up not confirmed"
[ "$(cat "$WORK/list")" = "email=news%40example.com" ] || fail "the list got something other than the address: $(cat "$WORK/list")"
[ "$(asks) $(asks) $(asks)" = "False False False" ] || fail "asked again after signing up"
echo "asked every third sign-in until signed up, and only the address is sent"
# How a copy starts with the setting left out, at off, and empty. It only reads:
# with the setting left out, a signup here would reach the makers.
starts() {
  "$@" "$WORK/server" -datadir "$WORK/other" -addr ":$OTHER_PORT" -open-signup >>"$WORK/server.log" 2>&1 &
  OTHER=$!
  PIDS+=("$OTHER")
  for _ in $(seq 1 50); do curl -sf "http://localhost:$OTHER_PORT/health" >/dev/null 2>&1 && break; sleep 0.1; done
  [ -n "${OTHER_AUTH:-}" ] || OTHER_AUTH="Authorization: Bearer $(curl -sf "http://localhost:$OTHER_PORT/v1/auth/register" \
    -d '{"email":"sam@ourco.com","password":"correct-horse-battery-9","org_name":"Other"}' | json access_token)"
  RELEASES=$(curl -sf -H "$OTHER_AUTH" "http://localhost:$OTHER_PORT/v1/release-emails" | json on)
  QUESTIONS=$(curl -sf -H "$OTHER_AUTH" "http://localhost:$OTHER_PORT/v1/questions" | json on)
  RESETS=$(curl -sf "http://localhost:$OTHER_PORT/v1/auth/forgot" | json on)
  kill "$OTHER"; wait "$OTHER" 2>/dev/null || true
}
starts env -u QCORE_RELEASE_EMAILS -u QCORE_QUESTIONS -u QCORE_RESET_EMAILS
[ "$RELEASES" = True ] || fail "release emails are off with no setting"
[ "$QUESTIONS" = True ] || fail "questions are off with no setting"
[ "$RESETS" = True ] || fail "reset emails are off with no setting"
for setting in off ""; do
  starts env QCORE_RELEASE_EMAILS="$setting" QCORE_QUESTIONS="$setting" QCORE_RESET_EMAILS="$setting"
  [ "$RELEASES" = False ] || fail "release emails are on with the setting at '$setting'"
  [ "$QUESTIONS" = False ] || fail "questions are on with the setting at '$setting'"
  [ "$RESETS" = False ] || fail "reset emails are on with the setting at '$setting'"
done
echo "on unless the setting is off or empty"

echo "== questions to the makers =="
question() { status "$B/v1/questions" -d "{\"kind\":\"$1\",\"message\":\"$2\",\"email\":\"$3\",\"version\":\"abc1234\"}"; }
SENT=$(wc -l <"$WORK/list")
[ "$(question question "" ada@example.com) $(question question Hi nobody) $(question spam Hi ada@example.com)" = "400 400 400" ] || fail "a question that is not filled in was taken"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $KEY" "$B/v1/questions" -d '{"kind":"question","message":"Hi","email":"ada@example.com"}')" = 403 ] || fail "a key sent a question"
[ "$(wc -l <"$WORK/list")" = "$SENT" ] || fail "a refused question was sent"
[ "$(question feature "Dark mode" Ada@Example.com)" = 200 ] || fail "a question was refused: $(cat "$WORK/body")"
[ "$(tail -n 1 "$WORK/list")" = "email=ada%40example.com&kind=feature&message=Dark+mode&version=abc1234" ] || fail "something else was sent: $(tail -n 1 "$WORK/list")"
echo "a question is sent with the reply email and the version, and nothing else"

echo "== collector =="
HOST=$(sed -n 's|^const URL = "https://\(.*\)"$|\1|p' internal/collector/collector.go)
[ -n "$HOST" ] && grep -q "pattern = \"$HOST\", custom_domain = true" collector/wrangler.toml ||
  fail "the CRM and the collector name different addresses"
if command -v node >/dev/null; then
  (cd collector && node --test >"$WORK/collector.log" 2>&1) || { cat "$WORK/collector.log"; fail "the collector's tests"; }
  echo "the collector's tests pass"
else
  echo "SKIPPED: the collector's tests need node; run them with: cd collector && node --test"
fi

echo "== password reset =="
"$WORK/server" reset-password -datadir "$WORK/data" sam@ourco.com >"$WORK/reset"
TEMP=$(sed -n 's/^Temporary password: //p' "$WORK/reset")
[ "$(status "$ORG/data/accounts/records")" = 401 ] || fail "old sign-in survived the reset"
SESSION=$(curl -sf "$B/v1/auth/login" -d "{\"email\":\"sam@ourco.com\",\"password\":\"$TEMP\"}")
AUTH="Authorization: Bearer $(echo "$SESSION" | json access_token)"
echo "reset signs in with the temporary password"
forgot() { curl -sf "$B/v1/auth/forgot" -d "{\"email\":\"$1\"}" | json request; }
SENT=$(wc -l <"$WORK/list")
forgot nobody@example.com >/dev/null || fail "an address with no account is answered differently"
REQUEST=$(forgot Sam@OurCo.com)
for _ in $(seq 1 50); do [ "$(wc -l <"$WORK/list")" -gt "$SENT" ] && break; sleep 0.1; done
[ "$(wc -l <"$WORK/list")" = $((SENT + 1)) ] || fail "not one code sent for two addresses, one with an account"
CODE=$(tail -n 1 "$WORK/list" | sed -nE 's/^code=([0-9]{8})&email=sam%40ourco\.com$/\1/p')
[ -n "$CODE" ] || fail "something other than the address and a code was sent: $(tail -n 1 "$WORK/list")"
use() { curl -s -o "$WORK/body" -w '%{http_code}' "$B/v1/auth/reset" -d "{\"request\":\"$1\",\"code\":\"$2\",\"new_password\":\"correct-horse-battery-10\"}"; }
[ "$(use "$(forgot nobody@example.com)" "$CODE")" = 400 ] || fail "a code worked away from the page that asked for it"
[ "$(use "$REQUEST" "$CODE")" = 200 ] || fail "the code was refused: $(cat "$WORK/body")"
SESSION=$(cat "$WORK/body")
[ "$(status "$ORG/data/accounts/records")" = 401 ] || fail "old sign-in survived the emailed code"
AUTH="Authorization: Bearer $(echo "$SESSION" | json access_token)"
[ "$(status "$ORG/data/accounts/records")" = 200 ] || fail "the code did not sign in"
[ "$(use "$REQUEST" "$CODE")" = 400 ] || fail "a code worked twice"
echo "an emailed code sets a new password, once"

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
call "$ORG/google" | grep -q '"keep_unmatched":false' || fail "a new mailbox keeps email that matches nobody"
call -X PATCH "$ORG/google/sam@ourco.com" -d '{"keep_unmatched":true}' | grep -q '"keep_unmatched":true' || fail "the choice is not saved"
call -X POST "$ORG/google/sync" >/dev/null
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'Pricing question' && echo "email on the contact"
call "$ORG/data/tasks/records?filter=type:Email&filter=contact_id:$ADA" > "$WORK/email"
[ "$(json records.0.fields.name <"$WORK/email")" = "Pricing question" ] || fail "an email is not a task of type Email on its contact"
# What pressing Emails on a contact lists.
[ "$(call "$ORG/data/tasks/records?filter=type:Email&on=$ADA" | json records.0.fields.name)" = "Pricing question" ] ||
  fail "a contact's email list does not have their email"
[ "$(json records.0.fields.status <"$WORK/email") $(json records.0.fields.completed_at <"$WORK/email")" = "Completed 2026-12-11T14:40:00Z" ] ||
  fail "an email does not come in completed at its own time: $(cat "$WORK/email")"
call "$ORG/data/tasks/records?not=type:Email" | grep -q 'Pricing question' && fail "emails are not left out when asked"
echo "each email is a task, completed at its own time"
# The one to Grace, who is nobody's contact, waits; an assistant files it on Ada, and a contact with her address takes it.
MAIL=$(keyed "$ORG/emails/unfiled" | json emails.0.id)
[ "$(keyed "$ORG/emails/unfiled?search=following" | json emails.0.person)" = grace@navy.example ] || fail "email that matches nobody is not under Unfiled"
use_tool() { keyed "$ORG/mcp" -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2}}"; }
use_tool list_unfiled_emails '{}' | grep -q 'Following up' || fail "an assistant does not see unfiled email"
use_tool attach_email "{\"id\":\"$MAIL\",\"to\":{\"contact_id\":\"$ADA\"}}" | grep -q 'attached\\":1' || fail "an assistant cannot attach an email"
[ "$(call "$ORG/emails/unfiled" | json total)" = 0 ] || fail "an attached email is still unfiled"
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'Following up' || fail "the attached email is not on the contact"
GRACE=$(call "$ORG/data/contacts/records" -d '{"last_name":"Hopper","email":"other@navy.example"}' | json id)
call "$ORG/emails/$MAIL/attach" -d "{\"contact_id\":\"$GRACE\"}" >/dev/null
call "$ORG/data/contacts/records/$ADA/emails" | grep -q 'Following up' && fail "a moved email is still on the first contact"
call "$ORG/data/contacts/records/$GRACE/emails" | grep -q 'Following up' || fail "a moved email is not on the second contact"
[ "$(status -X DELETE "$ORG/emails/unfiled/$MAIL")" = 404 ] || fail "a filed email can be erased as unfiled"
echo "email that matches nobody waits under Unfiled, is attached by an assistant, and can be moved"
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
filed() { call "$ORG/export" | grep -o '"name":"While you were away' | wc -l; }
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
mail = [r["fields"] for r in rows["tasks"] if r["fields"]["type"] == "Email"]
assert any(m["name"] == "Pricing question" and m["email_from"] == "ada@engines.example" for m in mail), "filed email missing"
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

echo "== updates on Railway =="
RAIL_PORT=$((PORT + 4)); FAKE_RAIL=$((PORT + 5)); RB="http://localhost:$RAIL_PORT"; R="$WORK/railway"
mkdir -p "$R/data"
python3 scripts/fake_railway.py "$FAKE_RAIL" "$R" &
PIDS+=($!)
# Two programs, as Railway would build them: the older one and the newer one.
for build in 1 2; do
  go build -ldflags "-X github.com/fastcrm/qcore/internal/modules/version.tree=tree$build" -o "$R/server$build" ./cmd/qcore
done
OLDER='{"sha":"1111111111111111111111111111111111111111","commit":{"message":"The older version","committer":{"date":"2026-01-02T03:04:05Z"},"tree":{"sha":"tree1"}}}'
NEWER='{"sha":"2222222222222222222222222222222222222222","commit":{"message":"The newer version","committer":{"date":"2026-02-03T04:05:06Z"},"tree":{"sha":"tree2"}}}'
# on_railway starts program 1 or 2 with what Railway puts in the environment, and any settings after it.
RAIL_SERVER=""
on_railway() {
  local build=$1; shift
  [ -z "$RAIL_SERVER" ] || { kill "$RAIL_SERVER"; wait "$RAIL_SERVER" 2>/dev/null || true; }
  env RAILWAY_PROJECT_ID=p1 RAILWAY_SERVICE_ID=s1 RAILWAY_ENVIRONMENT_ID=e1 RAILWAY_VOLUME_MOUNT_PATH="$R/data" PORT="$RAIL_PORT" \
    QCORE_OWNER_EMAIL=rail@ourco.com QCORE_VERSIONS_URL="http://127.0.0.1:$FAKE_RAIL/versions" "$@" "$R/server$build" >>"$R/log" 2>&1 &
  RAIL_SERVER=$!
  PIDS+=("$RAIL_SERVER")
  for _ in $(seq 1 50); do curl -sf "$RB/health" >/dev/null 2>&1 && return; sleep 0.1; done
  fail "the server did not start as on Railway"
}
# told waits until the Update section would say this; the first look is made just after the start.
told() {
  for _ in $(seq 1 50); do [ "$(call "$RB/v1/version" | json "$1" 2>/dev/null)" = "$2" ] && return; sleep 0.1; done
  fail "on Railway $1 is not $2: $(call "$RB/v1/version")"
}
on_railway 1
AUTH="Authorization: Bearer $(curl -sf "$RB/v1/auth/login" -d "{\"email\":\"rail@ourco.com\",\"password\":\"$(sed -n 's/^Temporary password: //p' "$R/log")\"}" | json access_token)"
for _ in $(seq 1 50); do call "$RB/v1/version" | grep -q look_failed && break; sleep 0.1; done
[ "$(call "$RB/v1/version" | json sure)" = False ] || fail "the newest version is claimed though GitHub did not answer"
# A new start, so that the press is not held back as too soon after the last look.
echo "[$OLDER]" >"$R/versions"
on_railway 1
told sure True
echo "[$NEWER,$OLDER]" >"$R/versions"
sleep 10
[ "$(call "$RB/v1/update" -d '{"what":"look"}' | json newer.title)" = "The newer version" ] || fail "Check now did not find the newer version"
RAIL_KEY=$(call "$RB/v1/auth/keys" -d '{"name":"script"}' | json key)
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $RAIL_KEY" "$RB/v1/update" -d '{"what":"look"}')" = 403 ] || fail "a key can check for a newer version"
echo "a check on Railway looks at once, and a look that failed is told"
press() { status "$RB/v1/update" -d '{"what":"update"}'; }
[ "$(press)" = 409 ] || fail "an update on Railway was taken without a token"
API="http://127.0.0.1:$FAKE_RAIL/graphql"
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token
told can_update True
told newer.title "The newer version"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $RAIL_KEY" "$RB/v1/update" -d '{"what":"update"}')" = 403 ] || fail "a key started an update on Railway"
echo "No commit found for rail-token" >"$R/refuse"
[ "$(press)" = 200 ] || fail "the press was not taken"
told result.ok False
call "$RB/v1/version" | grep -q 'No commit found' || fail "why Railway refused is not told"
rm "$R/refuse"
echo BUILDING >"$R/status"
[ "$(press)" = 200 ] || fail "a second press was not taken"
told asked update
[ "$(cat "$R/deploys")" = 2222222222222222222222222222222222222222 ] || fail "Railway was not asked for the newest version, once"
echo FAILED >"$R/status"
sleep 11
told asked ""
call "$RB/v1/version" | grep -q 'did not build' || fail "a deploy that failed is not told"
echo BUILDING >"$R/status"
touch "$R/project-token"
[ "$(press)" = 200 ] || fail "a press with a project token was not taken"
told asked update
on_railway 2 RAILWAY_DEPLOYMENT_ID=d2 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token
told asked update
sleep 20
told result.message "Updated to: The newer version"
told title "The newer version"
told number "$NUMBER"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $RAIL_KEY" "$RB/v1/update/auto" -d '{"on":true}')" = 403 ] || fail "a key turned the switch on, on Railway"
# With the switch on, the older program asks by itself; not again after it failed.
rm "$R/data/_update/railway.json"
echo FAILED >"$R/status"
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token
told newer.title "The newer version"
before=$(wc -l <"$R/deploys")
call "$RB/v1/update/auto" -d '{"on":true}' >/dev/null
told asked update
sleep 11
told result.ok False
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token
told newer.title "The newer version"
sleep 1
[ "$(wc -l <"$R/deploys")" = $((before + 1)) ] || fail "Railway was asked $(( $(wc -l <"$R/deploys") - before )) times by itself, not once"
grep -rq rail-token "$R/log" "$R/data" && fail "the Railway token is in the log or the data folder"
call "$RB/v1/version" | grep -q rail-token && fail "the Railway token came back"
# The key pasted under Setup, on an install of its own: in use at once, kept across a start, and never given back.
rm -r "$R/data" "$R/project-token"; mkdir "$R/data"; : >"$R/log"; echo BUILDING >"$R/status"
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API"
AUTH="Authorization: Bearer $(curl -sf "$RB/v1/auth/login" -d "{\"email\":\"rail@ourco.com\",\"password\":\"$(sed -n 's/^Temporary password: //p' "$R/log")\"}" | json access_token)"
told newer.title "The newer version"
told railway_key.make_url "https://railway.com/project/p1/settings/tokens?environmentId=e1"
told railway_key.open_url "https://railway.com/project/p1/service/s1?environmentId=e1"
paste() { status "$RB/v1/update/key" -d "{\"key\":\"$1\"}"; }
RAIL_KEY=$(call "$RB/v1/auth/keys" -d '{"name":"script"}' | json key)
for method in POST DELETE; do
  [ "$(curl -s -o /dev/null -w '%{http_code}' -X $method -H "Authorization: Bearer $RAIL_KEY" "$RB/v1/update/key" -d '{"key":"rail-token"}')" = 403 ] || fail "a program's key can change the Railway key"
  [ "$(curl -s -o /dev/null -w '%{http_code}' -X $method "$RB/v1/update/key" -d '{"key":"rail-token"}')" = 401 ] || fail "the Railway key can be changed without signing in"
done
[ "$(paste wrong-token)" = 400 ] && grep -q 'does not accept this key' "$WORK/body" || fail "a wrong Railway key was not refused: $(cat "$WORK/body")"
[ "$(paste elsewhere-token)" = 400 ] && grep -q 'another project' "$WORK/body" || fail "a key of another project was not refused: $(cat "$WORK/body")"
call "$RB/v1/version" | grep -c '"can_update":true' >/dev/null && fail "an update can be pressed without a Railway key"
[ ! -e "$R/data/_update/railway-key.json" ] || fail "a refused Railway key was kept"
touch "$R/project-token"
[ "$(paste ' rail-token ')" = 200 ] || fail "a Railway key that works was refused: $(cat "$WORK/body")"
told can_update True
told railway_key.kind project
told railway_key.ends oken
[ "$(stat -c %a "$R/data/_update/railway-key.json" 2>/dev/null || stat -f %Lp "$R/data/_update/railway-key.json")" = 600 ] || fail "others on the server can read the Railway key"
[ "$(paste wrong-token)" = 400 ] || fail "a wrong key replaced the Railway key"
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API"
told can_update True
told newer.title "The newer version"
[ "$(press)" = 200 ] || fail "a press with the saved key was not taken"
told asked update
on_railway 2 RAILWAY_DEPLOYMENT_ID=d2 QCORE_RAILWAY_API="$API"
sleep 20
told result.message "Updated to: The newer version"
call "$RB/v1/version" | grep -q rail-token && fail "the saved Railway key came back"
RAIL_ORG="$RB/v1/t/$(call "$RB/v1/auth/me" | json org_id)"
call "$RAIL_ORG/export" >"$R/export.json"
grep -q '"objects"' "$R/export.json" || fail "no export on Railway"
grep -q -e rail-token -e railway-key "$R/export.json" "$R/log" && fail "the saved Railway key is in the export or the log"
on_railway 2 RAILWAY_DEPLOYMENT_ID=d2 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token
told railway_key.variable True
[ "$(paste rail-token)" = 409 ] || fail "a key was saved over the variable"
on_railway 2 RAILWAY_DEPLOYMENT_ID=d2 QCORE_RAILWAY_API="$API"
call "$RB/v1/update/auto" -d '{"on":true}' >/dev/null
[ "$(status -X DELETE "$RB/v1/update/key")" = 200 ] || fail "the Railway key was not removed"
call "$RB/v1/version" | grep -c '"can_update":true' >/dev/null && fail "an update can be pressed without a Railway key"
told auto False
grep -rq rail-token "$R/data" && fail "a removed Railway key is still in the data folder"
echo "a Railway key pasted under Setup is checked, works at once and after a start, and is in no answer, log or export"
# GitHub's list refuses, its limit used up. The two other addresses still tell the newer version, by number.
NEXT=$((NUMBER + 1)); NEWEST=2222222222222222222222222222222222222222
rm -r "$R/data" "$R/versions" "$R/deploys"; mkdir "$R/data"; : >"$R/log"; echo BUILDING >"$R/status"
echo "$NEWEST" >"$R/head"; printf '%s Do a new thing\n%s Older\n' "$NEXT" "$NUMBER" >"$R/number"
GITHUB=(QCORE_VERSION_BRANCH_URL="http://127.0.0.1:$FAKE_RAIL/branch" QCORE_VERSION_FILE_URL="http://127.0.0.1:$FAKE_RAIL/file/{sha}")
on_railway 1 RAILWAY_DEPLOYMENT_ID=d1 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token "${GITHUB[@]}"
AUTH="Authorization: Bearer $(curl -sf "$RB/v1/auth/login" -d "{\"email\":\"rail@ourco.com\",\"password\":\"$(sed -n 's/^Temporary password: //p' "$R/log")\"}" | json access_token)"
told newer.title "Version $NEXT: Do a new thing"
call "$RB/v1/version" | grep -q look_failed && fail "a look that worked without GitHub's list is told as failed"
call "$RB/v1/update/auto" -d '{"on":true}' >/dev/null
[ ! -e "$R/deploys" ] || fail "a program that may be a changed copy was replaced by itself"
call "$RB/v1/update/auto" -d '{"on":false}' >/dev/null
[ "$(press)" = 200 ] || fail "a press found without GitHub's list was not taken"
told asked update
[ "$(cat "$R/deploys")" = "$NEWEST" ] || fail "Railway was not asked for the version found without GitHub's list"
on_railway 2 RAILWAY_DEPLOYMENT_ID=d2 QCORE_RAILWAY_API="$API" QCORE_RAILWAY_TOKEN=rail-token "${GITHUB[@]}"
sleep 20
told result.message "Updated to: Version $NEXT: Do a new thing"
told sure True
# Every way refuses: why and until when are told, and a press asks GitHub nothing.
rm "$R/head"
on_railway 1 "${GITHUB[@]}"
for _ in $(seq 1 50); do call "$RB/v1/version" | grep -q look_wait && break; sleep 0.1; done
call "$RB/v1/version" | grep -q '"look_wait".*"next_look"' || fail "until when GitHub asked to wait is not told: $(call "$RB/v1/version")"
grep -q 'could not look for a newer version: .*403 Forbidden, limit 60, left 0; not asking again before' "$R/log" || fail "the log does not say why a look failed"
before=$(wc -l <"$R/asked")
sleep 10
call "$RB/v1/update" -d '{"what":"look"}' | grep -q look_wait || fail "a press hides that GitHub asked to wait"
[ "$(wc -l <"$R/asked")" = "$before" ] || fail "a press asked GitHub again though it asked to wait"
echo "a newer version is found and brought in while GitHub's list refuses; when every way does, the reason is told and GitHub is left alone"
echo "a press on Railway asks for the newest version, and success is told only by the newer version itself"
echo "with the switch on, Railway is asked once for each version"

echo "ALL CHECKS PASSED"
