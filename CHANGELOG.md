# 更新说明

版本号为日期+时间（无 v 前缀），更新只需拉 `latest` 镜像重建 tps 容器，
compose 不用改。每一版的更新点记录在此，同步发到 GitHub Release。

## 2026.12.28-2130

- 磁力预览加 SOCKS5 UDP 中继：NAS 直连 UDP 被拦（DHT 节点
  无回应）时，预览找 peer 的 DHT get_peers 与 UDP Tracker
  announce 先经设置里的代理走 SOCKS5 UDP ASSOCIATE 中继
  （代理填 socks5 直接用；填 http 按同地址同端口试 SOCKS5，
  Clash 混合端口需开启 UDP 转发），中继不通回退直连 UDP，
  再不行走 HTTPS torrent 缓存兜底。元数据仍从 peer 直连
  TCP 拉取。
- 设置 → 网络 → 代理新增「预览 UDP 经代理中继」开关（默认
  开）与「测试 UDP 中继」按钮（经中继 ping DHT 节点）。
- 复杂设置项（代理地址、UDP 中继、trawl、FlareSolverr、
  插件 use_bypass）加 ? 悬停提示，深色气泡说明怎么用、
  什么时候需要用；简单设置不加。
- 预览失败原因区分：代理 UDP 中继不通 / 中继下 DHT 也无
  回应 / 直连 UDP 被拦 / 缓存服务无此种子。

## 2026.12.28-2120

- 资源核对改强组合逻辑（TPDB 场景由片商+日期+片名+演员共同
  确定，任一强组合对上即匹配）：只有片名但完全对得上
  （Jumping.For.Jizz = Jumping for Jizz，归一化全等/关键词
  全覆盖）、只有片商+日期且完全对得上（正确日期顺序）、
  演员+片名、演员+片商+日期，都判匹配。演员缺失不单独判
  不一致（片商日期片名对上即可），仅片名也对不上时才备注
  演员不一致。片名覆盖（去虚词拆关键词）低于 50% 且无其他
  强组合命中时才判片名不一致。置换日期（16.05.20）、合集/
  图片包仍标红。磁力缓存 key 升 v12，旧缓存自动重搜。
- 其他匹配信号：TPDB 场景 hash、sku、external_id、原站 slug
  出现在资源名/预览文件里任一命中即强匹配；导演名对上、
  文件名时长与场景时长接近、预览单主视频结构为辅助加分
  （只确认部分匹配，不单独判不一致；时长差太多在已有其他
  不一致原因时备注「时长不一致」）；预览多视频/纯图片结构
  标合集/图片包。预览核对同步传 hash/时长/sku/slug/导演。
- 设置 → 数据源 → 资源站页新增「资源匹配逻辑」说明卡片，
  列清强匹配组合、辅助信号与不一致红标判定。
- 预览加 HTTPS 元数据兜底：DHT/tracker 无 peer（如 NAS UDP
  出站被拦）或 peer 拉不到时，经设置代理从公开 torrent
  元数据缓存服务（itorrents/torrage/btcache 依次试）按
  infohash 拉 .torrent，校验 infohash 后解析文件清单，
  成功同样永久缓存。失败区分「DHT 无回应」与「缓存服务
  无此种子」。预览总预算放宽到约 100 秒。

## 2026.12.28-2110

- 资源核对标记：抓到资源后按名称再核对与目标片是否一致
  （番号/日期顺序、片名覆盖、演员、合集/图片包），结果带
  `match_status`（ok/mismatch/unknown）+ `mismatch_reasons`。
  同片商同演员但片名日期不同的（如详情页同表其他片）整行
  红框红字并备注原因（如「片名不一致、日期不一致」），仍可
  下载，排序沉底；匹配的保持桔红主题。
- 预览拉到文件清单后用文件名再核对一次，前端据此更新红标。
- 磁力缓存 key 升 v11，旧缓存自动重搜。


## 2026.12.28-2100

- 磁力资源加「预览」：资源行右侧按钮区（原站左边）新增预览
  按钮，点击展开文件清单面板（像 NextFind：文件名逐行 +
  大小，顶部文件数/总大小，长列表滚动，可收起）。
- 后端 `GET /api/preview?magnet=…`：DHT（BEP5 get_peers）+
  磁力自带 Tracker（UDP/HTTP）找 peer，BEP9 ut_metadata 拉
  torrent 元数据解析文件列表，纯 Go 标准库实现。结果永久
  存 Postgres `preview_cache` 表（infohash 主键），命中直接
  返回；拉取是异步任务（202 + 轮询，避免反代 504），同一
  哈希复用、最多 3 个并发。失败说清原因：没找到 peer
  （DHT 无回应时会提示 NAS UDP 出站可能被拦）、超时、元数据
  拉取失败，前端可重试。

## 2026.12.28-2045

- 修 AvGood 大小仍提取不到：按实机 markup 的 class 精确解析
  `div.magnet-item` 块，名称取 `magnet-name` 内磁力锚文本，
  大小取 `span.magnet-size`，日期取 `span.magnet-date`；
  通用行解析作兜底。此前同行复制按钮重复同一磁力链接，
  行段在大小栏之前被截断，8 条名称对但大小全无。插件版
  AvGood（含 size_regex）同步走 class 精确解析。磁力缓存
  key 升 v10，旧缓存自动重搜。
- 资源行悬停/选中时整条往右挪一点（translateX 6px，带
  transition），像 AvGood 选中行；桔红边框、名称变桔红保留。
- 资源行右侧三按钮（原站/复制磁链/下载到 115）鼠标经过时
  轻微放大（scale 1.05）+ 变亮 + 阴影，颜色不加深。

## 2026.12.28-2020

- 修 AvGood 详情页资源提取：下载信息表按行解析，名称取行内磁力
  名称（拒绝「滑鼠右键点击并选择【复制连结网址】」等通用提示/
  title 属性），大小取档案大小栏，分辨率从资源名称提取
  （1080p/720p/SD 等）。进入正确详情页后整表磁力全部收录
  （如 8 行全收），不再被打分过滤掉同页其他行；插件版 AvGood
  同步。磁力缓存 key 升 v9，旧缓存自动重搜。
- 资源行更紧凑：行高/内边距减小，大小/字幕/分辨率/资源站标签
  更小，右侧按钮同步缩小。
- 全站主题强调色改桔红（#f97316 系）：按钮、筛选焦点、分页、
  开关、标签统一协调，替换原红/粉强调。
- 资源行标签只显示匹配到的：大小未知、无字幕、分辨率未知时
  不再显示对应标签；有大小显大小、有中字显中字、有分辨率显
  分辨率，资源站标签保留。

## 2026.12.28-2000

- Docker Copilot 等面板可显示 TPS logo：容器端口免登录提供
  `/favicon.ico`、`/favicon.png`、`/apple-touch-icon.png`
  （现有 TPS logo），页面 favicon 改指 `/favicon.png`；镜像加
  OCI 标签 `org.opencontainers.image.logo`（指向仓库
  `assets/logo.png`）及 title/description/source，README 与
  compose 示例注明。更新容器后 Copilot 探测 favicon 即可展示，
  不再是默认方块图标。
- 去掉筛选栏内「« 收起」按钮，统一用顶部 Filters 按钮控制
  筛选栏收起/展开（状态持久化不变）。
- 去掉页面大标题（Scenes 及 Performers / Performer-Sites /
  Sites / Tags 浏览页一致）；Card 开关和 Sort 从标题行挪到
  上分页栏 Go 按钮旁边，功能不变。

## 2026.12.28-1955

- 修 AvGood 搜到错片：场景日期 2020-05-16 的番号是
  `20.05.16`，此前 `16.05.20`（2016-05-20 的另一部片）因三段
  数字相同被误判为同片。日期只认顺序正确的写法
  （YY.MM.DD / YYYY.MM.DD / MM.DD.YY / MM.DD.YYYY），资源名里
  出现顺序不同的排列日期（分隔或紧凑写法）一律重罚过滤，
  不再靠片商/标题/演员词重合得分；AvGood 详情页挑选同此规则，
  不会再进错片详情页。磁力缓存 key 升 v8，旧缓存自动重搜。
- 修 SkrBT 插件测试裸 504：trawl 过墙 32 秒仍是挑战页再加
  FlareSolverr，同步等待超过反代超时。插件测试改为异步任务 +
  前端每秒轮询，等待中显示已等秒数，不再被反代掐断；失败
  显示 trawl/FlareSolverr 逐项原因和总耗时，不再显示裸 504，
  轮询遇反代瞬时错误自动重试。
- 过墙返回页校验：trawl / FlareSolverr 返回页必须含磁力链接或
  详情/结果链接（或真无结果页的搜索框+无结果文案、无磁力详情页
  的标题+字段）才算过墙成功；只有普通导航链接的挑战/中间页
  视为过墙失败，自动换下一通道。此前 SkrBT 经 trawl 返回中间页
  （0 磁力 0 详情）被当成功。过墙失败与插件测试失败会显示返回页
  标题和字节数，方便定位。
- 详情页精确匹配全进：搜索结果先按名称精确匹配（番号日期顺序
  正确 / 标题一模一样，归一化后比较），有几个一模一样的就进
  几个详情页抓磁力，上限 10 个，超出在搜索记录注明共几个、
  超出几个未进；不完全匹配（含排列日期错片）不进。插件与内置
  AvGood / JavDB / SkrBT 同此规则，SkrBT 搜索页有磁力时也进
  精确详情页；插件 `max_detail_pages` 默认/上限改为 10，仓库
  三个现成插件同步更新（AvGood/JavDB v1.2.0、SkrBT v1.3.0，
  需在插件页重新上传覆盖）。
- 修右上角 Card 开关圆钮不动：此前只有底色灰/绿变化、圆钮始终
  在右。现关时圆钮在左、开时滑到右，标签同步滑动，带过渡动画；
  Card/List 切换功能不变。
- 分页栏更紧凑，每页条数可选 25 / 50 / 100（默认 25，正好等于
  TPDB 单次上限；50 后端拼 2 次、100 拼 4 次上游请求合并，筛选/
  排序参数一致、每段都穿透 CDN 缓存，最后一页不足照常显示，后段
  拉取失败时显示已拉到的部分并提示）。总页数与 Showing 范围按所选
  条数计算；Scenes、浏览页（Performers/Performer-Sites/Sites/Tags）、
  演员详情 Scenes 同步，选择记入 URL（per_page，25 时省略）并持久化
  偏好，刷新/分享链接保持。页码、按钮、跳页输入框缩小间距占位更小。

## 2026.12.28-1930

- 资源列表 UI 重做：每行左侧磁力图标 + 资源名称（一行省略，
  悬停看全名），名称下小标签显示大小 / 中字或无字幕 / 分辨率 /
  资源站（多来源都标），白底圆角边框、hover 橙色高亮；最右边
  「原站」直达来源页面（新标签）、「复制磁链」、「下载到 115」
  三个按钮。
- 修资源名提取：名称优先 magnet dn，其次磁力所在行/列表项的
  标题与文本，再次详情页标题；大小从磁力附近文本提取。提取
  不到时显示「未命名资源 · hash 后 8 位」，不再拿整串 hash
  当标题、大小不再一片未知。资源带 page_url（详情页抓的填
  详情页、搜索页填搜索页），磁力缓存 key 升 v7 旧缓存自动重搜。

## 2026.12.28-1920

- 修 Cloudflare 拦截误判：FlareSolverr 已返回真实页面
  （Challenge not detected、200 OK）时，TPS 仍因正常页内嵌的
  challenges.cloudflare.com 脚本、cf_clearance 等弱标记误报
  「被 Cloudflare 拦截」。拦截判定收紧为：HTTP 403/503 且带
  挑战特征、标题为 Just a moment / Attention Required、或正文
  为挑战文案且无实际内容；页面含磁力链接或搜索结果/详情链接
  时直接接受，过墙返回页同此判定。弱标记不再单独触发拦截，
  裸 403 不再报 CF 拦截。

## 2026.12.28-1916

- 过墙失败原因逐项展示：插件测试、搜索记录和日志不再只有
  「被 Cloudflare 拦截（已尝试 trawl/FlareSolverr 过墙）」笼统句，
  改为逐项写清 trawl 结果与 FlareSolverr 结果，如
  「trawl 过墙失败：仍是 CF 挑战页（HTTP 403，耗时 23.0s）；
  FlareSolverr 过墙失败：连接被拒绝（耗时 12ms）」；未配置的
  通道明确写「未配置」，插件未开 use_bypass 也注明。过墙返回
  挑战页（含 FlareSolverr solution 状态 403）识别为失败并继续
  下一通道。

## 2026.12.28-1853

- 内置资源源开关：设置 → 数据源 → 资源站可分别启用/停用内置
  AvGood / JavDB / SkrBT（默认全部启用，旧设置无此字段时默认开，
  现有用户行为不变）。装了同名插件时关掉对应内置源，避免同一站
  重复搜索；资源搜索只跑启用的内置源 + 启用的插件，关掉的源
  不出现在搜索记录里。三个内置源全关且无启用插件时详情页给出
  明确提示，不报错。磁力缓存指纹纳入内置源开关状态（与插件
  指纹叠加），开关变化后按新源组合重搜、不误用旧缓存；默认
  全开时缓存 key 与旧版一致，现有缓存继续有效。插件页文案同步
  说明可关内置源避免重复搜。

## 2026.12.28-1809

- 插件系统支持进详情页抓磁力：新增 `detail_regex`（从搜索页提取
  详情页链接，捕获组 1 或整匹配为 href，相对链接按 search_url 域名
  补全，只进同域名链接）和 `max_detail_pages`（默认 3、上限 5）。
  插件搜索先提取搜索页磁力，再按与内置源相同的链接打分
  （番号/标题/演员/片商）挑详情页逐个抓取合并；详情页遇 CF
  同样按 use_bypass 走 trawl/FlareSolverr；搜索记录注明进详情页数量，
  测试搜索也进详情页。
- 仓库新增 `plugins/` 目录：AvGood（detail_regex `/c/\d+\.html`）、
  JavDB（`/v/[^"' ]+`）、SkrBT（通用 href 模式）三个现成插件，
  可直接在设置 → 插件页上传。PLUGIN.md 更新字段表与详情页说明。

## 2026.12.28-1756

- 修 trawl 测试误报不通：trawl 过墙抓取本身慢（日志 tier=3 成功
  耗时可达 13-48 秒、其 timeoutMs=60000），旧测试经 trawl 连 TPDB API
  容易超时。测试 trawl 改为先探 trawl 健康接口（/health、/healthz、/），
  必要时再经 trawl 打开简单 HTTPS 页（example.com），最长等 75 秒，
  测试中显示已等待秒数，成功显示耗时。
- trawl/FlareSolverr 过墙抓取超时统一放宽到 75 秒
  （FlareSolverr maxTimeout 70 秒），资源搜索走过墙时单次抓取
  不再受 12 秒直连预算限制；搜索记录注明经 trawl/FlareSolverr 的耗时。
- 测试失败原因区分连接被拒绝 / DNS 解析失败 / 请求超时 / TLS 失败 /
  HTTP 状态码，FlareSolverr 测试同样放宽到 75 秒并区分原因。

## 2026.12.28-1750

- 三源匹配度优化：命名归一化等价（大小写、点/空格/连字符/下划线等价，
  如 `vixen.26.09.29` = `Vixen 26 09 29` = `vixen-26-09-29`），
  日期多格式命中（YY.MM.DD / YYYY-MM-DD / MM.DD.YY 等），
  片商名别名/去空格，演员名顺序与中间名省略、姓命中分档，
  标题停用词与标点清洗。
- 每源按命名方式组合搜索词（每源最多 4 词、全部尝试、搜索记录逐行）：
  AvGood 番号点版/空格版+片商标题关键词；JavDB 番号连字符版/无连字符版；
  SkrBT 片商+演员、片商+标题、番号变体。
- 打分细化：番号归一化精确命中最高，标题 token 覆盖率分档，
  演员全名/姓命中分档，日期/片商命中加分；分辨率/中字只影响排序；
  合集打包、带其他番号或不同片商日期的名字扣分。阈值保持宁缺毋滥，
  低分在搜索记录里说明已过滤。磁力缓存 key 升 v6。
- 新增插件系统：声明式 JSON 插件（不执行代码）新增资源站。
  字段 name/version/description、search_url 模板（{keyword} 占位）、
  keyword_templates（{code} {code_space} {code_dash} {site} {title}
  {performer} {date} 等变量组合）、result_regex/magnet_regex、
  title_regex/size_regex、headers、use_bypass（CF 时走 trawl/FlareSolverr）、
  enabled。设置新增「插件」页（/settings/plugins）：上传 .json 或粘贴 JSON、
  列表启停/删除、测试搜索、校验错误明确提示；插件存 Postgres 重启保留，
  启用的插件与三源一起并发搜索、匹配打分、搜索记录、hash 去重、优先级排序。
  限制文件 256KB、正则编译校验、URL 必须 http/https。
- 新增 PLUGIN.md 插件开发文档（格式、字段、变量表、完整示例、
  上传/测试/启停步骤、安全说明），README 已链接。

## 2026.12.28-1737

- 修首页不刷新最新：根因是 TPDB API 前面的 CDN 按完整 URL 缓存，
  `page=1&per_page=20&orderBy=most_relevant` 这个 URL 被缓存了近两小时
  （实测同 URL 一直返回 15:46 的第一条，加任意参数立刻返回最新）。
  后端所有 TPDB 请求自动加唯一 `_cb` 参数绕过 CDN 缓存，
  并带 `Cache-Control: no-cache, no-store` / `Pragma: no-cache` 头；
  刷新按钮带 force 参数。日志记录上游 Age/CF-Cache-Status 与首条
  created/title，页面拉取时间旁显示首条创建时间，可判断数据新旧。
- 修片商 logo 白块：卡片/详情页小图标改优先方形 favicon
  （Vixen 的 logo 是宽幅图，挤进小方块成白块），无 favicon 用 logo，
  都无只显示片商名；图标透明底、加载失败自动隐藏。
  Manyvids 子站 logo 为空时回退 parent/network 的 logo/favicon。

## 2026.12.28-1723

- 资源搜索结果全部列出：三源每个关键词都搜（每源最多 4 个，不再命中即停），
  匹配同一部的磁力全部列在详情页，按 4K中字＞4K＞1080p中字＞1080p＞720p、
  同级大小降序排序，不截断；同 hash 只留一条并标注全部来源站，
  每条标来源/清晰度/中字/大小。
- 详情页资源区下方新增「搜索记录」表，逐行列 资源站 | 关键词 | 结果/失败原因
  （如 AvGood | vixen.26.09.29 | 未找到匹配详情页；
  SkrBT | vixen.26.09.29 | Cloudflare 拦截，trawl 过墙失败：…），
  并标注经代理/trawl/FlareSolverr 通道。有资源时默认收起可展开，
  全部失败时默认展开。
- 缓存命中注明来自缓存及缓存时间；重新搜索后显示新一轮搜索记录。
  磁力缓存 key 升 v5，旧缓存自动重搜一次带上搜索记录。

## 2026.12.28-1716

- 修筛选栏折叠图标 bug：展开/合起的 +/− 图标之前是初始渲染写死的文字，
  点击只切换展开状态、图标不跟随，会出现「显示 − 却没有展开内容」
  （或展开了还显示 +）。图标改由展开状态统一生成，
  展开必 − 且有内容、合起必 + 且无内容；
  Scenes 与浏览页（Performers 等）筛选栏同样修复，
  URL 带筛选自动展开、默认展开项、多项同时展开均一致。

## 2026.12.28-1711

- 资源搜索优化：搜索词顺序改为番号点版 → 片商+标题 → 演员+片商 → 其余变体，
  每源最多 4 词、命中即停；AvGood 只试点版+空格版两个番号变体，
  并增加片商+标题关键词、演员+标题关键词的列表搜索。
- AvGood 改用站点真实搜索入口 `/c/s/?q=`，详情页 `/c/<id>.html`
  按番号/标题/演员/片商打分挑选（旧版猜错搜索路径且误杀详情链接）。
- 任一源遇 Cloudflare 拦截/403 不再刷屏报错：立即用 trawl（作代理重试）
  或 FlareSolverr（request.get 取 HTML）过墙重新抓取，先 trawl 后
  FlareSolverr，都失败才报一条简短错误（不带 HTML/长链接）。
- SkrBT 这类已知 CF 站，配了 trawl/FlareSolverr 时直接走过墙通道首抓。
- JavDB 对欧美番号无结果时只记一条简短说明；各源错误去重、截断。
- 未来日期场景在资源区提示「未上映/预告，可能暂无资源」，
  仍搜一次，空结果不进永久缓存，上映后访问会自动重搜。
- 设置新增「网络」页（`/settings/network`）：代理地址（http/socks5）、
  代理用户名、代理密码（密码框，保存后不回显、日志脱敏）、
  FlareSolverr 地址、trawl 地址；存数据库重启保留，
  compose 的 HTTP_PROXY 作默认、设置页优先。
- 资源搜索三源与 TPDB API 走代理（图片 CDN 浏览器直连不受影响）；
  局域网地址与 NO_PROXY 不走代理。
- 设置页加「测试代理 / 测试 trawl / 测试 FlareSolverr」按钮，
  未保存也可测，显示通/不通与耗时。
- 磁力缓存 key 升 v4，旧缓存自动失效重搜。

## 2026.12.28-1704

- 分页照 TPDB：`Showing 9,981 to 10,000 of 10,000 results`，
  右侧 `< 1 … 494–499 [500] > 20 / page`，当前页绿框，上下两条一致；
  保留手动输入页码跳转。
- Date 筛选照 TPDB：绿框文本框显示 `2026-12-28`、框内 ⊗ 清除、
  点开日历选日期、Please Select 操作符 + Apply；
  去掉浏览器原生日期框，可手动输入并校验真实日期。
- 筛选栏输入框/下拉/Apply 按钮风格统一到 TPDB。

## 2026.12.28-1700

- 筛选网址照抄 TPDB 格式：`/scenes?tags[222]=Rimming`、
  `performers[<id>]=<Name>`、`site_id=`、`date=&date_operation=` 等，
  刷新/分享保留筛选，旧格式网址仍兼容。
- 详情页点标签跳带筛选的 Scenes 页，筛选栏自动展开显示已选 chip 可删。
- 新增演员详情页 `/performers/<slug>`：演员信息卡（生日/出生地/身材/
  别名/简介等）+ 下面列他参演的全部 Scenes，可排序、分页、跳页、多选下载。
- Performers 页点卡片进演员详情；卡片演员药丸、Site 名也可点跳转。

## 2026.12.28-1653

- 首页排序照 TPDB Sort 菜单 9 项（Most Relevant / Recently Added /
  Oldest Added / Recently updated / Former updated / Recently released /
  Former released / Longest / Shortest），默认 Most Relevant 拉最新，
  页面显示拉取时间与刷新按钮。
- Showing 显示总场景数与总页数（最后一页即总页数），可手动输入页码跳转。
- 筛选 1:1 照 TPDB 且可组合：Tags/Performers/Site/Directors 输入一半出
  预选下拉，点选成 chip 可 × 去掉，AND 开关 + Apply；
  Date 改单个日期+操作符（修复同日范围搜不到的 bug，旧链接自动修正）；
  Duration 分钟+操作符；Search 带类型下拉。
- 资源站新增 SkrBT（skrbtso.cc），与 AvGood/JavDB 三源并发搜索，
  番号多变体、匹配打分过滤无关结果、按磁力 hash 去重，资源标来源。
- 磁力缓存 key 升 v3。

## 2026.12.28-1630

- 纯 TPDB 镜像：去掉 StashDB，只用 ThePornDB 数据源。
- 去掉列表/图片/联想缓存（只有磁力资源缓存），刷新即拉 TPDB 最新；
  图片直连 TPDB CDN。
- 每页独立网址后缀：`/scenes`、`/performers`、`/performer-sites`、
  `/sites`、`/tags`、`/scenes/<slug>`、`/settings/<tab>`。
- 去掉卡片右上角星标/勾选图标。
- 场景详情整页 1:1 照 TPDB（信息齐全），资源链接放在 Similar Scenes 上方。
- 设置页改 Yori 风格：分段 tab + 白卡表单 + 保存按钮。
- 筛选栏 1:1 复刻 TPDB，并加收起/展开按钮。

## 2026.12.28-1605

- TPDB 镜像五页：Scenes / Performers / Performer-Sites / Sites / Tags
  页面与 TPDB 一致，顶部导航切换。
- 真实上游筛选：片商/演员/标签等选了就传 TPDB API 服务端查
  （修复选 Vixen 搜不到的问题），联想索引走 API。
- 详情页改独立整页 `/scenes/<slug>`，不再悬浮弹窗。
- 图片优先 TPDB CDN（background 横图），拉到后缓存本地。

## 2026.12.28-1553

- 首页卡片改横版 16:9、一页 5 列 20 部，照 TPDB 卡片
  （日期+时长、片商 logo、演员性别药丸）。
- 新增遮罩模式：眼睛按钮模糊封面，状态记住。
- 首页缓存优先秒开 + 后台更新；修复 504 加载失败自动重试。

## 2026.12.28-1533

- 左上角 TPS 下显示版本号（日期+时间，无 v 前缀），
  更新只拉 `latest`，不用改 compose。
- 首页排序按 TPDB Scenes 默认排序。
- 补上筛选栏；设置按钮简化为「设置」，下载目录/按钮简化；
  新增日志页可查看/导出。
