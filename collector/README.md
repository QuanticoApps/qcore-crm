# The collector

One small program at one fixed address, `https://hello.quanticocrm.com`, that takes a form from any copy of Quantico Core. It emails signups and questions to the makers at `hi@quanticocrm.com`, and a password reset code to the person who asked for it. It runs on Cloudflare as the Worker `quantico-core-collector`.

If you run your own copy of the CRM you do not need this folder. To send your forms somewhere else, or nowhere, see [Host it](../docs/host.md#release-emails).

## What it takes

| Post to | Fields | Sent by |
|---|---|---|
| `/` | `email` | The CRM, when someone presses **Sign up** for release emails |
| `/question` | `kind` (`question` or `feature`), `message`, `email`, `version` | The CRM, when someone sends the form under **Account > Help** |
| `/reset` | `email`, `code` (eight digits) | The CRM, when someone asks for a code under **Forgot password?** |

It answers 204 when Cloudflare accepted the email for sending, and an error otherwise. The email of a question has the person's address as its reply address, so **Reply** answers them.

`GET /reset` answers 204 when a code could be sent now and 429 when the day's limit is reached. It sends and counts nothing. The CRM asks this first, so that its page can say the same whether or not an address has an account.

## What it keeps

The program keeps no copy of anything sent. To hold the daily limits it counts by internet address and by email address, and erases the counts at the end of the day (UTC). When an email cannot be sent it logs one word for the reason, never what was in the form. Cloudflare's own log of sent emails shows each one's recipient and subject for about a month. Its preview of whole emails is turned off for `notify.quanticocrm.com`, because a reset email holds a code.

## What stops abuse

- Signups and questions have one fixed recipient, in the code and again in the Worker's email setting. Nothing in a request can change it.
- A reset code can go to any address, so the email is of no use to anyone else: its words are fixed, it has no link, and only the eight digits come from the request.
- Only a small form with one plainly shaped email address is taken. Posts from web pages are refused.
- For each form, in one day: 45 in all, 15 from one internet address, and for one email address 5 signups or 15 questions. Resets stop at 30 in all, 10 from one internet address and 3 to one email address.
- All forms together stop at 90 a day, which stays inside the 3,000 emails a month that Cloudflare's paid Workers plan includes.
- Cloudflare does not send to an address that bounced or complained before.
- When a limit is reached, the CRM tells the person to write to `hi@quanticocrm.com`.

What is left: a stranger can use up a day's resets, or send one person three codes they did not ask for. Codes sent to addresses that do not exist also count against the sender's standing with Cloudflare, which can pause all sending. To stop resets alone, set `all` to 0 in `RESET_LIMITS` in `src/settings.js` and release it. Each CRM then shows how to reset the password without an email.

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

It relies on one thing made once in the account: `notify.quanticocrm.com` set up for sending under **Email Service > Email Sending**. That added records under `notify.quanticocrm.com` only. The records of `quanticocrm.com` itself, which bring its mail to Google, are not part of this and must stay as they are. In that domain's **Settings** there, **Enable email preview** must stay off.

To check a release, post a made-up signup and question and look for them in the activity log under **Email Service > Email Sending**:

```sh
curl -i https://hello.quanticocrm.com/ -d email=release-test@example.com
curl -i https://hello.quanticocrm.com/question -d kind=question -d message=Testing -d email=release-test@example.com -d version=test
curl -i https://hello.quanticocrm.com/reset
```

For the reset email itself, ask for a code to an inbox of your own, never to a made-up address: that one bounces.

```sh
curl -i https://hello.quanticocrm.com/reset -d email=hi@quanticocrm.com -d code=12345678
```

To stop everything at once, disable the Worker's address in the Cloudflare dashboard. Each CRM then tells people to write to `hi@quanticocrm.com` instead, or how to reset their password without an email.
