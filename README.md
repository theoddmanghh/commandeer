<img src="logo.png" alt="Commandeer logo: two monitors, one lit and one black" width="96">

# Commandeer

A small Windows app that lets Claude black out one of your monitors and open your apps and games when you ask.

- **"Turn left monitor off"** covers that monitor with solid black. Windows don't get moved around.
- **One monitor always stays on** by default. Asking for the other one swaps them.
- **Optional setting** to let every monitor go black. It is off by default, and only the person at the PC can change it.
- **Set up monitors** to use up to 6 and give them your own names, like "turn TV off". It starts with two: left and right.
- **Emergency key: Ctrl+Alt+B** brings every monitor back. It can't be changed. If another program already uses that key, blacking out every monitor stays locked.
- **"Open Steam"** opens installed apps, Steam games and Store apps by name.
- Claude can only use it while the app is open.

## Download

Get `Commandeer.exe` from the [latest release](https://github.com/theoddmanghh/commandeer/releases/latest). Microsoft Defender may warn you, because the app isn't signed.

## Pairing

1. Open the app. The first run downloads Cloudflare's `cloudflared` (about 55 MB) and checks it against GitHub's published SHA-256. Later starts check it again and update it when Cloudflare releases a new one.
2. Press **Copy link**, then **Open Claude connectors**.
3. Add a custom connector and paste the link.

**Copy message for Claude** copies the link with an explanation of what it is and what Claude can do with it. Paste it into a chat if you want Claude to walk you through pairing. Pasting it doesn't pair the app by itself: the link still has to be added as a connector.

Keep the link private: anyone who has it can use these controls. The link changes each time the app restarts, so it has to be added again.

## Security and privacy

- The app listens only on your own PC. The way in from outside is the pairing link, which holds a random 192-bit secret that is new on every start. Anything else gets a 404.
- Someone with your link could black out monitors, list your installed apps and open them. They can't read files, type, click, run commands or see your screen through it.
- If the link gets out, press **New link** or close the app. The old link stops working straight away.
- It has no accounts, analytics or tracking. It contacts GitHub (to get and check `cloudflared`) and Cloudflare (for the tunnel). Those two see your IP address, as any website does. What Claude asks for and the replies pass through Cloudflare.
- Settings stay in `%LocalAppData%\Commandeer`.

## Build

Needs Go. There are no other dependencies.

```
go test ./...
go build -trimpath -ldflags "-H windowsgui" -o Commandeer.exe .
```

On Linux or Mac, set `GOOS=windows GOARCH=amd64` for the build. `app_windows_amd64.syso` holds the icon, version details and Windows manifest. After changing the version or `app.manifest`, remake it and `logo.png` with:

```
go run ./tools/resources
```

## Known issues

- Microsoft Defender may warn you when you download or open the app, because it isn't signed.
- "Off" means a black screen, not cut power. The backlight stays on.
- A game in exclusive fullscreen may show over the black screen.
- The link changes on every restart. Cloudflare's free quick tunnels have no uptime guarantee.
- If Claude can't connect to a brand new link, wait a minute and try again.

## Licence

GPL-3.0. See [LICENSE](LICENSE).
