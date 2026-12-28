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
- Older mail comes in only when you ask: on the **Gmail** tab choose how far back (30 days, 90 days, a year, everything) and press **Bring in older email**. It works in the background at about 7,000 emails an hour (3,000 when email from people not in the CRM comes in too), so a large mailbox takes hours; the tab shows how far it has got and has a **Stop** button. It keeps the emails the mailbox is set to bring in, never adds people, and never files an email twice.
- Keeps each email as a [task](screens.md) of type **Email**, on the contact and account it matches. It comes in **Completed**, at the time it was sent. Find it on the **Tasks** tab under **Emails**, or press **Emails** on its contact or account to see only theirs. An email with several of your contacts is one task: its **Contact** is the first of them, and it is in the **Emails** list of each.
- Files mail only on the contacts and accounts you already have. What happens to mail matching nobody is [your choice](#which-emails-come-in).
- Keeps who it is from and to, the subject and a 200-character preview. Full text is opt-in per mailbox.
- Deleting an email's task erases the email from the CRM. It stays in Gmail, and comes back if you bring in older email again.
- Your rules and required fields on tasks do not hold back an email that comes in. They hold when you edit its row.
- Disconnecting stops the sync but does not erase what was copied, unfiled email included.
- If one of your rules refuses a person or company the sync wants to add, the **Gmail** tab lists them under **Not added** with the reason. Change the rule and press **Add**, or press **Dismiss**.

## Which emails come in

Each mailbox on the **Gmail** tab has this choice:

- **Only from people already in the CRM.** Email with someone who is a contact, or whose company is an account. Nothing else is stored. Every mailbox starts this way.
- **Also from people not in the CRM.** The same, and email that matches nobody too. It waits under the **Unfiled** tab until you attach it. That tab shows only while there is email to file. Until then it is an Email task with no contact or account.

The second choice stores email from people you never added, which can include private mail: the subject and preview, or the full text if you keep that. Anyone with your sign-in or a key can read it, and **Export all data** includes it. These are still left out: newsletters and mailing lists, automatic or shared senders such as `noreply@` and `info@`, your own addresses, and domains the mailbox is set to skip.

Under **Unfiled**, which appears beside **Gmail** when there is email to file:

- **Attach** puts an email on a contact or account. The other unfiled emails from the same person go along unless you untick that. Later replies follow their conversation.
- **New contact** in the same box adds the person. However a contact is added, all unfiled email from its address moves to it by itself. That includes people added after you reply to them.
- **Delete** erases an email from the CRM. It stays in Gmail, and comes back if you bring in older email again.

Attached one to the wrong place? Press **Move** on the email's row under **Tasks**. It takes the email to the contact's own account too.

The choice counts from then on. For what came before, press **Bring in older email**. Going back to the first choice, or disconnecting, brings in no more, and keeps what is under **Unfiled** until you attach or delete it.

An [AI assistant](agents.md) or [a program](api.md#the-calls) can do the attaching.

The sync rules are ported from open-crm; see [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
