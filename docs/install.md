# Install it on your own computer

You need [Docker](https://docs.docker.com/get-docker/).

```sh
git clone https://github.com/QuanticoApps/qcore-crm crm && cd crm
./install.sh
```

It asks for your email, and for a web address. Leave the address empty to use the CRM on this computer only. It prints a temporary password and where to sign in.

An empty CRM starts with sample rows, so there is something to click: three accounts of each type (Customer, Prospect, Partner), contacts linked to them, and a few tasks. Edit or delete them like any row; they never come back.

Stop it with `docker compose down`; your data stays. Start it again with `./start.sh`. It holds one account.

To reach it from elsewhere, [host it on a server](host.md), [put it on Cloudflare](cloudflare.md) or [put it on Railway](railway.md).

## Forgot your password?

Press **Forgot password?** on the sign-in page, and type your email. A code comes by email; type it on that same page with a new password. It works for 15 minutes and signs you out everywhere else. [What is sent, and how to turn it off](host.md#password-reset-emails).

### Reset it yourself

This needs no email. On the computer that runs the CRM, in this folder:

```sh
./reset-password.sh you@example.com
```

It prints a temporary password and signs you out everywhere. Sign in with it, then change it under **Account**. Without Docker, run `qcore reset-password -datadir <dir> you@example.com`.

Keys keep working after a reset. Remove them under **Account** if someone else may have had your password.

On Railway, follow [these steps](railway.md#forgot-your-password) instead.
