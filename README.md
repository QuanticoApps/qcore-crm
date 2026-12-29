![Quantico Core: a free CRM backend with single-button deploy, which you can modify to fit your needs](docs/quantico-core.png)

# Quantico Core

> A free CRM backend that you run yourself and change to fit.

Put your own copy online with one button. The CRM is free to use for your own business; Railway charges for running it.

[![Deploy on Railway](https://railway.com/button.svg)][railway]

> [!IMPORTANT]
> **Get your password from the log.** When the deployment is done, open its **Deploy Logs** on Railway and copy the password after `Temporary password:`. Only the first deployment shows it. Sign in with it and the email you typed. [See each step](docs/railway.md#install-with-the-button), or [make a new password](docs/railway.md#forgot-your-password) if you missed it.

It brings the parts every CRM needs:

- Accounts, contacts, tasks, and objects of your own
- Your own fields, and rules checked on every save
- An API and an MCP server, so programs and AI agents can work in it

|                | Rented CRM                 | Quantico Core                                    |
| -------------- | -------------------------- | ------------------------------------------------ |
| You pay        | A monthly fee              | Only for where it runs                           |
| Your data      | On their servers           | On your computer, your server or your Railway    |
| Your agent     | Whatever they let it do    | Reads and changes your data through a key        |
| Need a change? | Ask for it, and wait       | Change it yourself, or have Claude do it         |

## What's inside

- [Screens](docs/screens.md): lists that work like a spreadsheet, with filters, sorting and your own columns.
- [API](docs/api.md): everything you set up on the screens can be scripted.
- [AI agents](docs/agents.md): connect Claude Code, or another agent that speaks MCP.
- [Gmail sync](docs/gmail.md): files new email on your contacts. It only reads, never sends.

## Get started

> [!NOTE]
> After you first sign in, change the temporary password under **Setup**.

### With the button

[Press it][railway], type your email, and sign in with the password it writes to its logs. The [Railway guide](docs/railway.md#install-with-the-button) shows each step.

### On your own computer

You need [Docker](https://docs.docker.com/get-docker/).

```sh
git clone https://github.com/QuanticoApps/qcore-crm crm && cd crm
./install.sh
```

It prints a temporary password and where to sign in. [More about this install](docs/install.md), or [host it on a server](docs/host.md).

### Connect your agent

Make a key under **Setup**, which also shows your address. For Claude Code:

```sh
claude mcp add --transport http crm "<your address>" --header "Authorization: Bearer <key>"
```

### Make it your own

Add objects, fields and rules on the screens. To go further, [change the code](docs/change-it.md).

## What it does not do

- No teammates: one account per copy.
- No import and no webhooks.

## Usage reports

There are none. The CRM never reports on you or your data.

Three forms reach us, each only when you fill it in and send it. You can turn off each one:

- [Release emails](docs/host.md#release-emails): your email address. The CRM asks for it now and then.
- [A question](docs/host.md#questions-to-the-makers) under **Setup**: what you write, your reply email and the version of the CRM.
- [Forgot password?](docs/host.md#password-reset-emails) on the sign-in page: your email address and a code, which our sender emails to you.

## Help

- A question, or a feature you miss? Press **Setup**, then **Help**, then **Ask a question or request a feature**.
- Something broken or missing? [Open an issue](https://github.com/QuanticoApps/qcore-crm/issues).
- All the guides are in [docs](docs).

## License

Free to use and change for your own business. It is not open source: you may not pass it on to others. See [LICENSE](LICENSE), the PolyForm Internal Use License 1.0.0.

<!-- The address both button links on this page use. -->
[railway]: https://railway.com/deploy/7lKB06?referralCode=UtHIu2&utm_medium=integration&utm_source=template&utm_campaign=generic
