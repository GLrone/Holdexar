<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="web/public/assets/site_logo_light.png">
  <img src="web/public/assets/site_logo_dark.png" alt="Holdexar" width="180">
</picture>

# Holdexar

**本地 Steam 多区价格监控与史低提醒终端 · Local Steam Multi-Region Price Tracker**

**简体中文** | [English](README_en.md)

[![最新公开版](https://img.shields.io/github/v/release/GLrone/Holdexar)](../../releases/latest)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Vue 3](https://img.shields.io/badge/Frontend-Vue%203-42b883?logo=vuedotjs&logoColor=white)](https://vuejs.org)
[![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-0078D4?logo=windows&logoColor=white)](https://github.com)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

</div>

<p align="center">
  <img src=".github/assets/preview.png" alt="Holdexar Steam 多区比价与史低监控界面预览" width="100%">
</p>

## 主要功能

- **多区比价**：覆盖 Steam 41 个区，新装默认启用中国、印度、南亚、乌克兰 4 区（老库保留已有设置）。展示本币、折扣、人民币折算（39 种货币及历史汇率）和史低标记。
- **降价提醒**：按价格、折扣或史低设规则，走站内通知，可选配 SMTP 邮件。
- **愿望单与账号**：填公开 `SteamID` 同步愿望单；也可以在本地加密登录，拉取成就、家庭共享和账单；支持按需安装的本地扩展插件。
- **促销与捆绑包**：抓 Epic 喜加一、Humble Choice 月包和在售包、Fanatical / Green Man Gaming 捆绑包、Game Pass 进出库、Steam 免费游戏及大促倒计时。
- **代理可选**：默认直连，需要时挂自己的 Clash 订阅（不内置订阅源）。
- **导入导出**：可导出 Excel、HTML 报告和长图，也可在游戏商店导入已导出的报告浏览（只做展示，不进监控）。局域网访问默认关闭，开启后需设密码。

## 怎么用

1. 去 [Releases](../../releases/latest) 下 `Holdexar-win64-v*.zip`，顺手用 `Get-FileHash Holdexar-win64-*.zip -Algorithm SHA256` 对一下校验值。
2. 解压到桌面或 `D:\Holdexar` 这类可写目录（别放系统受保护目录），双击 `Holdexar.exe`。没签名可能弹 SmartScreen 或 Smart App Control，核对来源和校验值后按系统提示决定，或者直接照下面自己编译。
3. 不登录也能在「游戏商店」看目录、收藏关注、粘商店链接盯价；手上有别人分享的 HTML/Excel 报告，点「导入」就能看里面的价格和排序（不加监控）。
4. 自动发现默认是正式模式，会直接收录热门和特惠游戏。想先看名单再决定，去「自动抓取」切到「影子预演」。
5. 应用内支持校验更新，默认只提醒不自动下载（Beta 通道可选），升级中断会回滚并保留 `data/`。便携版删文件夹就卸干净了。

## 隐私、网络与安全

没有 Holdexar 后台服务器，不收账号信息，也不做统计上报。主程序数据全在本地 `data/` 的 SQLite 里；登录密码只在内存里用于鉴权，不落盘、不进日志。保存的凭据会加密，新装 Windows 默认用 DPAPI 保护主密钥。

联网时直连这些外部地址：Steam 接口与图片 CDN、Augmented Steam、`open.er-api.com`、Frankfurter、Epic、GamerPower、Humble、Fanatical、Green Man Gaming、GameBundleGuardian、DekuDeals、Microsoft / Xbox Game Pass、Barter.vg、GitHub 历史清单、可选 SteamPY/SteamCICI、GitHub Releases 及镜像（更新和按需下载内核）、IP 探测（`api.ipify.org`、`ip-api.com` 等），以及你自己填的 Clash 订阅和 SMTP。若你手动安装了本地扩展插件，插件自身的联网行为由该插件说明。

**HTML 报告里的可选油猴脚本**：导出的报告会带上 `steamhl-helper.user.js`，不会自动装，只有你手动导入 Tampermonkey 才会跑。启用后它会在 `store.steampowered.com` 和 `steamcommunity.com` 用 `GM_cookie` 读 `steamLoginSecure`、`steamRefresh_steam`，用 `unsafeWindow` 读家庭组状态；如果你手动填了 Steam Web API Key，会以**明文**存在油猴存储里（可在菜单里删）。请求由浏览器直连脚本 `@connect` 声明的域名（Steam、Augmented Steam、`open.er-api.com`、Epic、SteamPY/SteamCICI），不经过 Holdexar。

**安全与反馈**：发现安全问题别在公开评论区贴凭据、Cookie 或数据库文件，优先走 GitHub 私人反馈或联系维护者。日常问题可去 [Releases](../../releases/latest) 或 QQ 群（[申请入群](https://qm.qq.com/q/yVrMZEzIKA)）。

## 常见问题

<details>
<summary>数据安全吗？会上传账号或账单吗？</summary>
不会。没有 Holdexar 后台服务器，账单和凭据只存在本机 `data/` 目录里。
</details>

<details>
<summary>首次运行提示「Windows 已保护你的电脑」或被拦截？</summary>
安装包没签名，系统会弹提醒。确认下载自官方 Releases 且 SHA-256 对得上，按系统策略处理，或者自己拉源码编。
</details>

<details>
<summary>抓取超时、转圈或价格更新失败？</summary>
如果开了加速器或代理的 TUN 全局模式，把 `127.0.0.1` 放行，或者先关掉 TUN 再试。请求太密也可能被 Steam 限流，有需要可以挂自己的 Clash 订阅。
</details>

<details>
<summary>刚装好部分游戏没有价格，必须登录吗？</summary>
不用。不登录也能加游戏和盯价，同步愿望单只要公开 `SteamID`（登录只用于钱包、账单和私有库）。默认每 6 小时自动刷新，新加游戏会在首轮补齐。
</details>

## 源码运行

需 Windows 10/11、Go ≥ 1.27、Node.js ≥ 22.13 与 WebView2 Runtime：

```powershell
git clone https://github.com/GLrone/Holdexar.git && cd Holdexar
Push-Location web && npm ci && Pop-Location
.\dev-go-native.bat -dev        # 原生窗口 + 热更新（仅后端：cd server-go && go run ./cmd/serverd）
cd server-go && go test -count=1 ./...
```

## 协议与致谢

- **开源协议**：**GNU GPLv3**（见 [LICENSE](LICENSE)、[NOTICE.txt](packaging/licenses/NOTICE.txt) 和 [THIRD_PARTY_LICENSES.txt](packaging/licenses/THIRD_PARTY_LICENSES.txt)，含 Inter / JetBrains Mono 的 SIL OFL 1.1 声明）。
- **依赖与参考**：[mihomo](https://github.com/MetaCubeX/mihomo)（GPL-3.0）、[go-pinyin](https://github.com/mozillazg/go-pinyin) 与 [pinyin-data](https://github.com/mozillazg/pinyin-data)（MIT）、[Augmented Steam](https://github.com/IsThereAnyDeal/AugmentedSteam)、[Steam_Buff](https://github.com/SuCaiJun/Steam_Buff)（GPL-3.0-or-later）、[HoldexarPlus](https://github.com/Solvora-orbit/HoldexarPlus)（GPL-3.0）、[EpicFreeGamesList](https://github.com/josephmate/EpicFreeGamesList)、[humble_retriever](https://github.com/Appsolutely-Wonderful/humble_retriever)、[Humble-monthlies](https://c12h.github.io/HumbleBundle/Humble-monthlies.html)、[Frankfurter](https://github.com/hakanensari/frankfurter)、[steam-family-game-analysis](https://greasyfork.org/scripts/588235)（SmallRob · GPL-3.0）、[SteamRedeemKeys](https://greasyfork.org/scripts/32718)（Makazeu）。
- **外部数据源**：[Augmented Steam Rates](https://api.augmentedsteam.com)、[ExchangeRate-API](https://open.er-api.com)、[Barter.vg](https://barter.vg)、[GamerPower](https://www.gamerpower.com)。
- 独立开源项目，与 Valve / Steam、Epic Games、Humble Bundle 没有官方关系。
