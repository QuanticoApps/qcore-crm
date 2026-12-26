# Gmail sync

Sync is off until you give the CRM your own Google app. The **Gmail** tab walks you through it and shows the exact redirect URI for your copy. In the [Google Cloud console](https://console.cloud.google.com/):

1. Create a project and turn on the **Gmail API**.
2. Set up the OAuth consent screen for External users and publish it, so its status is **In production**. Left in Testing, Google drops the mailbox after 7 days.
3. Create an **OAuth client ID** of type *Web application* with the redirect URI `http://localhost:8080/public/google/callback`.
4. Paste the client ID and secret into the **Gmail** tab and press **Save keys**. Nothing needs a restart.
5. Press **Connect Gmail** and sign in to Google with your own email. Google warns that it has not checked the app: it is yours, so choose to continue.

The keys are kept in the CRM's data folder, beside the mailbox's own sign-in, and the secret is never shown again. **Change keys** on the Gmail tab replaces them.

**With a sign-in relay.** If the publisher of this CRM runs a sign-in relay, you need no Google app of your own. Put its address in `.env` as `QCORE_GOOGLE_RELAY=https://…` and run `./start.sh` again. The **Gmail** tab then shows **Connect with Google**: it names your CRM on a page, takes you to Google to sign in with your own email, and comes back connected. The relay holds the shared Google app's secret; your CRM never does, and your mailbox's sign-in is kept only on your CRM. Your CRM asks the relay to renew it about once an hour, so if the relay is down, new mail waits and then catches up. A CRM on your own computer can use a relay as it is; a CRM at a web address must first be listed by the relay's publisher. Keys of your own, typed in or in `.env`, still work and win over the relay. A mailbox keeps the way it was connected: one connected through the relay stays on the relay after you add keys, and one connected with keys stays on those keys. If that way is taken away, the tab asks you to connect the mailbox again. The relay itself is in [`relay/`](../relay/README.md); no relay is running yet.

You can instead put the keys in `.env` (made by `./install.sh`) and run `./start.sh` again. Keys in `.env` win, and the tab then has no key boxes.

What it does:

- Only reads Gmail. It never sends or changes mail.
- Copies new mail only, checked every five minutes.
- If the CRM was off, asleep or updating, it reads the mail that arrived meanwhile when it comes back, however long it was off, at about 3,600 emails an hour. After a stop of about a week or more, the **Gmail** tab says when the sync stopped and how many emails it has read since.
- Older mail comes in only when you ask: on the **Gmail** tab choose how far back (30 days, 90 days, a year, everything) and press **Bring in older email**. It works in the background at about 7,000 emails an hour, so a large mailbox takes hours; the tab shows how far it has got and has a **Stop** button. It keeps only mail with people already in the CRM, never adds people, and never files an email twice.
- Files mail on contacts you already have. Mail matching nobody is not stored.
- Keeps the subject and a 200-character preview. Full text is opt-in per mailbox.
- Disconnecting stops the sync but does not erase what was copied.
- If one of your rules refuses a person or company the sync wants to add, the **Gmail** tab lists them under **Not added** with the reason. Change the rule and press **Add**, or press **Dismiss**.

The sync rules are ported from open-crm; see [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
