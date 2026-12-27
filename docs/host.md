# Host it

You need a computer that stays on, keeps its disk, and has [Docker](https://docs.docker.com/engine/install/) with Compose. A small rented Linux server is enough.

## Install

1. Point a DNS record such as `crm.example.com` at the server, and open ports 80 and 443.
2. On the server:

   ```sh
   git clone <this repository> crm && cd crm
   ./install.sh you@example.com crm.example.com
   ```

3. Open the address and sign in with the temporary password it printed.

The account is made before the address is turned on, so nobody else can claim it. The certificate is fetched and renewed for you.

Cloudflare itself cannot hold this CRM: its containers start with an empty disk after they sleep.

## Keep your data

Data lives in a Docker volume and stays across restarts and updates.

```sh
./backup.sh                          # copies everything to backups/<time>
./update.sh                          # brings in the newest version; saves a copy first
```

**Account** shows the version number at the very top. Its **Update** section shows which change that is and, when a newer one is on GitHub, an **Update** button. The **Account** button in the top bar then says **Update Ready**. Nothing updates by itself unless you say so: each update is pressed there, or run as `./update.sh` on the server. Only the owner signed in with the password can press it; a key cannot.

To have the CRM update itself, tick **Update by itself when a newer version is out** in the same section. It is off at first. It does what a press does, a copy of the data included. A version that fails is not tried again by itself.

The button works through a small checker that `./install.sh` turns on where the server has systemd. Once a minute it tells the CRM it is there, looks on GitHub every quarter of an hour, and carries out a press. It can only run `./update.sh`; the CRM itself has no access to Docker or to GitHub. Turn it off with `./update.sh checker off`, and on again with `./update.sh checker on`. Whoever can change the main line of the repository decides what an update brings in.

When the checker cannot look, for example because the server is offline or its GitHub sign-in may no longer read the repository, the **Update** section says so, with the time of the last look that worked. Run `./update.sh` on the server to see what is wrong. **Check now** has the checker look, which takes about a minute. The section says this is the newest version only after a look in the last hour that worked, and never for a folder that holds changes of its own.

`./update.sh` fetches the newest version from GitHub with the same access you cloned with, builds it while the old one keeps running, and swaps over in a few seconds. If the new version does not build or does not start, the old program is put back; your data is left as it is, and the copy saved before the update is named. It refuses to run if files in the folder have been edited.

A backup holds your data and your Gmail access. Move copies off the server and keep them private. **Never run `docker compose down -v`: it erases the data.**

## How sign-in is protected

- One account. Sign-up closes once it exists.
- Ten wrong passwords lock that visitor out for 15 minutes; a hundred from anywhere lock the account for 15 minutes.
- Sign-in calls are limited to 20 a minute per visitor, and wrong keys to 30.
- Forgot the password: a code by email, from the sign-in page. It works once, for 15 minutes, only on the page that asked, and stops after five wrong tries.
- Without email: `./reset-password.sh you@example.com` on the server.

There is no two-step sign-in. Use a long password, and keep the server updated. Whoever can read your email can reset the password, so protect that too.

## Release emails

At the first sign-in, and every third one after, the CRM asks for an email address to send news of new releases to. When someone presses **Sign up**, your server posts one form field, `email`, to `https://hello.quanticocrm.com`, which emails it to the makers of Quantico Core. Nothing is sent before that, and nothing else is sent. After signing up, a person is not asked again. The code of that program is in [collector](../collector/README.md).

- **Turn it off**: put `QCORE_RELEASE_EMAILS=off` in `.env` and run `./start.sh`; on Railway, add it as a variable. Then nobody is asked and nothing can be sent. An empty value does the same.
- **Send signups to your own list**: set it to the list's web address, `https://…`. The list must answer with a 2xx status when it kept the signup, and with an error or a redirect when it did not.

## Questions to the makers

**Account** has a **Help** section with a form to ask a question or request a feature. When someone presses **Send**, your server posts four form fields to `https://hello.quanticocrm.com/question`: `kind`, `message`, `email` (where the answer goes) and `version` (the version number of the CRM, and the id of the change it was built from). That program emails them to the makers of Quantico Core. Nothing else is sent, and the CRM keeps no copy.

- **Turn it off**: put `QCORE_QUESTIONS=off` in `.env` and run `./start.sh`; on Railway, add it as a variable. An empty value does the same.
- **Send them somewhere else**: set it to a web address that takes those fields and answers with a 2xx status when it kept them.

## Password reset emails

When someone asks for a code under **Forgot password?** and the address has an account, your server posts two form fields to `https://hello.quanticocrm.com/reset`: `email` and `code`. That program, run by the makers of Quantico Core, emails the code to that address from `password@notify.quanticocrm.com`. Before that, for any address typed, your server asks the same program whether it can send, without saying for whom.

The program keeps no copy. To hold its limits it counts by email address and by your server's internet address, and erases the counts at the end of the day (UTC). It runs on Cloudflare, whose log shows the recipient and the subject of each email for about a month, and not the code. The email has no link in it, and does not name your CRM.

It sends 30 codes a day for everybody, 10 for one server and 3 to one address. When it cannot send, the page says so and shows how to reset the password yourself.

- **Turn it off**: put `QCORE_RESET_EMAILS=off` in `.env` and run `./start.sh`; on Railway, add it as a variable. The page then only shows how to reset it yourself. An empty value does the same.
- **Send them yourself**: set it to a web address that takes those two fields and emails the code. It must answer a GET with a 2xx status when it can send, and a POST with one when it did. Use `https://`, because whoever reads the code can use it.

## Gmail on a hosted CRM

Set the redirect URI in your Google app to `https://crm.example.com/public/google/callback`. The **Gmail** tab shows the exact address for your copy and takes the client ID and secret; you can also put them in `.env`. With a sign-in relay (`QCORE_GOOGLE_RELAY`, see [Gmail sync](gmail.md)) you need no Google app, but the relay's publisher must list your address first.

## Optional: Cloudflare Tunnel

A tunnel is a small Cloudflare program that runs beside the CRM and connects out to Cloudflare, so the server needs no open ports. Skip this unless you already use Cloudflare for your domain.

The full walk-through, with what to click and how to turn it off, is [Put it on Cloudflare](cloudflare.md).

1. Run `./install.sh you@example.com`, with no address.
2. In the Cloudflare dashboard, open **Networking > Tunnels**, create a tunnel and copy its token.
3. Add a published application: your hostname, with service `http://crm:8080`.
4. Add to `.env`:

   ```
   CRM_DOMAIN=crm.example.com
   TUNNEL_TOKEN=the token
   COMPOSE_FILE=compose.yaml:compose.tunnel.yaml
   ```

5. Run `./start.sh`.

These tunnel steps follow Cloudflare's documentation and have not been run with a real account.
