# TPS (ThePornStash)

<p align="center"><img src="assets/logo.png" width="160" alt="TPS logo"></p>

ThePornDB 镜像站（Go + Postgres）：数据直连 ThePornDB API，
磁力资源聚合与 115 离线下载。

每版更新点见 [CHANGELOG.md](CHANGELOG.md)（同步发 GitHub Release）。
新增资源站插件见 [PLUGIN.md](PLUGIN.md)（声明式 JSON 插件，后台上传；
仓库 `plugins/` 有 AvGood / JavDB / SkrBT 现成插件，支持进详情页抓磁力）。

## 功能

1. **数据来源**：只用 ThePornDB，列表/浏览/详情/筛选联想每次直连 TPDB API
   拿最新数据（不缓存），首页排序照 TPDB Sort 菜单（默认 Most Relevant，显式传 orderBy=most_relevant），共 9 种排序。
   页面路由照 TPDB：`/scenes`、`/performers`、`/performer-sites`、`/sites`、
   `/tags`、`/scenes/<slug>` 详情整页、`/settings/<tab>` 设置整页。
   TPDB 只读 Token 不支持搜索参数时自动降级重试，错误显示在页面上并可重试。
2. **首页**：卡片严格照 ThePornDB 卡片（白卡圆角轻阴影、海报占满卡宽自然比例不裁剪；
   海报底部深色半透明条左日期 `yyyy.mm.dd` + 时长 `hh:mm:ss`、右片商小 logo + 片商名；
   下面白底片名、细分隔线、演员药丸：女性浅粉底 ♀、男性浅蓝底 ♂，卡片上不堆标签）。
   选择框默认隐藏，点「多选」才显示选择框和批量栏（目录下拉 + 批量下载）。
   左侧筛选栏 1:1 照 TPDB（Search/Exclude/Hash/Tags/Performers/Performer
   Genders/Date/Site/Directors/Duration/Favourite/Collected，实体输入带 API
   联想下拉），可收起（状态记住）；收藏/已收集为本地标记存数据库，在详情页标记。
3. **资源来源**：点开详情后按推导番号（欧美命名如 `BrazzersExxtra.21.02.01`，
   或日式番号）去 **AvGood（欧美分类 c/513）**、**JavDB** 和 **SkrBT（skrbtso.cc）** 三源并发搜同番号，番号多变体+匹配打分过滤无关结果、按 btih 去重，
   磁力聚合排序：**4K 中字 ＞ 4K ＞ 1080p 中字 ＞ 1080p ＞ 720p**（同档按大小）。
   还可通过插件系统新增资源站（设置 → 插件上传 JSON，见 [PLUGIN.md](PLUGIN.md)），
   启用的插件与启用的内置源一起并发搜索、统一打分去重排序。
   内置 AvGood / JavDB / SkrBT 可分别开关（设置 → 数据源 → 资源站，默认全开）：
   装了同名插件时关掉对应内置源即可避免同一站重复搜索，关掉的源不搜、
   也不出现在搜索记录里；改开关后磁力缓存按新源组合自动重搜。
   三个内置源全关且无启用插件时，详情页会提示未启用任何资源源。
4. **下载到 115**：详情一键离线、首页勾选批量离线（每部取最佳资源）。
   115 登录支持**粘贴 Cookie** 或**扫码（网页/安卓/iOS/iPad/电视等终端）**。
   多个下载目录（浏览 115 文件夹添加）+ 自定义规则
   （片商/标题/番号/标签/演员/分辨率/中字/来源，优先级命中）。
5. **缓存**：影片数据不缓存，直连 TPDB API；图片直接用 TPDB CDN 地址由浏览器缓存；
   只有磁力资源链接缓存在 Postgres（永久缓存，详情页显示「缓存」标记，
   「重新搜索资源」强制刷新）。新增/启停插件、开关内置源后，
   缓存按新源组合自动失效重搜，不会误用旧源组合的结果。
6. **网络**：设置页「网络」可填代理（http/socks5，含用户名密码）、
   trawl 与 FlareSolverr 地址。资源搜索与 TPDB API 走代理
   （图片 CDN 浏览器直连）；搜索遇 Cloudflare 拦截自动先 trawl
   后 FlareSolverr 过墙，SkrBT 配了过墙通道直接首抓。
   compose 的 `HTTP_PROXY` 作默认，设置页优先。磁力预览可配
   qBittorrent 兜底（设置 → 网络 → qBittorrent）：暂停添加只读
   文件清单、读完删任务不删文件；优先方式自动/优先 qB/不用 qB。
7. **日志**：顶栏「日志」查看最近日志（自动刷新），可导出 `.txt` 发给开发者排查；
   API Key、Cookie、密码、sign/token 等敏感值自动打码。

## 安装（威联通 / 任意 Docker）

把仓库里的 `docker-compose.yml` 复制到 NAS，改好 `APP_PASSWORD` 和数据库密码
（`DATABASE_URL` 与 `POSTGRES_PASSWORD` 两处一致）后执行 `docker compose up -d` 即可，
不需要下载源码。compose 包含 tps + postgres 两个服务，
数据在 `/share/Container/tps/pgdata`，备份拷这个目录。

打开 `http://NAS的IP:19090`，进「设置」填 ThePornDB API Key，
扫码或粘贴 Cookie 登录 115，添加下载目录和规则，即可使用。

镜像：`ghcr.io/herman98521/tps:latest`

容器图标：TPS 在容器端口免登录提供 `/favicon.ico`、`/favicon.png`、
`/apple-touch-icon.png`（TPS logo），镜像也带
`org.opencontainers.image.logo`（https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png）等 OCI 标签；Docker Copilot 等面板
更新/重建容器后即可探测并显示 TPS logo，不再是默认方块图标。

## 配置

| 环境变量 | 说明 |
|---|---|
| `DATABASE_URL` | Postgres 连接串（必填） |
| `APP_PASSWORD` | 网页访问密码，强烈建议设置 |
| `TPDB_API_KEY` | 也可在网页设置页填（存数据库） |
| `JAVDB_BASE` / `AVGOOD_BASE` | 镜像站地址（站点换域名时改） |
| `HTTP_PROXY` / `HTTPS_PROXY` | NAS 出网代理；115 域名建议放进 `NO_PROXY` 直连 |

所有状态（设置、115 Cookie、目录、规则、缓存、任务、收藏标记）在 Postgres 里。
**不要把数据库目录或 Cookie 发给任何人。**

## 已知限制

- AvGood/JavDB/SkrBT 是网页抓取，站点改版、Cloudflare 拦截、需要登录时会搜不到，
  详情页会显示具体错误；可在设置里换镜像地址。
- 115 离线接口是非官方网页接口，可能触发验证码（先在 115 网页端手动加一次过验证）
  或随官方调整失效；扫码选 Windows/Mac 端可能已被官方下架，推荐网页/安卓端。
- 实体筛选（片商/演员/标签/导演）多选带 ID 传 TPDB 服务端过滤（AND 开关对应 tag_and/performer_and/director_and），日期为单日期+操作符、时长为分钟+操作符，均可组合；收藏/已收集
  在当前页本地过滤。
- 番号推导对欧美站按「片商.年.月.日」命名，个别站命名不同可能搜不到资源。
- 无用户系统，靠 `APP_PASSWORD` 保护；不要直接暴露到公网。
