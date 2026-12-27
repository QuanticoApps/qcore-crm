# The collector

One small program at one fixed address, `https://hello.quanticocrm.com`, that takes a form from any copy of Quantico Core and emails it to the makers at `hi@quanticocrm.com`. It runs on Cloudflare as the Worker `quantico-core-collector`.

If you run your own copy of the CRM you do not need this folder. To send your signups somewhere else, or nowhere, see [Host it](../docs/host.md#release-emails).

## What it takes

| Post to | Fields | Sent by |
|---|---|---|
| `/` | `email` | The CRM, when someone presses **Sign up** for release emails |
| `/question` | `kind` (`question` or `feature`), `message`, `email`, `version` | The CRM, when someone sends the form under **Account > Help** |

It answers 204 when Cloudflare accepted the email for sending, and an error otherwise. The email of a question has the person's address as its reply address, so **Reply** answers them.

## What it keeps

The program keeps no copy of anything sent. To hold the daily limits it counts by internet address and by email address, and erases the counts at the end of the day (UTC). When an email cannot be sent it logs one word for the reason, never what was in the form. Cloudflare's own log of sent emails shows each one's subject for about a month, and a preview of the whole email for about seven days.

## What stops abuse

- The recipient is fixed, in the code and again in the Worker's email setting. Nothing in a request can change it.
- Only a small form with one plainly shaped email address is taken. Posts from web pages are refused.
- For each form, in one day: 45 in all, 15 from one internet address, and for one email address 5 signups or 15 questions. The total stays inside the 3,000 emails a month that Cloudflare's paid Workers plan includes.
- When a limit is reached, the CRM tells the person to write to `hi@quanticocrm.com`.

## Run the tests

```sh
node --test
```

They use stand-ins for Cloudflare. Nothing is sent.

## Release it

For the owner of the `quanticocrm.com` Cloudflare account. From this folder:

```sh
npx wrangler deploy
```

It is not released by itself when the code changes. Release it before a CRM that needs the change.

It relies on one thing made once in the account: `notify.quanticocrm.com` set up for sending under **Email Service > Email Sending**. That added records under `notify.quanticocrm.com` only. The records of `quanticocrm.com` itself, which bring its mail to Google, are not part of this and must stay as they are.

To check a release, post a made-up signup and question and look for them in the activity log under **Email Service > Email Sending**:

```sh
curl -i https://hello.quanticocrm.com/ -d email=release-test@example.com
curl -i https://hello.quanticocrm.com/question -d kind=question -d message=Testing -d email=release-test@example.com -d version=test
```

To stop everything at once, disable the Worker's address in the Cloudflare dashboard. Each CRM then tells people to write to `hi@quanticocrm.com` instead.
