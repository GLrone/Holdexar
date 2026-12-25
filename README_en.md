<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="web/public/assets/site_logo_light.png">
  <img src="web/public/assets/site_logo_dark.png" alt="Holdexar" width="180">
</picture>

# Holdexar

**Local Steam Multi-Region Price Tracker & Historical-Low Alert Terminal**

[简体中文](README.md) | **English**

[![Latest Release](https://img.shields.io/github/v/release/GLrone/Holdexar)](../../releases/latest)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Vue 3](https://img.shields.io/badge/Frontend-Vue%203-42b883?logo=vuedotjs&logoColor=white)](https://vuejs.org)
[![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-0078D4?logo=windows&logoColor=white)](https://github.com)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

</div>

<p align="center">
  <img src=".github/assets/preview.png" alt="Holdexar Steam multi-region price comparison and historical-low tracker UI preview" width="100%">
</p>

## What it does

- **Multi-region pricing.** Covers 41 Steam regions. New installs turn on China, India, South Asia (PK), and Ukraine by default; existing databases keep whatever you picked. Shows local prices, discounts, historical lows, and CNY conversions across 39 currencies.
- **Alerts.** Set rules on price, discount, or historical low. Notifications land in the app bell or optional SMTP email.
- **Wishlists and accounts.** A public `SteamID` is enough to sync a wishlist. Local encrypted login adds achievements, family sharing, and purchase history. Supports optional on-demand local extension plugins.
- **Deals and bundles.** Tracks Epic free games, Humble Choice monthly and store bundles, Fanatical and Green Man Gaming bundles, Game Pass additions/departures, Steam freebies, and upcoming sale dates.
- **Optional proxies.** Direct connection is the default. You can add your own Clash subscription (none is included).
- **Import and export.** Exports Excel files, HTML reports, and posters. You can also import a previously exported HTML or Excel report just to browse its prices (not monitored, not refreshed). LAN access is off by default and requires a password if turned on.

## Quick start

1. Grab `Holdexar-win64-v*.zip` from [Releases](../../releases/latest). Check the hash with `Get-FileHash Holdexar-win64-*.zip -Algorithm SHA256`.
2. Unzip to a writable folder such as `D:\Holdexar` (not a read-only system folder) and open `Holdexar.exe`. Builds are unsigned, so SmartScreen or Smart App Control may warn you; verify the source and checksum or build from source below.
3. No login is needed to browse Game Store, star games, or paste store links. If someone shared an HTML/Excel report with you, import it inside Game Store to view saved prices and sorting (display only).
4. Auto-discovery starts in active mode and adds popular and discounted titles automatically. Switch to Shadow Preview under Auto-Crawl if you want to review candidates first.
5. In-app updates notify you by default but do not auto-download (Beta channel is optional). Failed updates roll back and leave `data/` alone. Delete the folder to uninstall.

## Privacy and network

There is no Holdexar server, account system, or telemetry. Main-app data sits in a local SQLite file under `data/`. Login passwords are only held in memory during Steam auth and are not written to disk or logs. Saved credentials are encrypted, using a DPAPI-protected master key by default on new Windows installs.

Outbound requests go directly to: Steam APIs and CDNs, Augmented Steam, `open.er-api.com`, Frankfurter, Epic, GamerPower, Humble, Fanatical, Green Man Gaming, GameBundleGuardian, DekuDeals, Microsoft / Xbox Game Pass, Barter.vg, GitHub JSON feeds, optional SteamPY/SteamCICI, GitHub Releases and mirrors (for updates and on-demand kernel download), IP probes (`api.ipify.org`, `ip-api.com`, etc.), and any Clash or SMTP endpoints you configure. Any optional local plugin you install separately defines its own network endpoints.

**Optional userscript in HTML reports.** Exported HTML reports embed `steamhl-helper.user.js`. It does not auto-install; it only runs if you manually load it into Tampermonkey. When enabled on `store.steampowered.com` or `steamcommunity.com`, it reads `steamLoginSecure` and `steamRefresh_steam` via `GM_cookie`, reads family-group state via `unsafeWindow`, and saves any optional Steam Web API Key in **plaintext** inside Tampermonkey storage (you can clear it from the script menu). Requests go straight from your browser to the `@connect` hosts (Steam, Augmented Steam, `open.er-api.com`, Epic, SteamPY/SteamCICI). Nothing is sent to Holdexar.

**Issues and security.** Please keep credentials, cookies, and database files out of public comments. For updates and questions, use [Releases](../../releases/latest) or the community [QQ group](https://qm.qq.com/q/yVrMZEzIKA).

## FAQ

<details>
<summary>Is my account or purchase data uploaded anywhere?</summary>
No. There is no Holdexar backend; credentials and history stay inside your local `data/` directory.
</details>

<details>
<summary>Why does Windows warn about SmartScreen or Smart App Control?</summary>
Portable builds are unsigned. Confirm the file came from official Releases with matching SHA-256, keep system protections enabled, or compile from source.
</details>

<details>
<summary>Requests time out, spin, or fail with rate limits?</summary>
If a VPN/accelerator uses TUN mode, bypass `127.0.0.1` or temporarily disable TUN. High-frequency requests can also hit Steam rate limits; optional Clash subscriptions help distribute traffic.
</details>

<details>
<summary>Missing prices right after launch — do I have to log in?</summary>
No login is required to track games; wishlist sync only needs a public `SteamID` (login is only for wallet/bills/private library). Refreshes run every 6 hours by default.
</details>

## Build from Source

Requires Windows 10/11, Go ≥ 1.27, Node.js ≥ 22.13, and WebView2 Runtime:

```powershell
git clone https://github.com/GLrone/Holdexar.git && cd Holdexar
Push-Location web && npm ci && Pop-Location
.\dev-go-native.bat -dev        # native window + HMR (backend only: cd server-go && go run ./cmd/serverd)
cd server-go && go test -count=1 ./...
```

## License & Notices

- **License:** **GNU GPLv3** (see [LICENSE](LICENSE), [NOTICE.txt](packaging/licenses/NOTICE.txt), and [THIRD_PARTY_LICENSES.txt](packaging/licenses/THIRD_PARTY_LICENSES.txt), including Inter / JetBrains Mono SIL OFL 1.1).
- **Projects & lists:** [mihomo](https://github.com/MetaCubeX/mihomo) (GPL-3.0), [go-pinyin](https://github.com/mozillazg/go-pinyin) and [pinyin-data](https://github.com/mozillazg/pinyin-data) (MIT), [Augmented Steam](https://github.com/IsThereAnyDeal/AugmentedSteam), [Steam_Buff](https://github.com/SuCaiJun/Steam_Buff) (GPL-3.0-or-later), [HoldexarPlus](https://github.com/Solvora-orbit/HoldexarPlus) (GPL-3.0), [EpicFreeGamesList](https://github.com/josephmate/EpicFreeGamesList), [humble_retriever](https://github.com/Appsolutely-Wonderful/humble_retriever), [Humble-monthlies](https://c12h.github.io/HumbleBundle/Humble-monthlies.html), [Frankfurter](https://github.com/hakanensari/frankfurter), [steam-family-game-analysis](https://greasyfork.org/scripts/588235) (SmallRob · GPL-3.0), [SteamRedeemKeys](https://greasyfork.org/scripts/32718) (Makazeu).
- **Data sources:** [Augmented Steam Rates](https://api.augmentedsteam.com), [ExchangeRate-API](https://open.er-api.com), [Barter.vg](https://barter.vg), [GamerPower](https://www.gamerpower.com).
- Not affiliated with Valve / Steam, Epic Games, or Humble Bundle.
