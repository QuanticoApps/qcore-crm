# Put it on Railway

[Railway](https://railway.com) runs the CRM for you, keeps its disk, and gives it an `https` address. You need no server and no Docker of your own.

An install with the button has worked on a real Railway account, in December 2026. The [steps by hand](#what-you-need) follow Railway's documentation of the same month and have not been run on one.

## Install with the button

[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/7lKB06?referralCode=UtHIu2&utm_medium=integration&utm_source=template&utm_campaign=generic)

With the button, Railway attaches the disk and makes the web address for you:

1. Select the button and sign in to Railway. It shows the CRM as one service.
2. Beside the line that says a variable value is needed, select **Configure**. Type your email as `QCORE_OWNER_EMAIL`, and leave `PORT` as it is.
3. Select **Deploy**. This starts a real service, which Railway charges for. The first build takes a few minutes.
4. Click the service's box, then the **Deployments** tab, then the newest deployment or its **View logs**. Choose the **Deploy Logs** tab and copy the password after `Temporary password:`. It is shown once, at the first start only.
5. Open the service's address, under **Settings > Networking > Public Networking**. Sign in with your email and that password, then change the password under **Setup**.

If the **Gmail** tab later shows a redirect address that is not your web address, deploy once more: the CRM learns its address when it starts.

**Who can use it.** Anyone with a Railway account. The button builds from the public repository, [QuanticoApps/qcore-crm](https://github.com/QuanticoApps/qcore-crm).

### Make the template once

For the owner of this repository; it is already made, so this is for making it again. The template stays unlisted: only people with its address find it.

1. Open [Templates](https://railway.com/workspace/templates) in Railway and select **New Template**.
2. Select **Add New**, then **GitHub repo**, and pick `QuanticoApps/qcore-crm`. If it is not in the list, give Railway access to it: in Railway's [account settings](https://railway.com/account), select **Edit Scope** in the GitHub panel.
3. In the service's **Variables**, add two:
   - `QCORE_OWNER_EMAIL`: leave the value empty and mark it required, with the description *The email you will sign in with*. Do not type your own email: everyone who uses the template would get it.
   - `PORT`: the value `8080`.
4. In the service's **Settings**, under **Networking > Public Networking**, select **+ HTTP Proxy**, not **TCP Proxy**. If it asks for a port, give `8080`.
5. Right-click the service, select **Attach Volume**, and give the mount path `/data`.
6. If Railway shows an **Apply** button after a change, select it. The template saves as you go.
7. Select **Share** at the top right and copy the link. Do not select **Publish to Marketplace**: that lists it publicly.
8. Put the link in this page's button and in the last line of the README. `scripts/verify.sh` fails if the two differ.

See also Railway's [template documentation](https://docs.railway.com/templates/create). Railway changes its screens now and then, so a label may differ a little.

## What you need

- A Railway account. Railway charges for what the service uses; see [their pricing](https://railway.com/pricing).
- This repository on GitHub, in an account you can connect to Railway. It can stay private.
- About ten minutes.

## Steps

### 1. Make the project

1. In the [Railway dashboard](https://railway.com/dashboard), select **New Project**, then **GitHub repo**.
2. If Railway asks, connect your GitHub account and give the Railway GitHub app access to this repository. A private repository shows in the list only after that.
3. Pick the repository, then choose **Add variables**, not **Deploy Now**. This keeps Railway from deploying before the disk is there.
4. Add one variable: `QCORE_OWNER_EMAIL`, with your email as its value. The CRM makes your account from it at its first start, so nobody who finds the address can make the account before you. Without it the CRM refuses to start on Railway.

### 2. Attach the disk

Railway calls a disk that survives deploys a *volume*. Without one the CRM would lose its data at every deploy, so on Railway it refuses to start until one is attached.

1. Right-click the project canvas, or open the command palette (`Ctrl K` or `⌘K`), and choose to make a **Volume**.
2. Connect it to the CRM's service.
3. Give it the mount path `/data`.

### 3. Deploy

Select **Deploy** at the top of the canvas. Railway finds the `Dockerfile` and builds it; the first build takes a few minutes. There is no start command to set: the CRM reads the port, the address and the volume from Railway.

If you chose **Deploy Now** in step 1, the first deploy fails with *No volume is attached* in its deploy logs. Attach the volume and deploy again. If it fails with *No owner email is set*, add `QCORE_OWNER_EMAIL` under the service's **Variables** and deploy again.

### 4. Get the address

Railway does not give a service an address by itself. You ask for one:

1. Open the service, then **Settings**, then **Networking > Public Networking**.
2. Select **Generate Domain**. Railway makes an address that ends in `.up.railway.app`, with the padlock already on. Railway finds the port the CRM listens on by itself; if it offers a list, take the one it found.
3. If Railway shows changes waiting, select **Deploy**, and wait for it to finish. The CRM learns its own address at this deploy.

### 5. Sign in

The CRM made your account at its first start and wrote a temporary password to its logs.

1. Click the service's box, open the **Deployments** tab, then the service's first deployment or its **View logs**, and choose the **Deploy Logs** tab. Find the line `Temporary password:`, under `Account made for` your email. It is shown once, at the first start only.
2. Open the address, and sign in with your email and that password.
3. Under **Setup**, change the password straight away: the temporary one stays readable in the logs.

You are now in the CRM. It starts with sample rows, so there is something to click.

The CRM holds one account, and it is yours: **Create an account** on the sign-in screen is refused for everyone else. If you cannot find the line in the logs, see [Forgot your password?](#forgot-your-password).

## Use your own domain

1. Under **Settings > Networking > Public Networking**, select **+ Custom Domain** and type the name, such as `crm.example.com`.
2. Railway shows two DNS records, a `CNAME` and a `TXT`. Add both where your domain is managed. The domain does not work with only one of them.
3. The certificate arrives by itself, usually within the hour.
4. Under the service's **Variables**, add `QCORE_PUBLIC_URL` with the value `https://crm.example.com`, and deploy. This is the address the **Gmail** tab uses.

## Keep your data

Your data lives in the volume and stays across deploys and restarts. Deleting the volume, or the service with it, erases the data.

Railway can save copies of a volume: open the service's **Backups** tab to make one or to set a daily, weekly or monthly schedule. **Setup**, then **Your data**, then **Export all data**, downloads everything as one file as well. If you saved a [Railway key](#update-from-inside-the-crm), the copies of the volume hold it, so keep them private.

Run one copy of the service, which is how Railway starts it. Railway cannot share a volume between copies.

## Updates

On Railway an update is a new deploy. Railway deploys by itself each time a change lands on the branch it follows, and the CRM is away for a few seconds while it swaps over.

- To choose when: in the service's **Settings**, turn the automatic deploys off. Then deploy by hand from the command palette with **Deploy Latest Commit**.
- Installed with the button: by Railway's documentation it does not deploy by itself at each change. Railway shows in the project that an update is available, and you choose when to take it.
- **Updates** under **Setup** shows which version runs, with the number that is also at the very top of **Setup**, and whether a newer one is out. Once you have pasted a key from Railway there, it also has an **Update** button.

### Update from inside the CRM

Railway lets the CRM ask for a new deploy only with a key from your account, which Railway calls a *token*. You add it once:

1. In the CRM, open **Setup**, then **Updates**, and select **Get a key from Railway**. It opens the **Tokens** page in your project's settings on Railway.
2. Type any name, choose the environment the CRM runs in (usually `production`), and press **Create**. Copy the token Railway shows. This is a *project token*: it reaches only that environment.
3. Back in the CRM, paste it and press **Save**. The CRM asks Railway about it at once, and keeps it only if Railway knows it and it is for this project.

From then on **Updates** shows an **Update** button whenever a newer version is out. One press starts it: Railway builds that version while the CRM keeps running, then swaps over. The section says it worked only once the newer version runs. If Railway refuses, or the build fails, it says so in red and the CRM stays on its version.

- **It says *Railway refused*, *Not Authorized*.** The check at **Save** cannot tell whether a key may start an update; only the first update can. Railway's documentation says a project token can deploy, but some people report a refusal. Then make a *workspace token* on [your account's tokens page](https://railway.com/account/tokens), choosing your workspace, and save it with **Replace**. It reaches every project in that workspace, so use it only if the first kind is refused. Never choose **No workspace**: that token reaches everything you have on Railway.
- **It says a commit was not found.** The CRM asks for a version of the public repository. An install that follows your own copy on GitHub is updated by bringing the change into that copy.

**Where the key is kept.** In a file of its own on the CRM's volume, which only the CRM's program reads. It is not scrambled, so whoever can read the volume can read the key, and Railway's backups of the volume hold it too. The CRM never shows it again, apart from its last 4 characters, and never writes it to the logs. **Export all data** leaves it out. Only you, signed in with your password, can save, replace or remove it; the keys you make for programs cannot.

**If someone gets hold of it.** A project token lets them change what runs in that environment, and so reach the data the CRM keeps there. A workspace token lets them do that to every project in the workspace. Delete the token on Railway's **Tokens** page, which stops it at once, then make a new one and use **Replace**. **Remove** makes the CRM forget the key, but does not delete it on Railway, and turns off updates by themselves.

**With a variable instead.** The CRM also takes the token from the variable `QCORE_RAILWAY_TOKEN`, under the service's **Variables**. It then wins over a key saved in **Setup**, stays out of the volume, and is changed on Railway only. The section says which one is in use.

No copy of your data is saved first. Set a daily one in the service's **Backups** tab.

To have the CRM update itself, tick **Update by itself when a newer version is out** in the same section. It is off at first, and needs the key. The CRM then asks for a newer version when it finds one, at any hour. A version that fails is not tried again by itself. If one does not start, the CRM stays away until you [put the old program back](#update-by-hand), so set the daily backup first.

The CRM uses Railway's [public API](https://docs.railway.com/integrations/api). This has been tried against a stand-in only, not on a real account. The addresses of the two pages the buttons open are not in Railway's documentation, so they may change; the steps above name the way there.

### Update by hand

**Open this CRM on Railway**, in the **Updates** section, opens the CRM's own page there. To update an install made with the button:

1. Save a copy of your data first; nothing does it for you. Use the service's **Backups** tab, or **Export all data** under **Setup > Your data**.
2. Open the project on Railway. Railway checks for a newer version each time you open it, and shows a notice when there is one. Take the update from there.
3. No notice, though **Setup** says a newer version is out? Click the service's box, press `Ctrl K` or `⌘K`, and try **Deploy Latest Commit**.
4. Open **Setup** again. **Updates** should name the newer version.

If the newer version does not start, the CRM stays away until you put the old program back. In the **Deployments** tab, click the three dots beside the last deployment that worked and choose **Rollback**. That puts back the program, not your data.

To know this, the CRM asks GitHub when it starts and every six hours. It sends nothing about your install. It asks which change is the newest, at the address git itself uses, and reads that version's number and title from its `versions.txt`. Neither counts against the 60 requests an hour that GitHub's API allows one internet address, which matters because what runs on Railway may share its address with others. The API's list of changes is asked only when that fails, or when the CRM cannot otherwise tell that it runs one of our versions.

When it cannot look, **Updates** says why and when the CRM tries again by itself: after 15 minutes, or later when GitHub asks it to wait longer. **Check now** looks at once, but asks GitHub nothing while GitHub has asked to wait. The service's logs on Railway have a line starting with `could not look for a newer version`, with GitHub's answer.

Versions before 16 used only the API's list. If one keeps saying *Could not look*, update it once by hand, as above.

The CRM does not update itself, even with the switch on, while it cannot tell that it runs one of our versions: a copy with changes of its own would lose them.

These steps follow Railway's documentation on [template updates](https://docs.railway.com/templates/updates), [deploys from GitHub](https://docs.railway.com/deployments/github-autodeploys) and [rollback](https://docs.railway.com/deployments/deployment-actions), and have not been run on a real account.

## Forgot your password?

Press **Forgot password?** on the sign-in page and type your email. A code comes by email; type it on that same page with a new password.

If no email comes, reset it yourself. The page names `./reset-password.sh`, which is for installs made with `./install.sh`. On Railway:

1. In the service's **Settings**, set the custom start command to `/qcore reset-password -datadir /data you@example.com`, and deploy.
2. Open the deploy logs. They show `Temporary password:`; if it shows more than once, the last one counts.
3. Remove the custom start command and deploy again.
4. Sign in with the temporary password, then change it under **Setup**.

This follows Railway's documentation and has not been run on a real account.

## Gmail

The **Gmail** tab shows the exact redirect address for your copy, and takes the client ID and secret. To set them outside the CRM, add `QCORE_GOOGLE_CLIENT_ID` and `QCORE_GOOGLE_CLIENT_SECRET`, or `QCORE_GOOGLE_RELAY`, under the service's **Variables**. See [Host it](host.md#gmail-on-a-hosted-crm).

## How sign-in is protected

The same as on any host: see [Host it](host.md#how-sign-in-is-protected). Wrong passwords are counted per visitor; on Railway the CRM reads each visitor's address from the `X-Real-IP` header Railway adds.
