# Put it on Cloudflare

This page gets the CRM's spreadsheet screens open at your own address, such as `https://crm.example.com`, through your Cloudflare account.

## How it fits together

```
your browser  ──►  Cloudflare (your address, HTTPS)  ──►  tunnel  ──►  the CRM on your computer
```

- **The CRM** runs on a computer that stays on and keeps its disk. Your data lives there.
- **A tunnel** is a small Cloudflare program that runs beside the CRM and connects out to Cloudflare. The computer needs no open ports and no address of its own.
- **Cloudflare** gives it the address and the padlock.

Cloudflare cannot hold the CRM by itself today. The CRM keeps its data in files, and a Cloudflare container starts with an empty disk each time it wakes from sleep. Cloudflare has a beta feature that saves and restores a container's disk, but this CRM does not use it, so a CRM placed there would lose its data.

## What you need

- A Cloudflare account with your domain on it. The free plan is enough.
- A computer that stays on, with [Docker](https://docs.docker.com/engine/install/) and Compose. A small rented Linux server is enough.
- About ten minutes.

## Steps

### 1. Install the CRM

On the computer:

```sh
git clone <this repository> crm && cd crm
./install.sh you@example.com
```

Give no web address. It prints a temporary password: keep it for step 5. The CRM now runs on that computer only.

### 2. Make the tunnel

1. In the [Cloudflare dashboard](https://dash.cloudflare.com/?to=/:account/tunnels), open **Networking > Tunnels**.
2. Select **Create a tunnel**, give it a name such as `crm`, and select **Create Tunnel**.
3. Where it asks for your operating system, choose **Docker**. It shows a command that ends with `--token` and a long run of letters. Copy only that long run: it is the tunnel's token.
4. Leave the page open.

The token lets a program serve your address. Treat it like a password.

### 3. Give the CRM the token

In the `crm` folder, add three lines to the file `.env`:

```
CRM_DOMAIN=crm.example.com
TUNNEL_TOKEN=the token
COMPOSE_FILE=compose.yaml:compose.tunnel.yaml
```

Use the address you want in place of `crm.example.com`. Then:

```sh
./start.sh
```

The Cloudflare page shows the tunnel as connected within a minute. Select **Continue**.

### 4. Give it the address

1. Still under **Networking > Tunnels**, select your tunnel.
2. On **Routes**, select **Add route**, then **Published application**.
3. Enter the subdomain, such as `crm`, and choose your domain. Together they must match `CRM_DOMAIN` from step 3.
4. For **Service URL**, enter `http://crm:8080`.
5. Select **Add route**.

Cloudflare adds the DNS record for you.

### 5. Open it

Open `https://crm.example.com`, sign in with your email and the temporary password, then change the password under **Account**.

## Click around

- The tabs along the top: **Accounts** and **Contacts**.
- **Add Account** (it names the tab you are on) adds a row. Click a cell, type, press Enter.
- **Account**, then **New object**, makes your own tab.
- **Columns** chooses which of the tab's fields show as columns: show another one, hide one, or move one left or right.
- **Fields** makes a new field, changes a field's name, makes it required, or sets its choices.
- **Rules** adds a check that runs on every save.
- **Account** makes keys for programs and shows the address for AI assistants. See [Connect an AI agent](agents.md).

## Bring in a change

When the CRM's code changes, open **Account**, then **Updates**, and press **Update**. Or, on the computer:

```sh
./update.sh
```

The address and your data stay. See [Keep your data](host.md#keep-your-data) for how updating works.

## Who can reach it

Anyone can open the address, and the CRM's own sign-in is what stands in front of your data. See [How sign-in is protected](host.md#how-sign-in-is-protected). Use a long password.

Cloudflare can add its own gate in front, called Access, which asks visitors for a code sent to their email. It also stops programs and AI assistants that use a key, unless you let them through there.

For Gmail sync at this address, see [Gmail on a hosted CRM](host.md#gmail-on-a-hosted-crm).

## Turn it off

- **For a while:** in the dashboard, delete the route. The CRM keeps running on its computer.
- **For good:** delete the tunnel in the dashboard, remove the three lines from `.env`, and run `docker compose down --remove-orphans && ./start.sh`. Your data stays.

## If it does not open

| You see | Do |
|---|---|
| `./start.sh` says `set TUNNEL_TOKEN in .env` | Add the three lines from step 3. |
| Cloudflare never shows the tunnel as connected | Run `docker compose logs tunnel`. A wrong token shows there. |
| A Cloudflare error page saying the tunnel cannot be reached | The tunnel is not running. Run `./start.sh`. |
| A "Bad gateway" page | The Service URL must be exactly `http://crm:8080`. |
| The sign-in page, but Gmail connect fails | `CRM_DOMAIN` must match the address in step 4. |

## What has been checked

Steps 1 and 3 have been run as written, up to the point where the tunnel needs a real token. Steps 2 and 4 follow Cloudflare's documentation as of December 2026 and have not yet been run with a real account.
