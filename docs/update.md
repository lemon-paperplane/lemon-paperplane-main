# 自动升级

发现新版本 → 后台下载并校验 → 提示「新版本已准备好」→ 点「更新并重启」→ 几秒后程序以新版本重新打开。
Mac 不用打开 DMG 拖拽，Windows 不用点安装向导，Linux 无头版原地换文件重启；客户端还能让连着的远程服务器一键升级。

## 1. 版本号

- 版本号 = `<Xcode 工程 MARKETING_VERSION 的主.次>.<main 的提交数>`，如 `0.1.15`。**每次提交到 main 自动加一**。
- 云端（`.github/workflows/build.yml` 的「版本号」任务，完整拉取历史）和本机 `build.sh` / `build.ps1` 用同一个算法，同一个提交算出的版本号相同。推 `v0.2.0` 标签时用标签。
- Mac 的 `CFBundleVersion` = 版本号最后一段；Windows 安装包 / 程序版本、Linux 无头版、内核 `system.info.version` 都用这个版本号。
- 判断有没有更新：清单里的版本号**比自己新**（按数字逐段比较）就升级到它。本机构建如果比云端的新（还没推送的提交），不会被「降级」。
- 安卓版：`versionName = 0.1.<手机版仓库提交数>`，`versionCode = 1000 + 提交数`（比以前的 `100 + 构建序号` 大，能覆盖安装）。

## 2. 发布与清单

每次 main 构建，「最新构建」发行版（`latest-build`）里除了安装包，还有：

| 文件 | 内容 |
|---|---|
| `LemonPaperplane-<版本>-macos.zip` | 升级用：zip 里就是 `LemonPaperplane.app`（DMG 照旧给首次安装用） |
| `update.json` | `{product, version, commit, publishedAt, notes, assets: {键: {name, size, sha256}}}` |
| `update.json.sig` | `update.json` 原始字节的 Ed25519 签名（base64） |

安装包键名：`darwin-universal`、`windows-x64-setup` / `windows-arm64-setup`、`windows-x64-zip` / `windows-arm64-zip`、`linux-<架构>`（amd64、arm64、armv7、armv6、386、riscv64、loong64、ppc64le、s390x、mips64le）。安卓版仓库的 `update.json` 里是 `android`。

签名私钥在仓库 Secrets `UPDATE_SIGNING_KEY`（主仓库和手机版仓库同一把），备份在 `~/Documents/LemonPaperplane-更新签名密钥`；公钥编在内核 `internal/update` 和安卓 App 里。**没有正确签名的清单一律不认**，所以清单和安装包走第三方加速镜像也是安全的。

## 3. 下载

- 地址：官网 `https://product.lemonit.cn/lemon-paperplane/releases/latest-build/<文件>`（官网仓库 lemon-product-portal 的启动器每 10 分钟从 GitHub 同步「最新构建」，`update.json` 验签通过、清单里的安装包全部下到官网后，才把 `latest-build/` 指到这次构建；手机版在 `latest-build/android/`）；备用 `https://github.com/lemon-paperplane/lemon-paperplane-main/releases/download/latest-build/<文件>`。
- 顺序：官网一次 → GitHub 直连重试 3 次（间隔 2、4 秒）→ 公共加速镜像依次各试一次（`https://gh-proxy.com/`、`https://ghfast.top/`、`https://ghproxy.net/`，前缀 + 完整 GitHub 地址；2026-12 实测 gh-proxy.com 约 960 KB/s，GitHub 直连约 170 KB/s）→ 都不行就报「更新失败」。清单从哪里下到，安装包就先从哪里下（从镜像下到时：那个镜像 → 官网 → 其他镜像 → GitHub）。镜像列表可以在设置 `updateMirrors` 里换。
- 官网比 GitHub 最多晚一个同步周期：刚推送的构建可能先从 GitHub 出现，官网同步完后客户端下一次检查就会从官网取到。
- 下到 `$DATA/updates/<版本>/<文件>.part`，断点续传（Range），60 秒没有数据算卡住换下一个来源；核对大小与 SHA-256 后改名。
- 启动 20 秒后第一次检查，之后每 6 小时；设置 `autoUpdate`（默认开）关掉后只在手动「检查更新」时查。

## 4. 怎么替换

| 种类 | 判断 | 做法 |
|---|---|---|
| `mac-app` | 内核在 `/Applications`（或 `~/Applications`）里的 `.app` 中 | 内核先解压 zip、核对签名完好、Bundle ID 相同；当前 App 是证书签名的，新 App 必须满足同一个签名要求（`codesign --verify -R`）。然后启动升级程序并退出；升级程序等内核退出、结束 App 里还在跑的进程，把旧 App 挪开、新 App 放回原位置（改过名时顺便换成新名字）、登记，最后 `open` 重新打开。失败时放回旧 App。 |
| `windows-setup` | 安装目录里有 `unins000.exe` | 升级程序等内核退出、关掉界面，`setup.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /NOCANCEL /LOG=…`，再从卸载信息里的安装目录打开 `LemonPaperplane.exe`（改名迁移时目录会变）。 |
| `windows-zip` | 免安装版 | 升级程序解压 zip 覆盖安装目录（去掉 zip 最外层文件夹）。 |
| `linux-binary` | Linux 无头版（单文件） | 内核自己：新文件放在旁边、确认 `新文件 version` 报出新版本号，原子替换自己；停掉运行后 `exec` 自己（PID 不变，systemd 下也能用）。目录不可写时报错（用有权限的账号 `paperplane update`）。 |
| 不能升级 | 开发构建、自定义数据目录（测试）、`PAPERPLANE_NO_UPDATE` | 状态里 `supported=false` 和 `reason`；仍会告诉你有新版本（`available`） |

- 升级程序 = 内核把自己复制成 `$DATA/updates/updater`，以 `updater __apply-update $DATA/updates/plan.json` 脱离内核启动（Windows 脱离 Job）；日志在 `$DATA/updates/apply.log`。
- `relaunch`：`ui` = 重新打开窗口（用户在这台电脑上点的）；`background` = 只在菜单栏 / 托盘（远程服务器、命令行）。
- **运行中的服务会被停掉**（内核退出 / 重启）。界面在点「更新并重启」前要确认。

## 5. 接口

| 操作 | 说明 |
|---|---|
| `update.status` | 这个内核（本机，或经网关时那台服务器）的升级状态 `UpdateStatus` |
| `update.check` | 马上检查（后台进行，结果看状态 / 事件） |
| `update.apply` `{relaunch}` | 更新并重启；没下载好就先下载、下好自动应用。远程可调（远程服务器一键升级），记审计日志；不给 MCP |
| `appupdate.status` / `appupdate.check` / `appupdate.apply` | 同上，但**永远是这台电脑上的 App**：经网关调用时由本机内核处理，不转发。界面里 App 自己的更新一律用 `appupdate.*` |

事件：本机内核发 `update.changed`（data = `UpdateStatus`）。**经网关连远程时，网关把本机的 `update.changed` 改名为 `appupdate.changed` 混进转发的事件流**，那条流里的 `update.changed` 则是服务器自己的。所以界面：连本机时 App 的状态看 `update.changed`；连远程时 App 看 `appupdate.changed`、服务器看 `update.changed`。

```jsonc
// UpdateStatus
{ "current": "0.1.15", "kind": "mac-app", "supported": true, "reason": "",
  "state": "ready",   // idle | checking | uptodate | available | downloading | ready | applying | error
  "latest": { "version": "0.1.18", "commit": "…", "publishedAt": "…", "notes": "提交说明第一行", "size": 33554432 },
  "percent": 100, "error": "", "source": "github" /* 或镜像主机名、cache */, "checkedAt": "…", "auto": true }
```

设置（`settings.update`）：`autoUpdate`（bool，默认 true）、`updateMirrors`（字符串数组，空 = 内置列表）。

命令行：`paperplane update [--check]`。内核在跑时交给内核（停掉运行、升级、重启）；没在跑时在本进程里查、下载、替换（Linux 无头版）。

## 6. 界面（Mac 与 Windows 一致）

- **新版本已准备好**（App 的状态 `ready`）：主窗口右下角常驻提示卡片（不自动消失）：「新版本 0.1.18 已准备好」+ 提交说明一行 +「更新并重启」「稍后」。「稍后」只在这次运行里不再弹，下次启动或又有更新的版本时再提示。菜单栏 / 托盘菜单顶部同样出现「更新并重启（0.1.18）」。
- **更新并重启**：本机有运行中的服务时先确认（「更新会停掉运行中的服务」，列出数量）→ `appupdate.apply {relaunch: "ui"}` → 显示「正在更新并重启…」，状态变成 `applying` 后界面自己退出（不再去拉起内核）。
- **设置 → 通用 → 更新**：当前版本、状态文字（检查中 / 已是最新 / 下载中 xx% / 已下载好 / 错误原因 / 不能自动升级的原因）、上次检查时间、「检查更新」按钮、「自动检查并下载新版本」开关（i 说明）。菜单栏 / 托盘菜单加「检查更新…」。
- **远程服务器一键升级**：连着远程服务器时读 `update.status`（服务器的）。服务器 `state` 为 `available` / `downloading` / `ready` 且 `supported` 时，服务器切换器里那台服务器的行和「设置 → 服务器」里显示「服务器有新版本 0.1.18」+「升级服务器」。点了先确认（服务器上运行中的服务会被停止）→ `update.apply {relaunch: "background"}` → 显示「X 正在升级，完成后自动重连…」，每 3 秒重试 `gateway.open`，连上且版本变了提示「已升级到 0.1.18」；3 分钟连不上提示超时。服务器 `supported=false`（如开发构建）时只显示版本，不给按钮。
- 文案键：`update.*`、`server.update.*`（shared/i18n）。

## 7. 安卓版

- 启动后与每 6 小时查「最新构建」的 `update.json`（同一把密钥验签；先官网 `…/releases/latest-build/android/`，再手机版仓库 GitHub → 镜像），比自己新就在「更多」页顶部提示「新版本 x 可以安装」→「下载并安装」：下载 APK（显示进度）、核对 SHA-256，用 `PackageInstaller` / `ACTION_VIEW` 交给系统安装（安卓要求安装那一下必须用户确认；第一次要允许「安装未知应用」，引导去设置）。
- 连着的服务器有新版本时，服务器详情里同样有「升级服务器」（调服务器的 `update.apply`，`relaunch: "background"`）。

## 8. 测试开关（只在设置了 `PAPERPLANE_DATA_DIR` 的隔离环境里生效）

`PAPERPLANE_UPDATE_BASE`（本地发行目录，设了就不走官网和镜像）、`PAPERPLANE_UPDATE_PUBKEY`（测试公钥）、`PAPERPLANE_UPDATE_FORCE`（允许不在「应用程序」里的 App）、`PAPERPLANE_UPDATE_TEST_KIND` / `_TEST_KEY`（模拟某种安装方式）、`PAPERPLANE_UPDATE_NO_RELAUNCH`（不重新打开）。端到端测试覆盖：替换可执行文件并原地重启（PID 不变、运行被停）、经网关区分 `appupdate.*` 与 `update.*` 及事件、Mac App 整体替换与签名要求不符时拒绝。

## 9. Mac 签名

App 用自签名 20 年证书签（`~/Documents/LemonPaperplane-Mac签名证书`，Secrets `MACOS_CERT_P12` / `MACOS_CERT_PASSWORD` / `MACOS_SIGN_IDENTITY`），签名要求 = `identifier "cn.lemonit.paperplane" and certificate root = H"<证书 SHA-1>"`，20 年内升级后钥匙串里的服务器密钥和隐私权限都不丢。本机 `build.sh` 自动用这张证书（临时钥匙串）。不能公证：别的 Mac 第一次打开仍要在「隐私与安全性」里放行（自动升级下载的文件不带隔离属性，不受影响）。从以前的临时签名版本换到证书签名版本时，钥匙串会最后弹一次。
