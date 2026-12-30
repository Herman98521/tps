# TPS (ThePornStash)

<p align="center"><img src="assets/logo.png" width="160" alt="TPS logo"></p>

ThePornDB 镜像站（Go + Postgres）：数据直连 ThePornDB API，
磁力资源聚合与 115 离线下载。

每版更新点见 [CHANGELOG.md](CHANGELOG.md)（同步发 GitHub Release）。
新增资源站插件见 [PLUGIN.md](PLUGIN.md)（声明式 JSON 插件，后台上传；
仓库 `plugins/` 有 AvGood / JavDB / SkrBT 现成插件，支持进详情页抓磁力）。
从其他站爬的番号/磁力导入合并见 [IMPORT.md](IMPORT.md)（通俗说明，
下载模板表格照着填；设置 → 数据库 → 导入导出数据库也可下载模板表格）。

## 功能

1. **数据来源**：只用 ThePornDB，列表/浏览/详情/筛选联想优先由浏览器
   用本机/手机网络直连 TPDB API 拿最新数据（不缓存；需开代理，没开代理
   自动改 NAS 加载，省 NAS 上传流量），首页排序照 TPDB Sort 菜单（默认 Most Relevant，显式传 orderBy=most_relevant），共 9 种排序。
   页面路由照 TPDB：`/scenes`、`/performers`、`/performer-sites`、`/sites`、
   `/tags`、`/scenes/<slug>` 详情整页、`/settings/<tab>` 设置整页。
   TPDB 只读 Token 不支持搜索参数时自动降级重试，错误显示在页面上并可重试。
2. **首页**：卡片严格照 ThePornDB 卡片（白卡圆角轻阴影、海报占满卡宽自然比例不裁剪；
   海报底部深色半透明条左日期 `yyyy.mm.dd` + 时长 `hh:mm:ss`、右片商小 logo + 片商名；
   下面白底片名、细分隔线、演员药丸：女性浅粉底 ♀、男性浅蓝底 ♂，卡片上不堆标签）。
   选择框默认隐藏，点「多选」才显示选择框和批量栏（目录下拉 + 搜索选中资源 + 批量下载；
   可跨页勾选，「搜索选中资源」提交到 NAS 后台逐部搜索，切换页面/锁屏都不停，
   队列落库、重启续跑，页面只轮询进度和标记）。
   左侧筛选栏 1:1 照 TPDB（Search/Exclude/Hash/Tags/Performers/Performer
   Genders/Date/Site/Directors/Duration/Favourite/Collected，实体输入带 API
   联想下拉），可收起（状态记住）；收藏/已收集为本地标记存数据库，在详情页标记。
3. **资源来源**：TPS 无内置资源源，只靠插件搜索。点开详情后按推导番号
   （欧美命名如 `BrazzersExxtra.21.02.01`，或日式番号）用设置 → 插件里
   上传并启用的插件并发搜索（见 [PLUGIN.md](PLUGIN.md)），搜索词由插件
   `keyword_templates` 控制，匹配打分过滤无关结果、按 btih 去重，
   磁力聚合排序：已解包且内容匹配优先、无法解包排后，组内 **4K 中字 ＞ 4K ＞ 1080p 中字 ＞ 1080p ＞ 720p**（同档按大小），不匹配沉底。资源搜索优先用浏览器/手机网络抓资源站页面，NAS 提取匹配后永久缓存数据库；资源站不允许浏览器跨域读取时自动改 NAS 搜索。
   仓库 `plugins/` 保留了 AvGood / JavDB / SkrBT 三个插件文件，上传启用即可加回；
   没有启用任何插件时，详情页会提示未启用任何资源源。
4. **下载到 115**：详情一键离线、首页勾选批量离线（每部取最佳资源）。
   115 登录支持**粘贴 Cookie** 或**扫码（网页/安卓/iOS/iPad/电视等终端）**。
   多个下载目录（浏览 115 文件夹添加）+ 自定义规则
   （片商/标题/番号/标签/演员/分辨率/中字/来源，优先级命中）。
5. **缓存**：影片数据不缓存，浏览器直连 TPDB API（无代理时 NAS 代拉）；图片直接用 TPDB CDN 地址由浏览器缓存；
   只有磁力资源链接缓存在 Postgres（永久缓存，详情页显示「缓存」标记，
   「重新搜索资源」强制刷新）。原来已有资源的场景不自动重搜
   （模板/插件变了也不重搜），只有手动重新搜索才重搜；
   原来没搜到的，插件/模板变更后自动按新词重搜。搜到资源时后台会
   同时提前解包磁力（排队落库、重启不丢，详情页优先于自动获取，
   已解过的跳过，失败写明原因并几秒后自动重试、最多重试 3 次，
   3 次仍失败就不再自动重试、点「预览」可手动重试），
   文件清单存 preview_cache，点「预览」直接读库秒开，不用现等解包。
6. **网络**：设置页「网络」可填代理（http/socks5，含用户名密码）、
   trawl 与 FlareSolverr 地址。影片数据与资源搜索优先走浏览器/手机
   网络（图片 CDN 本就浏览器直连），NAS 只回资源条数/标记/缓存资源；
   没开代理或资源站跨域被拦时自动改 NAS 加载/搜索（NAS 侧走这里的代理）；搜索遇 Cloudflare 拦截自动先 trawl
   后 FlareSolverr 过墙（插件 `use_bypass=true` 时）。
   compose 的 `HTTP_PROXY` 作默认，设置页优先。磁力预览可配
   qBittorrent 兜底（设置 → 网络 → qBittorrent）：暂停添加只读
   文件清单、读完删任务不删文件；优先方式自动/优先 qB/不用 qB。
7. **日志**：顶栏「日志」查看最近日志（自动刷新），每条标明流量来源（蓝标 NAS 流量 / 绿标客户端流量 / 灰标 NAS 本机）和级别（正常/提醒/错误），白话排版，网络失败会提示检查 NAS 还是手机代理；可导出 `.txt` 发给开发者排查；批量搜索时多选栏下有进度条和「停止任务」按钮；
   API Key、Cookie、密码、sign/token 等敏感值自动打码。
8. **自动获取资源**：设置 → 系统 → 自动获取资源，后台按发布日期一天一天
   往前爬到最旧场景（防漏：不按页码偏移爬，每天一个分区复扫到无新场景，
   已处理场景记库去重），逐部搜索并存入本地数据库（已有资源的场景
   自动跳过）。持续爬取不分轮停：每轮先补最近几天新片（默认 7 天），再从
   保存的断点续爬往前，每爬 30 天回头补新，全部爬完后每 30 分钟补新一轮，
   只有手动停止才停；页面看阶段/正在爬的日期/断点/处理数/找到/没找到/
   跳过/失败和爬取历史（最近运行 + 最近爬取的场景）。
   防风控每源单独设置线程数和冷却时间（默认保守：JavDB 线程 1、冷却 2 分钟；
   SkrBT 1/3 分钟；AvGood 2/1 分钟；其他 1/1 分钟），失败自动退避；
   没有哪种设置能保证永不被限流，越慢越稳。每源在这里有独立的「自动获取启用」开关，和插件页开关互不影响：这里打开就爬（插件关着也能爬），这里关了就不爬；没动过的源默认跟随插件开关。无内置源。
9. **上传资源（无用户系统）**：不注册账号，只要网址 + 访问密码登录即可使用；
   影片详情页点「我来分享」任何人都能上传（磁力/ED2K/http），每次上传随机
   生成头像和昵称（可点「换一个」）。上传资源和爬到的资源存同一个数据库表
   （resource_cache），一起显示、一起导出，重新搜索也不会被清掉。

## 安装（威联通 / 任意 Docker）

把仓库里的 `docker-compose.yml` 复制到 NAS，改好 `APP_PASSWORD` 和数据库密码
（`DATABASE_URL` 与 `POSTGRES_PASSWORD` 两处一致）后执行 `docker compose up -d` 即可，
不需要下载源码。compose 包含 tps + postgres 两个服务，
数据在 `/share/Container/tps/pgdata`，备份拷这个目录。

打开 `http://NAS的IP:19090`，进「设置」填 ThePornDB API Key，
扫码或粘贴 Cookie 登录 115，添加下载目录和规则，即可使用。

镜像：`ghcr.io/herman98521/tps:latest`

容器图标：TPS 在容器端口免登录提供 `/favicon.ico`（真多尺寸 ICO，
约 15KB）、`/favicon.png`、`/favicon.svg`、`/apple-touch-icon.png`、
`/icon-192.png`、`/logo.png` 及 `/assets/`、`/static/`、`/public/`
下的同名别名（TPS logo），全部带跨域头（面板在别的域名下用
fetch 抓图标也不会被浏览器拦），页面和登录页 head、`/site.webmanifest`
也都链了图标；镜像带 `org.opencontainers.image.logo` / `.icon` /
`net.unraid.docker.icon` 标签（https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png）。
Docker Copilot 等面板更新/重建容器后刷新即可探测并显示 TPS logo；
若面板缓存了旧的探测失败结果，重启面板容器或在面板里手动把自定义
图标填上面的直链。

## 配置

| 环境变量 | 说明 |
|---|---|
| `DATABASE_URL` | Postgres 连接串（必填） |
| `APP_PASSWORD` | 网页访问密码，强烈建议设置 |
| `TPDB_API_KEY` | 也可在网页设置页填（存数据库） |
| `HTTP_PROXY` / `HTTPS_PROXY` | NAS 出网代理；115 域名建议放进 `NO_PROXY` 直连 |

所有状态（设置、115 Cookie、目录、规则、缓存、任务、收藏标记）在 Postgres 里。头像在设置 → 系统里可上传图片或选预设（显示在顶栏/侧边栏），没设置时用镜像内置的默认头像。
**不要把数据库目录或 Cookie 发给任何人。**

## 已知限制

- 插件资源站是网页抓取，站点改版、Cloudflare 拦截、需要登录时会搜不到，
  详情页会显示具体错误；站点换域名时改插件的 search_url 重新上传。
- 115 离线接口是非官方网页接口，可能触发验证码（先在 115 网页端手动加一次过验证）
  或随官方调整失效；扫码选 Windows/Mac 端可能已被官方下架，推荐网页/安卓端。
- 实体筛选（片商/演员/标签/导演）多选带 ID 传 TPDB 服务端过滤（AND 开关对应 tag_and/performer_and/director_and），日期为单日期+操作符、时长为分钟+操作符，均可组合；收藏/已收集
  在当前页本地过滤。
- 番号推导对欧美站按「片商.年.月.日」命名，个别站命名不同可能搜不到资源。
- 无用户系统（无注册/积分/等级/VIP/排行榜），靠 `APP_PASSWORD` 保护；不要直接暴露到公网。
