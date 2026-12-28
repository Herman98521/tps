# TPS (ThePornStash)

<p align="center"><img src="assets/logo.png" width="160" alt="TPS logo"></p>

欧美影片聚合自托管 Docker（基础版）：ThePornDB + StashDB 数据源，磁力资源聚合与 115 离线下载。

## 功能

1. **数据来源**：ThePornDB + StashDB，首页按最新发布展示影片（海报/片商/日期/演员/标签），
   布局参考 ThePornDB；支持搜索（标题/演员/片商/番号）、分页、数据源切换（TPDB / Stash / 合并）。
2. **资源来源**：点开影片详情后，按推导出的番号（欧美命名如 `BrazzersExxtra.21.02.01`，
   或 StashDB code / 日式番号）去 **AvGood（欧美分类 c/513）** 和 **JavDB** 搜同番号详情页，
   把磁力链接聚合到详情页，按优先级排序：
   **4K 中字 ＞ 4K ＞ 1080p 中字 ＞ 1080p ＞ 720p**（同档按文件大小）。
3. **下载到 115**：详情页一键离线、首页勾选批量离线（每部自动取最佳资源）。
   115 登录支持 **粘贴 Cookie** 或 **扫码（可选网页/安卓/iOS/iPad/电视等终端）**。
   支持**多个下载目录**（可浏览 115 文件夹添加）和**自定义规则**
   （按片商/标题/番号/标签/演员/分辨率/中字/来源匹配到指定目录，按优先级命中）。

## 安装（威联通 / 任意 Docker）

```bash
git clone https://github.com/Herman98521/tps.git
cd tps
# 改 docker-compose.yml 里的 APP_PASSWORD、数据目录、代理（需要时）
docker compose up -d --build
```

打开 `http://NAS的IP:18080`，进「设置」填 ThePornDB / StashDB API Key，
扫码或粘贴 Cookie 登录 115，添加下载目录和规则，即可使用。

仓库公开后也可直接用镜像（compose 里已注释好）：
`ghcr.io/herman98521/tps:latest`

## 配置

| 环境变量 | 说明 |
|---|---|
| `APP_PASSWORD` | 网页访问密码，强烈建议设置 |
| `TPDB_API_KEY` / `STASHDB_API_KEY` | 也可在网页设置页填（存 `/data`） |
| `JAVDB_BASE` / `AVGOOD_BASE` | 镜像站地址（站点换域名时改） |
| `HTTP_PROXY` / `HTTPS_PROXY` | NAS 出网代理；115 域名建议放进 `NO_PROXY` 直连 |

所有状态（设置、115 Cookie、目录、规则、缓存、任务记录）在 `/data/tps.db`，
备份/迁移拷这个目录即可。**不要把 /data 或 Cookie 发给任何人。**

## 已知限制（基础版）

- AvGood/JavDB 是网页抓取，站点改版、Cloudflare 拦截、需要登录时会搜不到，
  详情页会显示具体错误；可在设置里换镜像地址。
- 115 离线接口是非官方网页接口，可能触发验证码（先在 115 网页端手动加一次过验证）
  或随官方调整失效；扫码选 Windows/Mac 端可能已被官方下架，推荐网页/安卓端。
- 番号推导对欧美站按「片商.年.月.日」命名，个别站命名不同可能搜不到资源。
- 无用户系统，靠 `APP_PASSWORD` 保护；不要直接暴露到公网。
