# TPS (ThePornStash)

<p align="center"><img src="assets/logo.png" width="160" alt="TPS logo"></p>

欧美影片聚合自托管 Docker（Go + Postgres）：ThePornDB 为主、StashDB 补充数据源，
磁力资源聚合与 115 离线下载。

## 功能

1. **数据来源**：ThePornDB 为主、StashDB 补充；两边都有的影片只显示 TPDB 的
   （按番号/标题+日期去重），Stash 独有的补进来。首页排序照 ThePornDB /scenes 的默认排序（不传 orderBy、本地不重排），Stash 独有的排在 TPDB 之后。
   TPDB 只读 Token 不支持搜索参数时自动降级重试，不会首页空白，错误会显示在页面上。
2. **首页**：卡片严格照 ThePornDB 卡片（白卡圆角轻阴影、海报占满卡宽自然比例不裁剪；
   海报底部深色半透明条左日期 `yyyy.mm.dd` + 时长 `hh:mm:ss`、右片商小 logo + 片商名；
   下面白底片名、细分隔线、演员药丸：女性浅粉底 ♀、男性浅蓝底 ♂，卡片上不堆标签）。
   选择框默认隐藏，点「多选」才显示选择框和批量栏（目录下拉 + 批量下载）。
   左侧抽屉筛选栏（中文）：搜索（全部/标题/演员/片商/番号）、排除、哈希、标签、演员、
   演员性别、日期、片商、导演、时长、收藏、已收集，清除筛选。
   标签/演员/片商/导演可点选当前结果聚合出的选项；收藏/已收集为本地标记存数据库，
   卡片和详情页都能标记。桌面端筛选栏可常驻，移动端抽屉滑出。
3. **资源来源**：点开详情后按推导番号（欧美命名如 `BrazzersExxtra.21.02.01`，
   或 StashDB code / 日式番号）去 **AvGood（欧美分类 c/513）** 和 **JavDB** 搜同番号详情页，
   磁力聚合排序：**4K 中字 ＞ 4K ＞ 1080p 中字 ＞ 1080p ＞ 720p**（同档按大小）。
4. **下载到 115**：详情一键离线、首页勾选批量离线（每部取最佳资源）。
   115 登录支持**粘贴 Cookie** 或**扫码（网页/安卓/iOS/iPad/电视等终端）**。
   多个下载目录（浏览 115 文件夹添加）+ 自定义规则
   （片商/标题/番号/标签/演员/分辨率/中字/来源，优先级命中）。
5. **缓存**：海报图片经 `/img` 接口首次下载到本地缓存目录（`CACHE_DIR`，compose 卷
   `/share/Container/tps/cache`），之后直接读本地并带长缓存头；磁力资源链接缓存在
   Postgres（永久缓存，详情页显示「缓存」标记，「重新搜索资源」强制刷新）；
   影片列表/详情数据缓存在 Postgres `scene_cache`，打开详情优先读缓存。
6. **日志**：顶栏「日志」查看最近日志（自动刷新），可导出 `.txt` 发给开发者排查；
   API Key、Cookie、密码、sign/token 等敏感值自动打码。

## 安装（威联通 / 任意 Docker）

把仓库里的 `docker-compose.yml` 复制到 NAS，改好 `APP_PASSWORD` 和数据库密码
（`DATABASE_URL` 与 `POSTGRES_PASSWORD` 两处一致）后执行 `docker compose up -d` 即可，
不需要下载源码。compose 包含 tps + postgres 两个服务，
数据在 `/share/Container/tps/pgdata`，备份拷这个目录；海报缓存在 `/share/Container/tps/cache`（可删，删了自动重新下载）。

打开 `http://NAS的IP:19090`，进「设置」填 ThePornDB / StashDB API Key，
扫码或粘贴 Cookie 登录 115，添加下载目录和规则，即可使用。

镜像：`ghcr.io/herman98521/tps:latest`

## 配置

| 环境变量 | 说明 |
|---|---|
| `DATABASE_URL` | Postgres 连接串（必填） |
| `APP_PASSWORD` | 网页访问密码，强烈建议设置 |
| `TPDB_API_KEY` / `STASHDB_API_KEY` | 也可在网页设置页填（存数据库） |
| `JAVDB_BASE` / `AVGOOD_BASE` | 镜像站地址（站点换域名时改） |
| `CACHE_DIR` | 海报图片本地缓存目录，默认 `/cache` |
| `HTTP_PROXY` / `HTTPS_PROXY` | NAS 出网代理；115 域名建议放进 `NO_PROXY` 直连 |

所有状态（设置、115 Cookie、目录、规则、缓存、任务、收藏标记）在 Postgres 里。
**不要把数据库目录或 Cookie 发给任何人。**

## 已知限制

- AvGood/JavDB 是网页抓取，站点改版、Cloudflare 拦截、需要登录时会搜不到，
  详情页会显示具体错误；可在设置里换镜像地址。
- 115 离线接口是非官方网页接口，可能触发验证码（先在 115 网页端手动加一次过验证）
  或随官方调整失效；扫码选 Windows/Mac 端可能已被官方下架，推荐网页/安卓端。
- 筛选在当前页合并结果上过滤（搜索词同时传给上游）；演员性别/哈希/导演主要来自
  StashDB 数据，TPDB 数据可能没有这些字段。
- 番号推导对欧美站按「片商.年.月.日」命名，个别站命名不同可能搜不到资源。
- 无用户系统，靠 `APP_PASSWORD` 保护；不要直接暴露到公网。
