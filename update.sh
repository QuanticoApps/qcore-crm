#!/usr/bin/env bash
# Brings in the newest version of the CRM from GitHub and restarts on it.
#   ./update.sh               update now
#   ./update.sh checker on    look for newer versions in the background, and carry
#                             out an update pressed under Setup (Linux, systemd)
#   ./update.sh checker off   stop that
# An update saves a copy of all data first. The old version keeps running while
# the new one is built. If the new one does not build, or does not start, the old
# program is put back; the data is left as it is, and the saved copy is named.
# The checker only looks, and waits for a press, unless the owner has let the CRM
# update itself under Setup.
set -euo pipefail
cd "$(dirname "$0")"
here=$PWD

stop() { echo "$*"; exit 1; }
# describe names a change by the number and title at the top of its list of
# versions. Without a number, or with one no higher than that of a second change
# given, it is the title of its last change that is not a merge.
describe() {
  local list=internal/modules/version/versions.txt line had=0
  line=$(git show "$1:$list" 2>/dev/null | sed -n 1p) || line=""
  [ -z "${2:-}" ] || had=$(git show "$2:$list" 2>/dev/null | sed -n 1p) || had=0
  had=${had%% *}
  if [[ "$line" =~ ^([0-9]+)\ (.+)$ ]] && [ "${BASH_REMATCH[1]}" -gt "${had:-0}" ]; then
    echo "Version ${BASH_REMATCH[1]}: ${BASH_REMATCH[2]}"
  else
    git log -1 --no-merges --format='%s' "$1"
  fi
}

update() {
  git rev-parse HEAD >/dev/null 2>&1 || stop "This folder is not a copy made with git clone, so it cannot be updated this way."
  docker compose version >/dev/null 2>&1 || stop "Docker with Compose is needed."
  command -v curl >/dev/null || stop "curl is needed."

  # One update at a time.
  exec 9>"$(git rev-parse --git-dir)/qcore-update.lock"
  if command -v flock >/dev/null; then flock -n 9 || stop "An update is already running."; fi

  git fetch --quiet origin main || stop "Could not reach GitHub to look for a newer version."
  local old new container image saved log
  old=$(git rev-parse HEAD)
  new=$(git rev-parse FETCH_HEAD)

  if [ "$old" = "$new" ]; then echo "Already on the newest version: $(describe "$old")"; exit 0; fi
  [ -z "$(git status --porcelain --untracked-files=no)" ] || stop "Not updated: files in this folder have been edited. Undo the edits, or keep them elsewhere, then run this again."
  git merge-base --is-ancestor "$old" "$new" || stop "Not updated: this folder holds changes that are not in the newest version."

  # forward and back put the folder on the newer change and on the old one again,
  # whether or not it follows a branch. Nothing in the folder was edited, so
  # going back loses nothing.
  forward() { if git symbolic-ref -q HEAD >/dev/null; then git merge --quiet --ff-only "$new"; else git checkout --quiet --detach "$new"; fi; }
  back() { if git symbolic-ref -q HEAD >/dev/null; then git reset --quiet --hard "$old"; else git checkout --quiet --detach "$old"; fi; }

  container=$(docker compose ps -q crm 2>/dev/null || true)
  [ -n "$container" ] || stop "The CRM is not running. Start it with ./start.sh, then run this again."
  image=$(docker inspect --format '{{.Config.Image}}' "$container")
  docker tag "$(docker inspect --format '{{.Image}}' "$container")" "$image:before-update"

  saved=$(./backup.sh 2>/dev/null | sed -n 's/^Saved //p')
  [ -n "$saved" ] || stop "Not updated: could not save a copy of the data first."
  echo "Data saved in $saved"

  echo "Building: $(describe "$new" "$old")"
  forward
  if ! log=$(./start.sh 2>&1); then
    back
    echo "$log" | tail -n 15
    stop "Not updated: the new version did not build. The old one is still running."
  fi

  # answers says whether the CRM replies within a minute.
  answers() {
    local at
    for _ in $(seq 60); do
      at=$(docker compose port crm 8080 2>/dev/null || true)
      [ -n "$at" ] && curl -sf -m 2 "http://$at/health" >/dev/null 2>&1 && return 0
      sleep 1
    done
    return 1
  }

  if ! answers; then
    back
    docker tag "$image:before-update" "$image"
    docker compose up -d --no-build >/dev/null 2>&1 || true
    if answers; then
      stop "Not updated: the new version did not start, so the old program was put back. Your data was left as it is; the copy saved before the update is in $saved"
    fi
    stop "The new version did not start, and neither did the old one. Your data is safe; the copy saved before the update is in $saved"
  fi
  echo "Updated to: $(describe "$new" "$old"). The copy saved before the update is in $saved"
}

# --- the checker ---------------------------------------------------------------
# tick is what the checker runs once a minute. It tells the CRM it is there,
# looks on GitHub now and then, and does what the owner pressed under Setup.
# It never updates unless asked, by a press or by the switch there.

crm() { docker compose exec -T crm /qcore "$@" -datadir /data 2>/dev/null; }

tick() {
  local wanted stamp lines out
  wanted=$(crm update-wanted) || exit 0   # the CRM is not running
  stamp="$(git rev-parse --git-dir)/qcore-update.looked"
  lines=""
  # waiting names the newer version, going by what was last fetched from the
  # main line. It is said
  # on every tick, so a version brought in by hand stops being offered.
  waiting() {
    git rev-parse -q --verify origin/main >/dev/null 2>&1 || return 0
    echo "newer=known"
    if [ "$(git rev-parse HEAD)" != "$(git rev-parse origin/main)" ] && git merge-base --is-ancestor HEAD origin/main; then
      echo "newer_id=$(git log -1 --format=%h origin/main)"
      echo "newer_date=$(git log -1 --format=%cI origin/main)"
      echo "newer_title=$(describe origin/main HEAD)"
    elif ! git merge-base --is-ancestor HEAD origin/main; then
      # Changes of its own: an update would be refused, whatever is waiting.
      echo "latest_id=$(git log -1 --format=%h origin/main)"
      echo "latest_date=$(git log -1 --format=%cI origin/main)"
      echo "latest_title=$(describe origin/main HEAD)"
    fi
  }
  # Looks when asked, and otherwise every quarter of an hour.
  if [ -n "$wanted" ] || [ -z "$(find "$stamp" -mmin -15 2>/dev/null)" ]; then
    # A look that hangs is given up before the CRM takes the checker for stopped.
    if timeout 100 git fetch --quiet origin main 2>/dev/null; then
      touch "$stamp"
      lines="looked=yes"$'\n'
    else
      lines="look=failed"$'\n'
    fi
  fi
  if [ "$wanted" = update ]; then
    if out=$("$here/update.sh" 2>&1); then lines+="result=ok"$'\n'; else lines+="result=failed"$'\n'; fi
    lines+="message=$(echo "$out" | tail -n 1)"$'\n'
  fi
  lines+="$(waiting)"$'\n'
  [ -z "$wanted" ] || lines+="done=yes"$'\n'
  # After an update the CRM may still be starting.
  for _ in $(seq 30); do
    if printf '%s' "$lines" | crm update-report; then return 0; fi
    sleep 2
  done
}

# The checker is a systemd timer named after this folder, so two CRMs on one
# computer each get their own.
checker() {
  local name units ctl
  command -v systemctl >/dev/null || stop "The checker needs Linux with systemd. On this computer, update by running ./update.sh."
  name="qcore-crm-update-$(printf '%s' "$here" | cksum | cut -d' ' -f1)"
  if [ "$(id -u)" = 0 ]; then
    units=/etc/systemd/system; ctl=(systemctl)
  else
    units="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"; ctl=(systemctl --user)
    export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
  fi
  case "${1:-}" in
    on)
      mkdir -p "$units"
      cat > "$units/$name.service" <<EOF
[Unit]
Description=Looks for a newer version of the CRM in $here

[Service]
Type=oneshot
WorkingDirectory=$here
ExecStart=$here/update.sh tick
Environment=PATH=$PATH
Environment=HOME=$HOME
${DOCKER_HOST:+Environment=DOCKER_HOST=$DOCKER_HOST}
EOF
      cat > "$units/$name.timer" <<EOF
[Unit]
Description=Looks for a newer version of the CRM in $here, once a minute

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=5s

[Install]
WantedBy=timers.target
EOF
      "${ctl[@]}" daemon-reload || stop "Could not reach systemd. On this computer, update by running ./update.sh."
      "${ctl[@]}" enable --now "$name.timer" >/dev/null 2>&1 || stop "Could not start the checker. On this computer, update by running ./update.sh."
      "${ctl[@]}" start "$name.service" >/dev/null 2>&1 || true
      # Without this a checker that is not root's stops when its owner logs out.
      [ "$(id -u)" = 0 ] || loginctl enable-linger "$(id -un)" >/dev/null 2>&1 || true
      echo "The update checker is on. Setup shows when a newer version exists, with a button to bring it in."
      echo "Turn it off with: ./update.sh checker off"
      ;;
    off)
      "${ctl[@]}" disable --now "$name.timer" >/dev/null 2>&1 || true
      rm -f "$units/$name.service" "$units/$name.timer"
      "${ctl[@]}" daemon-reload >/dev/null 2>&1 || true
      echo "The update checker is off. Update by running ./update.sh."
      ;;
    *) stop "usage: ./update.sh checker on|off" ;;
  esac
}

case "${1:-}" in
  "") update ;;
  tick) tick ;;
  checker) checker "${2:-}" ;;
  *) stop "usage: ./update.sh [checker on|off]" ;;
esac
exit
