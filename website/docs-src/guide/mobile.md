---
description: Use Alma on iPhone and Android, paired with Alma on your computer through Remote Access, end-to-end encrypted.
---

# iPhone and Android

The phone apps are a window onto Alma on your computer (or on an [Alma Server](/guide/server)). Your chats, models, tools and [herdr agents](/features/herdr) stay where they are; the phone reads them, writes to them and gets a notification when an agent needs you.

## Install

- **iPhone and iPad**: join the beta on [TestFlight](https://testflight.apple.com/join/rSzrhtBH).
- **Android**: download the APK from the [download page](https://alma.now/#download) and open it. Android asks once to allow installs from your browser.

## Pair with your computer

1. On the computer, open **Settings › Remote Access**.
2. Sign in to your Alma account (or paste a relay token from [community.alma.now](https://community.alma.now/connect-desktop)). The relay is free for Alma users.
3. Turn it on. A pairing QR code appears.
4. Scan it with the phone's camera, or paste the link into the app's **Settings › Connection**.

That's it: no port forwarding. The computer keeps an outbound connection to the relay, and the phone reaches it from anywhere.

::: tip Same Wi-Fi
On the same network the phone connects to the computer directly and only falls back to the relay when it can't. If a firewall blocks the port, Remote Access says so and shows how to allow it.
:::

## Security

- **End-to-end encryption** (on by default) means the relay only ever sees ciphertext. The key travels in the QR code, so show the code only to your own phone.
- The pairing link grants full access to that Alma. **Regenerate** it to cut off every paired phone at once, or remove a single phone from the list under the code.

## Self-hosted relay

To keep everything on your own infrastructure, deploy the relay yourself (Docker or Cloudflare Workers, behind HTTPS), then in **Remote Access** choose **Use a self-hosted relay** and enter its address. Paired phones follow the computer's relay; pair again after switching.

## Several computers

A phone can pair with more than one computer; switch between them in the app's Settings. One pairing serves one computer at a time: if a second Alma signs in with the same pairing, it takes over and the first one stays disconnected until you choose **Use this computer** on it.

Importing a backup keeps the computer's own pairing: a computer restored from another one's backup gets a pairing code of its own, so scan its QR code to add it. If a computer still shares a pairing with another (it was restored with Alma 0.4.2929 or earlier), choose **Regenerate** under Remote Access on it and scan the new code.

## What the phone can do

- Read and continue every chat, with the same models and tools as the desktop
- See every herdr agent, which ones need you, and answer them
- Notifications when a reply finishes or an agent is waiting
- Quota Left: what remains of each subscription signed in on the computer, and when it resets (Settings, or More in the agents list)
- Voice input: understood on the phone itself, or by the speech service set up in Alma on your computer, when you choose Your computer in its settings
- Usage: the tokens and estimated cost of your Alma chats, by provider and by model; coding agents' own sessions are not counted
- Remote Screen: see and control the computer's screen, on macOS, Windows or Linux
