# Commandeer

A small Windows app that lets Claude black out one of your monitors and open your apps and games when you ask.

- **"Turn left monitor off"** covers that monitor with solid black. Windows don't get moved around.
- **One monitor always stays on** by default. Asking for the other one swaps them.
- **Optional setting** to let every monitor go black. It is off by default, and only the person at the PC can change it.
- **Emergency key: Ctrl+Alt+B** brings every monitor back. It can't be changed. If another program already uses that key, blacking out every monitor stays locked.
- **"Open Steam"** opens installed apps, Steam games and Store apps by name.
- Claude can only use it while the app is open.

## Pairing

1. Open the app. The first run downloads Cloudflare's `cloudflared` (about 55 MB) and checks it against GitHub's published SHA-256.
2. Press **Copy link**, then **Open Claude connectors**.
3. Add a custom connector and paste the link.

Keep the link private: anyone who has it can use these controls. The link changes each time the app restarts, so it has to be added again.

## Build

Needs Go. There are no other dependencies.

```
go test ./...
go build -trimpath -ldflags "-H windowsgui" -o Commandeer.exe .
```

On Linux or Mac, set `GOOS=windows GOARCH=amd64` for the build. `app_windows_amd64.syso` holds the Windows manifest. Rebuild it after changing `app.manifest`:

```
x86_64-w64-mingw32-windres app.rc -O coff -o app_windows_amd64.syso
```

## Known issues

- The app isn't signed, so Windows may show a warning.
- "Off" means a black screen, not cut power. The backlight stays on.
- A game in exclusive fullscreen may show over the black screen.
- The link changes on every restart. Cloudflare's free quick tunnels have no uptime guarantee.

## Licence

GPL-3.0. See [LICENSE](LICENSE).
