# Put it on Railway

[Railway](https://railway.com) runs the CRM for you, keeps its disk, and gives it an `https` address. You need no server and no Docker of your own.

These steps follow Railway's documentation as of December 2026. The CRM's side of them is tested by starting it the way Railway does; the steps have not yet been run on a real Railway account.

## Install with the button

<!-- The template address goes here, once. When it exists: put it in place of TEMPLATE_ADDRESS, take the button line out of this comment, and delete the "not here yet" line below.
[![Deploy on Railway](https://railway.com/button.svg)](TEMPLATE_ADDRESS)
-->
**The button is not here yet.** It opens a Railway *template*, which the owner of this repository [makes once](#make-the-template-once). Until then, follow the [steps by hand](#what-you-need).

With the button, Railway attaches the disk and makes the web address for you:

1. Select the button and sign in to Railway. It shows the CRM as one service.
2. Beside the line that says a variable value is needed, select **Configure**. Type your email as `QCORE_OWNER_EMAIL`, and leave `PORT` as it is.
3. Select **Deploy**. This starts a real service, which Railway charges for. The first build takes a few minutes.
4. Open the service, then its first deployment and its **Deploy Logs**. Copy the password after `Temporary password:`. It is shown once, at the first start only.
5. Open the service's address, under **Settings > Networking > Public Networking**. Sign in with your email and that password, then change the password under **Account**.

If the **Gmail** tab later shows a redirect address that is not your web address, deploy once more: the CRM learns its address when it starts.

**Who can use it.** This repository is private, so the button works only for someone whose GitHub account can read it and is connected to Railway with access to it. In Railway's [account settings](https://railway.com/account), **Edit Scope** in the GitHub panel gives that access. Railway's documentation says a template can hold a private repository and that the person installing needs this access. It does not say what anyone else sees; expect the install to be refused.

### Make the template once

For the owner of this repository. The template stays unlisted: only people with its address find it.

1. Open [Templates](https://railway.com/workspace/templates) in Railway and select **New Template**.
2. Select **Add New**, then **GitHub repo**, and pick this repository. If it is not in the list, give Railway access to it with **Edit Scope**, as above.
3. In the service's **Variables**, add two:
   - `QCORE_OWNER_EMAIL`: leave the value empty and mark it required, with the description *The email you will sign in with*. Do not type your own email: everyone who uses the template would get it.
   - `PORT`: the value `8080`.
4. In the service's **Settings**, turn on public networking with **HTTP**. If it asks for a port, give `8080`.
5. Right-click the service, select **Attach Volume**, and give the mount path `/data`.
6. Select **Create Template**. On the templates page, copy the template's URL. Do not select **Publish**: that lists it in Railway's public marketplace.

These steps and the button's follow Railway's [template documentation](https://docs.railway.com/templates/create) and have not been run on a real account; a label may differ a little.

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

1. Open the service's first deployment and its **Deploy Logs**. Find the line `Temporary password:`, under `Account made for` your email. It is shown once, at the first start only.
2. Open the address, and sign in with your email and that password.
3. Under **Account**, change the password straight away: the temporary one stays readable in the logs.

You are now in the CRM. It starts with sample rows, so there is something to click.

The CRM holds one account, and it is yours: **Create an account** on the sign-in screen is refused for everyone else. If you cannot find the line in the logs, see [Forgot your password?](#forgot-your-password).

## Use your own domain

1. Under **Settings > Networking > Public Networking**, select **+ Custom Domain** and type the name, such as `crm.example.com`.
2. Railway shows two DNS records, a `CNAME` and a `TXT`. Add both where your domain is managed. The domain does not work with only one of them.
3. The certificate arrives by itself, usually within the hour.
4. Under the service's **Variables**, add `QCORE_PUBLIC_URL` with the value `https://crm.example.com`, and deploy. This is the address the **Gmail** tab uses.

## Keep your data

Your data lives in the volume and stays across deploys and restarts. Deleting the volume, or the service with it, erases the data.

Railway can save copies of a volume: open the service's **Backups** tab to make one or to set a daily, weekly or monthly schedule. **Account**, then **Export all data**, downloads everything as one file as well.

Run one copy of the service, which is how Railway starts it. Railway cannot share a volume between copies.

## Updates

On Railway an update is a new deploy. Railway deploys by itself each time a change lands on the branch it follows, and the CRM is away for a few seconds while it swaps over.

- To choose when: in the service's **Settings**, turn the automatic deploys off. Then deploy by hand from the command palette with **Deploy Latest Commit**.
- Installed with the button: by Railway's documentation it does not deploy by itself at each change. Railway shows in the project that an update is available, and you choose when to take it.
- The **Update** section under **Account** is for installs made with `./install.sh`. On Railway it has no button, and its line about `./update.sh` does not apply.

## Forgot your password?

The sign-in screen names `./reset-password.sh`, which is for installs made with `./install.sh`. On Railway:

1. In the service's **Settings**, set the custom start command to `/qcore reset-password -datadir /data you@example.com`, and deploy.
2. Open the deploy logs. They show `Temporary password:`; if it shows more than once, the last one counts.
3. Remove the custom start command and deploy again.
4. Sign in with the temporary password, then change it under **Account**.

This follows Railway's documentation and has not been run on a real account.

## Gmail

The **Gmail** tab shows the exact redirect address for your copy, and takes the client ID and secret. To set them outside the CRM, add `QCORE_GOOGLE_CLIENT_ID` and `QCORE_GOOGLE_CLIENT_SECRET`, or `QCORE_GOOGLE_RELAY`, under the service's **Variables**. See [Host it](host.md#gmail-on-a-hosted-crm).

## How sign-in is protected

The same as on any host: see [Host it](host.md#how-sign-in-is-protected). Wrong passwords are counted per visitor; on Railway the CRM reads each visitor's address from the `X-Real-IP` header Railway adds.
