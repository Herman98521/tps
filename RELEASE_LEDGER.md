# Release ledger — 2027.01.03-0047（全量拉取限流 v2：慢速记住）

李总 2027-01-03 00:44 截图（0031，日志分类→数据库）：「还是会触发限流。」00:38:48/00:40:03/00:41:21/00:42:39/00:43:54 五次 429，每轮约 575 部（23 页），每条日志都写「间隔放慢到 400ms」。问「怎么修？」→ 方案汇报（慢速记住、500 页才提速、暂停 30 秒起、全局共用限速、日志降噪，并问走代理还是直连）→ 李总 00:45「代理」→ 发版。

- [x] 根因：0027 连顺 20 页（500 部）就提速一档，间隔 200→400→200ms 来回震荡，永远降不到 800ms 以下；另 tpdbJSON 对 429 自动重试 4 次（0.2/0.6/1.5s），每次限流实际多撞 3 次
- [x] 修：起步 1s/次；撞限流降一档 0.7→1→1.5→2s 阶梯，学到的档位存 settings initialdb_learned_interval_ms，重启/重建不重置，旧 initialdb_interval_ms<700 不再把速度拉回去；连顺 500 页提一小档；暂停 30s 起（Retry-After 下限），恢复后 2 分钟内再撞翻倍封顶 30m，连顺 10 分钟才清零
- [x] 全局共用限速：tpdbGateWait 在 tpdbJSON 每 attempt 前按学到的间隔预约槽位（仅全量拉取/复查运行期间，crawlRange 计数），列表/详情/转投等 NAS TPDB 请求共用额度；refreshSceneCacheOnce 全量拉取期间让路跳过（静默不刷日志）；429 不再进 tpdbJSON 重试（isTransientTPDBError 去 429）
- [x] 日志降噪：429 日志最多 10 分钟一条，期间撞的次数合并进下一条（suppressed 计数），顶部倒计时保留
- [x] 防回归 TestInitialDBRateLimitAdaptive 重写（起步 1s、降档、100 页不提速不清零、500 页提一档、10 分钟清零、封顶、Retry-After、持久化键/门/让路/降噪断言）；TestTPDBRetryEOF 加 429 只打 1 次；Wiki/设置页/README 文案同步（暂停 30 秒、记住慢速度、500 页小步提速、共用限速让路）
- [ ] NAS 实机待验证：拉 latest 重建后不再每分钟撞限流、日志不再刷屏、已入库部数稳步往上涨；走代理额度若仍低（稳在 2s/次约 750 部/分钟、全量约 8 天），换代理节点或直连可再加速

# Release ledger — 2027.01.03-0031（顶部任务文字太长改滚动）

李总 2027-01-03 00:28 看顶部遮挡效果图（进度行尾巴被省略号截断）：「太长了看不到就改成滚动的嘛。」先做预览，李总 00:30「直接发版」。

- [x] 顶部任务两行（任务名/进度）文字宽过顶栏空位时来回滚动（htmarquee，头尾各停一会、右边渐隐），短的不滚、不再省略号截断；2 秒轮询只换文字不重启动画（部数实时走、滚动不回头），换任务才从头滚；prefers-reduced-motion 不滚
- [x] 正在拉日期段恢复整段「正在拉 2000-12-08 到 2002-07-02」（0017 为防截断缩成「…起」，现在靠滚动看全尾巴）；TestHeaderTaskIndicator 期望同步 + htmarquee/ht-scroll/htSetLine 断言
- [x] 真实前端手机宽度录帧验证：进度行 297px 宽、空位 182px，来回滚动头尾各停、尾巴「正在拉 2000-12-08 到 2002-07-02」整段露全不贴菜单按钮，轮询换部数滚动不回头；预览图/视频 workspace/tps-headertask-scroll-mobile-preview.png/.mp4；前端 2 script node --check 过，本机无 Go，Go 测试靠 CI
- [ ] NAS 实机待验证滚动速度/尾巴看得全

# Release ledger — 2027.01.03-0027（全量拉取限流自适应）

李总 2027-01-03 00:23 截图+日志：「一直触发限流。日志是开始全量拉了吧？」日志实证已开始全量拉（已拉 850→4735→11717→12142 部），但 429 暂停 1m→2m→4m→8m。问「限流解决方案是什么？」→「说人话。」→「没听懂，说详细一点。」→「拉顺是什么意思？」（连续拉成功、没再撞限流）→ 00:26「可以。发版。」按点头方案发。

- [x] 根因：initialDBCrawler.pause 只翻倍不清零（成功不重置），固定 200ms 一请求（5 次/秒）反复撞墙，暂停时 job 消息仍是「正在拉…」看不出在等限流
- [x] 修：onSuccess 清零 pause 档位（下次 429 重新停约 1 分钟）；onRateLimit 间隔翻倍 200→400→800ms 封顶 2s、连顺 20 页降一档回 200ms；Retry-After 下限保留；暂停中 job 消息「限流暂停中，约X后继续，已入库 N 部」每 5 秒更新剩余，顶部小字缩成「限流暂停约X」，设置页状态不写「正在限流暂停中」；日志写已拉部数+放慢后间隔；断点/分区记录不变
- [x] 防回归 TestInitialDBRateLimitAdaptive（清零、间隔翻倍/封顶、20 页降档、暂停封顶 30m、Retry-After、顶部文案）；前端 2 script node --check 过；本机无 Go，Go 测试靠 CI
- [ ] NAS 实机待验证：拉 latest 重建后撞限流只停约 1 分钟、顶部写「限流暂停约1分钟」、之后间隔放慢不再连撞、已入库部数持续往上涨

# Release ledger — 2027.01.03-0017（顶部任务进度遮挡修 + 瘦身索引改简表）

李总 2027-01-03 00:16 截图（2358 设置→数据库→初始数据库，红圈圈顶栏任务区与「瘦身索引」一词）：「什么是瘦身索引？还有任务进度条有遮挡。」截图实证：版本号 2027.01.02-2358 折两行，进度行「12,530 / 8,441,327 部 · 0.1% · 正在拉 2000-12…」被截断，发丝条贴到菜单按钮。

- [x] 根因：#headertask flex:1 把 .brandrow 挤窄（brand 无 flex:none、version 无 nowrap）；crawl 消息「正在拉 X 到 Y」太长超顶栏空位。修：.brandrow{flex:none}、.version{white-space:nowrap}、#headertask overflow:hidden 且右边距 6px 不贴菜单按钮；tasks.go 正在拉日期段只留起始日「正在拉 2000-12-08起」
- [x] 「瘦身索引」改「简表」：设置页/Wiki/README 写明只存片名/日期/片商/演员/标签/封面地址，不存封面图片/详情/密钥/磁力
- [x] 防回归 TestHeaderTaskIndicator：crawl 消息截短断言 + brandrow/version CSS 断言；前端 2 script node --check 过；本机无 Go，Go 测试靠 CI
- [ ] NAS 实机待验证：顶栏版本号一行、进度行完整不截、条不贴菜单按钮

# Release ledger — 2027.01.02-2358（顶部任务进度小字）

李总 23:57「可以发版。以后有任何任务就在这里显示进度。」定稿发版，版号实际时间 2027.01.02-2358；补 Emby 同步进任务汇总（任何任务），Wiki/README/CHANGELOG 同步；前端 2 script node --check 过，本机无 Go，Go 测试靠 CI

原话：「这种任务进度条可以放在这里用弱化视觉效果的小字。一行任务名，一行进度。无法点击，只显示任务进度。好了给我看看预览。」（2027-01-02 23:51，截图红圈圈顶栏 logo 右边空位；此前底部初始数据库条「不要常显了。占位置。」）

- [x] 顶栏 logo 右边空位加 #headertask：弱化小字两行（任务名 11px / 进度 10px，menu-muted 低透明）+ 2px 发丝进度条，pointer-events:none 不可点击，菜单打开时隐藏；手机顶栏显示、侧栏展开时在 logo 下整行、侧栏折叠隐藏、电脑顶栏隐藏（导航占满）
- [x] 后端 /api/tasks/status 汇总：初始数据库（未完整常显、已入库部数+百分比+后台补齐中/正在拉哪段，完整且空闲消失，导出中也显示）、后台搜索、自动获取资源、全量转投、RSS 刷新；多任务每 2 秒实时刷新并轮换一个并标（1/N）；轮询算后台不触发顶部粉条
- [x] 追加（23:54「总量几部也要显示出来。」）：初始数据库进度行改「410 / 8,441,327 部 · 0.0% · 补齐中」（已拉/总量带千分位，跟后台搜索「503 / 560 部」同格式；尾巴「后台补齐中」缩成「补齐中」不然手机顶栏宽度不够会被省略号吃掉，运行中消息里重复的已入库尾巴也去掉；任务自带总量时用任务总量），自动获取知道总量时同样显示「已处理 X / 总量 部」；防回归 TestHeaderTaskIndicator 期望文案同步
- [x] 防回归 TestHeaderTaskIndicator（文案/隐藏口径/不可点击）；前端 2 script node --check 过；本机无 Go，Go 测试未本地跑
- [ ] NAS 实机待验证顶部不挤 logo/菜单、已拉/总量实时走动、多任务轮换、Emby 同步显示

# Release ledger — 2027.01.02-2349（日志分类筛选 + 全量拉取 per_page 修 + sc.slug 修）

原话：「在这里加几个日志的分类。你分好类了跟我说。」（2027-01-02 23:44，日志页截图红圈圈顶部说明区；截图里有转投标签标注失败 sc.slug 报错与资源缓存两类日志混在一起）

- [x] 分类定稿（按现有日志实际内容分，每条只进一类）：全部 / 问题（提醒+错误）/ 资源搜索（单部·批量·自动获取·插件测试·资源缓存·磁力解包·上传）/ 转投匹配（转投·重新匹配·未匹配·收录归位·最近收录）/ RSS / Emby / 115下载 / 通知（TG）/ 数据库（含初始数据库·GitHub 导出·导入导出）/ TPDB数据（列表·详情·手机直连·全局筛选）/ 系统设置（启动·登录·设置·插件保存·网络测试·首页行）/ 其他
- [x] 后端 logCategoryOf 按行首判定（重叠按内容归属：TG 转投通知=通知、RSS 匹配=RSS、初始库 Emby 表=数据库、全局 Emby 筛选=TPDB数据），logEntry 带 category，导出每条带 [分类]
- [x] 前端日志页顶部横滑分类条（带条数、零条变淡、选中主题色），点选只看那一类，每条日志加分类标，自动刷新保留选中分类，空分类写明；Wiki/README 同步，分类名补英/日文
- [x] 李总 23:47「可以，就这样分类。」定稿发版，版号实际时间 2027.01.02-2349
- [x] 李总问「看一下日志有在全量爬场景吗？」附日志实证：没在爬——23:35/23:36 两次「初始数据库全量拉取中断：HTTP 422 per_page must not be greater than 25」，已入库只 99→126 部（本地缓存补的），进度 0.0%。根因 initialdb.go 探针/分页 per_page=100 超 TPDB 上限。修：per_page=25、探针第 400 页、循环 400 页、短页判定 <25；防回归 TestInitialDBCrawlPerPageWithinTPDBMax 禁 per_page=100 回来
- [x] 截图 sc.slug 报错一并修：老 scene_cache 表缺 slug 列，sceneCacheDDL 加 ALTER ... ADD COLUMN IF NOT EXISTS slug；防回归同上断言
- [x] 李总追加「底部不要常显。」：主页底部 initialdb-strip 整条+轮询去掉，进度只在设置/弹窗看，防回归断言 strip 不许回来
- [ ] NAS 实机待验证：底部不再常显进度条；点各分类只剩那一类、条数对、自动刷新不冲掉选中；拉 latest 后全量拉取真正开始、已入库部数往上涨；转投标签不再报错

# Release ledger — 2027.01.02-2337（顶部粉色进度条不消失/反复出现）

原话：「这个进度条什么时候才会消失？有时候显示好几次，有时候明明加载完了好久都不消失，有时候马上就消失了。」（2027-01-02 23:26，截图红圈圈屏幕最顶部粉条，2311 首页第 8 页）→「我说的是这个进度条解决了吗」（23:34；上一版误解成初始数据库进度条，这版修的是顶部页面加载条）

- [x] 根因一（卡着不消失）：progressDone 完成时重查 _progSuppress，预取下一页 suppression 开着期间完成的前台请求不减 _progPending，计数泄漏、粉条卡 ~90% 永不消失；被抑制请求在 suppression 解除后完成还会偷减别人的计数。修：progressStart 返回 counted token，progressDone(counted) 只认 token，api/tpdbFetch 两处调用点传回 token
- [x] 根因二（反复显示好几次）：progressBackground 先判 method!=='GET' 直接算前台，resource-counts/marks 每 3 秒 POST 轮询触发粉条；initialdb/status 每 3 秒、redirect/sweep、RSS poll、详情 silent loadRes 每 1.5 秒同样是前台。修：resource-counts/marks/initialdb/status 不分方法算后台，GET 轮询名单加 redirect/sweep、115/qr/status，pollRSS 与 silent loadRes 传 noProgress
- [x] 根因三（马上消失/闪烁）：显示延迟 120ms→200ms，200ms 内加载完不露头；_progShown 记录是否真显示过，显示过才走满 260ms 后消失，没显示过直接清零
- [x] 验证：node 模拟三场景（前台在 suppression 期间完成→pending 归零粉条消失；被抑制请求不偷减；快加载不露头）+ 后台分类断言（resource-counts POST/initialdb status 后台、scenes/download 前台）全过；前端 2 script node --check 过；go vet 过；TestTopProgressLoading 新增 token/后台名单断言与旧泄漏写法禁用（该测试仍有既有箭头旧断言失败，与本批无关）
- [ ] NAS 实机待验证：拉 latest 重建后翻页粉条走满消失、停在首页等 10 秒粉条不反复冒、详情页等解包粉条不反复冒

# Release ledger — 2027.01.02-2328（初始数据库：公开、跳过、全量 + 进度条）

原话：「那你还不如程序直接后台一次性把tpdb所有的场景都拉一次存本地。这个就当作程序的初始数据库，导出放github以后不管是重建还是别人新建docker都强制让他们登录后就拉一次这个初始数据库，不就变得很快了吗？」（2027-01-02 23:20）→「说清楚说详细。」→ 李总定：「公开，跳过，全量。」（23:23）→「进度条修。」

- [x] 公开：初始库走公开 GitHub Release 分片（initialdb-日期，gzip NDJSON 分片+manifest.json+SHA256），设置 → 数据库 → 初始数据库「导出并发布到公开 GitHub」打包发布（需数据库设置里的 GitHub Token）；新建 Docker 登录提示拉取，校验不过写明、再点修复
- [x] 跳过：首次登录弹窗「拉取初始数据库 / 跳过，先正常用」，跳过不卡住、降级正常使用，后台全量拉取继续补齐，设置里随时能回来拉；拉取失败/还没发布都写明可跳过
- [x] 全量：后台按日期分区递归拉 TPDB 全部场景（第 100 页探针判分片，避开总量 10000 上限；单日超上限标记 oversized 并写日志），断点存 initialdb_partitions、重启续爬，200ms 节流、429 暂停翻倍；填好 TPDB Key 且索引不完整时启动自动开始；拉完每 5 分钟增量补新、每天复查近 30 天；已有 scene_cache 启动补进索引，看过的列表/详情持续入索引
- [x] 本地查表：scene_index 瘦身索引+演员/标签关系表，Emby 同步后已有状态落 scene_index_emby；索引完整（全量拉完或拉取初始库）后全局筛选资源/Emby 走 SQL 本地查（含片商/演员/标签/性别/导演/日期/时长/关键词组合），不完整回退逐页扫描不冒充全量；封面 CDN 直连、详情打开再拉、分片不含密钥磁力
- [x] 进度条：设置 → 数据库 → 初始数据库状态下加进度条（已入库部数、百分比、正在拉哪段，2 秒自动刷新），首次登录弹窗拉取时同样显示进度条并自动刷新，拉完自动关；主页底部进度条常显（已入库部数+百分比+正在拉哪段，点开进设置详情），索引完整才收起——原因：进度条原来只在设置页/弹窗里、没跑时还隐藏，主页看不到
- [x] 防回归 TestInitialDBPublicSkipFull（瘦身去私密字段、分片排序、设置入口/弹窗/进度条/本地查表接线）；go vet 过，初始库/Emby/全局相关测试全过，前端 2 script node --check 过
- [ ] NAS 实机待验证：拉 latest 重建后后台全量拉取自动开始、设置里进度条走动；拉完后导出发布到公开 GitHub，再新建/清空验证登录拉取+跳过；全局筛选 Emby已有本地秒出

# Release ledger — 2027.01.02-2311（全局筛选 Emby已有像 AVDB 一样快）

原话：「全局筛选emby已有卡住加载不出来，其他可以加载出来不会报这个错。」（2027-01-02 23:02，附 1956 首页截图「加载失败：手机直连 TPDB 失败」+ 日志）→「怎么修？」→「什么意思？」→「avdb是怎么快速匹配出来emby已入库的。一秒都不到就能全加载出来了。而且是几万部的量级。你不能像他一样快吗？」（23:08，附 AVDB 资源页截图：已入库筛选秒出）

- [x] 根因一（误判失败）：日志 23:00:19 NAS 已扫完前 2000 部、符合 0 部并返回提醒；前端 nasScenes/load 把「结果为空+有提醒」当加载失败抛错，sceneListFetch 又让手机直连 TPDB 重扫 20 页，手机撞 429/失败变成截图报错、旧卡片留在页面像卡住。其他筛选前 2000 部有符合项、结果不为空，不走这条路所以正常
- [x] 根因二（标记慢）：sceneInEmby 每部场景把 Emby 全库（10920 部）从头扫两遍做子串比对；本地基准 2000 部标记 1.86 秒（快 CPU，NAS 更慢）。AVDB 快是因为资源和已入库集合都在本地、按番号查集合；TPS 要建同样的倒排索引（按日期/标题三字组查候选），标记变查表
- [x] 根因三（逐页拉取+预取放大）：全局扫描逐页串行拉 TPDB（未缓存页每页约 0.6 秒，20 页约 12 秒），且只扫前 2000 部、Emby已有在 2000 部之后永远找不到；前端预取相邻页时带全局参数，每次预取又触发一轮手机全局重扫，撞 TPDB 429（日志可见）
- [x] 修：Emby 索引加 byDate（首映日期+名字/路径里写的 YYMMDD/YYYYMMDD）+ byGram（hay 三字组倒排），sceneInEmby 只验候选、判定语义不变；全局扫描并行拉页（4 路）、上限放宽到当前筛选全部（最多 10000 部）、扫过的页永久缓存 NAS 下次本地扫、标记/条数整批一次贴、读缓存页不再逐页触发后台刷新；前端空结果+提醒按成功显示（写明扫了多少），不再手机重扫；预取/预热跳过全局筛选参数；手机直连兜底同口径并行+扫全
- [x] 防回归：大库基准 BenchmarkEmbyMarkLargeLibrary（10920 库标记 2000 部：旧 1.86 秒 → 新 14.7 毫秒，约 127 倍）；TestEmbyIndexCandidatesDoNotMiss（日期紧跟 1080p、单字片名、多词片名、首映日期唯一、同片商同日期两部不猜）；TestGlobalEmptyResultIsNotFailure（global_scanned 守卫、预取跳过全局、手机兜底 cap 10000）；Emby/全局 14 测试全过、go vet 过、前端 2 script node --check 过
- [ ] NAS 实机待验证：首页全局 Emby已有秒出/明确提示、符合项在 2000 部之后也能出、翻页快；Slayed 全局有资源+Emby已有不变

# Release ledger — 2027.01.02-1956（保留本页全选 + 新增全局筛选）

原话：「这个只能本页。如果我要全局筛选有资源和全局emby已有怎么筛选？」（2027-01-02 19:51，附 1940 Slayed 多选菜单截图：全选本页 86/无资源 80/有资源 6/Emby已有 1/Emby没有 85）→「不用全局筛选。」→「你这个帮我保留。另外帮我多加一个全局筛选的。你看看放哪里合适。」

- [x] 本页全选保留原样：多选栏「全选本页」下拉五项（全选本页/无资源/有资源/Emby已有/Emby没有带计数）不动
- [x] 全局筛选放左侧筛选框（和片商/演员/日期同一套筛选，手机在「搜索」筛选抽屉里）：新增「全局筛选」一节，资源（全部/有资源/无资源）+ Emby（全部/Emby已有/Emby没有）两个下拉，两个都选同时满足（如 Slayed + 有资源 + Emby已有）；跨所有页只显示符合的、分页只分符合项，可和片商/演员/日期组合；无资源=还没搜到缓存资源，Emby没有只算同步成功后确认没有的、没同步提示先去设置 EMBY 测试连接同步
- [x] 后端 listScenesGlobal/scanGlobalMatches：按当前筛选逐页（100/页，读 NAS 永久列表缓存）扫、贴资源条数/Emby 标记、只留符合项，结果内存缓存 1 分钟翻页不重扫，刷新强制重扫；最多扫前 2000 部，超过写明只扫了多少、缩小范围可扫全；手机直连 directScenesGlobal 同口径跨页扫（每批向 NAS 贴标记）
- [x] Wiki 浏览与筛选/README 同步；防回归 TestGlobalResourceEmbyFilter（四组合/没同步不算已有也不算没有/接线/本页菜单保留）
- [x] 预览电脑端已给，李总 19:55「可以。发版。」；版号实际时间 2027.01.02-1956（main.go const+登录页 / web/index.html / 本地 docker.yml / main_test.go 全部断言），代码无 2027.01.02-1940 残留（CHANGELOG/台账历史除外）
- [ ] NAS 实机待验证：Slayed 全局有资源+Emby已有跨页结果对不对、总数/分页、没同步提示

# Release ledger — 2027.01.02-1940（全选 Emby已有/没有 + 书签图标缩小一半）

原话：「全选加一个全选emby已有，全选emby没有。图二emby已有的那个图标再小一倍。太大了现在。」（2027-01-02 19:39，图一多选栏全选本页菜单 86/80/6，图二 Slayed Subbing 卡片封面左上黑金书签）

- [x] 全选菜单加 embyhas/embynone 两项带计数：已有=emby_known&&in_emby，没有=emby_known&&!in_emby（没同步成功的不算没有）；pagePickMode 当前项打勾、selectPagePicks 本页只留那类跨页累加、空选 toast 写明哪类没有；中英日文案、Wiki/README 同步
- [x] 黑金书签缩小一半：卡片/详情 .embyribbon 22×36→11×18、勾 12→6、缺口 7→3.5；列表视图 16×26→8×13；标题旁圆勾不变
- [x] 防回归：TestMultiSelectClickAndPickMenu 加两项/计数/文案/Wiki 断言（该测试仍有既有首页箭头旧断言失败，与本批无关）；TestEmbyCornerMarkNotPill 改半尺寸断言+旧尺寸不许回来、gone 列表去掉 Emby没有（全选菜单合法文案）；Emby 测试全过、go vet 过、前端 2 script node --check 过
- [x] 版号实际时间 2027.01.02-1940（main.go const+登录页 / web/index.html / 本地 docker.yml / main_test.go 全部断言），代码无 2027.01.02-1930 残留（CHANGELOG/台账历史除外）
- [ ] NAS 实机待验证：拉 latest 重建后多选点全选本页，菜单五项计数对不对、选 Emby已有/没有本页只留那类；书签图标小一半

# Release ledger — 2027.01.02-1930（Emby 已有不显示修：片商.日期.中文名命名）

原话：「库里明明有slayed 22.03.08这一部。不显示已有图标。」（2027-01-02 19:25，附图一 Emby 欧美无码库：Slayed.22.03.08 侍奉、MILFY.24.10.09 饥渴女上司、Tushy.16.09.13 等「片商.YY.MM.DD 中文名」命名；图二 TPS 1918 手机卡片 Slayed 2022-03-08 Subbing 无已有图标）

- [x] 根因：sceneInEmby 只认英文片名精确/词组对上，或片商+首映日期(完整 YYYYMMDD)+全部演员对上；库里命名「Slayed.22.03.08 侍奉」无英文片名 Subbing、无演员名，日期写的是 22.03.08 不是 20220308，首映日期又是刮削的年份日期，三条路全断，永远不标。单字片名 Subbing 在文件名里也不扫（旧版标题词扫描要 ≥2 个词）
- [x] 修：日期认名字/路径里写的 YYMMDD 和 YYYYMMDD 两种写法；片商+日期对上且库里只有一部 distinct 对得上就标已有（同一部复制到两个选中库按 Name+文件名去重算一部）；同片商同日期两部靠演员/英文片名区分、分不出不猜；首映日期+片商名单唯一对上且演员不冲突也标（演员冲突不标，保旧 TestEmbyIndexPrecomputesHayAndKeys 的错演员不标）；单字片名（≥4 字符）在文件名里+日期/片商+演员也认；英文片名精确对上但首映日期漂移时，片商+片名+写明的场景日期也认
- [x] 防回归 TestSceneInEmbyStudioDateChineseName：Slayed.22.03.08 侍奉标 Subbing、同片商异日期 Duet 不标、MILFY.24.10.09 标、双库副本标、同片商同日期两部无证据不猜/有演员元数据分得清、单字片名文件名标/日期演员冲突不标。Emby 相关 10 个测试全过（本地 Go 工具链实跑）；全量 go test 仍有既有旧断言失败（与 Emby 无关，1918 前就存在）；前端 2 script 语法检查通过
- [x] 所有页都修（李总追加「所有页都修。」）：审计全部场景展示面——主页/演员/片商/标签/搜索卡片（sceneCard+后端 listScenes/resource-counts 标记）、相似场景（similarScenes 标记）原本就有；漏三处：「最近」页 refreshLatestCounts 只贴资源条数不贴 Emby 标记、列表（表格）视图 sceneTableHTML 无标记、详情页 renderDetail 无标记（后端 /api/scene 和手机直连 directScene 都已标、前端没显示）。修：抽 embyMarksHTML 两套标记共用，表格视图封面书签+标题旁圆勾、详情页封面书签+标题旁圆勾、「最近」patchEmbyCard 原地贴标记（封面不重渲染）；防回归 TestEmbyMarkOnAllPages，Emby 测试全过
- [x] 一并带上未发版 EMBY 提速（hay/片商/演员键同步时预计算，见下一节）：本版 emby.go 判定改动建在预计算之上，提速随本版发、发版说明写明，不再单独等决定
- [x] 同步 Wiki EMBY 判定说明/README/CHANGELOG 2027.01.02-1930 条目；版号实际时间 2027.01.02-1930（main.go const+登录页 / web/index.html / 本地 docker.yml / main_test.go 全部断言）
- [ ] NAS 实机待验证：拉 latest 重建后 Slayed 2022-03-08 Subbing 卡片显示已有图标（标题旁圆勾或黑金书签按设置那套），同页其他 Slayed 日期对不上的不乱标；所有页核对：主页/演员页/片商页/列表视图/详情页/相似场景/最近页都显示已有标记

# Release ledger — 2027.01.02-1918（媒体库名不显示修）

原话：「不显示媒体库名。」（2027-01-02 19:17，附 1851 手机截图：设置 → EMBY → 媒体库选择，已选择 4 个媒体库，四个勾选框只有粉色勾、没有库名；已入库 10920 部）

- [x] 根因：.embylibs input 规则优先级（0,1,1）低于设置页通用输入框 .setrow .ctl input（0,2,1）——手机端通用规则 width:100% 把勾选框撑满整行，库名 span 被挤成 0 宽（overflow:hidden）看不见，勾居中在整行里；桌面端通用规则 padding:11px 14px 也塞进 17px 勾选框。库名数据本身没丢（后端 name 正常、已选择 4 个/同步 10920 部都对），纯前端样式挤没
- [x] 修：勾选框规则改 .setrow .ctl .embylibs input[type="checkbox"]（0,4,1）定死 flex:none/17px/无内边距/无外边距（带 !important 压过手机端 width:100%）；库名 span flex:1+min-width:0+color:var(--text) 占剩余宽度，长名省略号、title 悬停看全名不变
- [x] 防回归 TestEmbyLibraryNameVisible（main_test.go，随版推送）：断言新高优先级勾选框规则、库名 span 占宽、Wiki 写明每个勾选框旁显示媒体库名，旧低优先级规则不许回来。注：未发版 EMBY 提速修复仍在本地 emby.go/emby_test.go 待李总决定，本版不推这两个文件、不带提速
- [x] 验证：前端 2 个 script 块 node --check 通过；CSS 优先级核对新规则 (0,4,1) > 通用规则 (0,2,1) 且 width/flex/padding 带 !important；本机无 Go/浏览器，Go 测试与真机渲染未本地跑，靠 CI 构建 + NAS 实机
- [x] 同步 Wiki EMBY 章/README/CHANGELOG 2027.01.02-1918 条目；版号实际时间 2027.01.02-1918（main.go const+登录页 / web/index.html / 本地 docker.yml / main_test.go 全部断言），代码无 2027.01.02-1851 残留（CHANGELOG/台账历史除外）
- [ ] NAS 实机待验证：拉 latest 重建后手机打开设置 → EMBY → 媒体库选择，四个库名都显示在勾选框旁；电脑端同样核对

# Release ledger — EMBY 标记性能（hay/片商/演员键预计算，已随 2027.01.02-1930 发版）

复核 1851 时发现的性能问题，未发版、未 push，等李总决定。没改 UI、没动两套区分方式（标题旁圆勾/黑金书签）。

- [x] 根因：emby.go 的 sceneInEmby 对每部场景都全库扫描，且扫描里反复 compactKey(it.Name+" "+fileBaseNoExt(it.Path))（正则分词+拼串）——标题词扫描一遍、候选判定再算一遍、studio+date+performer 兜底又全库算一遍；performerListed/studioListed 还反复 compactKey 库里演员/片商名。Emby 库大时主页每页（25/50/100 部）都要把全库名字重复算几十上百遍，库越大页越慢。例：库里 2 万部、主页一页 50 部，旧版每页光 hay 就重算约 100 万次（全匹配上）到 200 万次（没匹配上、兜底再扫一遍）
- [x] 修：buildEmbyIndex 同步建索引时一次预计算每部的 hay、studioKeys、peopleKeys 存进 embyItem（拷贝切片、不改调用方的），sceneInEmby 三处扫描只读 it.hay，studioListed/performerListed 只查预计算的键集合，场景侧演员键每部场景只算一次；匹配时不再对库里任何名字做正则分词，只剩预计算字符串的子串/查表。匹配语义完全不变：同名冲突不标、文件名形式、studio+date+performer 兜底的判定条件一字未动
- [x] 防回归 TestEmbyIndexPrecomputesHayAndKeys：预计算 hay/片商键/演员键存在且等于旧算法、不改调用方切片；语义不变（精确匹配/文件名形式/同名冲突不标/studio+date+performer 兜底标、兜底演员不对不标）；源码断言匹配路径不许再出现 compactKey(it.Name…)/fileBaseNoExt(it.Path)/逐个 compactKey 库里片商演员
- [x] 验证：本机无 Go 工具链（无 go/gofmt/docker），Go 测试未本地跑；已静态核对语法平衡、引用（studioListed/performerListed 新签名调用处齐全）、匹配路径 compactKey 只剩场景侧标题/片商/演员；另用 Python 按同一分词规则复刻旧/新判定随机对照 6000 次零差异，并数出上面 2 万库一页 50 部的重算次数（新版同步时算 2 万次、之后每页 0 次库内重算）
- [x] 已随本版发（判定改动建在预计算之上，发版说明写明一并带上）；NAS 实机待验证：Emby 库大时主页翻页标记速度、标记对不对（同名冲突不误标、文件名形式和兜底仍标）

# Release ledger — 2027.01.02-1851（EMBY 一级分类 + 媒体库选择 + 两套区分方式设置可选）

原话：「帮我在一级分类新增EMBY。主要是通过地址和emby的apikey接入emby。就像这样。这样就可以在主页看哪一部emby已经有了，哪一部emby没有。」（2027-01-02 16:34，附 Yori 媒体服务器截图）；追加：「标记预览用图二。」（图二=Vixen 手机卡片页）；追加：「弄成这样子的效果给我看看。」（2027-01-02 16:41，附图一封面左下角 M/TV 小白字角标+图二 Vixen 卡片页，圈出 M 与 TV）；追加：「给我弄个区分。要能区分。无资源emby没有。无资源emby有。有资源emby没有。有资源emby没有。给我预览。我要看电脑端的。」（2027-01-02 16:55，第四种按四组合理解为有资源+Emby有）；追加：「加媒体库选择。」（2027-01-02 16:57）

- [x] 设置一级新增 EMBY（网络/115下载/EMBY/插件/RSS/通知/数据库/系统），二级「媒体服务器」：启用开关、Emby 服务器地址、API 密钥（留空不改不回显）、用户 ID 可选留空自动、测试连接并同步（未保存可测）、上次同步时间/已入库部数
- [x] 后端 emby.go：NAS 局域网直连 Emby（/System/Info、/Users、/Users/{id}/Views、/Users/{id}/Items 分页拉 Movie/Episode/Video），内存索引，保存/测试后同步、30 分钟自动刷新；密钥不回显不进日志
- [x] 主页卡片标记：先做绿色「✓ Emby 已有」胶囊+绿框，李总改要图一角标效果——封面左下角（日期条上方）小白字「Emby」、无底色无边框，右上角资源条数不变，没标记=Emby 没有；判定片名+日期/片商/演员强组合，同名冲突不误标；列表/相似/实时标记刷新都带 in_emby
- [x] Wiki EMBY 章节、README 同步；emby_test.go 防回归（精确匹配/文件名形式/同名冲突不标/不在库不标/设置页接线）
- [x] 四种状态明确区分（不靠没标记猜）：右上角粉色「N条」/深灰「无资源」，左下角角标绿勾「✓ Emby有」/红叉「✕ Emby没有」；新增 emby_known，Emby 同步成功后才标 Emby没有/无资源，没同步不乱标；实时标记刷新与已知标记缓存都带 emby_known；Wiki/设置/README 同步；电脑端预览图待李总看
- [x] 媒体库选择：设置 EMBY 新增「媒体库选择」+「获取媒体库」按钮，勾选要同步的库（已选择 N 个、全勾=全部、一个不勾不给保存），只有选中库算 Emby有；后端按 ParentId 逐库拉取去重，选中库不存在报错提示重选，库列表目录存设置里打开页面直接显示勾选，测试连接按当前勾选同步，保存改选自动重新同步；Wiki/README 同步
- [x] 多设计几种区分方式（2027-01-02 17:33 原话）：电脑端预览 6 种一行一种、四状态并排——A 现行（右上条数/无资源+左下小字）、B 双胶囊（左上 Emby 绿/红+右上资源粉/灰）、C 左边条+框（整卡左粗条绿/红+左下小签）、D 底部双段状态条（左资源右 Emby 整段上色）、E 图标角标（左下绿✓/红✕圆图标+Emby 小字）、F 标题下双圆点（●资源 ●Emby）；预览图 workspace/tps-emby-variants-desktop-preview.png，未改生产代码
- [x] 简化几版（2027-01-02 17:44 原话「没有不显示。有才显示图标。简化一点。再设计几版。」）：Emby 没有什么都不显示、有才显示纯图标，无资源也无框无字，有资源粉框+右上「N条」；电脑端 6 版一行一种——A 左下绿圆勾、B 左下播放图标、C 左上绿圆勾、D 左上三角角标、E 标题旁绿勾、F 左下 E 图标；预览图 workspace/tps-emby-simple-desktop-preview.png，未改生产代码
- [x] 高级感几版（2027-01-02 17:47 原话「高级感一点的有没有？」）：规则不变（Emby 没有什么都不显示、有才显示纯图标无文字、无资源无框无字、有资源粉框+右上「N条」），电脑端 6 版一行一种——A 磨砂玻璃勾（深色磨砂圆+细白边+细勾）、B 香槟金环勾（金色细环+金勾黑底）、C 极细白线播放（无底色白线圆+播放三角）、D 黑金书签（顶部垂下书签+金勾）、E 菱形玻璃标（旋转方块磨砂+白勾）、F 标题旁金勾（标题左细金勾无圆无底）；预览图 workspace/tps-emby-premium-desktop-preview.png，未改生产代码
- [x] 定版（2027-01-02 18:44 原话「用最后一组。然后用第一组的打勾图标。」）：最后一组 F 的位置（标题左边）+ 第一组 A 的打勾图标（深色磨砂圆+细白边+细勾，19px）；Emby 没有什么都不显示、有才显示纯图标无文字，无资源无框无字、有资源粉框+右上「N条」；已落生产代码（.embycheck/.titlerow，旧 embycorner 角标字/noresbadge 无资源胶囊/Emby没有 全删），Wiki/设置/README/emby.go 同步，emby_test.go 防回归改断言新样式+旧样式不许回来；电脑端预览 workspace/tps-emby-final-desktop-preview.png（真实前端 CSS、四状态并排，渲染核对圆勾 2 个都在标题左、条数徽标 2 个）；前端 2 script node --check 通过，本机无 Go 工具链 Go 测试未本地跑
- [~] 两组都要初版误解（2027-01-02 18:46 原话「好，这一组和这个的第四组。我都要。」）：曾做成定版组+第四组两处同时显示，李总 18:48 纠正「不是，我说的是这两种区分的方式我都要。」后追加「一个这个。」「一个第四个。」「一共两套。」——已取消同时显示，改下一条二选一；Emby 没有什么都不显示、无资源无框无字、有资源粉框+右上「N条」不变；已落生产代码（.embyribbon + sceneCard embyRibbon，emby_known&&in_emby 才渲染），Wiki/设置/README/emby.go 同步，emby_test.go 防回归加书签断言；电脑端预览 workspace/tps-emby-both-desktop-preview.png（真实前端 CSS、四状态并排，渲染核对圆勾 2 个+书签 2 个都在 Emby有两张卡、条数徽标 2 个）；前端 2 script node --check 通过，本机无 Go 工具链 Go 测试未本地跑
- [x] 一共两套二选一（2027-01-02 18:48-18:49 纠正）：方式一=定版组标题左边磨砂玻璃圆勾，方式二=高级感第四组黑金书签；设置 EMBY 新增「Emby 区分方式（一共两套）」二选一按钮，点选立即预览、保存存 NAS（emby_marker_style，只认 check/ribbon）手机电脑同步（client-config 下发+本机缓存），同一张卡只显示选中的那一套、绝不同时显示；Emby 没有什么都不显示、无资源无框无字、有资源粉框+右上「N条」不变；Wiki/设置/README/emby.go 同步，emby_test.go 防回归（两套文案/互斥 CSS/两处一起显示不许回来/normalize 只认两值）；电脑端预览 workspace/tps-emby-twosets-desktop-preview.png（真实前端 CSS、纯黑主题，两套各一行四状态+设置二选一，渲染核对方式一只有圆勾、方式二只有书签）；前端 2 script node --check 通过，本机无 Go 工具链 Go 测试未本地跑
- [x] 李总看一共两套预览说「对了。发版。」（2027-01-02 18:50），版号实际时间 2027.01.02-1851 push；NAS 实机待验证：填地址+密钥获取媒体库勾选、测试连接同步部数、主页标记对不对

# Release ledger — 2027.01.02-1533（全选本页下拉没法选择）

原话：「这里没法选择」（2027-01-02 15:32，附 Vixen 场景页多选栏截图，红框圈「全选本页」下拉）；追加：「所有页都修。」

- [x] 根因：.toolbar #batchbar{overflow-x:auto} 横向滚动容器把绝对定位的 .pickmenu 纵向裁掉，菜单打开了但被栏高裁没、点不到；场景页与演员场景页两处 pickmenu 同病
- [x] 修：.pickmenu 改 position:fixed，togglePickMenu 按按钮 getBoundingClientRect 定位在按钮下方并 clamp 进视口；滚动（capture）/resize 自动收起；两处入口共用同一函数，所有页一起修
- [x] TestMultiSelectClickAndPickMenu 加防回归断言（fixed 定位+按钮下方定位）；前端 2 script node --check 通过；本机无 Go/浏览器，Go 测试靠 CI
- [ ] NAS 实机待验证：拉 latest 重建后场景页/演员场景页点「全选本页」菜单弹出、三项可选

# Release ledger — 2027.01.02-1502（转投成功行跟未匹配一样弱化）

原话：「转投成功的也要跟未匹配一样弱化显示啊。」（2027-01-02 15:01，附 1453 电脑端详情页截图：转投成功行亮、圈出 Dark Matter 未匹配行暗）1453 已发，本批在其上叠加。

- [x] 根因：.res.mismatch.redirected{opacity:.88;filter:saturate(.85)} 单独提亮，普通不匹配 .52/.35；去掉提亮覆盖，转投成功行与普通不匹配同等暗淡，悬停/聚焦/选中恢复清晰规则同样适用；✅ 转投成功标签和直达按钮保留
- [x] Wiki/README/CHANGELOG 同步；TestMismatchResourceDimmed 防回归加禁止 redirected 提亮断言+弱化文案；go vet 通过，相关测试除既有首页行箭头字符串断言失败外通过，前端 2 script node --check 通过；真实 CSS Chromium 渲染核对：匹配行 opacity 1、不匹配与转投成功行均 0.52/saturate(0.35)
- [ ] NAS 实机待验证：拉 latest 重建后详情页转投成功行跟未匹配一样暗淡，标签/直达按钮还在

# Release ledger — 2027.01.02-1453（已转投标签直达按钮缺失根因修）

原话：「手机版桌面版都没有已转投标签和直达场景按钮。都修了这么多次了怎么还是没有？」（2027-01-02 14:46，附 1436 详情页不匹配行截图）1443 已发，本批在其上叠加。

- [x] 根因：同一磁力 hex/base32 两种 hash 写法，mismatch_redirects 按原始写法存、annotateRedirectTargets 按详情行写法精确查，对不上；backfill 只认转投来源 slug 行且节流 1 分钟，RSS/插件测试先存入对的场景的磁力补不回来
- [x] 修：resourceHashOf 全统一 normalizedInfoHash hex；annotate 查判定展开两种写法、DB hash 归一比对；判定缺失时 findRedirectTargetsInSlugCache 当场按两种写法查 slug 缓存证明（转投来源优先、RSS/插件测试也认、不限来源），写回判定；backfill 同步放宽+归一+冲突更新；全量转投已判定/队列/记录 hash 全归一
- [x] TestRedirectTagHashSpellingsAndCacheProof 防回归（base32 归一、两种写法展开、缓存证明排序、兜底接线）；Wiki/README/CHANGELOG 同步
- [ ] NAS 实机待验证：拉 latest 重建后打开原场景详情，已转投行显示「✅ 转投成功」标签和「直达匹配场景」按钮（手机电脑都看）

# Release ledger — 2027.01.02-1443（TG 演员折叠不是遮住）

原话：「不是遮住，是折叠起来。」（2027-01-02 14:42，附 1436 转投通知截图：演员块前 2 位露出、第 3 位起防偷窥遮住）1436 已发，本批在其上叠加。

- [x] performersBlockHTML：全部演员进同一个 blockquote expandable 折叠块不断开，不再 tg-spoiler 遮住；TG 折叠固定露前 3 行，第 3 行放零宽空行占位，折叠时只露前 2 位演员，其余展开看全部；两位及以下普通引用块全露，没有演员整块为空；性别图标/演员详情链接不变
- [x] 设置预览示例、小问号、Wiki、README、CHANGELOG 文案同步「同一块不断开、最多先露2位、其余折叠展开看全部」；变量说明同步
- [x] TestTGPerformersBlockOneBlockMaxTwoFoldRest 防回归（只有一个折叠引用块/无 spoiler/占位行前只露2位/两位不折叠/空块/自定义模板补块）；前端 2 script node --check 通过；本机无 Go 工具链，Go 测试未本地跑，靠 CI Docker 构建验证编译
- [ ] NAS 实机待验证：拉 latest 重建后转投通知（或测试连接）演员同一块折叠、只露 2 位、展开看全部（展开后第 2、3 位之间有一空行），点演员名跳详情页

# Release ledger — 2027.01.02-1436（TG 演员一块露2位其余遮住）

原话：「为什么有的会断开？」→ 选「保留露2位，遮住其余」（2027-01-02 14:34/14:35，附转投通知演员断成两块截图）1428 已发，本批在其上叠加。

- [x] performersBlockHTML：全部演员进同一个 blockquote 不断开，前 2 位直接露，第 3 位起整段 tg-spoiler 遮住点开看全部；两位及以下不遮，没有演员整块为空；性别图标/演员详情链接不变
- [x] 设置预览示例、小问号、Wiki、README、CHANGELOG 文案同步「同一块不断开、最多先露2位、其余遮住点开看全部」；变量说明同步
- [x] TestTGPerformersBlockOneBlockMaxTwoSpoilerRest 防回归（只有一个引用块/无 expandable/前2露其余 spoiler/两位不遮/空块/自定义模板补块）；go vet、相关测试、前端 2 script node --check 通过
- [ ] NAS 实机待验证：拉 latest 重建后转投通知（或测试连接）演员同一块不断开，露 2 位、其余遮住点开看全部，点演员名跳详情页

# Release ledger — 2027.01.02-1428（未匹配列表每条重新匹配/删除+批量按钮改名）

原话：「未匹配列表给每一个加一个重新匹配和删除按钮。删除后数据库不再存此资源。」（2027-01-02 14:25，附全量转投 75/243、未匹配 35 组截图）；追加：「改名重试所有未匹配、重试所有失败。」1414 已发，本批在其上叠加。

- [x] 每条按钮：未匹配/失败列表每组带 hashes（recordSweepFailure/状态接口 array_agg(hash)），条目下「重新匹配」「删除」两按钮；重新匹配 POST /api/redirect/sweep action=rematch 只重判这一组（collectResourcesByHash 从资源缓存取行、rematchOneSweepItem 同全量转投判定/转投缓存/进最近/通知，仍未匹配或失败放回对应列表写明原因，页面轮询 3 分钟无感刷新结果）
- [x] 删除：action=delete 先确认，deleteUnmatchedResources 清 resource_cache 全部行里的该磁力（空的 slug 行删行）+ mismatch_redirects/rss_magnets/preview_cache/preview_backlog/preview_failures，deleted_resources 只留 hash 删除记录；filterDeletedResources 在搜索结果、详情刷新、storeMatchedMagnets、全量转投、单条重匹配、转投队列各处过滤，以后搜索/RSS/转投再搜到同一磁力不存不显示
- [x] 批量按钮改名「重试所有未匹配」「重试所有失败」（确认文案同步），旧名全清
- [x] Wiki/README/CHANGELOG 同步；TestSweepItemRematchDeleteButtons 防回归（每条按钮/改名/旧名不在/删除清库/搜索过滤）；go vet 通过，相关 Go 测试通过，前端 2 script node --check 通过，node 渲染核对列表 HTML 两按钮+改名+hashes
- [ ] NAS 实机待验证：拉 latest 重建后未匹配列表每条点重新匹配看转投/回列表，点删除确认后该条消失、详情页不匹配行也没有、再全量转投不再出现

# Release ledger — 2027.01.02-1414（弱匹配逐条举例+测试匹配入口+命中规则条数+全局同字段同色）

原话：「这几个都要举例。比如第一行资源名是什么，第二行匹配什么。弄好了预览给我看。然后这一页在图二这里弄一个测试匹配入口。并内置几个用于测试的资源名。」（2027-01-02 13:59，附 1351 例外规则/资源匹配逻辑页截图）1355 已发，本批在其上叠加；预览确认后李总说「发版。」（2027-01-02 14:14）。

- [x] 例外和辅助规则 9 条（8 条弱匹配+辅助信号）逐条举例：第一行资源名、第二行匹配到（片商/日期/演员/标题），第三行标签/排序；真实前端手机整页预览核对
- [x] 资源匹配逻辑页顶部加测试匹配入口：粘贴资源名或点内置 9 个测试资源名（片商+演员唯一/缺日期/缺标题/日期差9天/月日写反/演员名不全/片商不一致/片商不全/正常匹配）填入并测试；POST /api/matchrules/test 走 matchRSSScene 同一套候选查找+判定，只测试不保存资源/不进最近，结果写资源名、匹配到片商日期演员标题、标签和详情链接，没匹配到写原因；Wiki/README 同步
- [x] 验证：go vet 通过，TestWeakExamplesAndMatchTestEntry/TestWeakMatchSwitchesEachOwn/TestMatchRules 相关测试通过，前端 2 script node --check 通过；真实前端 beegblack 手机 390px 整页预览 workspace/tps-match-test-examples-mobile-preview.png（结果区为种子示例展示）
- [x] 测试匹配说明第几条规则匹配成功（2027-01-02 14:02 原话）：结果区「✅ 匹配到」下面加「命中规则」一行；组合命中写「第N条组合规则「片商+日期+全部演员」匹配成功」（N 按设置页当前从上到下条数，拖动排序后跟着变），弱匹配按「例外和辅助规则」顺序编号写「弱匹配第N条「日期差也认」匹配成功」，多条弱匹配叠加逐条列（如片商+演员唯一同时列第1/2/3/6条）；后端 verifyMatchDetail/evalMatchRulesAt 带出命中条数，片商+全部演员唯一路径由标签补齐，日志也写命中规则；Wiki/README 同步；TestMatchTestNamesHitRuleNumber 防回归（第3条组合/弱匹配第4条/弱匹配第1+2+3+6条）
- [x] 验证：go vet 通过，相关 Go 测试通过，前端 2 script node --check 通过；真实前端 beegblack 手机 390px 整页预览 workspace/tps-match-rule-number-mobile-preview.png（结果区种子示例，命中规则行在「匹配到」下面，无横向溢出）
- [x] 资源名和匹配场景相同的高亮、缺的红字（2027-01-02 14:07 原话，附演员名不全举例截图）：举例和测试匹配结果都逐词对比两边，相同的词绿色高亮、只有一边有（缺的/写得不一样的）红字；日期按年月日逐项对（月日写反年高亮月日红、日期差9天只有日红、括号日期两种读法取对得上的、缺日期场景日期全红）；例外规则和测试入口加图例，Wiki/README 同步；前端 2 script 语法检查通过，9 条举例逐词核对（Charlie/Charli 红、缺标题标题全红、日期差只有日红、月日写反月日红、RickysResort/Ricky's Room 红、Blind Date 红），真实前端 beegblack 手机 390px 整页预览 workspace/tps-match-diff-highlight-mobile-preview.png（测试结果区种子示例：演员名不全），无横向溢出；本机无 Go 工具链，Go 测试未本地跑
- [x] 高亮跟资源名分色一样、全局同字段同色（2027-01-02 14:10 原话「跟这种高亮一样」附 Slayed 资源名分色截图，14:10 补「全局同字段同色」）：举例和测试匹配结果不再绿色高亮，改按字段分色——片商橙、日期蓝、演员粉、片名绿、分辨率黄，与详情页资源名分色同一套（同色相邻词连分隔符一整块，如 Blake.Blossom、23.01.03），缺的/不同的仍红字，And 等连接词不染色、片名里小词跟片名同绿；匹配组合 11 条标签和「自己加一条组合」点选标签也按字段同色（选中用内描边表示，不换色），图例同步；Wiki/README 同步；前端 2 script node --check 通过，9 条举例逐词核对分色（Charlie/Charli 红、缺日期日期全红、日期差只有日红、月日写反月日红、RickysResort/Ricky's Room 红、Blind Date 红），真实前端 beegblack 手机 390px 整页预览 workspace/tps-match-field-color-mobile-preview.png（测试结果区种子示例：演员名不全），scrollW=390 无横向溢出
- [ ] NAS 实机待验证：拉 latest 重建后点内置测试资源名看 TPDB 实际判定结果、命中规则条数和字段分色

# Release ledger — 2027.01.02-1355（所有排序长按整个卡片拖动）

原话：「长按整个卡片就能排序。不用点到左边那六个点才能排序。程序所有的排序都这样。」（2027-01-02 13:54）1351 已发，本批在其上叠加。

- [x] 四处排序统一 longPressDrag：匹配组合 mrrow、插件 pluginrow、目录规则 rulerow、首页演员/片商标签 hredit-chip；长按卡片非按钮/输入框/开关区约 380ms 浮起拖动（震动反馈），按住 ⠿ 立即拖；移动超 10px 取消（滚动不误触）；拖动中 touchmove 阻止页面滚动、禁长按菜单/选字；目录规则 HTML5 draggable 改 pointer 拖动，手机也能拖
- [x] 设置页/Wiki/README/CHANGELOG 文案同步「长按整个卡片拖动排序」；TestLongPressWholeCardDragSort 防回归（四处绑定/无 draggable/文案）；前端 2 script node --check 通过；真 Chromium 整页模拟：组合卡片长按中间浮起拖到第 3 位顺序 1,2,0、快速滑动不误触发，插件/规则长按整卡顺序 2,3,1，标签长按浮起正常；go vet 通过，相关测试除既有首页箭头字符串断言失败外通过
- [ ] NAS 实机待验证：手机长按组合/插件/规则卡片和演员标签拖动排序，松开保存；正常滚动页面不误触发

# Release ledger — 2027.01.02-1351（第11条放弱相关+删未启用组合+去番号字段）

原话：「第11片商全部演员只有一部就是他，多部看片名日期对不上不匹配。」→「第11放弱相关不参与排序。」→「删未启用组合，去番号字段。」（2027-01-02 13:48/13:49）1347 已发，本批在其上叠加。

- [x] 第 11 条片商+全部演员移出组合排序，进例外和辅助规则单独开关 site_cast_unique「片商+全部演员只有一部也认」默认开；判定：片商+全部命名演员查询成功且 TPDB 总数恰好 1 就是他（缺日期/缺标题/日期差/片名对不上也认，标签缺日期/缺标题/日期差N天/片商+全部演员唯一，排已匹配最后），多部靠片名/日期区分、对不上不匹配，限流确认不了唯一不猜；单个演员也适用；缺日期/缺标题/日期差/月日写反/片商不全开关仍各自门控对应缺陷
- [x] 删未启用组合：默认只列启用的 11 条，组合行去掉开启/关闭开关，旧配置 disabled 组合 normalize 时删掉；去番号字段：标签只剩片商/日期/全部演员/标题，含 code 的旧组合整条删，matchSignals 去 Code；旧第 11 条开→弱开关开、关/删→弱开关关；加组合选片商+全部演员自动开弱开关
- [x] 设置页/Wiki/README/CHANGELOG 同步（11 条、弱相关第 11 条、番号不是匹配字段）；真实前端渲染核对：11 条组合无番号标签无开关、例外规则首行片商+全部演员只有一部也认默认开；前端 2 script node --check 通过；防回归测试更新（默认 11 条/迁移删未启用+番号+第11条开关/唯一弱判定冲突日期片名/设置页文案）；本机无 Go 工具链，Go 测试靠 CI 构建验证
- [ ] NAS 实机待验证：拉 latest 重建后设置页组合只剩 11 条、无番号标签，例外规则有片商+全部演员只有一部开关；重试未匹配看唯一组合转投、多部对不上不匹配

# Release ledger — 2027.01.02-1347（弱匹配每个单独开关）

原话：「像这种弱匹配排最后的你都要列出来放在这里什么人名不全的。之前不是好几个弱匹配的吗？都有哪几个？说出来」→「日期差、月日写反、演员名不全、片商不全。每一个单独一个开关啊。」（2027-01-02 13:43/13:44）1337 已发，本批在其上叠加。

- [x] 例外和辅助规则列全弱匹配并每个单独开关：缺日期、缺标题、日期差、月日写反、演员名不全、片商不一致、片商不全（辅助信号保留原开关），默认全开；关掉对应弱匹配不再认（verifyMatch/weakSiteCastNote 逐条门控，月日写反关掉不被日期差多天救回），旧配置缺新字段按默认开迁移（指针 bool）
- [x] 设置页/Wiki/README/CHANGELOG 同步；TestWeakMatchSwitchesEachOwn 防回归（默认全开、旧配置默认开、逐个关只拒对应弱匹配、缺日期/缺标题门控、设置页七开关都在）；go vet/build、相关匹配测试、前端 2 script node --check 通过；真实前端渲染例外卡核对七开关+辅助默认开；全量测试既有字符串断言失败与本批无关
- [ ] NAS 实机待验证：例外规则七个弱匹配开关都在，逐个关掉对应资源不再弱匹配

# Release ledger — 2027.01.02-1337（设置页匹配规则文案补齐+统一片名说法）

原话：「现在这种匹配规则都有啥？有没有同步更新资源匹配逻辑页面？」→「好了直接发版。」（2027-01-02 13:35/13:36）1328 已发，本批在其上叠加，只改文案不改判定代码。

- [x] 设置 → 插件 → 资源匹配逻辑「全部判定规则」补齐：删掉「只有月日写反/差一天这一个例外」旧文案，新增月日写反/差一天、演员名不全、日期差多天+缺日期/缺标题、片商不一致/片商不全、括号日期两种读法+LANewGirl 片名里拆演员五段，排序段写明例外认下排已匹配最后带标签
- [x] 统一片名说法：Wiki（web/index.html）、README、CHANGELOG 里 LANewGirl 段改成片名说法（Episode 478 Sakura Lin 就是片名，字段举例片商/日期/演员）
- [x] 防回归 TestMatchRulesSettingsPageComplete（五条例外文案+排序标签在页、旧文案和集数说法不在 index）；前端 2 script node --check 通过；本机无 Go 工具链，Go 测试未本地跑、靠 CI 构建验证
- [ ] NAS 实机待验证：拉 latest 重建后打开设置 → 插件 → 资源匹配逻辑，「全部判定规则」五条例外齐全

# Release ledger — 2027.01.02-1328（LANewGirl集数演员+片商不一致/不全+Bellesa括号日期两种读法）

原话：「这几个为什么匹配不上？」→「解决一下。」（2027-01-02 13:06/13:25）1253 已发，本批在其上叠加。

- [x] LANewGirl：解析 Episode 集数+演员，候选加片商+Ep集数/片商+演员/片商+日期±1±2天，日期早/晚一至两天认，标签「日期早一天/早两天」等+「演员名不全」排已匹配最后
- [x] 片商不一致：日期+标题+演员全对且唯一时认（RickysResort/DigitalPlayground），标签「片商不一致」排已匹配最后
- [x] Bellesa：括号日期两种读法都试靠场景验证选，片商前缀算对上，标签「片商不全」排已匹配最后
- [x] 防回归测试+Wiki/README/CHANGELOG 同步，实际时间版号 push 确认 latest
- [ ] NAS 实机待验证：重试未匹配，LANewGirl 多集/RickysResort/Bellesa/DigitalPlayground 转投成功带标签排已匹配最后

# Release ledger — 2027.01.02-1253（12条未匹配：括号短日期+演员名不全+日期差多天）

原话：「这12条为什么匹配不上？」→「解决一下。」（2027-01-02 12:48）；追加：「演员名变体也要标签排最后。」→「标签写演员名不全。」1242 已发，本批在其上叠加。

- [x] 括号短日期：(16.06.26)/(31.05.23) 按日.月.年解析（guessRSSIdentity rssEuroDateRe 两位年、explicitNameDates 括号优先、dateOrderConflict 不再把括号欧洲日期当年月日写反否决）
- [x] 演员名不全：拼写变体（Charlie/Charli 插入字母、Maitland/Maiitland）、截断（Ellie Tay）、单名多写姓（Kate Vixen/Taylor Vixxen）、换姓（Megan Longoria/Murkovski）认下，行上写明「演员名不全」排已匹配最后；performerVariantNamed 判定、isMatchNote 认标签、转投/RSS/本地缓存匹配把标签落到行上
- [x] 候选门修复：演员段不再只吃前半截名字（单名后跟词不吃）、两词变体名唯一对应 TPDB 演员时按那位找候选、命名演员门对片商+日期+标题全对的场景放行（重复演员实体不挡）、片商+多演员唯一时精确查询因实体拼写不同返回 0 也认（3+演员、唯一弱候选）
- [x] 日期差多天：片商+标题（全对或截断前缀≥60%）+演员对上、日期差>1天也认，写明「日期差N天」排已匹配最后
- [x] TestTwelveUnmatchedCases（10 条可匹配逐条验状态+标签、括号身份、弱行排序、命名门）；go vet 通过；全量测试既有失败（首页行箭头/雪花/解包队列/种子解析字符串断言，与本批无关）；前端 2 script node --check 通过；Wiki/README/CHANGELOG 同步
- [ ] NAS 实机待验证：拉 latest 重建后重试未匹配，12 条里除 ATKGalleria（TPDB 没收录）外应转投成功，详情页演员名不全/日期差N天行排已匹配最后带标签

# Release ledger — 2027.01.02-1242（TG 转投通知演员折叠块）

原话：「tg通知在标题下面加一行演员的代码块，每个演员都要有演员详情页的直达链接。多个演员要折叠代码块。好了给我预览。每个演员前面要有性别图标。」（2027-01-02 12:32）；全部性别预览后李总「就这样。发版。」（12:40），追加「演员折叠最多显示2个。」1232 已发，本批在其上叠加。

- [x] performersBlockHTML：标题正下方演员块，每行性别图标（女♀️/男♂️/跨性别女、跨性别男⚧️/非二元◐/间性⚥/未知?）+演员名链接跳 /performers/<slug>（site_origin 拼地址，没打开过 TPS 时纯文字名）；PerformerList 为空时退回演员名列表
- [x] 折叠最多露 2 位：前 2 位普通引用块、其余 expandable 折叠块展开看全部；两位及以下不折叠；没有演员整块为空不留空行
- [x] 默认转投模板标题下带 {{performers_block}}，旧默认（1232 版）自动迁移；变量列表新增 performers_block；自定义模板没放变量时 ensurePerformersBlock 自动补到标题下；设置预览示例、测试连接示例（3 位演员演示折叠）、Wiki/小问号/README/CHANGELOG 同步
- [x] TestTGPerformersBlockFoldMaxTwo（全部性别图标、前 2 露/其余折叠、详情链接、两位不折叠、空块、自定义模板补块不重复、旧默认迁移接线）+ 默认模板渲染断言更新；前端 2 script node --check 通过；本机无 Go 工具链，Go 测试未本地跑、靠 CI 构建验证
- [ ] NAS 实机待验证：拉 latest 重建后转投通知标题下演员块最多露 2 位、展开看全部、点演员名跳演员详情页

# Release ledger — 2027.01.02-1232（片商+多演员唯一匹配+月日写反标签排序）

原话：「这种也匹配上。但是和日期差一天一样放在已匹配的最后面，并写明缺日期或者缺标题之类的标签。」（2027-01-02 12:25，Milfy 五演员无日期无标题例）；追加：「月日写反也排已匹配最后，写明原因标签。」1212 已发，本批在其上叠加。

- [x] 演员段整串解析：rssPerformerSegment 逗号/And 连接的演员名单读完（上限 8），以前只读前两个、其余演员进标题段
- [x] 片商+多演员唯一：weakSiteCastNote 判缺日期/缺标题且无冲突字段；matchRSSScene 收集弱候选，片商+全部命名演员查询成功且 TPDB 总数恰好 1（降级响应不算）才认，搜到多部/限流无法确认唯一不猜并写明原因
- [x] 标签与排序：认下资源带「缺日期」「缺标题」或「缺日期、缺标题」标签，存入时经 MatchNote 落到行上，合并时升级已搜到的不匹配行，排序组同日期差一天（已匹配最后、不匹配之前）；本地重验/解包重验不翻回不匹配
- [x] 转投回本片：详情页搜到本片的弱匹配存回本片带标签、无感翻已匹配，不发转投通知；转投到其他场景照常通知
- [x] 月日写反：verifyMatch 认下时带「月日写反」标签排已匹配最后；弱判定里月日写反+缺标题一并写明
- [x] Wiki 匹配章/设置匹配规则说明/README/CHANGELOG 同步；TestWeakSiteCastUnique + TestSwappedDateNoteAndSortLastOfMatched；go vet + 相关测试通过，前端 script node --check 通过（全量测试有既有失败：首页行箭头/雪花/解包队列等字符串断言，与本批无关）
- [ ] NAS 实机待验证：拉 latest 重建后重试未匹配，Milfy 五演员那条转投成功、详情页排已匹配最后带「缺日期、缺标题」；月日写反资源带「月日写反」排已匹配最后

# Release ledger — 2027.01.02-0953（解包提速六项）

原话：「有没有什么办法可以再优化解包速度？」→「全部都做」（2027-01-02 09:50）基于 0947，做好发版。

- [x] 1 清单走代理：fetchMetadataFromPeerVia 直连 TCP 与代理 SOCKS5 CONNECT 竞速、谁先连上谁用
- [x] 2 首个做种即开工：peerSet 流式通知，fetchPreviewClassic 第一个 peer 到就拉清单、后续加入，找种继续
- [x] 3 死磁力让路：工人 6→12、previewSem 16，首试 20 秒（previewFirstTryBudget）后排重试，手动/重试全预算
- [x] 4 先解最优 3 条：prefetch 按排序取匹配最优 3 条 prio 提升（详情 3/2、爬取 1/0），backlog 按 prio 领取
- [x] 5 qB 并行：自动方式 qB 与经典链竞速、输家取消（qB 任务清理走后台 ctx）
- [x] 6 找种热连接：应答过的 DHT 节点缓存 30 分钟种子下一次查找，bootstrap DNS 缓存
- [x] TestUnpackBestThreeFirst + 模式编排/工人断言更新；Wiki/README/CHANGELOG/设置文案同步
- [ ] NAS 实机待验证解包速度与 qB 并行

# Release ledger — 2027.01.02-0947（不匹配转投成功标签+直达按钮）

原话：「这种不匹配的但是转投成功的，要有一个转投成功的标签。还要有能直达对应匹配场景的按钮。做好了发手机端和电脑端的预览图给我看。」（2027-01-02 09:44）基于 0933，先给预览，不要上传。

- [x] annotateRedirectTargets：详情页资源返回时按 hash 查 mismatch_redirects 已匹配记录（本场景或历史重匹配），不匹配行带 redirect_slug/label
- [x] 资源行加 ✅ 转投成功标签（绿色醒目，悬停显示匹配场景名）+「直达匹配场景 →」按钮跳 /scenes/<slug>；手机端按钮整行
- [x] 手机/电脑预览已确认，李总说发版（09:47），版号改实际 2027.01.02-0947
- [ ] NAS 实机待验证转投成功行标签与直达按钮

# Release ledger — 2027.01.02-0933（TG转投通知代码块+防偷窥封面）

原话：「你弄错了。磁力链接我要代码块的，像图二。遮罩我要的是防偷窥的，像图三的效果。」（2027-01-02 09:29）逐帧确认图三视频：封面先是 TG 星点粒子防偷窥遮罩，点开才显示原图。

- [x] 磁力链接 <code> 行内改 <pre> 代码块，TG 点按复制
- [x] 封面去星空模糊，sendPhoto 带 has_spoiler=true 防偷窥，点开显示原封面；测试连接同样
- [x] Wiki/README/CHANGELOG/小问号同步；版号占位 0932
- [x] 追加（09:30）：共转投行前 📥 图标去掉，只留 ✅ 转投成功图标；旧默认模板自动迁移
- [x] 预览已确认，李总说发版（09:33），版号改实际 2027.01.02-0933
- [ ] NAS 实机待验证 TG 代码块复制+防偷窥点开

# Release ledger — 2027.01.02-0920（TG 转投通知+转投自动搜+批量下载顺序）

原话：「tg通知。加一个转投通知的开关。转投一个场景就发一个通知，要有自带通知模板。比如blacked.25.08.01 片名，这一部。之前的旧资源一共匹配到了4个。模板就是场景封面，第一行是blacked.25.08.01 片名。第二行是转投成功。第三行是4行磁力链接的名称。好了给我看一下预览。」（2027-01-02 08:53）0841 已发，本批在其上叠加；先给预览图（通知效果+设置页），不要上传。

- [x] 设置 → 通知新增「转投通知」开关（notify_redirect，默认开）+ 转投模板页签（编辑/预览/恢复默认/变量插入，notify_redirect_template）
- [x] 默认转投模板：{{scene_label}} / ✅ 转投成功 / 📥 共转投 {{count}} 条磁力链接，下面是最优一条 / {{magnets}}（只最优一条）；scene_label=片商.YY.MM.DD 片名（Blacked.25.08.01 片名）
- [x] notifyRedirect：sendPhoto 封面图（large 版）+ 模板作 caption，封面失败改纯文字；总开关/Token/聊天 ID 仍生效，日志写明
- [x] 实时转投一个场景发一条；历史全量重匹配按场景聚合（旧资源匹配到 4 条情况行写共转投 4 条、只列最优一条、一个场景一条）
- [x] 转投通知开关后小问号（qtip 悬停：什么是转投/什么时候发/通知形式，点问号不误触开关）
- [x] Wiki/README/CHANGELOG 同步；版号 2027.01.02-0920 全处同步（本地占位 0854 发版改实际时间）
- [x] 追加（08:58）：转投到的场景下次进入详情页自动触发一次手动搜索——redirect_search_pending 表标记（实时转投+历史转投+升级前已转投场景补标记），详情页打开（clientSearchPlan/fetchResourcesManual）原子消费标记改 force 搜索，只一次；再有新转投重新标记。日志写明
- [x] 追加（09:03）：批量下载顺序——选中的有资源的先一部一部提交 115，全部提交完后没资源的再逐部自动搜索，搜到选最优提交、搜不到跳过（batchdownload.go runBatchDownload 两阶段，空缓存行第二阶段重搜 recheckEmpty；TestBatchDownloadOrder 覆盖顺序/跳过；Wiki/README/CHANGELOG 同步）
- [x] 预览已确认，李总说好了直接发版（09:03），版号改实际发布时间
- [x] 追加（09:06）：每条磁力标题行前加 🧲 图标，标题下面代码块显示磁力链接（TG 点按复制）；超过 3 条整段 expandable blockquote 折叠展开看全部。封面 caption 超 1024 时封面短说明+磁力折叠发下一条、超长按磁力分片不截断。测试连接示例同步新格式；设置页预览/小问号/Wiki/README/CHANGELOG 同步；折叠/展开预览图待李总确认（未上传）
- [x] 追加（09:12）：去掉折叠引用竖线；只显示最优一条磁力（🧲标题+代码块链接）；转投成功行前加 ✅ 醒目图标并加粗；后面加一行转投情况（📥 共转投 N 条磁力链接，下面是最优一条）。旧默认模板自动迁移新版。预览图待李总确认（未上传）
- [x] 追加（09:14）：第一行标题带链接，点击用浏览器跳 TPS 对应场景详情页——默认模板第一行改 {{scene_link}}（旧默认自动迁移），scene_link=片商.日期 片名做成 <a> 链接到 /scenes/<slug>；TPS 地址在已登录访问时自动记住（site_origin，含反代转发头），没打开过 TPS 时标题纯文字。变量列表/设置预览/小问号/Wiki/README/CHANGELOG 同步；预览图待李总确认（未上传）
- [x] 追加（09:18）：场景封面要带遮罩（参考星空遮罩图）——covermask.go NAS 下载封面后重模糊（缩至640宽）+14px像素块+去饱和压暗+暗角+星点，multipart 上传遮罩 JPEG 到 TG；原图 URL 不再发 TG，遮罩失败改纯文字不发原图；测试连接示例同样遮罩。TestMaskedCover 防回归；Wiki/README/CHANGELOG/小问号同步。预览图待李总确认（未上传）
- [ ] NAS/手机实机待验证：转投后 TG 收到封面+✅转投成功+共转投N条+最优一条🧲名称+代码块磁力、点按可复制、无竖线、标题点开跳详情页；关开关不发

# Release ledger — 2027.01.02-0841（转投同名误匹配+串资源归位+历史不匹配全量重匹配）

原话：「这个转投是错的吧？」（2027-01-02 08:38，附 0508 手机截图：Good Time Girl 详情页外部导入区有 Anilos.20.11.27.Stefania.Good.Time.Girl 转投磁力，不匹配区有 Helina Dream 同名资源）；追加：「历史资源里已缓存的不匹配资源，也全部按新规则重新匹配、转投到对的场景（只存匹配到的，没匹配到的不存）。升级后自动跑一遍历史。」0508 已发，本批含本地备好未发的串资源修复，版号实际 2027.01.02-0841。

- [x] 根因一（串资源）：RSS/转投/插件测试明知确切场景却按片名/片商+日期等模糊别名行存磁力，同名/同片商同日期的其他场景详情页与卡片标记也对上。修：storeMatchedMagnets 带 SceneSlug 只存 import:slug:<slug> 钉死行；migrateKnownSceneAliasRows 升级一次性把旧 RSS/转投磁力按 rss_magnets/mismatch_redirects 记录移到各自 slug 行、从模糊行移除，单事务失败回滚下次重试，插件测试无记录/外部导入不动
- [x] 根因二（标题单独判匹配）：verifyMatch titleExact 单独算强组合，同名片名字里演员/片商/日期冲突也判 ok。修：titleOnlyConflict——结构化片商前缀（Site.YY.MM.DD/[Site]）片商不同、或片名前演员段无人是本片演员时，光片名对上不算匹配（报片商/演员不一致）；片商+日期、演员、番号、场景 id 等强组合佐证仍可匹配；日期冲突原有否决不变。TestTitleAloneConflictNotMatched 覆盖截图例（Stefania 资源对 Helina 场景 mismatch、对 Stefania 场景 ok、纯片名 ok、片商+日期佐证 ok）
- [x] 历史全量重匹配：sweepHistoricalMismatchRedirects 升级后后台自动跑一遍——扫 resource_cache 全部不匹配行按 hash 去重（导入/上传不算），逐组 matchRSSScene 新规则匹配，匹配到 storeMatchedMagnets 转投存对的场景+解包+进最近，没匹配到不存；from_slug=history-v2 逐 hash 记判定断点续跑，TPDB 搜索失败不记判定、下次启动重试，全部完成才写 settings 标记；日志报开始/进度/完成计数。TestCollectHistoricalMismatches 覆盖去重与启动钩子
- [x] 顺带：离开设置页后换主题/关雪花跳回设置页——renderSettings 加 _onSettingsPage 守卫、RSS 轮询同样守卫（TestSettingsRerenderGuardedByPage）
- [x] 同步 Wiki 匹配说明/README/CHANGELOG 2027.01.02-0841；版号全处改 2027.01.02-0841；go vet + 相关 test 通过（TestTitleAloneConflictNotMatched/TestKnownSceneSlugPinning/TestSplitKnownSceneItems/TestCollectHistoricalMismatches/TestMismatchRedirect/TestVerifyMatchEightRows/TestSitePerformerAloneNotMatched）；main_test.go 一处缺失反引号顺手修
- [ ] NAS/手机实机待验证：拉 latest 重建后 Helina 版 Good Time Girl 详情页不再有 Stefania 转投磁力、Stefania 版有；日志出现历史重匹配开始/完成，转投的进最近页

# Release ledger — 2027.01.02-0508（自动获取每源行手机端开关重叠+爬取历史长文本换行）

原话：「手机端没修。」（2027-01-02 05:07，附手机截图：0434 版、开关压线程框）0501 已发，本批在其上叠加；李总说好了直接发版不用预览，2027-01-02 05:08 发版。

- [x] 手机端（≤640px）每源行改两列网格：第一行「自动获取启用+开关 / 线程+输入框」，第二行「冷却（分钟）+输入框」整行；输入框去掉内联定宽、手机上自适应撑满，开关 flex:none 不被挤压
- [x] 电脑端不变（开关占位+三组一行、输入框 76px）
- [x] 追加：爬取历史长文本超出屏幕（2027-01-02 05:08）——.ledgerrow 两列 span 加 min-width:0+overflow-wrap:anywhere，长标题/长消息换行收进卡片，右侧状态列不被挤压
- [x] 手机 390px 渲染实测：开关与线程框不重叠、页面无横向溢出、历史长文本换行收进卡片
- [ ] NAS/手机实机待验证

# Release ledger — 2027.01.02-0501（自动获取每源行开关重叠；本地占位 0438，发版改实际 0501）

原话：截图红框圈出自动获取每源行启用开关压住线程输入框、文字被挡（2027-01-02 04:38，0434 电脑端）。0434 已发，本批在其上叠加；电脑预览已确认，2027-01-02 05:01 发版。

- [x] 根因：.switch 是 label 内的 inline span，width:42px 不生效，开关圆点绝对定位压到后面的「线程」文字和输入框上
- [x] 修复：.switch 改 inline-block 占位；每源行 ctl 加 crawlctl，三组 label flex 对齐、间距 18px，线程/冷却输入框定宽 76px 不再被 min-width:180px 撑开；main_test.go 加断言
- [x] 电脑预览已确认并发版 0501
- [ ] NAS 实机待验证

# Release ledger — 2027.01.02-0434（黑主题设置卡片泛红，追加）

原话：「追加：黑主题设置页API卡片泛红色（截图红框），原因是强调色粉红晕染。黑主题设置卡片改中性深灰，不要红色，一起发版。」（2027-01-02 04:34）0433 已发（最近页空框），本批在其上叠加、latest 同时包含两项。

- [x] 根因：.setcard 在玻璃层统一规则里带 color-mix(var(--glow)) 渐变+发光阴影，黑主题 --glow 是 logo 粉红 #e82078；beegblack 平面覆盖只写了 .card/.toolbar，漏了 .setcard
- [x] 修复：html[data-theme="beegblack"] .setcard 中性深灰 var(--card) #141414 纯色、1px var(--border) 边框、无阴影无毛玻璃；main_test.go 加断言；前端 script node --check 通过
- [ ] NAS/电脑实机待验证：拉 latest 重建黑主题设置页卡片中性深灰、无红色，强调色按钮仍粉红

# Release ledger — 2027.01.02-0433（最近页分页条上方空框）

原话：截图红框圈出最近页分页条上方一条空框/空行（2027-01-02 04:33，0313 电脑端）。0313 已发，本批在其上叠加。

- [x] 根因：最近页分页行用 .toolbar-green（场景页工具栏第二行样式：border-top 分隔线 + margin-top:6px + padding-top:6px），最近页只有一行，线+空距在分页条上方成一条空白框；空的 .err 还带 margin-bottom:10px
- [x] 修复：.latestwrap .toolbar-green 去 border-top/margin-top/padding-top；.err:empty 不占位；TestLatestCollectedPage 加断言防回归；前端 2 个 script node --check 通过
- [ ] NAS/电脑实机待验证：拉 latest 重建最近页分页条上方无空框

# Release ledger — 2027.01.02-0313（翻页滚动卡顿，要丝滑）

原话：「翻页和滚动的时候有点卡顿。我要很丝滑。」（2027-01-02 03:09，附视频：最近页第 3 页、雪花开、卡片发光框）0256 已发，本批在其上叠加。

- [x] 根因：.card/.bcard 带 backdrop-filter:blur(16px) saturate(1.3)（玻璃层统一规则），卡片底色各主题均不透明、模糊不可见，但雪花 canvas 在卡片后每帧动画，滚动时 25 张卡逐帧 re-blur；雪花最高 1100 片、DPR 1.75 全屏 canvas、每帧 querySelectorAll+getBoundingClientRect 所有按钮/卡片做 clip；顶栏 glassFloat/violetFlow 动画滚动中持续 repaint
- [x] 修复：卡片去 backdrop-filter（视觉不变，顶栏/设置玻璃保留）；.grid>.card/.latestcell content-visibility:auto 屏外不渲染；雪花上限 640、DPR 1.25、~30fps、clip rects 文档坐标缓存 800ms 刷新（滚动只偏移）；is-scrolling 时暂停顶栏/设置动画；poster hover will-change
- [x] 实测：真实 CSS+雪花 JS harness、25 张最近卡、1600x1000 程序滚动 4 秒，旧 avg 125.4ms/帧 p95 200ms → 新 avg 17.7ms/帧 p95 16.8ms；前端 script node --check 通过；TestScrollSmoothPerf 防回归
- [ ] NAS/手机实机待验证：拉 latest 重建最近页翻页滚动丝滑、雪花仍只在纯背景、卡片样子不变

# Release ledger — 2027.01.02-0256（最近页封面还是慢，全链路时序修复）

原话：「还是很慢！！！！」（2027-01-02 02:54）「李总实测最近页封面最少等3秒。目标封面1秒内出，对齐场景页。」0246 已发，本批在其上叠加。

- [x] 全链路对比：场景页=预热列表+封面、渲染后计数异步；最近页=/api/latest 服务端 applyMarks+applyResourceCounts（扫 resource_cache JSONB）阻塞返回、完整快照 payload、预热 idle 2.5s+400ms 冷加载
- [x] 修复：latestCollectedScenes 瘦身卡片 payload 且不算计数/标记；前端 applyKnownSceneMarks 先渲染、refreshLatestCounts 异步补徽标不重渲染图片、同签名跳过重渲染；启动立即 prewarmTab('latest',0) 预取整页 25 张封面（不等 idle、不受直连开关门控）
- [x] 实测：合成 25 条 payload 完整快照 63,744B→瘦身 18,869B（gzip 1,438→717B）；前端 script node 语法通过；TestLatestListNoBlockingCounts 防回归
- [ ] NAS/手机实机待验证：拉 latest 重建打开「最近」封面 1 秒内、徽标随后出现

# Release ledger — 2027.01.02-0243（不匹配资源转投，用户新规则直接发版）

原话：「加一个规则，如果匹配到的不是本片，就按照匹配规则去匹配其他场景，然后把这个资源放到匹配的场景的详情页里面，当然同时也要缓存。比如这个，虽然不是这一部片子，但是可以匹配到Besties Take Turns Cumming OnHis BBC这部片子。」（2027-01-02 02:41）0235 已发，本批在其上叠加，版号实际 2027.01.02-0243。

- [x] 转投逻辑：搜索完成（buildResourceResultSeeded final）与缓存命中（lookupCachedResources，非自动获取）两处把不匹配行交给单后台 worker（redirect.go queueMismatchRedirects），不拖慢页面；按猜测身份分组（720p/1080p 一次候选搜索），matchRSSScene 强组合匹配其他场景，匹配到 storeMatchedMagnets 缓存进那部详情页（来源标「转投 · 原来源」、后台解包）+ recordCollectedScene 进最近页；本页仍显示不匹配、不移除不改标
- [x] 去重：mismatch_redirects 表（hash+from_slug 主键）记录判定，匹配过不再查、未匹配 30 天后重试；内存队列防同轮重复；队列满丢弃本轮不记判定、下次打开重排
- [x] 无日期 dash 名解析：guessRSSIdentity 认「Blacked - Emiri Momota, Dolly Orchid - Besties...」片商段，rssPerformerSegment 认逗号连接第二演员并剥标题前 dash，matchRSSScene 无日期也走片商+演员/剩余片名候选查询，verifyMatch 终判
- [x] 同步 Wiki（不匹配转投条目）/README/CHANGELOG 2027.01.02-0243；数据库预览加 mismatch_redirects 表；版号全处改 2027.01.02-0243；TestMismatchRedirect 覆盖 Besties 例解析+分组+钩子
- [ ] NAS 实机待验证：拉 latest 重建打开 Blacked 那部详情页，Besties 资源转投进 Besties 场景详情页且进最近页、本页仍不匹配

# Release ledger — 2027.01.02-0235（最近页封面一次批量请求，用户报障直接发版）

原话：「还是不能像场景页一样快速cdn加载封面」（2027-01-02 02:25，附 0214 手机截图：最近页卡片仍 No Image）。0214 已发，本批在其上叠加，版号实际 2027.01.02-0235。

- [x] 根因：0214 无封面旧收录由浏览器逐部请求 TPDB 场景详情取封面（loadLatestPosters mapLimitClient 并发 4、一页 25 部=25 个详情请求），不像场景列表页一次列表请求带回整页 poster；REST /scenes 实测无 ids/slugs 批量参数（ids/slugs 被忽略、q 多个 slug 匹配 0）
- [x] 修复：整页无封面卡片一次 GraphQL 别名批量请求（findScene 按 slug/uuid、images{url}）浏览器直连 TPDB 取回全部封面、CDN 直连显示；真实 TPDB 实测 25 别名一次请求 25 张封面全回（约 1 秒）；本地 harness 实测 22 张无封面恰好 1 个请求、0 个详情请求
- [x] 封面存回快照：collected_posters 回存只写 poster/id（updateCollectedPosters），不写整场景、不污染详情缓存；下次打开直接显示。GraphQL 不可用（只读 Token 401）时才回退浏览器并行详情取封面并存回，正常路径单请求
- [x] 同步 Wiki/README/CHANGELOG 2027.01.02-0235；版号全处改 2027.01.02-0235；TestLatestCollectedPage 加批量断言；前端 script node --check 通过
- [x] 追加（02:31 视频）：资源卡片框会跳一下——根因 .res:hover{transform:translateX(6px)} 悬停整行右移 6px、移开跳回；去掉位移与 transform 过渡，悬停只变边框/阴影，TestResourceRowHoverNoShift 禁止 translateX(6px) 回归
- [x] 追加匹配误判（02:33）：场景 Blacked《Tiny Emiri Loves Black Cock》资源「Blacked - Emiri Momota, Dolly Orchid - Besties...」无日期片名不同被归匹配——根因 deriveCodes 把搜索短语「片商+首位演员」当番号，codeHit/exactDetailMatch 当强组合（score 188）；修：phraseCodes（片商+演员/片商+片名）不算番号、matchedResource 评分不覆盖 verifyMatch 不一致、缓存命中本地重验并回写修正标记（不用重搜）；TestSitePerformerAloneNotMatched 覆盖误判例+四种强组合
- [ ] NAS/手机实机待验证：拉 latest 重建打开「最近」封面整页快速出现、再次打开直接显示、资源行悬停框不跳

# Release ledger — 2027.01.02-0214（最近页封面不要补、客户端直连，直接发版）

原话：「不是，不要用补的啊。」（2027-01-02 02:12）「跟打开场景页一样啊。最近页封面加载方式与场景列表页完全一致（客户端直连TPDB CDN），不要后台补、不要NAS拉。」0205 已发，本批在其上叠加，版号实际 2027.01.02-0214。

- [x] 去掉 0205 打开时 fillCollectedPosters + 启动后台 repairCollectedPosters 逐部补封面（含 NAS fetchSceneDetailUpstream 拉 TPDB），latest.go 无残留、测试加禁用断言
- [x] 收录当时存完整快照含封面：recordCollectedScene（RSS/手动/批量/插件测试共用）存完整匹配场景，无封面时只用 NAS 本地 scene_cache/已有快照补全，不外部拉取
- [x] 已有无封面旧收录升级时一次性 rebuildCollectedSnapshotsOnce（collected_snapshot_v3 标记）从本地 scene_cache 重建完整快照，之后不再补
- [x] 最近页封面同场景列表：快照 poster URL + 浏览器直连 TPDB CDN；仍无封面的旧收录打开最近页时浏览器 tpdbFetchInner 直连 TPDB 取场景、normScene 显示 CDN 封面、storeClientScenes 存回完成快照（updateCollectedSnapshot），不走 NAS
- [x] 同步 Wiki/README/CHANGELOG 2027.01.02-0214；版号全处改 2027.01.02-0214；TestLatestCollectedPage 更新断言；前端 script node --check 通过
- [ ] NAS 实机待验证：拉 latest 重建后打开「最近」封面与场景列表一致、日志无后台补封面、旧无封面卡片浏览器直连显示后下次直接有封面

# Release ledger — 2027.01.02-0205（最近页封面 No Image 修复，用户报障直接发版）

原话：「最近页都没有封面图，点进去后有，修一下。」（2027-01-02 02:04，附电脑端最近页截图：229 条卡片全 No Image）0146 已发，本批在其上叠加，版号实际 2027.01.02-0205。

- [x] 根因：0146 历史补录 snap() 对不在 scene_cache 的场景（RSS 匹配收录、没打开过的）存裸快照（slug/片名/片商/日期，无 poster）；详情页现拉 TPDB 所以有封面
- [x] 修复：latestCollectedScenes 读时 fillCollectedPosters 从 scene_cache 一次查询补封面并写回快照；repairCollectedPosters 启动后台逐部补齐（scene_cache 优先、其余 fetchSceneDetailUpstream 走 NAS 拉 TPDB 详情永久缓存、间隔 250ms、30 分钟冷却、日志报补齐数）；recordCollectedScene 无封面时从 scene_cache/已有快照补，不再覆盖掉已有封面
- [x] 同步 Wiki/README/CHANGELOG 0205；版号全处改 0205；TestLatestCollectedPage 加封面修复断言
- [ ] NAS 实机待验证：拉 latest 重建后日志「封面补齐完成」、最近页卡片封面与场景列表一致

# Release ledger — 2027.01.02-0146（最近页补录修复 + 通知明细去重，用户报障直接发版）

原话：「怎么会没有东西？最少100个吧？加上之前手动搜索的。不可能没东西啊。数据库一部都没有？」（2027-01-02 01:45，附最近页空截图 + TG 通知 RSS 收录 74 部且明细每条重复两次）0136 已发，本批在其上叠加，版号实际 2027.01.02-0146。

- [x] 根因：backfillCollectedFromRSS 在 initDB 里调用，但全局 pool 在 initDB 返回后才赋值，补录每次都因 pool==nil 直接返回、标记也没写；最近页因此为空
- [x] 修复：补录移到 pool=p 之后；补录升级 v2 全量四来源（rss_items matched / rss_magnets / batch_search_items resources>0 / resource_cache 有可用资源的场景按标题·番号 normKey 对 scene_cache，来源标 RSS·订阅名/批量搜索/插件测试/已缓存资源），按 slug 去重取最新时间，日志报各来源计数
- [x] 最近页下面页码行始终贴页面最底部（latestwrap flex + margin-top:auto，空状态也贴底）
- [x] 通知去重：同场景多条目（720p/1080p）明细合并一行、新增数相加，NewScenes 按部去重；capLines 再做整行去重兜底
- [x] 同步 Wiki/README/CHANGELOG 0146；版号全处改 0146；TestLatestCollectedPage 加 pool 顺序回归 + v2 四来源 + lineIdx 断言；gofmt/vet/相关 test 通过
- [ ] NAS 实机待验证：拉 latest 重建后最近页有历史收录（≥74 部）、通知明细不再重复


# Release ledger — 2027.01.02-0136（导航 Wiki 位换「最近」收录页 + 插件测试匹配缓存，用户确认发版）

原话：「导航栏在标签右边新增一个最新。用于显示rss或者手动搜索收录的场景。插件测试页用来测试的番号如果也搜到了也要进行匹配缓存，而不是仅仅用作测试。」（2027-01-02 01:30）；更正：「导航方框Wiki位置直接换成「最近」，去掉Wiki导航项（不是标签右边新增最新）。最近页显示RSS/手动搜索收录场景。」（01:31）；澄清：「只去掉导航栏Wiki，Wiki页面本身保留（设置底部入口还在）。」0127 已发，本批在其上叠加，本地占位版号 0135，用户 01:36 确认发版，版号改实际 2027.01.02-0136。

- [x] 导航：TABS 里 wiki 项换 latest（时钟图标、i18n 最近/Latest/最近），路由 /latest、SPA 路径；Wiki 页面与 /wiki 路由保留、设置底部入口不变，wikiPage 不再高亮导航；手机菜单/电脑顶栏预览核对最近在标签右边、Wiki 导航项消失
- [x] 最近页：collected_scenes 表（slug 主键、场景快照、来源、收录时间），/api/latest 分页 25/50/100 按 collected_at 倒序，卡片复用 sceneCard（资源条数标记照常）+ 卡下收录来源/时间，空状态说明；历史 RSS 收录启动时一次性回填（rss_items matched + scene_cache 快照），手动搜索历史无法与自动获取区分、从本版起记录（Wiki/README 已写明）
- [x] 记录点：RSS 新磁力收录（storeRSSMagnets newCount>0）、详情页手动搜索/批量搜索 final 且有非导入非上传匹配资源（buildResourceResultOrigin origin manual/batch，自动获取 auto 不记录）、插件测试匹配收录；再次收录 upsert 回到最前面
- [x] 插件测试匹配缓存：testPluginSearch 命中后 matchRSSScene（强组合、结构化候选）匹配场景，storeMatchedMagnets 缓存进详情页标「插件测试 · 插件名」+ 后台解包 + 进最近页；没匹配不缓存、结果消息与日志写明原因，返回 collected_scene/collected_count
- [x] 同步 Wiki（导航说明/最近页/插件测试收录）/README/CHANGELOG 0135 条目；版号改 2027.01.02-0136（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），TestWikiPage 断言改最近导航+Wiki 保留，新增 TestLatestCollectedPage；dbpreview 加 collected_scenes 表
- [x] 测试：go vet 通过、TestLatestCollectedPage/TestWikiPage 通过、前端 2 个 script 块 node --check 通过（临时下载 go1.23.4 到 /tmp）；TestPluginDragSort 仍有旧前端字符串断言失败（双箭头带等，与本批无关、0127 基线即如此）
- [x] 预览图 ~/workspace/tps-latest-desktop-preview.png、tps-latest-mobile-preview.png、tps-latest-mobile-menu-preview.png（真实前端+示例数据，目检导航最近高亮、卡片来源/时间、手机菜单最近项）
- [ ] NAS 实机待验证：拉版后最近页有历史 RSS 收录、手动搜索/插件测试后场景进最近且详情页有资源、Wiki 从设置底部能进

---

上一批：2027.01.02-0127（插件行 UI：启用开关放名称右边 + 测试关键词框单独一行全宽 + 测试搜索/导出/删除一行，用户确认发版）

原话：「启用按钮放在名称右边。测试的搜索框放一行，不然看不清楚。」（2027-01-02 01:19，附 0106 手机截图：MyPorn.Club 行测试关键词框挤在开关和测试搜索之间只露「Over Her」一截）；0106 已发，本批在其上叠加，本地占位版号 0119，用户 01:27 确认发版，版号改实际 2027.01.02-0127

- [x] 插件行重排（web/index.html pluginrow + CSS .plughead/.plugdesc/.plugkw/.plugbtns）：第一行拖动手柄+插件名称/版本+启用开关（开关紧贴名称右边），说明一行，测试关键词输入框单独一行全宽，测试搜索/导出/删除三按钮一行等分，测试结果在下面；去掉旧 max-width:170px 窄框
- [x] 同步 Wiki 插件章/README/CHANGELOG 0127 条目；版号改 2027.01.02-0127（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），TestPluginDragSort 加 plughead/plugkw/plugbtns 断言并禁止旧窄框
- [ ] NAS/手机实机待验证：插件行开关在名称右边、测试框全宽长关键词看得清、三按钮一行

# Release ledger — 2027.01.02-0106（设置无感操作不跳顶 + RSS 匹配结构化候选搜索 + 每源通知开关处理完必发汇总 + 0056 RSS 行排版，用户确认直接发版；0100/0102 已推 main 被本版取代）

原话：「是怎么匹配的？你举个例子。就拿https://pornrips.to/feed/这个举例。」「就挑几个举例就行。」（2027-01-02 00:58，附 0032 截图：pornrips-RSS 上次刷新新收录 0、未匹配 100、失败 0）；举例说明根因（命名是片商.日期.演员名、没真片名，旧搜法把片商+日期拼一句普通关键词、拿演员名当片名搜，候选搜不回来）后用户选「按这个修法改」。0032 已发，本批含本地未上传的 0056（RSS 行整齐两行+长文件名换行，用户已看预览「可以」），版号 2027.01.02-0100 已推 main（7c24357）后用户追加通知问题，合并改版号 2027.01.02-0102 发版

- [x] RSS 候选搜索结构化（rss.go matchRSSScene）：查询分层最精确优先——番号 → 片商解析成 TPDB 片商（rssResolveEntity 精确规范化名匹配、短名也算、连写名驼峰拆词 GirlsOutWest→Girls Out West/LegalPorno→Legal Porno，结果含未解析都进程内缓存）+日期筛选当天场景 → 演员段解析（rssPerformerSegment 只在片商.日期.演员名格式读开头演员、支持 And 第二位、精确匹配才算，剩下的是真片名）按演员+日期、演员+片商搜 → 剩余真片名 → 整段片名 → 旧普通关键词兜底；每查法都轮得到（上限 8 查法/100 候选），不再 25 条无关结果占满就停；逐查法验证、全部磁力匹配即停；强组合 verifyMatch 判定不变
- [x] 解析清发布组标记：cleanRSSTitle 去掉尾部 PRT/RARBG/YTS 等标记（Eden Creed PRT→Eden Creed）；rss_test.go 加 pornrips 两例身份猜测+驼峰拆词断言
- [x] 同步 Wiki RSS 章/设置 RSS 说明/README/CHANGELOG 0100 条目（0056 未发条目合并）；版号改 2027.01.02-0100（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），代码无 0056 残留（台账历史除外）；前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑，靠 GitHub Actions 构建确认
- [x] RSS 没发通知根因（2027-01-02 01:02 用户追加：「RSS处理完没发通知到机器人。查为什么（100未匹配时成功/失败通知都不触发？），在RSS设置处加启用通知按钮（每源开关），开启后处理完发汇总通知。一起发版。」）：notifyRSSBatch 旧条件成功要 NewMagnet>0、失败要 Err/Failed>0，100 未匹配/0 新收录/0 失败两边都不触发且静默。修：rss_feeds 加 notify 列（默认开、ALTER 迁移旧表），设置 RSS 每源头部加「通知」开关（添加表单默认开，点一下即保存，启用/编辑保存不冲掉）；开启后处理完必发汇总（无失败发成功模板汇总、全未匹配也发并附未匹配明细前 10 条，有失败另发失败汇总），全局总开关/Token/聊天 ID/成功失败类型开关仍生效；没发时日志写明原因。同步 Wiki/README/CHANGELOG，rss_test.go 加通知开关前端断言
- [x] 设置无感操作（2027-01-02 01:05 用户追加：「通知模板变量按钮点击会跳到页面最顶部，修成插入变量不跳滚动位置。」「设置里点保存/任何按钮都不要跳最顶部、不要刷新页面，无感操作；保存时才提示保存成功。全面排查设置页按钮。」）：根因三处——insertTGVar/wrapTG 对模板框 focus() 把页面滚到模板框、renderSettings 末尾对一级分类选中按钮 scrollIntoView 滚页面、保存后 settingsPage 整页重载+加载占位使高度塌陷回顶。修：focus({preventScroll:true})+恢复 scrollY；分类居中改只滚分类行 scrollLeft；已在设置页时 settingsPage 静默刷新（不显示加载占位、保滚动位置），renderSettings 全程保 scrollY，离开设置页才清标记、重新进入才回顶；排查设置区无 form 提交/锚点跳转，保存类 toast 都在成功后。同步 Wiki，rss_test.go 加无感操作断言
- [ ] NAS/手机实机待验证：拉 latest 后手动刷新 pornrips 两个 RSS，未匹配数应大幅下降、匹配上的进场景详情页，处理完机器人收到汇总（全未匹配也收到）；关掉某源通知开关再刷新不发、日志写明；RSS 行整齐两行、长文件名换行；设置里点保存/变量插入/分类/主题都不跳顶不刷新、停在原位置

# Release ledger — 2027.01.02-0056（RSS 行手机排版：整齐两行+长文件名换行，本地未上传）

原话：「图一ui显示修一下。图二一行显示不了就显示两行。不要超出去。」（2027-01-02 00:56，附 0032 手机截图：pornrips-种子行删除按钮单独掉第二行、刷新进度长文件名超出右边缘）；0032 已发，本批在其上叠加，本地占位版号 2027.01.02-0056，未上传

- [x] RSS 头部分组（web/index.html rssFeedHTML + CSS）：名称+开关进 .rssmain、手动刷新/编辑/删除进 .rssbtns 整组，删除不再单独掉行；手机 ≤640px 整齐两行（第一行名称+开关，第二行三按钮等分），电脑一行不变
- [x] 长文件名不溢出：刷新进度 .rssprogmsg、.rssfeed small、收录记录标题/说明 overflow-wrap:anywhere，名称 b 同样换行
- [x] 同步 Wiki RSS 章/README/CHANGELOG 0056 条目；版号改 2027.01.02-0056（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言）
- [ ] NAS/手机实机待验证：两个 RSS 行整齐两行、刷新进度长文件名换行不超屏

# Release ledger — 2027.01.02-0032（0030 已发本批分类/RSS折叠/日志开关，0032 补 RSS .torrent 修复；原 0030 批：设置二级去框+横线分隔+三按钮滑到底才出现+去阴影+一级二级选中色深浅区分+RSS 已添加默认收起编辑展开+日志自动滚动开关+RSS .torrent 种子文件解析（失败100条修复），本地未上传）

原话：「二级分类的框框去掉。一级分类和二级分类之间用之前的一条横线分开。三个按钮只在滑到最底部的时候才出现。还有记得去掉按钮的阴影。一级分类和页脚三个按钮都有阴影。」（2027-01-02 00:16，附 0010 手机截图圈二级分类与贴底三按钮）；0010 已发，本批在其上叠加，本地占位版号 2027.01.02-0030，未上传

- [x] 二级分类去框（web/index.html，照 Yori 参考图）：未选中去边框/背景/阴影纯文字，选中深色块（--menu-chip2）+白下划线；hover 只变字色
- [x] 一级与二级一条横线顶到最左最右全宽：.settabs .row2 用负 margin  bleed 过容器 padding（--setpad 8/手机10），border-top 整行一条线，按钮仍内缩
- [x] 三按钮滑到最底部才出现：.setfoot 去 sticky/渐变底，改普通文档流排在设置内容末尾；.settingswrap 去一屏 min-height，不再常驻贴底遮内容
- [x] 去阴影：.settabs 容器 box-shadow/animation 关、一级分类按钮（含选中）box-shadow:none、页脚三按钮 box-shadow:none
- [x] 同步 Wiki 界面章/README 简介/CHANGELOG 0030 条目；版号改 2027.01.02-0030（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），TestHolidaySnowBackground 断言改为横线/去框/非 sticky/无阴影
- [x] 一级/二级选中色深浅区分（2027-01-02 00:17 用户附 Yori 参考图：「一级分类二级分类选中的时候的按钮颜色也类似这个做一下颜色深浅的区分。」）：.settabs 定义 --set-on1-bg/text（主题 --glow 混白浅块+混深深字）、--set-on2-bg/text（--glow 混深灰蓝深块+混白浅字），一级选中浅块深字圆角12、二级选中深块浅字+浅色下划线，hover 选中不变色；删黄色主题 settabs 选中字色特例避免盖掉深浅规则；同步 Wiki/README/CHANGELOG 0030
- [x] RSS 已添加默认收起（2027-01-02 00:22 用户附 RSS 页长截图圈两个已添加订阅：「添加完rss之后自动隐藏这些设置项，加一个编辑按钮，点了编辑按钮再显示设置项。」）：rssFeedHTML 头部只留名称+启用开关+手动刷新+编辑+删除，名称/链接/cron/上次结果/保存收进 #rssedit-{id} 默认 display:none，点编辑展开、按钮变「收起」再点收回，展开时 initCronEditors；刷新进度条留在头部下方常显；启用开关改 toggleRSSEnabled 点一下即按原名称/链接/cron 保存启用状态（失败回滚开关），收起状态也能开关；添加 RSS 表单保持展开。同步 Wiki RSS 章/README/CHANGELOG 0030
- [x] 日志自动滚动开关（2027-01-02 00:29 用户附日志页截图：「日志这里加一个按钮，自动滚动到底部的开关。关闭的时候不会自动滚动到底部。」）：日志弹窗顶部加「自动滚动：开/关」按钮（aria-pressed，默认开保持原行为），状态存 localStorage tps_log_autoscroll；loadLogs 开时滚到底、关时保存并恢复 scrollTop 停在当前位置；点开立即滚到底。同步 Wiki 日志章/README/CHANGELOG 0030
- [x] RSS 失败 100 条修复（2027-01-02 00:31 用户附日志 tps-log-20270102-003036：pornrips-RSS 与 pornrips-种子各 100 条全失败，原因全是「资源页里没找到磁力链接」）：根因是这类 RSS 资源页/附件给 .torrent 种子文件而非 magnet: 文本，extractMagnets 只认磁力文本。修复 rss.go：torrentFileMagnet 解析种子文件 info 算 infohash 生成磁力（名称/总大小），extractRSSMagnets 用于资源页与子链，页面裸 .torrent 链接也跟进；失败原因写清可能要登录/过验证。新增 TestTorrentFileMagnet
- [ ] NAS/手机实机待验证：RSS 手动刷新 pornrips 两源能抓到磁力收录、日志自动滚动开关开/关、关时刷新不拽走、二级纯文字无框、RSS 已添加默认收起、点编辑展开、启用开关即时保存、两行间一条横线、一级浅块二级深块选中区分、滚动中途三按钮不出现滑到底才出现、一级与页脚按钮无阴影

# Release ledger — 2027.01.02-0010（设置底部三按钮一行+关闭雪花移进菜单，三按钮始终贴底）

原话：「下一版把这三个按钮放在一行。按钮小一点。然后把关闭雪花按钮放在图二的页面里面，你找个位置放关闭雪花按钮。」（2027-01-02 00:07，附设置底部三按钮截图+汉堡菜单页截图）；0004 已发，本批在其上叠加，本地占位版号 2027.01.02-0007，未上传

- [x] 设置底部三按钮一行变小（web/index.html .setfoot）：flex-wrap:nowrap、三按钮 flex:1 1 0 等分一行、字号 15→13（手机 12）、内边距/图标缩小，手机不换行
- [x] 关闭雪花移进菜单：按钮从 body 固定右下角浮层移入 header（headspacer 后）；手机菜单打开时在底部工具行上方一行（order:5，工具行 order:6），菜单关闭时不显示；电脑顶栏右侧/侧栏居中；只在雪花开启时出现，关掉后设置→系统重新打开不变。Wiki/设置说明/README 同步改说法
- [x] 三按钮始终贴底（2027-01-02 00:09 用户附短设置页截图圈底部大空白：「始终放在最下面。好了直接发版。」）：.settingswrap 改 flex 纵列+min-height 一屏（减顶栏/页边距，侧栏模式单独算），.setfoot margin-top:auto 推到最下面+position:sticky bottom 安全区，短页面按钮贴页面最下面不再留大空白，长页面滚动时也始终在底部；headless 渲染短/长页面核对三按钮都在底部
- [x] 同步 CHANGELOG 条目；版号按实际发版时间改 2027.01.02-0010（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），TestHolidaySnowBackground 断言改为菜单位置+三按钮一行贴底、禁止 snowclose fixed 浮层
- [ ] NAS/手机实机待验证：设置底部三按钮一行贴底、菜单里关闭雪花位置、关雪后刷新仍关

# Release ledger — 2027.01.02-0004（RSS+通知）

原话：「帮我在设置一级分类新增一个rss和通知。rss：主要功能是填写rss连接。可以添加多个，自定义链接地址，名称等。设置rss自动刷新时间。也可以手动刷新。刷新的时候，自动进入所有资源链接抓取磁力。然后根据匹配规则去匹配场景，并把抓取到的磁力放在对应场景的详情页里面。并把已收录的情况通过通知发送到tg通知。通知：接入TG通知，根据提示填写机器人token设置通知模板。类似图片这样。知道要做啥不？」（2027-01-01 23:55，附 Yori 通知设置截图）用户批准方案后补充：「记得提供一个默认的通知模板。」「设置一级分类一行、二级分类一行，一共两行，放不下左右滚动。先给设置页预览图（手机+电脑）再发版」「去掉设置页顶部「设置」标题这一行，节省空间。」2307 已发，本批在其上叠加，本地占位版号 2027.01.02-0000，用户看预览后 2027-01-02 00:04「发版」，改版号 2027.01.02-0004 发版

- [x] 后端 rss.go：rss_feeds/rss_items/rss_magnets 三表；多源名称/URL/启用删除、每源 5 位 cron（视觉编辑器）+手动刷新单个/全部、cron 调度（容器关机错过补一次）；抓 RSS（RSS2/Atom）所有条目链接页磁力（条目内磁力+资源页+少量详情/下载子链，CF 时 trawl/FlareSolverr），强组合 verifyMatch 匹配 TPDB 场景，存入场景详情资源（别名行合并、标「RSS · 订阅名」、后台解包），hash 去重，未匹配/失败记录原因+磁力、手动刷新重试，进度接口+详细日志；自动刷新只处理新/变/失败条目
- [x] 通知：TG 机器人 Token（存 NAS settings、页面不回显、日志脱敏、DB 预览打码）/聊天 ID/话题 ID、成功失败开关、成功失败开箱默认模板（编辑/预览/恢复默认/变量插入/加粗斜体代码引用）、测试连接发示例、RSS 一批一条成功汇总+一条失败汇总、无新收录不发成功
- [x] 前端：设置一级分类新增 RSS、通知（网络/115下载/插件/RSS/通知/数据库/系统），一级一行二级一行、放不下左右滚动，去掉顶部「设置」标题行；RSS 页（订阅卡片+cron 编辑+进度条+收录记录）、通知页照 Yori 截图（启用开关、Telegram 卡、Token 显隐、通知类型勾选、模板页签编辑/预览、变量、话题 ID、测试连接、保存更改）
- [x] 同步 Wiki 新增「RSS 与通知」章/README 简介+功能列表/CHANGELOG 0004 条目；版号改 2027.01.02-0004（main.go const+登录页 / web/index.html / docker.yml / main_test.go 断言），新增 rss_test.go（RSS/Atom 解析、身份猜测、默认模板渲染、前端断言）
- [ ] NAS/手机实机待验证：添加真实 RSS 手动刷新收录进详情页、cron 到点自动刷新、TG 测试连接与汇总通知到达、设置两行横滚

# Release ledger — 2027.01.01-2307（雪花只擦头像/名字/片商块本身，行内间隙保留雪）

原话：「不要遮住任何卡片和按钮。你遮住了演员头像和片商这两行了，」（2027-01-01 22:58，附 2250 手机截图）；本地 2259 版整行擦除后用户 2027-01-01 23:07 纠正：「演员与演员之间，片商和片商之间不是有背景的吗，怎么变成纯黑了。」随后「改好直接发版不用预览」；2250 已发，本批在其上叠加，版号按实际发版时间 2027.01.01-2307

- [x] 根因：雪 canvas 在纯背景层 z-index 0 没盖内容，但 .homerows 透明，雪从头像/名字周围透出看着像遮住两行；2259 本地版把整行擦除+垫不透明背景，行内背景空隙也没了雪、整行纯黑，用户纠正
- [x] 修（web/index.html）：去掉 .homerows/.hrset 不透明背景；snowClip 擦除选择器去掉 .homerows、button 改 button:not(.hrperf)（不擦整个演员按钮），只擦 .hrperf-img 头像圆圈、.hrperf>span:last-child 名字、片商块（.hrsite 本身是 button）、齿轮、箭头、header/工具栏/卡片/筛选框/弹窗/其余按钮输入框、选中详情 .hrhero-visual/.hrhero-details（外扩 2px，逐帧跟随滚动）；演员之间、片商之间的背景空隙保留雪。密度/大小/慢落/生命周期/关闭按钮不变
- [x] 同步 Wiki 界面章/设置说明/README 简介/CHANGELOG 2307 条目；版号改 2027.01.01-2307（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestHolidaySnowBackground 断言改为新擦除选择器
- [ ] NAS/手机实机待验证：头像/名字/片商块/卡片/按钮上无雪，演员之间、片商之间空隙有雪，滚动时雪不进卡片

# Release ledger — 2027.01.01-2250（黑主题+性别色固定）

原话：「https://beeg.com按照这个网站的黑色主题，给我做一个一模一样的黑色主题。好了给我看。」（2027-01-01 22:37）；2235 已发，本批在其上叠加，本地版号 2027.01.01-2237，用户 2027-01-01 22:47「发」，改版号 2027.01.01-2247 已推（f91d793，latest 已更新）后用户暂停改白天纯黑，主题名 2027-01-01 22:49 用户先定为「纯黑」、随即改定为「黑」（「就用黑吧。」），改版号 2027.01.01-2250 重新发版，2247 被本版取代

- [x] 新增第 19 套主题 beegblack「黑」（web/index.html）：纯黑顶栏 #000000、纯黑背景 #000000（白天黑夜完全一样）、深灰卡片 #141414、白字 #f5f5f5、灰次级字 #a3a3a3、强调色用 TPS logo 粉 #e82078（2027-01-01 22:39 用户「强调色用logo分别颜色」；wordmark.png 主色实测约 #e82078，按钮/选中/发光粉底白字 --on-accent:#ffffff，替代原黄强调，黑背景/顶栏/卡片不变）；白天黑夜完全一样（2027-01-01 22:48 用户暂停发版改：白天背景也要纯黑 #000000，选中黑色主题不分白天黑夜完全一样）；只做配色，不抄对方内容/商标，主题名不用对方名字
- [ ] 配色核对说明：本环境打开 beeg.com 被域名策略拒绝，未能抓取该站实际 CSS 逐项量色；黑底/灰阶按 Beeg 公开品牌配色对齐，具体灰阶可能与站内实际值有细差；强调色已按用户要求改 TPS logo 粉，用户看预览后可再调
- [x] 同步 Wiki 界面章（十九套）/设置说明/README 简介/CHANGELOG 2250 条目；版号改 2027.01.01-2250（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestThemesAndFestivalFrontend 补 beegblack 断言；原有 18 套未改
- [x] 演员性别颜色永远固定（2027-01-01 22:42 用户：「演员性别不要变，不管主题什么颜色性别都永远不变。」）：核查全部 19 套主题，性别色原已硬编码、无主题覆盖；这一版抽成 :root 固定变量 --gender-female/male/trans/nonbinary/intersex/unknown（女粉 #ec4899/男蓝 #3b82f6/跨性别紫 #a855f7/非二元黄 #ca8a04/间性青 #14b8a6/未知灰 #9ca3af），.pill 与 .gsym 全走固定变量，主题块不定义 --gender-*；TestPerformerGenderColors 逐套断言 19 套主题不重定义性别色。同步 Wiki/README/CHANGELOG 2250
- [ ] NAS/手机实机待验证：选「黑」后白天/黑夜完全一样纯黑、粉按钮白字可读、卡片/顶栏/弹窗无串色

# Release ledger — 2027.01.01-2235（元旦/圣诞前后3天雪花背景+关闭按钮）

原话：「自动在元旦节，圣诞节前后3天加上类似tg这样的雪花背景（要有关闭背景效果按钮）。好了给我视频看看效果。」（2027-01-01 21:46，附 TG 雪花背景录屏）；1906 已发，本批在其上叠加，本地版号 2027.01.01-2146，用户 2027-01-01 22:35 看视频后「就这样。发版。」，改版号 2027.01.01-2235 发版

- [x] 日期窗（web/index.html）：snowHolidayOn 只认元旦 1/1、圣诞 12/25，前后各 3 天（圣诞 12/22–12/28、元旦 12/29–1/4，跨年安全）；原有节日花环/帽子仍是各节日 ±2 天、开关独立互不影响
- [x] 雪花背景（2027-01-01 21:58 用户看预览后重做：「你这效果不行啊。你弄成跟tg一模一样的，然后不要挡住场景，就在纯背景。」抽 TG 录屏帧对齐）：canvas 压到纯背景层 z-index 0、main 内容层 z-index 1，雪只在页面背景空隙可见，绝不覆盖场景卡片/图片/文字（CDP 核对 snowZ=0/mainZ=1、卡片中心命中卡片本身）；样子照 TG 帧——稀疏（手机屏约 73 颗、电脑上限 180）、约 40% 小六角结晶雪花片（直径 6–10px、双层分叉）+ 60% 细雪点（1–3px），去掉柔光大雪团，慢速直落 14–40px/s、轻微摆动、缓慢旋转，白色透明度 0.35–0.95；白天主题冰蓝色、黑夜白色，pointer-events none 不挡点击/滚动，DPR 上限 1.75，切后台暂停，prefers-reduced-motion 静止一帧
- [x] 关闭按钮：雪花出现时右下角玻璃胶囊「关闭雪花」（雪花图标+文字，安全区适配），点击关闭并存 localStorage tps_snow_background=0、弹提示；设置 → 系统新增「节日雪花背景」开关可重新打开（默认开）
- [x] 同步 Wiki 界面章/README 简介/CHANGELOG 2235 条目；版号改 2027.01.01-2235（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），新增 TestHolidaySnowBackground（日期窗边界 node 实测+前后端断言）
- [x] 雪花再调（2027-01-01 22:14 用户看重做预览后：「不够密集，雪花不够小。要像tg一样突然出现一片雪花一段时间后消失。下落速度要慢一点。」）：逐帧量 TG 录屏（720×1600，背景区 360×415 CSS px 内约 200 颗可见、结晶雪花片宽 8–16 录屏 px、逐帧匹配下落中位约 10 CSS px/s）：密度手机屏约 73→约 600 颗、电脑上限 180→1100（TG 全屏约 410，但 TPS 卡片盖住大半页面、只有间隙露雪，故再加密让间隙里也看得出密集）；结晶雪花片只占约 13%、直径 4–7px，其余 87% 是半径 0.4–0.85px 的细雪点；下落 7–13px/s（中位约 10）；每片独立生命周期——随机位置突然出现（0.3–0.8s 淡入）、停留漂移数秒（总寿命 5–11s）、1.2–2.2s 淡出消失后在别处重生，不再从顶部下雨式循环；仍纯背景层 z-index 0 不盖场景。同步 Wiki/设置说明/README/CHANGELOG 2235 条目，TestHolidaySnowBackground 补生命周期断言
- [ ] NAS/手机实机待验证：元旦窗内自动飘雪、右下角按钮关闭后刷新仍关、设置里重新打开、雪不挡点击滚动、手机按钮不挡底部内容

# Release ledger — 2027.01.01-1906（修加入首页被旧设置保存冲掉+同片并发搜索覆盖缓存）

来源：2026-12-31 晚主动审计 1308「加入首页置顶」与既有首页行逻辑交互发现的真漏（非用户原话）；本地版号 2026.12.31-1900，2027-01-01 晚追加同片并发搜索覆盖修复合并一版，用户 2027-01-01 19:06 确认「就这样，发版」，改版号 2027.01.01-1906 发版

- [x] 漏：电脑开着演员/片商设置弹窗（同步暂停、名单是打开时的）时，手机点「＋ 加入首页」加到行最前面并显示✓；电脑再保存，saveHomeRowEdit 整行替换，刚加入的人被冲掉；行隐藏时加入自动显示，也会被旧弹窗未勾选的显示框重新隐藏。两台同时加入同理：handleHomeRows 读-改-写无锁，后写覆盖先写，两边都显示✓
- [x] 后端（homerows.go）：POST 全部读-改-写加 homeRowsWriteMu 串行；设置保存带 base_performers/base_sites/base_show_*（弹窗打开时名单），mergeHomeRowSave 三方合并——当前有、打开时没有、保存里也没有的（别的设备刚加入的）留行最前面，本机排序/移除/搜索添加照常，别的设备已移除的不复活，上限 40 不变；显示框没动过不改当前显示状态，动过才应用。无 base 的旧缓存页面保持整行替换
- [x] 前端（web/index.html）：openHomeRowEdit 深拷贝 hrEditBase/hrEditBaseShow，saveHomeRowEdit 带上 base_*；Wiki 浏览章同步说明
- [x] 同步 CHANGELOG 1900 条目/README 简介；版号改 2027.01.01-1906（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），新增 TestHomeRowStaleSettingsSaveKeepsJoin（合并三例 + handler 旧弹窗保存保加入/保显示 + 20 并发加入不丢 + 前后端断言）
- [ ] NAS/手机实机待验证：电脑开演员设置弹窗不关、手机加入一位新演员、电脑拖一下顺序保存后新演员仍在行最前面；隐藏演员行后手机加入自动显示、电脑旧弹窗保存不重新隐藏；两台同时加入不同演员都在行里
- [x] 2027-01-01 晚主动复核追加（合并进本版、版号不动）：同片并发搜索整行无条件覆盖——批量慢搜（关键词/详情页 cap 子集）与详情页同时搜同一部，详情页先缓存 10 条，批量后搜完 4 条/干净空结果整行覆盖，已有资源不自动重搜使丢失成终局。修：final 写缓存改 CAS（resourceCacheFinalWriteSQL，WHERE resource_cache.created < 本次 searchStart，同秒算并发保留），被挡时白话日志写明哪部/这次几条不覆盖；新增 TestFinalCacheWriteKeepsConcurrentNewerRow；同步 CHANGELOG 1900 第二条/README/Wiki 资源章。本机无 Go 工具链，gofmt/vet/test 未本地跑（静态检查+node --check 前端）
- [ ] NAS 实机待验证（追加项）：批量搜索某部进行中时手机打开详情页先搜到资源，批量搜完后卡片标记/详情资源数不减少，日志出现「不覆盖更新的那份」
- [x] 同轮审计查出 1900 合并逻辑自身一漏并已修：电脑开设置弹窗时手机「恢复默认」，旧弹窗保存会把默认 16 人当「另一台刚加入」塞到自定义名单最前、截断尾部。修：仅当前行 custom 时才三方合并（真加入会标 custom；非 custom 时 effective 是默认名单，直接存弹窗所见）；TestHomeRowStaleSettingsSaveKeepsJoin 加 reset 后旧弹窗保存用例。残留：恢复默认后又立刻加入、再旧弹窗保存，默认名单仍可能混入（需 generation 计数才能全分清，概率极低未做）

# Release ledger — 2026.12.31-1308（加入首页按钮放名字右边）

原话：「加入首页按钮都放演员名和片商名的右边。」（2026-12-31 13:08）；1305 未发，本项合并改版号 2026.12.31-1308，未上传、等预览确认

- [x] 演员详情页（renderPerformer）：「＋ 加入首页」从名字/星级下方移到演员名右边同一行（.dtitle.perfnamerow，紧挨名字、垂直居中，长名字/手机自动换行），星级回到名字正下方
- [x] 选中演员/片商详情区（hrHeroHTML）：「＋ 加入首页」从「返回」旁边移到演员名/片商名右边同一行（.hrhero-namerow），「返回」单独一行不变；详情区固定高度不变、按钮不占新行
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG（1305 未发条目合并改名 1308 并注明按钮在名字右边）；版号改 2026.12.31-1308（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestHomeRowAddToFront 补 namerow 断言，代码无 1305 残留（台账历史除外）
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [x] 预览图 ~/workspace/tps-add-home-nameright-preview.png（示意渲染：演员详情页名字右边按钮/片商详情区名字右边按钮；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：两处按钮都在名字右边、长名字换行不挤、手机按钮不溢出、点击加入置顶照常

# Release ledger — 2026.12.31-1305（演员/片商详情页加入首页置顶）

原话：「https://tps.0521.uk:555/performers/ines-s-darkbrown-c2015-2016-metart 像这种演员页或者片商页，都加一个按钮，加入首页。这样就自动添加到首页的演员和片商那行上面了，最后添加的放最前面。」（2026-12-31 13:05）；1303 已发，本批在其上叠加，本地版号 2026.12.31-1305，未上传、等预览确认

- [x] 演员详情页按钮（web/index.html renderPerformer）：名字/星级下方「＋ 加入首页」主题色胶囊按钮（.hraddbtn），用 perf 的 id/name/face（无 face 用 image）/slug 加入；点击变「加入中…」→「✓ 已加入首页最前」+ toast，失败恢复按钮
- [x] 片商/演员详情区按钮（hrHeroHTML）：「返回」旁边同款「＋ 加入首页」；hrHeroItem 记住当前详情项避免名字转义问题
- [x] 没在首页行里的也能加：hrSelectedItem 在 URL 选中演员（performers[id]=名字）/片商（site_id+site）但不在行里时合成详情 hero（以前只显示两行、没地方加，如从网站列表/场景点进片商），loadHrHeroDetail 用 /api/suggest 补 logo/头像和 slug，加入前 addToHomeRow 也会补图；homeRowBack 对合成项用 hrHeroItem 做返回飞行
- [x] 后端置顶合并（homerows.go）：POST /api/home-rows 新增 add{kind,item}，服务端按 effectiveHomeRows 现行名单 prependHomeRow 置顶（最后添加排最前、已在行里移到最前不重复、同名也去重、上限 40），只把该行标 custom 并自动显示，另一行不冻结默认名单；多端旧页面不会覆盖顺序，日志白话写明加入哪行最前面
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1305 条目；版号改 2026.12.31-1305（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言，CHANGELOG 历史 ##1303 检查保留），新增 TestHomeRowAddToFront（置顶/已有移到最前/同名去重 + 前后端断言），代码无 1303 残留（CHANGELOG/台账历史除外）
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [x] 预览图 ~/workspace/tps-add-home-preview.png（示意渲染：演员详情页按钮/片商详情区返回旁按钮/回首页新加入在行最前面；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：演员详情页点加入后回首页演员行最前面、片商详情区点加入后片商行最前面、已在行里的移到最前不重复、没在行里的片商点进去有详情区可加入、其他设备几秒内同步

# Release ledger — 2026.12.31-1303（顶部计数左、分页右+顶部页码同长）

原话：「合并：顶部计数左、分页右。」（2026-12-31 13:03）；1301 已上传（commit f93a75d，GHCR latest 已更新），本项叠加为本地 2026.12.31-1303，未上传、等确认

- [x] 顶部计数左、分页右（web/index.html）：场景列表第二行 toolbar-meta（条数+拉取时间，弱化）移到分页左边、pager1 靠右（justify-content:space-between + margin-left:auto + pager justify-content:flex-end）；浏览（bpager1）/演员影片（ppager1）计数从第一行移到第二行左边、分页靠右，三处一致
- [x] 顶部页码同长（原话「顶部页码同长。」2026-12-31 13:03）：顶部页码输入框与左边每页条数下拉框等宽——电脑两者都定宽 76px，手机 61px（≤380px 56px、≤340px 54px），与底部分页条一致
- [x] 手机不变：≤640px 计数照常隐藏，分页恢复靠左 flex:1，不溢出穿模；底部分页居中不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1303 条目；版号改 2026.12.31-1303（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestToolbarCountPagerRowMultiSameRow 断言改计数左分页右，代码无 1301 残留（CHANGELOG/台账历史条目除外）
- [x] 预览图 ~/workspace/tps-top-count-left-preview.png（示意渲染、按真实 CSS 数值；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：顶部计数在左、分页在右，手机无计数分页不溢出

# Release ledger — 2026.12.31-1301（底部分页居中+页码框加长+去条数，含1254）

原话：「居中，然后页码按钮长一点，跟他左边那个一样长。条数去掉。」（2026-12-31 13:00，附 1248 版场景页第 2 页截图红框底部分页条：「26–50 · 共 10,000 条 ‹ 1 2 3 … 400 › [25/页] [页码] [Go]」）；本地 1254 未上传，本批在其上叠加，本地版号 2026.12.31-1300，用户确认「就这样，发版」，改版号 2026.12.31-1301 发版（CHANGELOG 未发的 1300 条目改名 1301，含 1254 滚轮横滚）

- [x] 底部分页居中（web/index.html）：.toolbar-bottom 改 justify-content:center，分页 span 不再 flex:1 撑满、.pager width:auto 并 justify-content:center，整条分页在底部条正中；场景/浏览/演员影片三处底部条同类一并生效，顶部工具栏分页行不变
- [x] 去条数：删三处底部条的 tcount（showing2/bshowing2/pshowing2）及对应 JS 赋值，底部不再显示「26–50 · 共 10,000 条」；顶部 Go 后弱化条数保留（手机仍隐藏）
- [x] 页码框加长：底部页码输入框与左边每页条数下拉框等宽——电脑两者都定宽 76px，手机 61px（≤380px 56px、≤340px 54px，与该宽度下每页下拉框同宽）；顶部页码框不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1301 条目（1254/1300 未发条目合并改名）；版号改 2026.12.31-1301（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestToolbarCountPagerRowMultiSameRow 补底部居中/等宽/Wiki 文案断言和 showing2 负断言，代码无 1254 残留（台账历史条目除外）
- [x] 预览图 ~/workspace/tps-bottom-pager-preview.png（示意渲染、按真实 CSS 数值；本机无浏览器渲染）；不上传（等确认）
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [ ] NAS/手机实机待验证：底部分页居中、无条数、页码框与「25/页」等长、手机底部分页不溢出

# Release ledger — 2026.12.31-1254（演员/片商行滚轮横滚）

原话：「鼠标悬停在这两行上面的时候可以用滚轮滚动进行行的左右滚动。而不是页面的上下滚动。」（2026-12-31 12:54，附 1248 版场景页截图红框演员行+片商行）；1248 已发，本批在其上叠加，本地版号 2026.12.31-1254，未上传、等预览确认

- [x] 滚轮横滚（web/index.html）：document wheel 监听（passive:false 才能 preventDefault），鼠标悬停在任一 .homerow（演员行/片商行，含箭头和齿轮区）上时把滚轮量写进该行 .homerow-scroll 的 scrollLeft 并 preventDefault，页面不上下动；移开两行不拦截、滚轮照常滚页面；向下滚行向右、向上滚行向左
- [x] 细节：Ctrl+滚轮（浏览器缩放/触控板捏合）不拦截；行内容装得下（scrollWidth-clientWidth<=8）不拦滚轮；deltaMode 行模式（Firefox 鼠标滚轮）×32、页模式×行宽、像素模式原样，触控板横滑 deltaX 占优时用 deltaX；滚轮时临时关 scroll-behavior:smooth 直接写 scrollLeft（避免每格滚轮排队平滑动画发飘），停滚 140ms 后恢复、箭头点滑仍平滑；滚后 hrUpdateArrows 同步箭头显隐/重叠渐变；手指滑/鼠标拖/箭头点滑保留最后一个不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1254 条目；版号改 2026.12.31-1254（main.go const+登录页 / web/index.html / docker.yml / main_test.go 版本断言），TestHomeRowArrowPaging 补 wheel 监听/passive:false/ctrlKey 放行/deltaMode/临时关 smooth/Wiki 文案断言，代码无 1248 残留（CHANGELOG/台账历史条目除外）
- [x] 前端 2 个 script 块 node --check 通过；滚轮量公式数值模拟（像素 100→100、-100→-100、行模式 3→96、页模式 1→行宽、横滑 -40→-40）；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [x] 视频预览 ~/workspace/tps-homerow-wheel-preview.mp4（9 秒示意动画：悬停演员行滚滚轮演员行横滚且页面不动→悬停片商行同理→移开两行滚轮恢复滚页面；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/电脑实机待验证：悬停演员行/片商行滚轮只横滚该行页面不动、移开恢复滚页面、Ctrl+滚轮缩放照常、到头后页面仍不动（移开才滚）

# Release ledger — 2026.12.31-1248（箭头等高+低饱和主题色+重叠渐变，含1218/1219）

原话：「箭头高度要和演员圆形头像和片商高度一样高。箭头颜色要符合主题曲。饱和度低一点。重叠的演员头像，名字，和片商的图标，名字。要从左到右或者从右到左从百分之100透明到不透明的渐变。」（2026-12-31 12:45，「主题曲」按主题色理解）；本地 1218/1219/1224/1230/1233/1238 未上传，本批在其上叠加，本地版号 2026.12.31-1245，用户确认视频预览「就这样，发版」，改版号 2026.12.31-1248 发版（CHANGELOG 未发的 1218/1219/1245 条目合并为 1248）

- [x] 箭头等高：演员行箭头按钮+图标高 64px=圆形头像高（手机 54px），片商行 74px=片商方块高（手机 60px），垂直中心仍对齐头像/方块本身（top 40/45px，手机 35/38px）
- [x] 低饱和主题色：渐变填充改为 glow/accent 与灰色 #9aa0a8 按 55% 混合，按钮 filter saturate(.55)（悬停 .7），发光改 color-mix 半透明主题色柔光；换主题仍跟随变色
- [x] 重叠渐变：滚动区 mask 改多段渐变，贴边 100% 透明→28px 处 30% 不透明→52px 处 72%→76px 处全不透明（手机 20/38/56px），左侧从左到右、右侧从右到左（to left），头像+名字、片商图标+名字整行一起渐变；只在箭头显示侧渐变、到头隐藏不渐变、点滑保留最后一个不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1248 条目（1238/1218/1219 未发条目合并改名）；版号改 2026.12.31-1248 三处+docker.yml，TestHomeRowArrowPaging 断言更新为等高/低饱和/多段渐变，代码无 1238 残留
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑（顺带修 TestHomeRowArrowPaging 一处旧断言「hr-arrow left」字面量不存在于模板，改实际模板串）
- [x] 视频预览 ~/workspace/tps-homerow-equal-arrow-preview.mp4（9 秒示意动画：箭头与头像/片商等高标注、点滑保留、到头隐藏、重叠渐变、切粉/绿主题低饱和跟随；抽帧核对；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：箭头与头像/片商等高、低饱和主题色、重叠渐变、点滑保留最后一个、到头隐藏

# Release ledger — 2026.12.31-1238（双重chevron发光箭头+重叠渐变透明）

原话：「弄成这样的左右箭头。然后演员片商和箭头重叠的部分要用100透明渐变到0透明。」（2026-12-31 12:38，附双重 chevron 发光图：两道粗 chevron、后道暗前道亮）；本地 1218/1219/1224/1230/1233 未上传，本批在其上叠加，本地版号 2026.12.31-1238，未上传、等视频预览确认

- [x] 箭头改双重 chevron 发光（web/index.html）：两道粗填充 chevron（SVG viewBox 0 0 52 72、按钮 52×80px、图标 46×72，手机 40×64 / 36×56），后道 opacity .38 暗、前道全亮，glow→accent 主题渐变填充 + 双层主题色 drop-shadow 发光（悬停放大 1.09 朝滑动方向移 3px、发光更强，按下 .93）；无圆形底，换主题跟着变色，位置仍对齐头像/logo 中心
- [x] 重叠渐变透明：滚动区左右内边距 38→8px，演员/片商滑到箭头底下；滚动区加 mask 渐变，贴边 100% 透明 → 64px 处 0% 透明（手机 48px），只在箭头显示的那侧渐变（hrUpdateArrows 同步 hr-fade-l/hr-fade-r 类，到头箭头隐藏时该侧不渐变、首尾完整显示）；点滑一屏保留上一页最后一个、到头隐藏不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1238 条目（1233 未发条目合并改名）；版号改 2026.12.31-1238 三处+docker.yml，TestHomeRowArrowPaging 断言更新为双重发光 chevron+渐变 mask（顺带修一处旧 slim 箭头残留断言）
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [x] 视频预览 ~/workspace/tps-homerow-double-chevron-preview.mp4（9 秒示意动画：双重发光箭头后暗前亮、点 ›› 滑一屏保留最后一个、到最右右箭头隐藏且左侧渐变、点 ‹‹ 滑回、片商行重叠渐变、切粉色主题箭头跟随变色；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：双重发光箭头样子、重叠渐变透明、点滑保留最后一个、到头隐藏、手机箭头不挡点击

# Release ledger — 2026.12.31-1233（箭头主题色加粗美观）

原话：「这也太丑了吧。要搭配主题色啊。图标也太细了吧。而且位置也不美观。」（2026-12-31 12:33，针对 1230 瘦长白箭头视频预览）；本地 1218/1219/1224/1230 未上传，本批在其上叠加，本地版号 2026.12.31-1233，未上传、等视频预览确认

- [x] 箭头改主题色加粗（web/index.html）：删白色细线（stroke 3.2），改 glow→accent 主题渐变粗描边（SVG viewBox 0 0 24 72、主描边 6.8、按钮 30×76px、图标 24×68，手机 24×62 / 19×54），底下垫一层 bg 色粗描边（11.5）保证压在头像/logo 上也看得清，主题色投影；换主题箭头跟着变色（双色主题是两色渐变）；仍无圆形底
- [x] 位置美观：箭头不再贴死边缘（左右各留 4px，滚动区内边距 26→38px、手机 21→31px，首尾演员/片商与箭头之间有呼吸感）；垂直中心对齐头像/logo 本身而不是含名字的整行（演员行 top 40px、片商行 45px，手机 35/38px）；悬停朝滑动方向轻移 2px + 放大 1.1、按下 .94，到头隐藏不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1233 条目（1230 未发条目合并改名）；版号改 2026.12.31-1233 三处+docker.yml，TestHomeRowArrowPaging 断言更新为粗主题色箭头
- [x] 前端 2 个 script 块 node --check 通过；本机无 Go 工具链，gofmt/vet/test/build 未本地跑
- [x] 视频预览 ~/workspace/tps-homerow-theme-arrow-preview.mp4（9 秒示意动画：橙色主题粗箭头对齐头像/logo、悬停放大、点 › 滑一屏保留最后一个、到头隐藏、点 ‹ 滑回、切粉色主题箭头跟随变色；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：箭头主题色加粗、位置对齐、换主题跟随、点滑保留最后一个、到头隐藏

# Release ledger — 2026.12.31-1230（箭头瘦长剪影）

原话：「不要圆形的，只要一个<>的瘦瘦长长的剪影。类似这样。」（2026-12-31 12:30，附截图红笔瘦长 <），追加「到头隐藏箭头。」（12:30）；本地 1224 未上传，本批在其上叠加，本地版号 2026.12.31-1230，未上传、等视频预览确认

- [x] 箭头改瘦长剪影（web/index.html）：删圆形玻璃底/边框/背景模糊/圆阴影，按钮 20×78px 透明、SVG viewBox 0 0 16 72 瘦长 ‹ ›（手机 16×64 / 11×54），只留细投影保证看得清；悬停放大 1.12 变主题色、按下 .94、到头直接隐藏（opacity 0、不可点）；滚动区左右内边距 40→26px（手机 34→21px），首尾演员/片商不被挡，齿轮固定最右不变
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1230 条目；版号改 2026.12.31-1230 三处，TestHomeRowArrowPaging 补瘦长剪影断言+圆形按钮负断言
- [x] 视频预览 ~/workspace/tps-homerow-slim-arrow-preview.mp4（示意动画：瘦长剪影贴边、悬停放大、点 › 滑一屏保留最后一个、到头隐藏；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：箭头瘦长无圆底、悬停/按下效果、点滑保留最后一个、手机不挡点击

# Release ledger — 2026.12.31-1224（演员/片商行左右箭头滑动保留最后一个）

原话：「要有<>的图标。点击要有一定的效果。把你的做法说给我听我再决定用不用」（2026-12-31 12:22，附 1207 版场景页截图红框两行边缘半截演员/片商）；做法已报（箭头贴边、点击平滑滑一屏、到头变淡），追加「滑动要保留一个上一页的最后一个。」（12:24）、「视频给我看看。」；1207 已发，本地 1218/1219 未上传，本批在其上叠加，本地版号 2026.12.31-1224，未上传、等视频预览确认

- [x] 两行左右箭头：.homerow-wrap 包住滚动区，‹ › 圆形玻璃箭头绝对定位贴左右边（32px，手机 28px），悬停放大 1.1、按下缩小 .92 带阴影，滚动区左右留 40px 内边距箭头不挡首尾演员/片商，齿轮按钮仍固定最右不动；行隐藏/内容装得下时箭头隐藏
- [x] 点击滑一屏保留最后一个：hrArrowScroll 向右时以当前页最后一个完整可见项为下页第一个（target=其左缘-左内边距），向左时以当前页第一个完整可见项为上页最后一个（target=其右缘-视宽+右内边距），平滑滚动（reduced-motion 直接跳），不跳过任何演员/片商
- [x] 到头变淡：hrUpdateArrows 按 scrollLeft/max 给左右箭头 disabled（opacity .28），scroll 事件（捕获）+resize+渲染后 rAF 实时更新，手指滑/鼠标拖时箭头状态同步
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1224 条目；版号改 2026.12.31-1224 三处，新增 TestHomeRowArrowPaging
- [x] 视频预览 ~/workspace/tps-homerow-arrows-preview.mp4（9.6 秒示意动画、按真实 CSS/滑动公式数值模拟：点 › 滑一屏上页最后一个留左边、再点到最右箭头变淡、点 ‹ 滑回保留、片商行同样；本机无浏览器渲染）；不上传（等确认）
- [ ] NAS/手机实机待验证：点 › 滑一屏且上页最后一个留在左边、点 ‹ 滑回保留、到头箭头变淡、手机箭头大小不挡点击

# Release ledger — 2026.12.31-1219（演员/片商排序多端同步）

原话：「片商和演员的排序多端同步。不要手机改了排序，电脑没变过来。」（2026-12-31 12:19）；1207 已发，本地 1218 未上传，本批在其上叠加，本地版号 2026.12.31-1219，未上传、等视频预览确认

- [x] 根因：顺序本来就存 NAS 数据库 settings.home_rows_custom（非本机存储），但已打开的页面只在进入场景页时 loadHomeRows 拉一次，别的设备改完排序后本页一直显示旧副本、要刷新才变；且齿轮设置从旧副本打开，保存会把别的设备的新顺序覆盖
- [x] 多端自动同步：syncHomeRows 每 5 秒 + 窗口 focus/pageshow/visibilitychange 切回时重拉 /api/home-rows，renderHomeRows 签名（顺序 id+名字+图）变了才重建、保留两行横向滚动；设置弹窗打开中或 hero 过渡中跳过同步，不中途换名单；请求走 progressBackground 不闪进度条，hrSyncBusy 防重入
- [x] 打开设置先拉最新：openHomeRowEdit 改 async，先 api('/api/home-rows',{timeout:8000}) 拉 NAS 最新顺序再填已选标签（失败回退本页副本），保存 toast 改「已保存，其他设备几秒内同步」，设置说明加多端同步
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1219 条目；版号改 2026.12.31-1219 三处，新增 TestHomeRowMultiDeviceSync（含顺序不存本机 localStorage 负断言、后端仍写 home_rows_custom 断言）
- [ ] 视频预览 ~/workspace/tps-homerow-sync-preview.mp4；不上传（等确认）
- [ ] NAS/手机实机待验证：手机改排序保存后电脑已开页面几秒内自动变新顺序不用刷新、电脑改后手机切回页面立刻同步、打开设置看到的是最新顺序

# Release ledger — 2026.12.31-1218（返回按钮裁剪 + 大头像悬停放大）

原话：「鼠标放到返回按钮上的时候会被裁剪掉。鼠标经过演员头像的时候要放大显示。」（2026-12-31 12:18，附 1207 版选中演员截图红框返回按钮）；1207 已发，本批在其上叠加，本地版号 2026.12.31-1218，未上传、等预览确认

- [x] 根因：.hrhero-details overflow:hidden 且返回按钮贴左边缘，悬停 translateX(-2px) 左边被裁；详情区改 overflow:visible 并加左/上内边距留悬停位移空间，固定高度/框内滚动不变
- [x] 选中后左上大头像 .hrhero-visual.performer 悬停 scale(1.14) 放大（.25s 过渡、阴影加深、z-index 盖过右侧详情），移开恢复；遮罩模糊仍只在圆内
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1218 条目；版号改 2026.12.31-1218 三处，TestHomeRowHeroTransitionBack 补 overflow/hover 断言
- [ ] 预览图 ~/workspace/tps-hero-hover-preview.png；不上传（等确认）
- [ ] NAS/手机实机待验证：返回按钮悬停完整不裁剪、大头像悬停放大不顶动工具栏

# Release ledger — 2026.12.31-1207（过渡丝滑+选中乱跳优化，含手机去计数）

原话：「切换的时候还不是很丝滑。在帮我优化一下。然后选中的时候还是会乱跳。也要优化。」（2026-12-31 12:03，附手机录屏）；1153 已发，本地 1201 手机去计数未上传，本批在其上叠加合并，本地版号 2026.12.31-1203，改版号 2026.12.31-1207 发版（用户确认两端视频预览「就这样，发版」）

- [x] 飞行层改 transform-only：hrAnimateFly 只动画 translate3d+scale（transform-origin 左上、will-change:transform,opacity），不再逐帧改 left/top/width/height 触发布局；时长 620→480ms，去掉容器 height 动画；对齐修正只在偏差>2px 时做 160ms，淡出 110ms
- [x] 详情固定高度防跳：.homerows/.hrhero 固定 188px（手机 164px，与两行同高），详情区 max-height+框内滚动，长简介/异步详情/场景数回填不再把工具栏和卡片顶下去；详情内容淡入
- [x] 去重复渲染乱跳：renderHomeRows 加签名缓存，同名单/同选中不重建 DOM、不重播 hero 动画（飞行进入时 hr-noanim）；返回后两行停在保存的横向位置不再平滑滚动，选中项仅在不可见时瞬间定位到中间
- [x] 含 1201 手机端去掉列表计数；同步 Wiki 浏览章/README 简介/CHANGELOG 1207 条目（1201 未发条目合并）；版号改 2026.12.31-1207 三处，TestHomeRowHeroTransitionBack 补 transform/固定高度/签名缓存断言与旧卡顿写法负断言
- [x] 视频预览：手机 ~/workspace/tps-transition-smooth-mobile-preview.mp4（412px）+ 电脑 ~/workspace/tps-transition-smooth-desktop-preview.mp4（1440px），真实前端 CSS 渲染、示例数据；用户确认后发版
- [ ] NAS/手机实机待验证：选中/返回过渡丝滑、详情不顶动、返回两行位置不乱跳、手机分页行无计数

# Release ledger — 2026.12.31-1201（手机端去掉列表计数）

原话：「手机端可以去掉这个。穿模了都。」（2026-12-31 12:01，红圈分页行 Go 后「共 10,000 条」挤出屏幕）；1153 已发，本批在其上叠加，本地版号 2026.12.31-1201，未上传、等预览确认

- [x] 手机端（≤640px）隐藏 .toolbar-meta（条数+拉取时间整块不显示，场景/浏览/演员影片三处列表同类一并生效），分页行不再被计数挤出穿模；电脑/平板照常弱化显示在 Go 后；底部翻页条计数手机原本已隐藏
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1201 条目；版号改 2026.12.31-1201 三处，TestToolbarCountPagerRowMultiSameRow 补手机隐藏断言
- [ ] 预览图 ~/workspace/tps-mobile-nocount-preview.png（手机宽度真实前端 CSS 渲染、示例数据）；等用户确认再发版
- [ ] NAS/手机实机待验证：手机分页行无计数不穿模、电脑计数照常

# Release ledger — 2026.12.31-1153（选中演员/片商过渡详情 + 返回动画）

原话：「然后选中演员或者片商的时候做一个动画，直接去掉演员片商行，然后放大演员片商在左上方。右侧是演员片商的详情。好了给我看视频。过渡要丝滑。然后要有一个返回按钮。返回的时候就自动动画过渡到原来的样子」（2026-12-31 11:48）；1145 已发，本批在其上叠加，本地版号 2026.12.31-1148，改版号 2026.12.31-1153 发版（用户确认视频预览「就这样，发版」）

- [x] 选中过渡：点演员/片商后两行淡出收起，被点头像/logo 用 FLIP 克隆层 620ms cubic-bezier(.22,1,.36,1) 放大飞到左上方（演员 150px 圆形、片商 240×150 方块，手机 104px / 142×96），容器高度同步过渡；筛选页重渲染后克隆层对齐真实大图再淡出，无跳切
- [x] 详情区：两行去掉后右侧显示返回按钮、演员/片商类型、名称、全部场景数（列表总数回填）、slug/ID；演员按 slug 读取详情补别名/简介/性别/生日/出生地/族裔/发色/瞳色/身高体重/三围/罩杯/纹身/穿孔/关联片商，片商补官网或简称/标识；详情读取失败只保留名称和场景数，不挡筛选结果
- [x] 返回动画：点「返回」大图克隆层反向缩小飞回原头像/logo 位置，详情淡出、容器高度恢复，回到点击前 URL、页面滚动位置和两行横向滚动位置；直接打开已筛选链接时返回场景页
- [x] 遮罩模式大图和飞行克隆层只在圆形/方块内部模糊；prefers-reduced-motion 时直接跳转不做飞行
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1153 条目；版号改 2026.12.31-1153 三处，新增 TestHomeRowHeroTransitionBack
- [x] 视频预览 ~/workspace/tps-hero-transition-preview.mp4（17.6 秒，真实前端 CSS/JS 渲染、示例名单与场景：点靠后演员过渡到左上大图+右侧详情，再点返回动画恢复两行；随后点片商同样过渡并返回；录制空闲段已裁剪并 1.25 倍速，实际过渡 620ms）；用户确认后发版
- [ ] NAS/手机实机待验证：点演员/片商过渡是否丝滑、详情和全部场景数、返回恢复原位置、手机大图尺寸、遮罩模糊

# Release ledger — 2026.12.31-1145（只保留选中保持可见，回退 Dock/大头像）

原话：「不改了。」「我点击最后一个或者后面几个的时候他会跳到最左边就不显示我选中的片商或者演员。改这个就行。」（2026-12-31 11:45）；1136 已发，本地 1139 Dock 放大与 1143 演员大头像网格均未上传，本批回退这两项、只保留选中保持可见，版号 2026.12.31-1145 发版

- [x] 保留选中保持可见：homeRowSelected() 从 URL 解析 performers[id]/site_id 标记 .selected（主题色描边、演员名字加粗，不常驻放大），renderHomeRows 保留两行 scrollLeft 并 requestAnimationFrame 把选中项平滑滚到行中间（多选优先刚点的，sessionStorage tps_hr_last）
- [x] 回退 Dock：删 pointermove/pointerout 邻近放大监听、--dock/--sel 变量与选中常驻放大，恢复原悬停放大（演员头像 1.14、片商方块 1.09），行 padding/齿轮 margin 恢复
- [x] 回退大头像：演员设置弹窗恢复与片商相同的小 chip 标签+⠿ 手柄拖动（弹窗 620px、说明文案恢复），删大头像网格 CSS/JS；拖动元素 pointer-events:none 修复保留
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1145 条目（删未发 1139/1143 条目）；版号改 2026.12.31-1145 三处，TestHomeRowDockMagnifySelectedVisible/TestHomeRowEditPerformerGridSiteChips 合并改 TestHomeRowSelectedVisible（含回退残留断言）
- [ ] NAS/手机实机待验证：点最后一个/靠后演员或片商筛选后选中项自动滚到可见、不跳回最左边，鼠标经过原放大、设置弹窗小标签拖动排序

# Release ledger — 2026.12.31-1143（演员设置大头像网格拖动，片商不变）

原话：「设置弹窗大头像网格拖动。」（2026-12-31 11:42）；追加「片商不变，只有演员大头像。」（11:43）；1139 未上传，本批在其上叠加，本地版号 2026.12.31-1143，未上传，已于 1145 回退不发

- [x] 演员设置弹窗（齿轮）：已选改大头像网格（72px 圆形头像+名字、弹窗加宽 780px），鼠标按住整块拖、手机按住左上角 ⠿ 拖，右上角 × 移除，悬停上浮描边，遮罩模式头像只在圆内模糊；拖到弹窗上下边缘自动滚动
- [x] 片商设置不变：还是小 chip 标签+⠿ 手柄拖动、弹窗宽 620px、说明文案原样；拖动逻辑共用（拖动元素 pointer-events:none，elementFromPoint 能找到下面目标——旧 chip 拖动也有此隐患一并修）
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1143 条目；版号改 2026.12.31-1143 三处，新增 TestHomeRowEditPerformerGridSiteChips
- [x] 预览图 ~/workspace/tps-edit-grid-preview.jpg（真实前端渲染、示例名单，拖动后 Amber Faye 从第 1 位移到第 4 位实测顺序变化）+ ~/workspace/tps-edit-site-preview.jpg（片商小 chip 原样）；不上传（等确认）
- [ ] NAS/手机实机待验证：演员大头像网格拖动排序保存、片商设置原样、手机 ⠿ 拖动

# Release ledger — 2026.12.31-1139（演员/片商行 Dock 放大 + 选中保持可见）

原话：「我点击最后一个或者后面几个的时候他会跳到最左边就不显示我选中的片商或者演员。加一个视觉效果，就是我鼠标经过这两行的时候可以像苹果dock栏一样放大的效果。选中的时候直接就是放大的效果，弄好了视频给我看。」（2026-12-31 11:39，附 1103 版场景页截图红框 VIXEN）；1136 已发，本批在其上叠加，本地版号 2026.12.31-1139，未上传，Dock 部分已于 1145 回退、只保留选中保持可见

- [x] 根因：点演员/片商筛选后场景页整页重渲染，homeRowsHTML 重建两行、横向 scrollLeft 归零，靠后的选中项被挤出可视区右边看不见；修复：homeRowSelected() 从 URL 解析 performers[id]/site_id 标记 .selected，renderHomeRows 先保留两行 scrollLeft 再 requestAnimationFrame 把选中项平滑滚到行中间（多选时优先刚点的那个，sessionStorage tps_hr_last 记 kind:id）
- [x] Dock 放大：pointermove 按光标到每个 item 中心的距离用高斯衰减设 --dock（演员最大 1.5、片商最大 1.3，邻居依次变小），移开清除；选中项 --sel 演员 1.34/片商 1.18 常驻放大+主题色描边+名字加粗，transform 取 max(--dock,--sel)，悬停时还能再放大；行上下 padding 加大防放大被裁，齿轮按钮 margin 同步
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1139 条目；版号改 2026.12.31-1139 三处，新增 TestHomeRowDockMagnifySelectedVisible，旧 .hrperf:hover img 断言改 .hrperf:hover .hrperf-img
- [x] 视频预览 ~/workspace/tps-dock-preview.mp4（真实前端 1440×540 渲染、示例名单：鼠标扫过演员行和片商行 Dock 邻近放大，滑到片商行末尾点 VIXEN 筛选后整页重渲染、选中项保持放大描边并自动滚到可视区，实测 sel=VIXEN、行 scrollLeft=1075 未归零）；不上传（等确认）
- [ ] NAS/手机实机待验证：鼠标扫过两行 Dock 放大、点最后一个片商/演员筛选后选中项保持放大且在可视区、手机点选后同样滚到可见

# Release ledger — 2026.12.31-1136（弹窗点空白关闭）

原话：「弹窗点空白关闭。」（2026-12-31 11:36）；1133 已发，本批在其上叠加，版号 2026.12.31-1136 发版

- [x] 演员/片商设置弹窗、我来分享弹窗点 backdrop 空白关闭（日志弹窗原有）；点弹窗内部不误关
- [x] CHANGELOG 1136 条目；版号改 2026.12.31-1136 三处，回归断言加 backdrop 关闭
- [ ] NAS/手机实机待验证：点空白关闭、点内部不关

# Release ledger — 2026.12.31-1133（设置弹窗已选拖动排序）

原话：「设置弹窗已选拖动排序，合并发版。」（2026-12-31 11:33）；1129/1131 已发，本批在其上叠加，版号 2026.12.31-1133 发版

- [x] 演员/片商齿轮设置弹窗已选 chip 加 ⠿ 手柄，pointer 拖动（鼠标+手机触摸）实时换位，松开同步顺序，保存后按新顺序显示；弹窗说明/Wiki/README 同步
- [x] CHANGELOG 1133 条目；版号改 2026.12.31-1133 三处，回归断言加 hrChipDragStart
- [ ] NAS/手机实机待验证：弹窗拖动排序、保存后首页顺序、移除/添加照旧

# Release ledger — 2026.12.31-1131（月一位回车/右键跳日 + 日框回车应用）

原话：「月一位按Enter/右键跳日。」「日框Enter应用。」（2026-12-31 11:31）；1129 已发，本批在其上叠加，版号 2026.12.31-1131 发版

- [x] 月框一位数时 Enter 或右方向键（光标在末尾）补零并跳日框，不误应用半截日期；日框 Enter 应用筛选（一位数应用时补零，原有行为确认保留）
- [x] 同步 Wiki/README/CHANGELOG 1131 条目；版号改 2026.12.31-1131 三处，回归断言加 ArrowRight
- [ ] NAS/手机实机待验证：月输 1 回车跳日、右键跳日、日输 30 回车应用

# Release ledger — 2026.12.31-1129（日期日框只能输一位修复 + 遮罩模糊只在框内）

原话：「只能输一位数，没法输两位数。」（2026-12-31 11:29，附 1103 版日期框截图：年 2022 月 12 日框 04）；追加「修完直接发版1129。」；本地 1127（遮罩模糊）未上传，本批合并改版号 2026.12.31-1129 发版

- [x] 根因：dateBoxesToHidden 把半截月/日 padStart 补零（如日输 4 变 04），syncDateUI 写回框里填满 maxlength=2，第二位输不进去；月框同理
- [x] 修复（web/index.html）：输入过程中不补零，隐藏值只在年4位+月2位+日2位齐全时生成；点「应用」时一位数月/日才补零，单数字日期仍可应用；日历选日/清除/粘贴拆框照旧
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1129 条目（合并 1127 遮罩条目）；版号改 2026.12.31-1129 三处，TestDateBoxesAutoJumpNoBottomApply 加补零回归断言
- [ ] NAS/手机实机待验证：日框输 30 两位数、月框输 12、输一位点应用自动补零、日历选日照旧、遮罩模糊只在圆内

# Release ledger — 2026.12.31-1127（遮罩模糊只在圆形/方块内部）

原话：「模糊的时候只模糊圆形内部。你把外面也模糊了」（2026-12-31 11:27，附 1103 版场景页截图红框演员头像）；1103 已发，本批在其上叠加，本地版号 2026.12.31-1127，未上传

- [x] 根因：遮罩模糊直接加在演员头像 img 上，filter:blur 会溢出圆形边界到外面；改圆形容器 .hrperf-img（border-radius:50% + overflow:hidden）裁切，img 在容器内模糊并放大 1.18 避免边缘透底，悬停放大改到容器
- [x] 片商方块同理：.hrsite 加 overflow:hidden，logo 模糊只在方块内部
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 1127 条目；版号改 2026.12.31-1127 三处，新增 TestHomeRowMaskBlurClipped
- [ ] 预览图给用户看；不上传（等确认）；NAS/手机实机待验证：遮罩开时头像只圆内模糊、片商只方块内模糊、悬停放大照旧

# Release ledger — 2026.12.31-1103（工具栏计数移分页行+多选操作同行）

原话：「图一计数移到分页行Go后弱化；图二多选操作放第一行不多一行。预览图，先别发版。」（2026-12-31 10:59）；1056 已发，本批在其上叠加，本地版号 2026.12.31-1100，改版号 2026.12.31-1103 发版（用户确认预览「就这样，发版」）

- [x] 计数移到分页行 Go 后弱化：toolbar-meta 从第一行移到第二行 pager 后，12px muted + opacity .62，拉取时间同行小字，手机隐藏拉取时间只留计数
- [x] 多选操作放第一行不多一行：batchbar 从 flex:1 1 100% order:5 改 flex:1 1 auto 同行 nowrap（窄屏行内横滑），sortwrap margin-left:auto 靠右
- [x] 同步 Wiki/README/CHANGELOG 1103 条目；版号改 2026.12.31-1103 三处，新增 TestToolbarCountPagerRowMultiSameRow
- [ ] NAS/手机实机待验证：计数在 Go 后弱化、多选第一行不增高、窄屏横滑

# Release ledger — 2026.12.31-1056（场景页上方演员/片商行+筛选框固定+日期三框）

原话：「在这个位置插入演员（圆形头像，下面是名字）和片商（9:16的方形放logo，下面是片商名字。）弄好了先给我预览。我直接点击演员就是筛选演员的所有场景，点片商就是筛选片商的所有场景。一行演员一行片商，演员和片商就用https://theporndb.net/首页下面的最佳表演者和本周热门网站。这两行的最右边要有一样的圆形和方形按钮可以设置或自定义显示的演员和片商。」（2026-12-31 10:32，附 TPS 场景页红框+TPDB 首页最佳表演者/本周热门网站截图）；追加「片商不用9:16，按图方块比例，只方块logo，下面不用片商名。」（10:34）、「演员片商鼠标经过放大。」（10:34）、看预览后「演员不能一整行填满吗？」（10:38，预览里演员只有 5 个、桌面只占半行，右边空着）；0817 已发，本批在其上叠加，本地版号 2026.12.31-1032，改版号 2026.12.31-1056 发版；追加「还有左边的筛选框，在页面上上下滚动的时候会跳来跳去的。让他在滚动的时候一直距离最上方和最下方都是固定的距离。向上滚有导航栏的时候他就丝滑的变矮下来。知道我的意思吗？然后去掉筛选这一行，把导航栏的筛选按钮改成搜索」（10:42，附筛选框上下红框+导航筛选按钮红框截图）、「演员片商行可左右滚动显示其他。」（10:43）

- [x] 数据核查：TPDB API 无首页最佳/热门榜单（orderBy 无 rating/trending、GraphQL 无榜单字段、/home 404），官网首页是 JS 壳抓 HTML 无数据；替代取数：默认名单按截图首页前列种子、NAS 用 API 按名解析 id/头像/logo 并缓存 24 小时，自定义名单覆盖默认
- [x] 场景页工具栏上方一行演员（圆形头像+名字）一行片商（按图横方块只放 logo、无名字），横向滚动，悬停放大，遮罩模式模糊
- [x] 点演员筛该演员全部场景（performers[id]=Name）、点片商筛该片商全部场景（site_id+site）
- [x] 每行最右边同形按钮（演员圆形、片商方块）打开设置：搜索添加/移除/显示开关/恢复默认，保存到 NAS 数据库
- [x] 同步 Wiki 浏览章、README 简介、CHANGELOG 1056 条目；版号改 2026.12.31-1056 三处
- [x] 预览图 ~/workspace/tps-homerows-preview.png（第一版 5 演员）；填满版预览图 ~/workspace/tps-homerows2-preview.png（真实前端 1600 宽渲染，16 演员真实脸图/12 片商 logo，演员一行排满到齿轮按钮、其余横滑，片商行同样排满溢出；场景卡为示例数据）
- [x] 演员填满整行（10:38 追加）：默认演员种子 5→16 个（截图前 5 + Angela White/Riley Reid/Mia Malkova/Abella Danger/Adriana Chechik/Lana Rhoades/Violet Myers/Emily Willis/Sky Bri/Blake Blossom/Elsa Jean，逐个用 TPDB 接口实测精确匹配且都有脸图；Kazumi 无精确匹配已弃用），桌面一行排满还可横滑；两行滚动区加 justify-content:space-between，名单较少/超宽屏时也两端对齐填满不留空半行（溢出时回落左对齐+固定间距，片商 12 个桌面已填满溢出、同理检查）；默认名单缓存数量与种子数对不上时自动重新解析（旧 5 人缓存不卡 24 小时）
- [x] 筛选框滚动固定（10:42 追加）：根因是筛选框只设 max-height，底部间距随内容/导航状态变、上下滚动时跳；改固定定位（sticky 到布局底部会释放跳位，实测后改 fixed+占位列 syncFilterPanel 同步 left/width）——导航出现时 top:76px（64px 导航+12px）、bottom:12px，导航隐藏时 top:12px、bottom:12px，底部始终 12px，top 与导航 transform 同 .28s 过渡，向上滚导航出现丝滑变矮、向下滚丝滑变高；侧栏模式 top:12px 同样固定顶/底；筛选内容框内滚动；去掉筛选框顶部「筛选」标题行（第一项直接是搜索）；导航栏按钮 Filters→Search（中文显示「搜索」，功能仍是展开/收起左侧框）
- [x] 演员/片商行左右滚动（10:43 追加）：两行横向溢出滚动（手机手指滑、触控板横滑），新增电脑鼠标按住拖动滚动（拖过 6px 抑制点击、不误触发筛选，拖动中 grabbing 光标），图片禁拖拽；右边同形设置按钮在滚动区外固定不动
- [x] 同步 Wiki 浏览章、README 简介、CHANGELOG 1056 条目；更新 TestNavHideFilterNoGap 断言，新增 TestFilterPanelFixedGapsSearchButtonHomeRowDrag
- [x] 预览视频 ~/workspace/tps-filter-fixed-preview.mp4（真实前端 1440×900 渲染、示例数据：演员/片商行鼠标拖动左右滚动、两个齿轮设置弹窗、上下滚动筛选框固定+导航出现变矮；量测导航出现时筛选框 top76/底12、导航隐藏时 top12/底12，拖动后两行 scrollLeft 414/391 且未误触发筛选）+ 齿轮弹窗图 ~/workspace/tps-gear-performer-preview.jpg、~/workspace/tps-gear-site-preview.jpg；用户确认后发版；NAS/手机实机待验证：默认名单解析与缓存、演员行填满、点演员/片商筛选、自定义保存/恢复默认/隐藏行、悬停放大、手机横滑、筛选框滚动不跳且顶/底固定、导航按钮显示「搜索」
- [x] 日期年/月/日三框自动跳（10:56 追加「日期年/月/日三框自动跳；去底部应用筛选，上面应用取代」）：日期筛选拆成年/月/日三框（隐藏 f_date 仍存 yyyy-mm-dd 供筛选逻辑读），填满 4 位年自动跳月、填满 2 位月自动跳日，只输数字、空框退格回上一框、粘贴完整日期自动拆框、日历点选/×清除照旧、年月日没填完整点应用会提示并聚焦缺的框；去掉筛选框底部「应用筛选」按钮（词典条目一并删），上面搜索区「应用」取代（各区自己的应用保留），底部只留「清除筛选」；同步 Wiki/README/CHANGELOG 1056，新增 TestDateBoxesAutoJumpNoBottomApply

# Release ledger — 2026.12.31-0817（没搜完标记 + 后台补搜）

原话：主动复核 0134 查出漏，用户 2026-12-31 08:17「就这样，发版」；0134 已发，本批在其上叠加，改版号 2026.12.31-0817 发版

- [x] 修复（resources.go/plugins.go/clientdirect.go/web/index.html）：sourceHit.incomplete 标记关键词页/详情页失败，最终结果带 search_incomplete=[没搜完的源] 进永久缓存（已有资源/卡片标记不丢）；下次打开详情页已有资源先显示、只后台补搜没搜完的源（手机优先、抓不了 NAS 补、25 秒看门狗不变），种子合并旧资源与其他源搜索记录，补完清标记更新缓存；补搜再失败标记保留、2 分钟内不重复重试、轮询不触发补搜；已禁用/删除源不补搜；批量/自动获取低频不变（只写标记）；403/429 仍不写缓存照旧延后；前端汇总框显示「⚠ X 没搜完」
- [x] 同步 Wiki 资源章、README 简介、CHANGELOG 2026.12.31-0817 条目；版号改 2026.12.31-0817 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0134 残留（台账/CHANGELOG 历史除外）；新增 TestIncompleteSearchMarkedAndCompleted，旧版号断言同步
- [ ] NAS/手机实机待验证：没搜完标记显示、下次打开只补搜失败源且已有资源先显示、补完清标记、补搜失败不反复打源

# Release ledger — 2026.12.31-0134（双击导航栏空白处快速回顶部 + 加载动画更好看）

原话：「加一个双击导航栏空白处可以快速到达顶部。」（2026-12-31 01:32，附详情页手机截图，红圈标导航栏一带）；0126 已发，本批在其上叠加，本地版号 2026.12.31-0132，改版号 2026.12.31-0134 发版

- [x] 改动（web/index.html）：导航栏 click 监听手动识别双击/双点（450ms 内、两次落点相距 ≤48px，手机双点不依赖浏览器 dblclick），命中空白处（header 本身、间隔区、工具/标签容器空隙）平滑滚回顶部并显示导航栏；logo（.brandrow）、菜单/标签链接、工具按钮、输入控件、侧栏分组文字不触发，手机全屏菜单打开时不触发（不滚动锁定的底页）；header 加 touch-action:manipulation 去掉手机双点缩放延迟；prefers-reduced-motion 时直接跳顶不平滑滚动
- [x] 同步 Wiki 浏览章、README 简介、CHANGELOG 0134 条目；版号改 2026.12.31-0134 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0126 残留（台账/CHANGELOG 历史除外）；新增 TestNavBlankDoubleTapTop，旧版号断言同步
- [x] 追加「加载动画好看，发预览。」（2026-12-31 01:33）：顶部进度条改粉色流光渐变+发光（tpsprogshine），.loadspin 改居中双环 conic 渐变转圈（mask 镂空、drop-shadow 发光）+ 呼吸三点（tpsdots），骨架卡片 .skel 加边框与扫光层（tpsskelshine）；prefers-reduced-motion 时流光/三点/扫光停、转圈放慢；同步 Wiki/README/CHANGELOG 0134 条目，新增 TestLoadingAnimationPretty；预览图 ~/workspace/tps-loading-preview.png 发用户确认
- [ ] NAS/手机实机待验证：页面中间双击/双点导航空白快速回顶、加载动画（流光进度条/双环转圈/骨架扫光，昼夜各主题）、点 logo/菜单/工具按钮不误触发、全屏菜单空白不滚底页、桌面顶栏与侧栏空白双击回顶

# Release ledger — 2026.12.31-0126（资源搜索加速三步 + 插件拖动排序 + 资源说明精简加用时 + 分享标题自动格式）

原话：「有没有办法加速这个搜索？」（2026-12-31 01:09，附详情页「搜索中…」截图）；先汇报三步方案（详情页并发+跨词去重 / 先出结果后台补齐 / 慢源 25 秒不拖全局+手机哪个插件先完先显示），用户 01:12「好，都弄。」；追加「插件拖动排序，手机可拖。」（01:14）、「资源说明删叉段，框段美化加用时。」（01:18）、「分享标题自动格式，发预览。」（01:21）、「资源信息预览也发。」（01:21）；0107 已发，本批在其上叠加，本地版号 2026.12.31-0120，改版号 2026.12.31-0126 发版

- [x] 第一步 详情页并发+去重（plugins.go）：单部手动搜索详情页 4 并发（同站封顶）、跨关键词详情链接去重只抓一次，403/429 立刻停该源剩余详情页（已在飞的完成并合并后报停）；批量搜索/自动获取保持串行低频、每词独立（TestManualSearchFastDetailConcurrencyDedupe 实测并发≥3、6 详情页各抓 1 次、旧路径各抓 2 次）
- [x] 第二步 先出结果后台补齐（resources.go manualSearchRun + plugins.go onProgress）：每关键词完成即报进度（精确模板先搜），搜到匹配资源立刻先显示，其余关键词/源在 NAS 后台继续搜完、页面轮询自动更新，全部完成才写永久缓存+写汇总日志（部分结果不缓存）；已有上传/导入资源先显示；批量下载仍等完整结果选最佳
- [x] 第三步 慢源不拖全局：单部搜索最多等 25 秒（manualSearchBudget）先返回已搜到的、后台继续；手机端改按插件并行流水线（共享 8 并发抓取上限），哪个插件先抓完先回 NAS 先显示（clientdirect.go 单插件提交/详情阶段回快照），手机抓不了的源改 NAS 后台补搜，25 秒还没交的插件 NAS 接管（迟到手机结果忽略不重复搜）；轮询 GET 只读快照不重复启动搜索
- [x] 插件拖动排序（plugins.go/main.go/web/index.html）：plugins 表加 sort_order 列（老库自动补列不用清库，新插件排最后、覆盖更新保留原位），listPlugins 按 sort_order 返回（搜索记录分组/批量源顺序/自动获取列表都按此序），POST /api/plugins/reorder 校验须为当前全集才保存；设置页插件行加 ⠿ 手柄，Pointer Events 拖动（touch-action:none，手机按住手柄拖不滚页面，拖到边缘自动滚，取消恢复原序），松开自动保存、失败刷新恢复（TestPluginDragSort）
- [x] 资源说明精简（web/index.html/resources.go）：删详情页资源卡长说明段，汇总改 .ressummary 小框条（共/匹配/不匹配/已解包/解包中/解包失败/后台继续搜源名），新增 search_elapsed_ms 显示搜索用时（部分快照为已用时、完成为总用时，缓存不显示）
- [x] 分享标题自动格式（web/index.html shareAutoTitle/refreshShareTitle）：打开分享按「片商.YY.MM.DD 片名」生成（片商去空格、与日期点号连写，如 DirtyMasseur.21.01.31 Hands All Over Her；用户 01:24 纠正点号格式），选分辨率/来源/字幕自动补 [1080p] [WEB-DL] [简中内嵌] 等尾标；手动改过不再覆盖，「自动格式」按钮可重新生成；预览图分享标题+资源信息两张发用户确认
- [x] 同步 Wiki 资源/客户端网络/插件章、README 简介+功能、CHANGELOG 0126 条目；版号改 2026.12.31-0126 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0107 残留（台账/CHANGELOG 历史除外）；新增 TestManualSearchFastDetailConcurrencyDedupe/TestManualSearchPartialAndBudget/TestPluginDragSort，旧断言同步单插件流水线文案
- [ ] NAS/手机实机待验证：详情页搜到先显示、其余源后台补齐自动更新、慢源 25 秒先返回、手机哪个插件先完先显示、失败源 NAS 补搜、插件手柄手机拖动排序松开保存且靠前先搜、批量/自动获取限速不变、分享标题自动生成与手动覆盖、资源信息小框与用时

# Release ledger — 2026.12.31-0107（页面中间点菜单直接打开）

原话：「在页面中间点击右上角三条杠的时候要滑倒最上面才行。这个修一下。」（2026-12-31 01:05，附手机录屏：在详情页中间上滑露出导航栏后点三条杠，菜单没打开、导航栏反而隐藏；滑到最上面点才打开）；0101 已发，本批在其上叠加，本地版号 2026.12.31-0105，改版号 2026.12.31-0107 发版

- [x] 修复（web/index.html）：setNavMenu 打开时先记下当前滚动位置、去掉 nav-hidden 隐藏状态，把页面 scroll-lock 在原地（body fixed + top 负偏移、html.nav-locked overflow hidden），菜单 header 样式末尾覆盖块固定 inset:0 全屏、z-index 300、transform/transition 清除，任何位置点三条杠都直接全屏打开；关闭时解除锁定并 scrollTo 恢复打开前的确切位置、重置导航滚动锚点，不跳走也不误隐藏
- [x] 防误关：toggleNavMenu 350ms 内重复触发只算一次（防一次点按被重复派发成打开+关闭）；resize 只在宽度从 ≤900 跨到 >900 时关菜单，手机浏览器工具栏伸缩引起的高度 resize 不再关菜单
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 0107 条目；版号改 2026.12.31-0107 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0101 残留（台账/CHANGELOG 历史除外）；新增 TestNavMenuOpensMidPage，旧版号断言同步
- [x] 追加「主题面板下移不变形」（2026-12-31 01:07）：主题面板 top 64→72px 下移不贴顶栏、宽度 min(340px,100dvw-32px) 不拉伸；触屏全局按钮 min-height:40px 把 34px 主题色圆点拉成高椭圆，现圆点 flex:none+min-width/min-height:34px+aspect-ratio:1 正圆；手机菜单打开时面板原 z-index:80 被全屏菜单（300）盖住，现降到底部工具行上方（bottom:76px+安全区、z-index:320）打开；同步 Wiki/README/CHANGELOG 0107 条目，新增 TestThemePanelMovedDownNoDeform，旧菜单测试断言同步防误关/宽度跨界关闭
- [ ] NAS/手机实机待验证：页面中间点三条杠直接全屏打开菜单不用滑回顶部、关闭后回到原位置、顶部点开/关闭不变、菜单里点导航/筛选/日志正常跳转、主题面板下移不贴顶栏且色圆点正圆不变形、手机菜单里点主题面板在底部工具行上方打开

# Release ledger — 2026.12.31-0101（搜索记录点开后不自动折叠）

原话：「点了搜索记录后他会自动折叠，修一下。」（2026-12-31 01:00，附手机截图：详情页资源下方「搜索记录（6 次）」红圈）；0055 已发，本批在其上叠加，本地版号 2026.12.31-0100，改版号 2026.12.31-0101 发版

- [x] 根因：后台解包轮询时 loadRes(silent) 定时重画整个资源区，attemptsHTML 每次按默认状态重建 details（有匹配资源默认折叠），用户刚点开的搜索记录被下一次重画冲回折叠
- [x] 修复（web/index.html）：attemptsOpenState 按场景 slug 记住展开/收起状态；summary 点击时先记下目标状态（防轮询重画抢在 toggle 事件前），details ontoggle 同步实际状态；attemptsHTML(d,slug) 重画时优先用记住的状态，无记录才用默认（无匹配资源默认展开）；手动收起后刷新不重开，换场景恢复默认
- [x] 同步 Wiki 资源章/README 简介/CHANGELOG 0101 条目；版号改 2026.12.31-0101 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0055 残留（台账/CHANGELOG 历史除外）；新增 TestAttemptsRecordStaysOpen，旧版号断言同步
- [ ] NAS/手机实机待验证：点开搜索记录后等后台解包刷新不自动折叠、再点收起后不自动重开、无匹配资源时默认展开、换一部影片恢复默认状态

# Release ledger — 2026.12.31-0055（返回筛选页空页深修）

原话：「从筛选页点击场景进去之后再返回筛选页是空的。还是要再点一下应用筛选才行。这个修一下。」（2026-12-31 00:53）；此前 2305 只抬了 lastPage 防 load 早退，用户实测仍空，本批深修，本地版号 2026.12.31-0053，改版号 2026.12.31-0055 发版

- [x] 根因面（多条都通向空页）：返回只靠按 URL 重构筛选条件拼 listCache key，拼不上就走骨架屏等请求，请求失败/返回空页就把格子清空；浏览器/NAS 永久缓存可能存了「total>0 但 items 空」的毒空页并一直喂空页；load() 对 p>lastPage 直接早退留骨架屏；详情异步加载完不查路由，返回后仍可能盖掉列表；bfcache 冻结的空场景页只刷标记不重建
- [x] 修复（web/index.html）：点进场景时 snapshotScenesReturn 按确切 URL 存列表快照（items/页码/总数/滚动位置），返回 scenesPage 按 URL 精确命中秒显、后台 silent 刷新，快照渲染异常落到真实 load；load() 去掉 p>lastPage 早退（抬 lastPage 继续加载）；返回空页但 total>0 判定毒缓存，删浏览器缓存并 force 重拉最多 2 次，仍失败保留快照不清空并后台重试；请求失败时有快照/已显示卡片不清空、自动重试一次；cachedList 不存不读毒空页（favourite/collected 本地过滤空页除外）；detailPage 加载完查路由，返回后不渲染详情；pageshow bfcache 空场景页重建
- [x] 修复（scenecache.go）：sceneListPoisoned 守卫，NAS 永久缓存不存、不读 total>0 的空页（旧毒缓存自动作废重拉上游）
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 0055 条目；版号改 2026.12.31-0055 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0048 残留（台账/CHANGELOG 历史除外）；新增 TestReturnToFilterListNotEmpty，TestReturnToListPage 守卫断言同步，旧版号断言同步
- [x] 追加「菜单图标位移、底部图标变形修复」（2026-12-31 00:56）：打开菜单 × 对齐关闭时汉堡按钮位置（top:9.5px，含顶栏 1px 下边框的居中位）、菜单图标固定 20x20、筛选行文字与菜单标签左对齐（padding-left:44px）；底部工具行不换行、不收缩，头像/遮罩/语言/主题按钮 44x44 正圆/正方形（窄屏 40x40、日志/设置只留图标）（此前 46px 最小高度把 40x38 头像按钮拉成 40x46 椭圆、图标按钮成高椭圆，≤360px「设置」还被挤到第二行），图标 flex:none 不被挤压变形；同步 Wiki/README/CHANGELOG 0055 条目
- [ ] NAS/手机实机待验证：筛选后点进场景再返回列表直接显示不用点应用（含第 2 页以后、带标签/演员/片商/日期筛选）、返回后滚动位置、后台刷新失败不清空、详情未加载完就返回不盖列表

# Release ledger — 2026.12.31-0048（不匹配资源暗淡弱化）

原话：「这些不匹配的资源让他看起来不明显一点，弄好给我看看。」（2026-12-31 00:45，附 iPad 截图：不匹配行红框和鲜艳高亮太抢眼）；方向纠正：不是更明显，是更不明显。0044 已推送完成，本批在其上叠加，本地版号 2026.12.31-0045，预览确认后改版号 2026.12.31-0048 发版

- [x] 改动（web/index.html 样式末尾覆盖块）：不匹配整行 opacity .52 + saturate(.35) 暗淡降饱和，1px 普通细边框、无红条无发光、灰色小警告标、文件名改 muted 不加粗；悬停/聚焦恢复到 .84、选中 .92，仍可读可用；匹配行不变；资源汇总、Wiki、插件说明和搜索日志文案同步改「暗淡弱化」
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 0048 条目；版号改 2026.12.31-0048 三处（main.go const+登录页 / web/index.html / docker.yml）；TestMismatchResourceDimmed 断言同步
- [x] 预览图：~/workspace/tps-mismatch2-preview.png（匹配行正常、不匹配行暗淡对比，见汇报）
- [ ] NAS/iPad/手机实机待验证：不匹配行明显变暗不抢眼（昼夜/各主题）、悬停或选中恢复清晰、预览/复制/下载仍可用、匹配行不受影响

# Release ledger — 2026.12.31-0044（长文件名只滚选中的资源）

原话：「只有选中的资源才滚动，没有选中的资源不需要滚动。」（2026-12-31 00:40，看完 0035 滚动视频后）；0035 本地未上传，本批在其上叠加，本地版号 2026.12.31-0040，改版号 2026.12.31-0044 发版

- [x] 改动（web/index.html）：去掉所有可见长名自动滚动（autoMarqueeScan/mqAutoStart/IntersectionObserver 全删）；新增选中状态 mqSelectedMagnet（按磁力记）——点资源行或展开预览选中该资源（.res.mq-selected 高亮边框），只有选中行的资源名 .resname 与解包文件名 .pvname 左右滚动；点选中的资源名再点取消选中停止，选中另一条时上一条停；按钮/链接点击不误选；MutationObserver/窗口尺寸变化只重扫选中行并停掉未选中行的滚动；后台解包轮询重渲染后按磁力恢复选中行继续滚，换场景清选中；场景卡片长标题仍点一下滚动；prefers-reduced-motion 不自动滚
- [x] 同步 Wiki 浏览章/README 简介/CHANGELOG 0044 条目；版号改 2026.12.31-0044 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0035 残留（台账/CHANGELOG 历史除外）；TestLongTitleMarquee 断言同步选中滚动，旧版号断言同步
- [x] 滚动效果视频：真实前端渲染录制（见汇报）
- [ ] NAS/手机实机待验证：未选中资源不滚动、点选后只有该条滚动、展开预览解包长名滚动、再点取消、切换选中上一条停、轮询刷新后选中保留

# Release ledger — 2026.12.31-0035（长文件名自动滚动 + 细框发光更明显）

原话：「还是没有自动滚动。」（2026-12-31 00:35，附手机截图：0027 版展开预览后解包文件长名截断不动、红圈标出）；追加「录滚动视频。」「细框发光更明显。」；0032 本地未上传，本批在其上叠加，本地版号 2026.12.31-0035，未上传

- [x] 根因：长名滚动以前只靠点击触发（toggleMarquee 单动画），展开预览/选中资源不会自动开始，解包文件长名就一直截断
- [x] 修复（web/index.html）：资源名 .resname 与解包文件名 .pvname 可见即自动左右滚动（每元素独立 Web Animations 动画、多个同时滚），IntersectionObserver 停滚出屏幕的、滚回继续，MutationObserver 拾取重渲染/展开预览新出现的长名，后台解包轮询重渲染后自动接着滚；点一下暂停、再点继续；场景卡片长标题仍点一下滚动；prefers-reduced-motion 不自动滚；窗口尺寸变化重新测量
- [x] 细框发光更明显：边框粗细不变（标记 A 1.5px、默认 F 1px），发光改三层（0 0 5/6px 主题色 + 0 0 18/22px focus + 0 0 28/34px accent-shadow）
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0035 条目；版号改 2026.12.31-0035 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0032 残留（台账/CHANGELOG 历史除外）；TestLongTitleMarquee/TestHasResCardRingThinnerSaturated 断言同步，旧版号断言同步
- [x] 滚动效果视频：真实前端渲染录制（见汇报）
- [ ] NAS/手机实机待验证：展开预览解包长名自动滚动、多个资源长名同时滚、点暂停/继续、滚出滚回、细框发光（各主题/昼夜）

# Release ledger — 2026.12.31-0032（有资源卡片细框修复）

原话：「还是没有细框啊。」（2026-12-31 00:32，附手机截图：0027 版有资源卡片带「12条」角标但看不到细框）；0030 本地未上传，本批在其上叠加，本地版号 2026.12.31-0032，未上传

- [x] 根因：细框是卡片外侧 box-shadow 环 + @supports 相对颜色饱和写法，手机浏览器对 var() 相对颜色在计算时判定无效会整条丢弃 box-shadow（覆盖掉基础环），外侧环也可能被相邻卡片盖住
- [x] 修复（web/index.html 样式末尾覆盖块）：去掉相对颜色/@supports，细框改卡片自身实线边框、纯主题色（标记 A 1.5px、默认标记 F 1px），保留外侧发光阴影，贴卡片边缘不被裁剪/盖住
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0032 条目；版号改 2026.12.31-0032 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0030 残留（台账/CHANGELOG 历史除外）；TestHasResCardRingThinnerSaturated 断言同步新边框写法，旧版号断言同步
- [ ] NAS/手机实机待验证：有资源卡片细框一眼可区分、无资源卡片无框（各主题/昼夜、标记 A/F）

# Release ledger — 2026.12.31-0030（按钮文字居中 + 目录下拉框同高不遮挡）

原话：「这个的高度跟其他一样高。还有文字遮挡住了。所有按钮的文字要居中呀。有几个不居中。」（2026-12-31 00:30，附 iPad 多选栏截图：红圈「目录：默认」下拉框比旁边按钮矮、文字被挤压，页码 1 按钮偏高）；0027 已发，本批在其上叠加，本地版号 2026.12.31-0030，未上传

- [x] 根因：目录 select 继承通用 select 的 8px 上下内边距，塞进工具栏调矮后的 28px 高度（border-box）只剩约 10px 内容高，文字被挤压遮挡；触屏 coarse-pointer 规则给 button/pager 按钮 min-height:40px，页码按钮的 .pager .pgnum 特异性高于 .toolbar button 的 28px 覆盖，页码/批量按钮被撑到 40px、比 28px 的目录下拉框高
- [x] 修复（web/index.html 样式末尾覆盖块）：所有 button 改 inline-flex 上下左右居中（align/justify center + text-align:center + line-height:1.2，语言菜单/全选菜单/侧栏筛选等原本左对齐的菜单项由其更高特异性规则保留）；多选栏 #batchbar 按钮/目录 select/输入统一 height/min-height 28px（手机 ≤640px 27px）、上下内边距清零、line-height:1.2，目录 select 左内距 10px、右留 30px 箭头位，文字完整露出；已选计数同高居中；分页按钮/每页条数/页码输入显式 min-height 28px（手机 27px）覆盖触屏 40px，页码不再偏高
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0030 条目；版号改 2026.12.31-0030 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0027 残留（台账/CHANGELOG 历史除外）；新增 TestButtonTextCenteredBatchDirHeight，旧版号断言同步
- [ ] NAS/iPad/手机实机待验证：多选栏目录下拉框与旁边按钮等高、文字不遮挡，页码按钮高度正常，各处按钮文字居中（顶栏/工具栏/分页/详情/设置）

# Release ledger — 2026.12.31-0027（有资源卡片框恢复明显）

原话：「要有框框区分呀。不是让你直接没掉。」（2026-12-31 00:26，针对 0021 有资源卡片框改细后几乎看不见）；0021 已发，本批在其上叠加，本地版号 2026.12.31-0026，改版号 2026.12.31-0027 发版

- [x] 有资源卡片框恢复明显（web/index.html 样式末尾覆盖块）：标记 A 环 1.5px→2px、默认标记 F 环 1px→1.5px（仍细于最初 3px/2px），环色保持饱和度提升的主题色；基础规则先用主题色实环，饱和色相对颜色写法移入 @supports，老浏览器不支持时显示主题色边框、不会因整条 box-shadow 失效而没框
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0027 条目；版号改 2026.12.31-0027 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0021 残留（台账/CHANGELOG 历史除外）；TestHasResCardRingThinnerSaturated 断言同步新环宽与兜底，旧版号断言同步
- [ ] NAS/手机实机待验证：有资源卡片边框一眼可区分、无资源卡片无框（各主题/昼夜、标记 A/F）

# Release ledger — 2026.12.31-0021（按钮高度：应用同左 + 工具栏按钮调矮 + 有资源卡片框更细更高饱和）

原话：「应用按钮的高度跟左边的一致。还有图二按钮高度调矮一点。还能再解决一点空间，这样美观一点。」（2026-12-31 00:19，附 iPad 筛选框截图：应用按钮比左边下拉框高；手机工具栏截图：按钮偏高占空间）；0015 本地未上传，本批在其上叠加，本地版号 0019 改 0021 发版

- [x] 应用同左（web/index.html 样式末尾覆盖块）：筛选框输入框/下拉框与 .applybtn 统一 height/min-height 38px，应用按钮 padding 改 0 20px 并居中，覆盖触屏 button min-height:40px 把应用撑高的旧规则；性别复选框不套高度
- [x] 工具栏按钮调矮：多选/排序/刷新/卡片切换/分页页码/每页条数/页码输入/Go 及展开的批量栏控件统一 28px（手机 ≤640px 27px、卡片切换 26px），覆盖触屏 40px 最小高度；工具栏内边距 6px→5px、第二行上距/上内距 6px→5px、条数/拉取时间字号微收，两行更省空间；底部翻页条同高
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0021 条目；版号改 2026.12.31-0021 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0015 残留（台账/CHANGELOG 历史除外）；新增 TestButtonHeightsCompact，旧版号断言同步
- [x] 有资源卡片框更细更高饱和（追加原话「有资源卡片框更细更高饱和。」2026-12-31 00:20）：标记 A 环 3px→1.5px、默认标记 F 环 2px→1px，环色改饱和度提升的主题色 hsl(from var(--accent) h min(100%,s*1.45) l*.92)，辉光收小；Wiki/README/CHANGELOG 同步，新增 TestHasResCardRingThinnerSaturated
- [ ] NAS/iPad/手机实机待验证：筛选应用与左边下拉框等高对齐、工具栏两行变矮不挤压、分页一行不换行、多选展开批量栏高度、有资源卡片细框饱和色（各主题/昼夜）

# Release ledger — 2026.12.31-0015（筛选框平板适应）

原话：「筛选框适应一下。弄好了视频给我看看效果」（2026-12-31 00:15，附 iPad 实拍视频：顶栏换两行、筛选框过宽挤压卡片）；本地版号 2026.12.31-0015，未上传

- [x] 平板筛选适应（web/index.html 样式末尾覆盖块）：901–1200px 顶栏一行不换行（导航收紧、工具按钮只留图标、字标 30px），筛选框 248px、卡片最小宽 185px；641–900px 平板竖屏筛选框左侧 242px 粘性列（top:76px、独立滚动），不再整宽块推卡片；手机 ≤640px 与电脑 >1200px 不变
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0015 条目；版号改 2026.12.31-0015 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0004 残留（台账/CHANGELOG 历史除外）；新增 TestTabletFilterAdaptation
- [x] 导航显隐联动筛选框（追加原话「导航出现不挡筛选框，隐藏时无留白。」2026-12-31 00:17）：筛选框 sticky 偏移随导航状态过渡，出现时 top:76px 在导航下方不被挡，隐藏时 top:12px 滑到顶部无留白，max-height 同步
- [ ] 效果视频 ~/workspace/tps-filter.mp4；NAS/iPad 实机待验证：顶栏一行、筛选框不挤卡片、竖屏左侧列滚动

# Release ledger — 2026.12.31-0004（顶部进度条 + 加载动画）

追加：「暂停发版，加顶部进度条+加载动画。」（2026-12-31 00:02）；注意暂停指令到达时 0001 已推送 main（commit 4f94f3a）且 GHCR latest 已更新（digest eaa80240…），无法撤回，Release 页面待父级补发；本批在其上叠加，本地版号 2026.12.31-0002 改 2026.12.31-0004 发版

- [x] 顶部进度条（web/index.html）：屏幕最顶 3px 粉色渐变条（#ed207b→主题 accent，带辉光），前台请求驱动——api() 与手机直连 tpdbFetch() 计数，120ms 延迟显示（缓存秒显不闪）、缓动爬到 90%、完成走满 100% 后淡出；后台轮询（批量搜索/自动获取进度、预览 job、资源标记/计数、筛选联想、日志）按 URL 排除，空闲预备/预取用 _progSuppress 抑制，都不触发
- [x] 加载动画：.loadspin 转圈（粉色弧）+「加载中…」，详情页/演员页/设置页占位和首屏初始占位都用它；列表骨架屏闪光照旧；prefers-reduced-motion 时转圈放慢、进度条只淡入淡出
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0004 条目；版号改 2026.12.31-0004 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 0001 残留（台账/CHANGELOG 历史除外）；新增 TestTopProgressLoading
- [ ] push-files 上传 main + 确认 Actions；NAS/手机实机待验证：切页/翻页/筛选/详情进度条走动与走满消失、后台轮询不闪、缓存秒显不闪、转圈动画

# Release ledger — 2026.12.31-0001（头部同 TPDB）

追加：「暂停发版，头部同TPDB。」（2026-12-31 00:00）；注意暂停指令到达时 2358 已推送 main（commit f925ea0）且 GHCR latest 已更新（digest af605f18…），无法撤回，Release 页面待父级补发；本批在其上叠加、本地版号 2026.12.31-0000，改版号 2026.12.31-0001 发版

- [x] 头部同 TPDB（web/index.html 样式末尾覆盖块）：顶栏由悬浮圆角玻璃卡改贴顶全宽深蓝实色栏（#071124、top:0/margin:0/圆角0/无阴影无毛玻璃/底边细线、高度64px、内边距8/16），节日花环细条在顶栏隐藏；电脑顶部导航与手机两种导航模式都生效，电脑侧边栏不变；手机菜单打开背景同深蓝、内边距10/16、× top:10/right:16 与关闭状态对齐原地展开
- [x] 同步 Wiki 浏览章/README 顶部简介/CHANGELOG 0001 条目；版号改 2026.12.31-0001 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2358 残留（台账/CHANGELOG 历史除外）；TestMobileHamburgerNav 加头部断言
- [x] push-files 上传 main（commit 4f94f3a，6 文件，docker.yml 跳过）+ Actions 完成、GHCR latest 已更新（digest eaa80240…）；Release 页面待父级补发；NAS/手机实机待验证：头部贴顶全宽深蓝、菜单开合 logo 与 × 不跳位、滚动隐藏、电脑顶栏/侧栏

# Release ledger — 2026.12.30-2358（菜单原地展开 logo 不动 + 点 logo 回首页）

追加：「logo 和打叉的位置不对应。」（2026-12-30 23:55，附 2348 详情页与打开菜单两张截图）+「菜单原地展开，logo不动。」（23:55）+「点logo回首页。」（23:56）；2348 已发，本批在其上叠加，版号改 2026.12.30-2358 发版

- [x] 根因：关闭状态顶栏 margin/top 8px、高 64px、内边距 8/14，节日花环只是 22px 细条贴上沿叠在品牌后面；打开全屏菜单却 padding 20/22、节日时 padding-top 56px 预留一排花环，字标和 × 一起往下跳约 39px，位置对不上。修复（web/index.html 样式表末尾覆盖块）：打开菜单 padding 改 17.2px 23px、节日 padding-top 同为 17.2px（花环两种状态都贴上沿不占行）、× 按钮 top:18px;right:23px，与关闭状态坐标完全一致，点汉堡只有图标变 ×、背景铺满，logo 和按钮原地不动（两种导航模式、横屏矮屏都生效，横屏旧 padding-top:12px 一并覆盖回 17.2px）
- [x] 点 logo 回首页：品牌行（字标+版本号，侧栏折叠时方形图标）加 onclick navTo('/scenes') + title「回首页」+ cursor:pointer；navTo 先关菜单再跳转，菜单打开时点 logo 先关菜单回场景页，电脑顶栏/侧边栏同样可点
- [x] 同步 Wiki 浏览章（菜单原地展开、打开时字标和右上角按钮位置不动、点左上角字标回首页）/README 顶部简介/CHANGELOG 2358 条目；版本号改 2026.12.30-2358 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2348 残留（台账/CHANGELOG 历史除外）；TestMobileHamburgerNav 加原地展开坐标与点 logo 回首页断言，旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过、前端 2 个 script 块 node --check 通过；真实前端无头渲染量坐标 412×915 / 390×844 / 844×390：关闭与打开两状态品牌左上角同为 (23,17.2)、汉堡/× 按钮同位置同尺寸（412 宽时 x=345,y=18,44×44），节日花环开/关不影响；NAS/手机实机待验证：点汉堡 logo 与 × 不跳位、点 logo 回场景页（菜单打开时也回）、电脑版点 logo 回首页

# Release ledger — 2026.12.30-2348（THEPornS 字标落地，透明底）

追加：「设计一个跟这个图左上角一样的图标。」（2026-12-30 23:34，TPDB 详情页截图）+「配色也用这个配色。」（23:34）+「你直接照抄吧。就用THEPornS」（23:36，附 TPDB 字标大图）+「把最后DB改成S就行。」（23:38，附白底 THEPornDB 字标图）+「字体跟它一样啊。这个一看就不一样。」（23:39）+「用这个，记得改成透明底。」（23:46，附黑底 THEPornS 字标图 1952×528）；2333 本地未上传，本批在其上叠加，版号改 2026.12.30-2348，不上传

- [x] 透明底字标 assets/wordmark.png（900×269，约 50KB）：用用户图抠底——从四边洪泛填充黑底改透明，P 内黑色剪影被粉色字母包围、不与外底连通，保持不透明黑色（浅色栏上也看得见）；边缘像素按粉色覆盖率算 alpha 且颜色强制为字标粉 #ED207B，深/浅/棕底合成目检无黑边毛边；字母内 JPEG 噪点压平为纯粉、剪影压平纯黑减小体积；四角 alpha=0
- [x] 落地位置：顶栏左上角品牌（方形图标+「TPS」文字 → THEPornS 字标，版本号仍在字标下；手机全屏菜单、电脑顶栏/侧边栏同一处）、登录页（方形图标+标题 → 字标）、README 顶部大图；方形 logo.png 保留作 favicon/容器图标/面板探测（小尺寸宽字标看不清），侧边栏折叠窄栏仍显示方形图标（.brandicon，仅折叠时显示，≤900px 回顶栏时隐藏）；节日小装饰 logodeco 改挂字标右上 S 处
- [x] 路由：main.go embed wordmarkPNG，/wordmark.png 及 /assets/、/static/、/public/ 别名免登录（同图标路由，带跨域头/ETag）；字标 CSS 块放样式表最后，覆盖旧方形 logo 36px/32px !important 尺寸规则防压扁（顶栏高 34px、侧栏 32px、手机 32px、≤380px 29px，宽按比例约 114px，64px 顶栏内字标+版本号不溢出）
- [x] 同步 Wiki 浏览章（左上角品牌是粉色 THEPornS 字标、透明底，登录页也是）/README 顶部简介+图标说明/CHANGELOG 2348 条目；版本号改 2026.12.30-2348 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2333 残留（台账/CHANGELOG 历史除外）；新增 TestWordmarkBrand（PNG 宽幅/四角透明/粉字+黑剪影像素量/四路由免登录/登录页与顶栏引用/折叠方图/CSS 顺序/Wiki/README/CHANGELOG），旧版号断言同步
- [x] 测试：前端 2 个 script 块 node --check 通过；静态核对全过（顶栏/登录字标引用、旧 TPS 文字 logo 已删、CSS 顺序、Wiki/README/CHANGELOG、版号三处 2348、代码无 2333 残留）；透明底深/浅/棕底合成目检无黑边、剪影不透明；真实前端渲染 390/1280 顶栏与登录页截图目检字标+版本号不溢出、无黑底块（本地静态服务无 API，列表 404 与字标无关）；本机无 Go 工具链未跑 gofmt/go vet/go test/go build（新增 TestWordmarkBrand 待 CI/有工具链时跑）；不上传；NAS/手机实机待验证：顶栏/菜单/侧栏/登录页字标大小与透明底（各主题栏底色上无黑块）、折叠侧栏方图、节日装饰位置

# Release ledger — 2026.12.30-2333（手机菜单打开效果同 TPDB）

追加：「导航栏打开效果要跟视频1（tpdb）一样。」（2026-12-30 23:33，两段视频：视频1=TPDB 点汉堡立刻全屏实色菜单、点 × 立刻回页面；视频2=TPS 菜单约 0.2 秒透明淡入、底下详情页透出来）；2328 本地未上传，本批在其上叠加，版号改 2026.12.30-2333，不上传

- [x] 根因：手机菜单打开带 `animation:navMenuIn .22s ease`（opacity 0→1 + translateY(-10px)→0），淡入期间菜单半透明，底下页面透出；TPDB 视频逐帧看是点开即全屏实色、无淡入无滑动。修复（web/index.html）：删 navMenuIn 动画与 keyframes、删对应的 reduced-motion 覆盖行；全屏菜单最终覆盖规则加 `animation:none;transition:none`，顶栏滚动隐藏的 transform 过渡也不参与菜单开合，点开立刻全屏实色显示、点 × 立刻关闭（两种导航模式都生效）
- [x] 同步 Wiki 浏览章（点开立刻全屏显示、不淡入不滑动、点 × 立刻关闭）/README 顶部简介/CHANGELOG 2333 条目；版本号改 2026.12.30-2333 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2328 残留（台账/CHANGELOG 历史除外）；TestMobileHamburgerNav 加即时打开断言并禁 navMenuIn 残留，旧版号断言同步
- [x] 前端 2 个 script 块 node --check 通过；静态核对 web/index.html 无 navMenuIn 残留、全屏菜单规则含 animation:none;transition:none、版号三处 2333；本机无 Go 工具链未跑 gofmt/go vet/go test/go build（本批为 CSS+文案+版号+测试断言）；不上传；NAS/手机实机待验证：点汉堡立刻全屏实色菜单不透底、点 × 立刻关闭、滚动隐藏导航不受影响

# Release ledger — 2026.12.30-2328（工具栏两行落地+箭头统一+页字不挡）

追加：「把红色框放在一行，绿色的放在一行。弄好预览图给我看看。让他看起来美观柔和。」（2026-12-30 23:21，iPhone 截图红框=多选/拉取时间/刷新/条数/卡片/排序，绿框=分页/每页/页码/Go）+「字体大小和间距就按照这个来。」（23:23，TPDB 手机菜单截图）+预览图确认后「所有箭头统一下。还有页字被挡住了。」（23:28，预览图红圈排序箭头与 25/页 箭头压住「页」字）+「工具栏框更窄。」（23:29）；2320 已发，本批在其上叠加，版号改 2026.12.30-2328，不上传

- [x] 工具栏两行落地（web/index.html）：场景/浏览（表演者/表演者网站/网站/标签）/演员影片三处列表统一 .toolbar 紧凑玻璃框（18px 圆角、发丝边框、淡分隔线，框收窄：内边距 6/8、行距 6、按钮收小）；红行=多选+条数/拉取时间上下两小行（条数改紧凑「1–25 · 共 10,000 条」，拉取时间只留「拉取于 …」，首条创建于移悬停提示）+卡片/表格切换+排序+圆形 ↻ 刷新图标按钮（带刷新提示）；绿行=整行分页（页码+每页条数+页码输入+Go 一行不换行）；多选展开的批量栏在红行内整行换到下一排，不挤红行；底部翻页条同款收紧（手机隐藏重复条数只留分页一行）
- [x] 手机分页收少保证绿行一行：pageWindow ≤640px 紧凑窗口（第一页 1–5 … 末页、中间 1 … 当前±1 … 末页、末页 1 … 末5页），电脑仍 TPDB 1–7 窗口；手机分页按钮/每页/跳页/Go 尺寸收紧（≤380px 再收一档）
- [x] 所有箭头统一：排序/全选本页/语言按钮改同一种 14px 线性 chevron SVG（删 ⌄/▾ 字形箭头，Sort 文案翻译同步）；全部原生 select（每页条数、筛选、设置、数据库等）appearance:none + 同路径 chevron 背景图 + 右侧留白，文字不被箭头覆盖——「25 / 页」的「页」字完整露出（每页框加宽到 61px、箭头位留 20px）；数据库表头排序箭头、目录树展开箭头也换同族 chevron（上/下/右旋转）
- [x] 手机菜单字号间距同 TPDB：菜单项 16px/24px 行高、内边距 8/12、项间距 4px、圆角 8px，筛选行同规格（覆盖 2320 的 10/12 内边距与 15px 筛选字）
- [x] 追加「菜单全屏无圆角全填充。」（2026-12-30 23:32）：打开的手机菜单 width:100dvw;height:100dvh、margin/border/阴影全去、border-radius:0、背景 var(--bar) 实色铺满，header::before 与花环圆角一并清零，两种导航模式都生效
- [x] 同步 Wiki 浏览章（工具栏两行+箭头统一+页字不挡、菜单字号间距同 TPDB）/README 顶部简介/CHANGELOG 2328 条目；版本号改 2026.12.30-2328 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2320 残留（台账/CHANGELOG 历史除外）；新增 TestCompactTwoRowToolbar，旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestCompactTwoRowToolbar，旧 pagerwrap/菜单高度断言同步）、前端 2 个 script 块 node --check 通过；真实 CSS+pagerHTML/sortHTML 渲染量宽 390/360/320/1280 红绿两行与底部条均不溢出（390 工具栏高 90px），页码窗口手机 1–5…400/中间 1…当前±1…400、电脑 1–7…400；菜单打开量得 390×844 铺满、圆角 0、实色背景；不上传；NAS/手机实机待验证：红绿两行不换行、排序/每页箭头样子一致且页字完整、多选展开批量栏、菜单全屏无圆角与字号间距、电脑版工具栏

# Release ledger — 2026.12.30-2320（手机菜单在下面+字太大修复）

追加：用户 2026-12-30 23:20 截图「怎么变成在下面了，而且这个字也太大了吧。」；2314 已发，本批在其上叠加，版号改 2026.12.30-2320，不上传。

- [x] 根因：导航高度批的覆盖规则 `body.nav-open header{height:auto;top:auto}` 取消了全屏菜单 inset:0 的 top，只剩 bottom:0，菜单按内容高度贴在屏幕底部，上半截内容露出。修复：覆盖规则改回 position:fixed;inset:0;top:0;height:100dvh;max-height:100dvh;transform:none，菜单从顶部全屏打开（两种导航模式都生效）
- [x] 菜单字号收小：菜单项 21px→16px、图标 23→20px、内边距 13/14→10/12、筛选 17→15px，横屏菜单 18→16px
- [x] 同步 Wiki 浏览章（菜单从顶部全屏打开、正常字号）/README 顶部简介/CHANGELOG 2320 条目；版本号改 2026.12.30-2320 三处（main.go const+登录页 / web/index.html / docker.yml），TestMobileHamburgerNav 断言同步（16px/顶部全屏）
- [x] 前端 2 个 script 块 node --check 通过、新断言字符串核对通过；本机无 Go 工具链未跑 go test（本批为 CSS+文案+版号）；NAS/手机实机待验证：点菜单从顶部全屏打开、字号正常、× 关闭、底部工具行

# Release ledger — 2026.12.30-2314（排序遮挡+密码错误回登录页）

追加：「暂停发版，加排序遮挡+密码错误回登录页。」（2026-12-30 23:13）；注意暂停指令到达时 2312 已推送 main 且 GHCR latest 已更新（digest 64b412a…），无法撤回；本批在其上叠加、本地版号改 2026.12.30-2314，用户确认后发版 2314。

- [x] 排序遮挡（web/index.html）：.showing 毛玻璃 backdrop-filter 形成层叠上下文且无 z-index，后面的卡片（同样毛玻璃）整层盖住伸出条外的排序菜单。修复：.showing position:relative;z-index:20（卡片上方、顶栏 z30 下方，滚动不盖导航），.sortwrap z-index:20（演员页 Scenes 排序菜单同样压过下方卡片）
- [x] 密码错误回登录页（main.go）：登录失败以前只回 401 纯文字「密码错误」；改回完整登录页，密码框上方红字「密码错误，请重新输入」（loginerr 默认 hidden，失败时去掉 hidden），密码框 autofocus，Content-Type/Cache-Control 与未登录页一致，日志改记已回登录页
- [x] 同步 Wiki 浏览章（排序菜单不遮挡+密码错误回登录页）/README 顶部简介/CHANGELOG 2314 条目（2312 自适应条目恢复原号）；版本号改 2026.12.30-2314 三处（main.go const+登录页 / web/index.html / docker.yml），新增 TestSortMenuNotOccludedAndLoginErrorReturns
- [x] 用户确认发版 2026.12.30-2314；NAS/手机实机待验证：场景页/演员页排序菜单完整显示可点、滚动时排序条不盖顶栏、密码输错回登录页提示并可直接重输

# Release ledger — 2026.12.30-2312（UI 自适应各设备）

追加：「暂停发版，加UI自适应各设备。」（2026-12-30 23:07）；注意暂停指令到达时 2305 已推送 main 且 GHCR latest 已更新（digest 0501cf1…），无法撤回；本批在其上叠加、本地版号改 2026.12.30-2312，用户确认后发版。

- [x] UI 自适应（web/index.html 样式末尾覆盖块 + viewport-fit=cover）：流式排版按实际宽度——卡片网格 auto-fill 按最小卡宽流动列数（筛选展开 220/收起 200，超宽屏 240/220、≤1200px 205/190、平板 190/180、横屏 170/160），页面边距/间距 clamp() 随宽度缩放，main 最大 1720（超宽 1880），筛选栏 clamp(260,22vw,320)；≤900px 平板/折叠屏内屏设置标签 auto-fit、相似网格流动；≤640px 大手机两列+输入框 16px 防 iOS 聚焦放大；≤380px 小手机/折叠外屏藏版本号、卡片字号收小；≤320px 单列；横屏矮屏（max-height:500）导航/菜单紧凑；刘海屏 safe-area 四边留边、弹窗/目录选择/主题面板按 dvh 限高可滚；触屏 pointer:coarse 按钮≥40px、hover 位移关闭
- [x] 同步 Wiki 浏览章（界面按设备宽度自适应）/README 顶部简介/CHANGELOG 2312 条目；版本号改 2026.12.30-2312 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2305 残留（台账/CHANGELOG 历史除外）；新增 TestResponsiveAllDevices
- [x] 用户确认发版 2026.12.30-2312；NAS/各设备实机待验证：小屏手机/折叠屏/平板竖横屏/桌面/超宽屏列数边距、刘海安全区、横屏菜单、触屏按钮

# Release ledger — 2026.12.30-2313（手机汉堡菜单+导航高度同 TPDB+滚动隐藏）

追加：「导航栏能不能改成这样的。」（2026-12-30 22:44，附 TPDB 手机截图：顶栏只留 Logo + 右上角汉堡按钮，点开全屏竖排菜单、右上角 × 关闭、底部一排图标）；2240 已发，本批在其上叠加，版号改 2026.12.30-2301，预览确认后发版 2301

- [x] 手机汉堡菜单（web/index.html 样式末尾 @media(max-width:900px) 覆盖块，两种导航模式都生效）：顶栏只留品牌行 + 右上角汉堡按钮（46px 圆角方钮），菜单/工具/筛选/头像行全部收起，顶栏从两三排变一排（节日花环留白保留）；点汉堡打开全屏菜单（header position:fixed inset:0、z-index 45 在日志弹窗/主题面板/语言菜单之下）：品牌+× 在顶部，场景/表演者/表演者网站/网站/标签/Wiki 竖排大字（21px、图标+文字、当前页主题渐变胶囊高亮），Filters 筛选一行在菜单下（详情页等无筛选的页面仍不显示），头像/遮罩/语言国旗/主题/日志/设置一排钉在底部（带分隔线，日志/设置带文字）；打开时 body 锁滚动，点菜单项/筛选/日志自动关菜单，点 ×/Esc/窗口拉宽到桌面也关；语言菜单从底部工具行打开时改为向上弹出不溢出屏幕；桌面顶部/侧边导航不变
- [x] 同步 Wiki（浏览与筛选章首条加手机汉堡菜单说明）/README（顶部简介）/CHANGELOG 2301 条目；版本号改 2026.12.30-2301 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2240 残留（台账/CHANGELOG 历史除外）；新增 TestMobileHamburgerNav，TestMobileResponsiveFrontend 旧横滚导航断言同步
- [x] 追加「返回列表空，要点应用筛选才显示，修。」：根因是 lastPage/blast/plast 初始值 1，load/loadBrowse/loadPerfScenes 开头 `p>lastPage&&p>1` 直接 return——新打开/浏览器恢复详情后返回第 2 页以后（或缓存 key 对不上走普通加载时）初始加载被吞，网格一直空/骨架；应用筛选固定 load(1) 不受守卫拦，所以点它才显示。修复：scenesPage/browsePage/performerPage 进页先把 lastPage/blast/plast 抬到目标页（缓存分支同样取 max），翻页越界守卫保留；Wiki 浏览章+CHANGELOG 2244 同步，新增 TestReturnToListPage 断言
- [x] 追加「导航胶囊裁切阴影修」「场景按钮阴影去掉」：导航选中胶囊（场景等当前页按钮）的外发光阴影在顶栏/侧栏/手机菜单五处样式里全部去掉（只留内侧高光线），阴影不再被导航容器上下裁切；设置页胶囊阴影未动
- [x] 追加「详情黑条跟TPDB一样窄、圆角」：详情封面下黑条（.dblack）内边距 10/14→6/10、按钮 8/14→5/10 字号 13、片商日期字号 13，整条变窄；封面图上两角、黑条下两角圆角连成一张卡（后统一 8px），下面的标题卡改全圆角并留间距
- [x] 追加「详情左右边距改窄同TPDB」「圆角同TPDB」：手机详情页 main 左右边距收窄到 4px（main:has(.detail)，只影响详情页、列表页不变），封面/黑条/标题卡圆角统一 8px（TPDB 同款小圆角）
- [x] 追加「导航栏的高度也和tpdb的一致。然后不管在哪个页面往下滚动的时候就隐藏导航栏，要显示导航栏的时候就往上滚动就能显示，不用滑到最上面。」（2026-12-30 23:03，附 TPDB 详情页截图红圈顶栏高度）：顶栏固定 64px（TPDB 同高）——手机（两种导航模式）header position:sticky top:8px height/min-height:64px padding 8/14、汉堡钮 46→44、logo 38→36；电脑顶部导航 min-height:64px padding 上下 8；节日花环不再预留 42px 一排，改 22px 细条贴顶栏上沿叠在品牌后面（fest padding-top 覆盖回 8px，筛选栏 fest top 同步 108→88）；手机全屏菜单打开时 height:auto 不受 64px 挤压。电脑侧边导航侧栏高度/版式不变
- [x] 滚动隐藏/显示（web/index.html JS）：任何页面下滚 >8px 顶栏 translateY 滑出隐藏（.28s 过渡），上滚 >8px 马上滑回，不用回顶部；锚点记当前方向最远点，长滚后小幅反向滚动也能切换；顶部 80px 内、手机菜单打开、电脑侧栏模式不隐藏；隐藏时顺手关语言/主题弹窗防悬空；切页面（route）、切换导航位置、焦点进顶栏都恢复显示；prefers-reduced-motion 关过渡。同步 Wiki 浏览章首条/README 顶部简介/CHANGELOG（2301 条目改名 2303 并加导航条）；版本号改 2026.12.30-2313 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2301 残留（台账历史除外）；新增 TestNavBarHeightScrollHide
- [x] 测试 gofmt 无输出、go vet/test/build 通过、前端 2 个 script 块 node --check 通过；预览图 ~/workspace/tps-nav-preview.png（关闭/打开两格，真实前端 390×844 渲染）目检通过：关闭只留品牌+汉堡、打开全屏竖排菜单+筛选+底部工具行、头像正常、场景胶囊无外阴影；不上传（等确认）；NAS/手机实机待验证：汉堡开合、菜单项跳转、筛选/日志/设置、语言菜单向上弹、节日花环下不压品牌、桌面版不变、返回第 2 页以后直接显示、详情黑条窄+圆角+左右边距

# Release ledger — 2026.12.30-2240（启动 bug 修复：column scene_id does not exist）

追加：用户 2026-12-30 22:38 截图，拉 2232 重建后 tps 容器日志一直刷 `ERROR: column "scene_id" does not exist (SQLSTATE 42703)`、启动重试循环、页面打不开；2232 已发，本批在其上叠加，版号改 2026.12.30-2240，不上传

- [x] 根因：旧数据库已有同名 scene_cache 表（旧版场景详情缓存留下的，无 scene_id 列）；2232 的 sceneCacheDDL 里 CREATE TABLE IF NOT EXISTS 看到表已存在不建新列，只 ALTER 补了 detail，紧接着 CREATE INDEX scene_cache_scene_id_idx ON scene_cache(scene_id) 报错，initDB 失败，main 启动循环每 3 秒重试、永不监听端口；日志还误报「等待 Postgres 数据库就绪、先检查 tps-postgres 容器/DATABASE_URL」，其实 ping 已成功、是表结构迁移失败
- [x] 修复（scenecache.go）：scene_cache 的 scene_id/data/detail/updated、scene_list_cache 的 filters/page/per_page/data/updated 全部 ALTER TABLE ADD COLUMN IF NOT EXISTS（data 带 DEFAULT '{}'::jsonb，旧表有数据也能补），补列在建索引之前；旧数据保留、不用清库。CREATE TABLE 的 data 同步加 DEFAULT 与补列口径一致
- [x] 启动日志改准（main.go）：ping 成功但 initDB 失败时记「数据库表结构初始化失败（数据库本身已连接，不是没启动）：第 N 次尝试失败…原因：…」，不再误导查容器/地址密码；真连不上仍是原「等待 Postgres 数据库就绪」口径
- [x] 同步 Wiki（浏览与筛选章加「旧数据库的场景缓存表会自动补齐新列，不用清库」）/README（缓存段同句）/CHANGELOG 2240 条目；版本号改 2026.12.30-2240 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2232 残留（台账/CHANGELOG 历史除外）；新增 TestSceneCacheLegacyTableMigration（两表全列补齐断言、补列在索引前、表结构失败日志口径、Wiki/README/CHANGELOG 文案），旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestSceneCacheLegacyTableMigration）、前端 2 个 script 块 node --check 通过；不上传；NAS 实机待拉新版看：旧库直接重建能正常启动（不再刷 scene_id 错误）、场景页秒显与定时拉新日志正常

# Release ledger — 2026.12.30-2232（NAS 场景永久缓存+后台定时拉新）

追加：「场景数据永久缓存吗？」「那一天后缓存过期不是一样打开很慢吗」「那tpdb数据更新怎么办？」「怎么定时拉新？」「那如果是旧的场景更新了呢？」「可以。」（2026-12-30 22:27–22:28，同意 NAS 提前存场景数据、后台定时拉新、旧场景打开后台更新）；2217 已发，本批在其上叠加，版号改 2026.12.30-2232，发版

- [x] NAS 永久缓存：Postgres 新表 scene_list_cache（按筛选+页码+每页条数存列表页）/ scene_cache（按 slug 存详情，detail 标记区分列表版/完整详情、列表版不覆盖完整详情），不过期不清理；降级（warning）结果不写缓存；收藏/已收/资源数/类似场景不存、每次实时查
- [x] 打开先读 NAS：/api/scenes、/api/scene 命中缓存立即返回，过期（列表 2 分钟/详情 10 分钟/列表版详情）后台异步刷新换上（同 key 去重）；未命中才拉 TPDB 并永久存；force 强制拉最新替换；上游失败但有缓存时回缓存不空白。前端场景列表/详情改 NAS 优先、失败改手机直连，手机直连加载的列表/详情 POST /api/scenes/cache 存回 NAS；预备/预取仍手机直连并顺带存 NAS
- [x] 后台定时拉新：cron 默认 */5 * * * *（scene_cache_cron 可改，5 位 cron 口径），启动后按 cronDue 立即补跑一轮；每轮拉最新默认排序 100/页第 1–2 页并派生 25/50 每页条目，再轮换刷新 3 个 30 分钟以上的旧筛选页；日志一行汇总存了几页/轮换几页/缓存总量，失败写明查 NAS 代理与 Key、页面继续读缓存
- [x] 同步 Wiki（浏览与筛选章+客户端网络章）/README（顶部简介+数据来源/缓存/网络段）/CHANGELOG 2232 条目；版本号改 2026.12.30-2232 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2217 残留（台账/CHANGELOG 历史除外）；新增 TestNasScenePermanentCache，旧版号断言同步；数据库预览白名单加 scene_cache/scene_list_cache
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestNasScenePermanentCache，含缓存键等价/分页拆分/cron 5 分钟/接线文案断言）、前端 2 个 script 块 node --check 通过；NAS 实机待拉新版看：重开场景页/翻页/筛选是否秒显、详情秒开后后台更新、5 分钟定时拉新日志、NAS 代理未填时拉新失败日志与手机直连存回

# Release ledger — 2026.12.30-2217（打开和翻页提前备好）

追加：「那你也提前备好。」（2026-12-30 22:15，背景：打开场景页和筛选比直接在 TPDB 慢）+「打开和翻页一起优化。」（22:15）；2210 已发，本批在其上叠加，版号改 2026.12.30-2217，发版

- [x] 根因：2004 的列表缓存只有浏览器内存 2 分钟，关页面重开/隔一会儿筛选仍现等 TPDB；预取只有下一页；client-config 首拉串行等一轮 NAS 往返。TPDB 官网快是因为数据提前备好/缓存命中
- [x] 本地持久缓存+先秒显后刷新（web/index.html）：列表页（场景/浏览/演员影片）落 localStorage tps_list_cache_v1（最多 12 页、约 1.5MB、留一天），启动 hydrateListCache 恢复；cachedList 新鲜（2 分钟内）直接回、过期先回备好的旧页并后台 revalidate，三个 loader（load/loadBrowse/loadPerfScenes）拿到新数据后静默重渲染换上（seq 守卫、失败保留旧页不空白）；force 刷新仍绕过。筛选联想同样落本地（tps_suggest_cache_v1），重复词先秒显旧联想再后台刷新
- [x] 打开预备：启动时 tpdbConfig 与首屏并行拉；route 后空闲 prewarmLists 用手机网络预备场景前两页+表演者/表演者网站/网站/标签第一页（错峰、只跑一次、直连不通不备且成功直连后重试、切回前台重试）；导航标签 hover/触摸 prewarmTab 先备该标签
- [x] 翻页预备：每页加载完 prefetchAround 错峰预备后面 3 页+上一页（场景/演员页连封面，下一页前 16 张）；页码/上一页/下一页按钮 hover/触摸 prefetchPager 先备目标页。全部只走手机网络、直连不通跳过、不占 NAS 上传；代价多用一点手机流量，Wiki/README/CHANGELOG 写明
- [x] 同步 Wiki（浏览与筛选章加速条重写）/README（顶部简介+缓存段）/CHANGELOG 2217 条目；版本号改 2026.12.30-2217 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2210 残留（台账/CHANGELOG 历史除外）；新增 TestPrewarmAndStaleListCache，旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestPrewarmAndStaleListCache）、前端 2 个 script 块 node --check + JS harness（持久旧页秒显+后台换新、失败保留旧页、force 绕过、落盘、prefetchAround 页码集合）通过；NAS/iPhone 实机待拉新版看：重开 TPS 场景页是否秒显、切标签/翻后面几页是否秒切、筛选重复词联想、手机流量增加是否可接受

# Release ledger — 2026.12.30-2210（iPhone 长文件名滚动修复+顶栏裁切+细线头像/卡片细边框）

追加：「还是不能滚动呀。」（2026-12-30 22:02，iPhone 截图：详情页多条已解包资源展开文件清单，红圈圈住长文件名行 milfy.26.04.15.shay.sights.milf.fashion.mod… 一行省略，点一下不滚动）；2137 已发，本批在其上叠加，版号改 2026.12.30-2210，发版

- [x] 根因：长名滚动动画是 CSS @keyframes mqScroll + var(--mq-x)/var(--mq-dur)，iOS Safari 不执行带 CSS 变量的 @keyframes，动画根本不动（安卓 Chrome 正常）；且 toggleMarquee 只用 inner.scrollWidth 量溢出，Safari 省略号截断时 scrollWidth 可等于 clientWidth，误判放得下直接 return。另后台解包轮询 loadRes 每 1.5 秒整表重渲染，mq-on 类被复制到新 DOM 但动画不续，滚动也会被打断
- [x] 修复（web/index.html）：删 @keyframes/CSS 变量动画，滚动改 JS Web Animations（inner.animate 往返、两端停顿、约 55px/s 封顶 14 秒，无 WAAPI 时 transition 往返兜底，prefers-reduced-motion 改横滑）；marqueeOverflow 按 max-content 自然宽度实测溢出；选中内层 width:max-content；stopMarquee 统一取消动画、同时只滚一个；loadRes 重渲染前记 mqState（磁力+资源名/解包文件名+文本），恢复预览后按磁力找回同一行重启滚动
- [x] 追加顶栏装饰/导航裁切修复（web/index.html 样式末尾）：≤900px 侧栏转顶栏的 padding:9px 14px（折叠 8px 16px）与 body.fest header{padding-top:42px} 同权重靠后/更高权重，把节日花环预留的顶部留白覆盖掉，手机存了侧栏偏好时花环压住品牌+导航行；末尾以更高权重重申所有导航模式 fest padding-top:42px。花环方角溢出顶栏圆角→border-top-*-radius:inherit 裁到圆角内；顶栏光带/描边装饰 header::after z-index:2 盖在导航上→改 z-index:0（子元素 z-index:1）；手机横滚导航 overflow-y:hidden 裁掉选中胶囊辉光→nav.tabs 上下 padding 8/12 + 负 margin 抵消。TestSpeedOptimizations 断言同步
- [x] 追加默认头像改细线人物（assets/default-avatar.svg：去掉实心人像剪影+星点，改描边细线头圆+肩弧 stroke-width 7、橙环 7→4，深色底保留；断言锁定无 fill="#f4f6fb" 实心）+ 卡片边框改细（玻璃卡组 .setcard/.fpanel/.card/.bcard/.dcard/.rescard 等 border 1px→.5px 发丝线，.perfcard 同步 .5px；断言锁定）
- [x] 追加顶栏双层边框改一层细边框（web/index.html）：删 header::after 渐变描边层（原 border 1px + ::after padding:1px mask 渐变环 = 双层）及末尾 z-index 覆盖、reduced-motion 名单同步；glassFloat 动画 50% 的 0 0 0 1px 环去掉；顶栏主边框 1px→.5px 发丝线。断言锁定无 header::after/无 1px 环
- [x] 追加手机端性别图标错位居中修复（web/index.html）：性别符号原是文字字形 ♀/♂/⚧/◐/⚥ 塞进彩色圆圈，手机字体基线/字形度量与桌面不同，符号在圆圈里偏上/偏下错位；改内联 SVG 几何符号（GSYM_SVG：女圆+十字/男圆+箭头/跨性别·双性圆+箭头+十字/非二元半圆，未知保留 ?），.pill .sym svg/.gsym svg 定尺寸 block 居中，.gsym vertical-align 固定 -3px 改 -.22em 随字号对齐。断言同步
- [x] 同步 Wiki（浏览与筛选章长名滚动句）/README（顶部简介+缓存段）/CHANGELOG 2210 条目；版本号改 2026.12.30-2210 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2137 残留（台账/CHANGELOG 历史除外）；TestLongTitleMarquee 断言同步新机制并断言旧 @keyframes/var(--mq-*) 已删
- [x] 测试 gofmt 无输出、go vet/test/build 通过（TestLongTitleMarquee 同步）、前端 2 个 script 块 node --check + JS harness（模拟 Safari 省略号 scrollWidth==clientWidth 时按自然宽度量出溢出、WAAPI 往返动画启动、同时只滚一个、再点停、短名点击穿透）通过；发版 2210；NAS/iPhone 实机待拉新版看：解包文件长名点一下滚动、再点停、解包轮询刷新时不打断

# Release ledger — 2026.12.30-2137（只解包匹配资源）

追加：「只解包匹配的上的资源。」（2026-12-30 21:35）；2115 已发，本批在其上叠加，版号改 2026.12.30-2137，发版

- [x] 口径：匹配 = 界面「匹配 N 条」口径，即 match_status != mismatch（ok/unknown/空/Imported/Uploaded 都算匹配，verifyResource 对上传/导入本就置 ok）；不匹配红色行不自动后台解包，手动点「预览」仍可解包、下载/复制磁链不变
- [x] 排队过滤在唯一入口 prefetchPreviewResourcesPrio（preview.go）：mismatch 直接跳过，搜索新鲜/缓存命中、批量、自动获取、上传、外部导入、数据库缓存导入全覆盖；已排队解包计数（日志/汇总）随之只算匹配的
- [x] enrichResourcesFromPreview：不匹配行不计 unpack_pending/unpack_failed、不挂 UnpackError（有旧失败记录也不显示，页面不再为它们轮询/挂徽标）；已解包过的不匹配仍显示真实体积并计 unpacked
- [x] 旧队列清理：initDB 一次性（settings 标记 unpack_matched_only_purge）删除 preview_backlog 里只在 resource_cache 以 mismatch 出现的 hash（hash 字段或磁链 urn:btih 匹配）；同一 hash 在任一影片非 mismatch、或不在缓存里（如手动预览重试）保留；best-effort，删了几条记日志
- [x] 同步 Wiki（资源与解包章+数据库章导入句）/README（顶部简介+缓存段）/详情页资源汇总文案/CHANGELOG 2137 条目；版本号改 2026.12.30-2137 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2115 残留（台账/CHANGELOG 历史除外）；新增 TestUnpackMatchedOnly（ok/unknown/imported 排队、mismatch 不排队、mismatch-only 零排队、enrich 不计数不挂错误、接线/文案断言）
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestUnpackMatchedOnly）、前端 2 个 script 块 node --check 通过；不上传；NAS 实机待验证：不匹配行无解包徽标/不进队列、匹配照常解包、升级后旧队列清理日志、手动预览不匹配仍可解包

# Release ledger — 2026.12.30-2115（简化解包失败文案）

追加：「简化解包失败，好了给我看。」（2026-12-30 21:13，附截图：多条 ThePirateBay 资源红色徽标铺满没找到 peer/DHT 无回应/HTTPS torrent 缓存失败/qB 等元数据超时整串原因）；2004 已发，本批在其上叠加，用户确认「就这样，发版」、版号改 2026.12.30-2115

- [x] 资源行短提示：新增 unpackErrorShort 把完整失败链归成一句短原因（无人做种/连接中断/获取超时/找种网络连不上/缓存源没有/缓存源无效/qB 连不上/磁力无效，未知短句截到 18 字、再不行写「暂时解不开」）；徽标改「解包失败 · <短原因> · 正在重试」/「解包失败 · <短原因> · 点预览重试」，不再显示已失败次数、最多重试、不用等 5 分钟和整串 unpack_error；完整原因保留在日志，徽标 title 也保留全文供电脑悬停查看。资源汇总行同步简化为「N 条解包失败」
- [x] 同步 Wiki（资源与解包章+常见问题）/README（缓存段）/CHANGELOG 2115 条目；版本号改 2026.12.30-2115 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 2004 残留（台账/CHANGELOG 历史除外）；新增 TestUnpackErrorShortWording，旧长文案断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestUnpackErrorShortWording，旧长文案断言同步）、前端 2 个 script 块 node --check + unpackErrorShort JS harness（截图长链→无人做种、连接中断、获取超时、缓存源没有、qB 连不上、未知长错误→暂时解不开）通过；预览图 ~/workspace/tps-unpack-preview.png 已生成给用户看；发版 2115；NAS 实机待拉新版看

# Release ledger — 2026.12.30-2004（筛选分页慢修复）

追加：「筛选的时候加载太慢。点击下一页的时候切换也很慢。要等很久。」（2026-12-30 19:56）+「把优化前优化后对比给我。」（19:58）；1941 已发，本批在其上叠加，用户确认发版、版号改 2026.12.30-2004

- [x] 根因（代码核对）：①列表页无缓存无预取，每次翻页/筛选全量重拉 TPDB，翻回上一页也重拉；②每页 50/100 分块是先等第 1 块（拿 total）才并行拉其余，2 个往返；③directScenes 渲染前串行等 applyNasMarksCounts 的 NAS 往返，load 后又立刻 refreshResourceMarks 重复查一遍；④applyResourceCounts 用 code LIKE '%:scene' 查 resource_cache，无索引整表扫描+JSONB 展开，列表加载和每 3 秒标记轮询都跑，缓存越多越慢，listPlugins(true) 每轮询也查库反序列化；⑤筛选联想 debounce 300ms、无缓存、无过期守卫，clientOrNas 每次成功还 POST 一条日志到 NAS；⑥resolveClientEntityNames/resolveEntityNames 名字解析逐个串行（最多 3-4 个往返）；⑦load/loadBrowse/loadPerfScenes 无序号守卫，连点时慢请求后到盖掉新页；⑧applyLang 每次 DOM 变化全页走文本节点重翻译
- [x] 前端：listPageCache 内存缓存 2 分钟+在途去重（场景/浏览/演员页列表共用 cachedList，force 绕过并替换，失败不缓存，容量 40 页）；空闲预取下一页+前 8 张封面（prefetchList 只走手机直连，tpdbDirectDown 时跳过、不占 NAS 上传）；tpdbStitch 全部分块同时启动；directScenes 除收藏/已收集筛选外不再等 NAS 标记，先用 knownSceneMarks 已知标记渲染、refreshResourceMarks 后台补（load 仅在缓存页/标记未应用时立即刷，不再重复查）；联想 150ms+5 分钟缓存+序号守卫+silent 不发日志 POST；名字解析 Promise.all 并行；load/browse/perf 序号守卫+加载中变淡+翻页回顶部；trText 结果缓存
- [x] 服务端：stitchPages 全部分块并行启动（末页多发一个空分块，TestStitchPagesPerPage 断言同步）；resolveEntityNames 四个名字 goroutine 并行；applyResourceCounts 改 substring(code from ':[^:]*$') = ANY 等值查 + initDB 建表达式索引 resource_cache_scene_seg_idx（best-effort，建失败查询仍可用）；enabledPluginsCached 内存缓存插件列表（保存/删除/开关时失效，TTL 1 分钟兜底）；listScenes 与 /api/resource-counts 的标记/计数两查询并行
- [x] 同步 Wiki（浏览与筛选章加加速说明）/README（顶部简介+缓存段，改掉「影片数据不缓存」旧口径）/CHANGELOG 2004 条目；版本号改 2026.12.30-2004 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 1941 残留（台账/CHANGELOG 历史除外）；新增 TestListPagingSpeed（前端缓存/预取/守卫/并行分块断言、索引查询断言、stitch 4 分块并行启动实测）
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestListPagingSpeed、TestStitchPagesPerPage 断言同步）、前端 2 个 script 块 node --check + JS harness（缓存命中/去重/force 绕过/失败不缓存/预取填充/直连不通不预取/分块并行/末页短页/联想缓存）通过；发版 2004；NAS 实机待拉新版看：100 条/页点下一页是否秒切、来回翻页、筛选应用、联想下拉、标记补上是否闪、索引是否建上（首次启动建索引耗时）

# Release ledger — 2026.12.30-1941（批量重搜失败修复）

追加：「并不是这个原因。新片可以搜索。只是批量搜索过一次再搜索就不行了。」（2026-12-30 19:38，附截图+日志 tps-log-20261230-193938：32 部 19:01/19:32/19:37/19:38 四次提交都在 1 秒内全部失败，AvGood-513 连接被中途关掉/ThePirateBay 请求超时；启动日志写明 NAS 代理未填写、trawl/FlareSolverr 已填写）；1840 已发，本批在其上叠加

- [x] 根因（日志+代码核对）：失败空结果被永久缓存并回放。fetchResourcesModeOpts 以前只要不是限流/未上映就把结果写 resource_cache，包括 0 条+errors；lookupCachedResources/pickCachedCandidate 对 exact current key 的空行也直接回缓存。于是第一次 NAS 直连失败（代理未填写）后，同一批每次提交都秒回旧错误、零网络请求（32 部 1 秒全失败、间隔规则根本没机会生效），新片无缓存所以能搜、单部详情走手机网络也能搜
- [x] 修复：①缓存写入跳过 len(errors)>0 && usable==0（失败/只有不匹配+错误不写永久缓存，干净没找到仍缓存、找到资源带单源错误仍缓存）；②cachedCandidate 加 errs，pickCachedCandidate exact 空行 errs>0 不回放（旧毒缓存自动作废、不用清库，legacy 有资源行仍优先）；③批量显式提交 recheckEmpty：lookupCachedResources 加参数，fetchResourcesModeOpts 传 opts.batch、暂停期 lookup 传 true，没资源/只有不匹配真的重搜，已有可用资源仍回缓存不重搜；自动获取原口径不变，详情页干净空结果仍回缓存
- [x] 日志提示改准：networkHint 在 NAS 代理未填写时写明「NAS 代理未填写，这次是 NAS 直连被拦/超时；批量/自动获取走 NAS 网络（单部详情走手机网络能搜不代表 NAS 能搜），到设置→网络→代理填写后重新搜索」，不再只说检查节点
- [x] 同步 Wiki（客户端网络章批量段）/README（顶部简介+缓存段）/CHANGELOG 1941 条目；版本号改 2026.12.30-1941 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 1840 残留（台账/CHANGELOG 历史除外）；新增 TestBatchResearchAfterFailure（毒缓存不回放/干净空回放/legacy 优先/不缓存失败/批量 recheck/代理未填写提示/版号），cachedCandidate 旧字面量改具名字段
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestBatchResearchAfterFailure）、前端 2 个 script 块 node --check 通过；不上传；NAS 实机待拉新版看：填好 NAS 代理后同一批 32 部重新提交真的逐部重搜（不再 1 秒全失败）、已有资源的不重搜、代理未填时日志写明未填写

# Release ledger — 2026.12.30-1840（日志减重复）

追加（日志减重复）：1732 全部日志详细，但环形缓冲只有 1000 条，批量 191 部时每部资源汇总+批量完成+解包排队至少 3 条、解包每条至少 2 条，合计超 1000，早期任务/限流/失败日志被挤掉、导出也只有最后 1000 条。李总 18:40 批准发版，版号改 1840（本地准备版号 1835）；1833 已发，本批在其上叠加。详细口径不改：片商日期片名、共/匹配/不匹配、哪个站匹配几条、失败原因保留

- [x] 批量/自动获取每部一行：fetchResourcesModeOpts quiet=opts.batch||crawl 时不写资源搜索汇总行、lookupCachedResources quiet 时不写缓存命中/迁移行；批量完成行 batchItemLogLine 独占、自动获取 crawlOneScene 新增同格式一行 sceneResultLogLine（前缀自动获取），一行含片商日期片名+共/匹配（各站匹配）/不匹配+已排队解包 N 条+全部 errors/notes（found 带单源失败也写），缓存行另含缓存于/已解包/解包中/解包失败；限流延后行保留。单部详情搜索汇总保留，排队数并入行尾
- [x] 解包排队不再单独一行：prefetchPreviewResourcesPrio 删排队成功日志（队列已满/存数据库失败仍记原因），返回数由各调用方并入汇总行尾「已排队解包 N 条」（资源搜索/缓存/批量/自动获取/上传/外部导入/数据库缓存导入）。解包通道行合并：删中继找到做种者/通道不通/找到 N 个做种者/HTTPS 缓存源拿到/qB 拿到五类进度行，previewResult.Channel 记录渠道（代理中继+NAS 直连并行找种/代理 UDP 中继找种/NAS 直连找种/HTTPS 缓存源/qBittorrent，找种带做种者数），成功只记 previewSuccessLogLine 一条；失败仍逐条记原因+重试（通道不通原因在 discoveryFailDetail 里随失败行出，qB 优先失败行保留）
- [x] 筛选联想成功不记日志：tpdbGETMode(logSuccess=false, label=筛选联想)，失败仍记且标明筛选联想·网站/表演者/标签/导演；列表/浏览/详情/表演者直连与 NAS 日志保留
- [x] sanitizeLog 秘密值内存缓存 logSecrets：设置保存 setSetting 失效、最多 60 秒刷新一次、DB 未就绪不缓存；不再每条日志同步查 proxy_pass/qb_pass 两次 DB
- [x] logCap 1000→5000（每条几百字节、内存几 MB；trim 留 512 条 slack 分摊拷贝，recentLogs 上限 5000），日志弹窗 /api/logs 只回最近 1000 条防手机每 5 秒重建 5000 行 DOM，导出含 5000 条，弹窗文案写明。重启丢日志评估：落盘需每条日志写 DB+新表迁移+失败处理，风险/负载不值，这版不做，Wiki/README/CHANGELOG 写明内存日志重启清空
- [x] 同步 Wiki（客户端网络章日志段）/README（功能段+日志段）/CHANGELOG 1840 条目；版本号改 2026.12.30-1840 三处（main.go const+登录页 / web/index.html / docker.yml）；新增 TestLogDedupe（批量/自动获取一行格式含各站匹配与失败原因、解包成功渠道行、logCap 5000/弹窗 1000/trim、秘密缓存失效、旧重复行文案已删断言）
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestLogDedupe）、前端 2 个 script 块 node --check 通过；预览图 ~/workspace/proactivity/tps-log-dedupe-20261230/preview.png；已发版 1840；NAS 待拉新版看：批量 191 部日志每部一行、解包成功一条带渠道、筛选联想不刷屏、导出含 5000 条

# Release ledger — 2026.12.30-1833（多选点影片只选择 + 全选下拉）

追加：「多选的时候点击影片不要进影片详情页，而是选择。多选的时候可以有下拉按钮让我选择全选，全选本页无资源，全选本页有资源的选项。」（2026-12-30 18:31）；1732 已发，本批在其上叠加，本地 1831 改版号 1833 发版

- [x] 多选点影片只选择：sceneCardClick/sceneTitleClick/sceneSiteClick/pillClick 在 body.multi 且 pickable 时只 togglePickAt 不 navTo（封面/标题/片商/演员标签都算，标题不再触发长标题滚动）；表格视图整行 sceneRowClick 切换、标题/片商/演员标签不跳走，显式 View 按钮仍进详情；Similar Scenes pickable=false 照常进详情；退出多选后恢复点卡进详情。选中态 syncPickUI 同步选择框 + 卡片 .picked 主题色边框/表格行底色，渲染时按 isPicked 烘焙 picked 类，标记轮询重渲染不丢
- [x] 全选下拉：多选栏原「全选本页」复选框（toggleAll/#all 已删）改下拉按钮 pickmenubtn/pickmenu（场景页+演员页共 2 处），三项全选本页/全选本页无资源/全选本页有资源，renderPickMenu 打开时按 resource_count 现算各几部并显示数量、本页正好等于某类时打勾；selectPagePicks 选哪项本页只留那类（先撤本页全部再加匹配子集），其他页篮子不动、跨页累加不变，toast 报本类几部/跨页共几部、本页没有该类时提示；点菜单外/Esc/取消多选关闭；三语 i18n
- [x] 同步 Wiki（客户端网络章多选口径）/README（顶部简介+功能段）/CHANGELOG 1833 条目；版本号改 2026.12.30-1833 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 1732 残留（台账/CHANGELOG 历史除外）；新增 TestMultiSelectClickAndPickMenu，TestCrossPageSelection 旧 indeterminate 断言同步
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestMultiSelectClickAndPickMenu，TestLongTitleMarquee 标题点击断言同步；顺带修 1732 遗留的 batchItemLogLine 旧签名测试——签名已改 resourceResult 但测试还传 6 个参数，vet/test 原本就过不了，现按新签名构造 20 条断言新日志行）、前端 2 个 script 块 node --check + 多选 JS harness（卡片点选/取消、Similar 与非多选照常进详情、标题/片商/演员标签多选不跳走、表格行切换/View 不切换、下拉计数、三项子集替换本页且跨页篮子保留）通过；已发版 1833；NAS 待拉新版看：多选点卡片/标题/片商/演员标签只勾选不进详情、表格行切换与 View 进详情、下拉三项数量与打勾、选无资源后本页只留无资源且跨页已选不丢

# Release ledger — 2026.12.30-1732（全部日志详细）

追加：「不只是搜索资源的日志要详细，系统日志和其他日志也要详细。好了给我看。」（2026-12-30 17:27）；1722 已发，本批在其上叠加，本地版号 1727，用户确认发版改 1732

- [x] 系统日志：数据库连接（版本/地址/表数/耗时/尝试次数/失败下一步）、系统启动完成（版本/端口/登录密码·TPDB Key·115 是否已填写/插件总数与开启数/代理·trawl·FlareSolverr·qB 是否已填写/待解包/批量待处理）、站点登录成功/失败（来源/浏览器，不记密码）、接口处理失败（位置/原因）
- [x] 设置与管理日志：设置保存列改动项中文名+当前代理/过墙/qB/预览方式/GitHub 与数据库源开关和下次时间（秘密只记已更新）；网络测试、插件保存/删除/开关/测试开始·完成·失败/单个与全部导出、115 目录添加/默认目录/规则添加·排序·测试·删除、影片标记、日志导出都写对象/数量/结果
- [x] TPDB 与客户端日志：NAS 列表/浏览/详情/表演者/类似场景写页码·条数·总数·筛选·耗时·CDN 状态·首条影片；手机直连写本页条数·总数·耗时·失败原因·回退 NAS，手机抓搜索页/详情页写成功/失败页数和补搜去向
- [x] 资源/网络/解包日志：代理配置无效、Cloudflare/trawl/FlareSolverr 尝试·成功·失败写目标站·页面大小·耗时·下一步；资源缓存写缓存时间·已解包/解包中/失败/新排队，资源搜索写插件数·搜索词数·耗时；磁力预览写缓存命中·手动开始·排队优先级·成功文件数/大小/耗时·失败次数/原因/手动重试，qB 写文件数/大小
- [x] 115/批量/自动获取日志：115 扫码二维码·登录·文件夹·离线（影片/资源名/大小/分辨率/目录/路径/命中规则）·批量汇总；批量提交/停止/任务结束写选中·排队·跳过·插件·限速·找到/缓存/没找到/失败/取消；自动获取启动/停止/进度清除/设置/结束写源·线程·冷却·断点·处理/找到/资源/没找到/跳过/失败/日期/阶段
- [x] 数据库/上传日志：数据库预览打开/读表、缓存导入/手动导出、外部导入、GitHub 手动与自动导出、数据库源手动与自动更新写文件大小·行数·新增/更新/跳过·仓库/分支/路径/来源·下次时间·失败下一步；上传/删除/旧资源迁移写影片·上传者·资源名·大小·分辨率·新增或合并
- [x] 日志底座：来源分类更准（设置/插件管理/导入=NAS本机，TPDB/资源站/115/GitHub=NAS流量，手机=客户端流量）；401/403 提示查 TPDB Key、429 提示停一停、网络提示不重复；完整磁力隐藏、长哈希只留前 8 位、网址只记协议/主机/路径不记查询参数；plainLog 补 via/status/preview_mode 等白话
- [x] 同步 Wiki（客户端网络章日志口径）/README（功能段+日志段）/CHANGELOG 1732 条目；版本号改 2026.12.30-1732 三处（main.go const+登录页 / web/index.html / docker.yml），代码无 1722 残留（台账/CHANGELOG 历史除外）；新增 TestAllLogsDetailed
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestAllLogsDetailed）、前端 2 个 script 块 node --check 通过；预览图 ~/workspace/tps-log-preview3.png 已做好给用户看；不上传、等用户决定；NAS 实机待验证：启动/设置/TPDB/115/数据库/自动获取/解包/手机直连日志文案与来源徽标

追加：「链接被中途关掉的原因是什么？」「有什么办法解决吗？」（2026-12-30 17:11，附日志截图：批量搜索找到 20 条、AvGood-513 连接被中途关掉）+「日志再详细一点不要啰嗦，改好发预览图，我决定要不要。」（17:11）；1658 已发，本批在其上叠加

追加：「第一条磁力预览是哪一部场景（片商日期片名）要写出来。」（2026-12-30 17:16，看日志预览图后）+「第四条第五条也是，写片商日期片名。」（17:17）+「哪个站匹配了哪几条都要写出来。」（17:17）+「最后一条也要写明是哪部影片。」（17:18）；本地 1711 未发，发版按发布时间改版号 1722

- [x] 场景标签 sceneLogLabel/sceneLogLabelJS：「片商 日期《片名》」（SiteShort 优先、日期截 YYYY-MM-DD、缺项省略）；第一条磁力预览日志改 previewLogSubject（场景标签+短哈希，如「磁力预览 MILFY 2025-07-02《Hot Housewife…》（6443a4b9）成功」），成功/失败重试/HTTPS 缓存源/qB/中继/通道/排队日志全带场景；标签随 prefetch 入队（资源搜索/缓存命中/上传/外部导入分组）并落 preview_backlog.scene_label（DDL+ALTER 迁移、claim/retry 带回、冲突时非空覆盖），容器重启后后台解包日志不丢场景；手动点预览用 v_site/v_date/v_title；进程内 hash→标签注册表兜底 join 中的任务；缓存导入行无场景信息时退回短哈希
- [x] 第四条资源搜索、第五条后台批量搜索写片商日期片名：资源搜索汇总、资源缓存命中/迁移、batchItemLogLine（完成/已有缓存/没找到/失败）、限流延后、暂停期缓存完成、115 离线、手机网络搜索完成日志全改场景标签
- [x] 哪个站匹配了几条：matchedBySourceLine 按 Sources 统计匹配（非 mismatch）条数（多站同 hash 各计一次并注明重复计、上传/导入无站名分组、按条数降序），写进资源搜索汇总、后台批量完成/已有缓存、资源缓存命中，如「匹配 6 条（AvGood-513 匹配 4 条、JavDB 匹配 2 条）」
- [x] 最后一条手机直连加载写明哪部：clientOrNas 加 labelOf，详情页直连成功日志「影片数据 片商 日期《片名》由手机/浏览器网络直连 TPDB 加载」，Similar 与手机搜索失败/改 NAS 日志同样带场景标签；列表等无单部场景的保持通用一句、5 分钟去重不变
- [x] 同步 Wiki（批量搜索章日志口径）/README/CHANGELOG 1722 条目；新增 TestLogSceneLabelAndMatchedBySource，batchItemLogLine/prefetch 断言同步；预览图 ~/workspace/tps-log-preview2.png；不上传、等用户决定；NAS 实机待验证：磁力预览/资源搜索/批量/直连日志场景标签与各站匹配数、重启后队列日志

- [x] 根因：资源站页面抓取（defaultFetcher/httpTextTimeout）没有断线重试——TPDB 有 EOF 重试、资源搜索没有。代理关闲置隧道/节点切换/源站 GOAWAY 时复用死连接即 EOF，该关键词直接失败不再试；日志只写总数（找到 20 条）看不出匹配 6 条，错误只写 EOF 白话版、无重试信息
- [x] 修复：isConnClosedError 识别 EOF/意外 EOF/reset/broken pipe/server closed idle/GOAWAY（HTTP 状态错误与暂停错误不算，403/429 不重试、限速口径不变）；单部/自动获取 defaultFetcher 换新连接重试最多 2 次（0.8s/2s，先 CloseIdleConnections 丢死隧道）；批量搜索 base 改 fetchPageOnce 不自重试、batchLimiter.wrap 内重试且每次仍等随机 1–5 秒低频间隔（不连发）；重试成功/失败都记日志，失败错误带「已换新连接重试 2 次仍失败」（connClosedError + shortSourceError/classifyNetError 白话）
- [x] 日志详细不啰嗦：资源搜索一句「《片名》共 N 条，匹配 M 条，不匹配 K 条；源失败原因。先检查 NAS 代理」（不再堆全部搜索词）；缓存命中写共/匹配条数；后台批量每部 batchItemLogLine（完成匹配/共/不匹配、已有缓存、没找到、失败原因，无 run 号/英文状态）；提交日志去任务号；磁力预览大小 humanSize（GB/MB）、HTTPS 缓存源不贴完整网址；plainLog 补 状态=found/cached/empty/error、资源=/部数=/尝试=/新增=/更新=/跳过=/合并=/场景= 等简写；networkHint 只写先查哪边代理（NAS/手机，不两边都念）
- [x] 同步 Wiki（批量搜索章加连接中途关掉自动重试口径）与项目简介（README 顶部简介 + 功能段同步重试与日志口径；GitHub 仓库简介待父级浏览器同步）
- [x] 版本号改 2026.12.30-1722 三处（本地 1711 改）（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，旧版号断言同步；新增 TestSourceConnClosedRetryAndLogs（详情 EOF 两次后成功/三次全断错误文案/403·429 不重试/批量重试等间隔/批量 429 不重试/日志行/humanSize/版号）
- [x] 测试 gofmt 无输出、go vet/test/build 通过（新增 TestSourceConnClosedRetryAndLogs）、前端 2 个 script 块 node --check 通过
- [x] 预览图 ~/workspace/tps-log-preview.png 已做好给用户看、等他决定要不要；不上传；NAS 实机待验证：AvGood 连接被关后自动重试成功、批量重试间隔、日志新文案


追加：「改成隔1秒即可，其他不变。发版。」（2026-12-30 16:58）→「改成随机1到5秒。」（16:58；1649 未发，本批在其上叠加，版号按发布时间改 1658）

- [x] 同步 Wiki 与项目简介：「以后更新同步wiki和项目简介，这版也同步。」（2026-12-30 16:59）Wiki 批量搜索章与 README 功能段已同步随机 1–5 秒口径，README 顶部项目简介同步现行功能（客户端直连、批量后台单线程低频+403/429 立停、磁力预览/后台解包、115、内置 Wiki）；GitHub 仓库简介（description）连接器无修改工具，待父级浏览器同步，建议文案见汇报
- [x] 间隔改随机 1–5 秒：batchBaseInterval 3s→1s、jitter 0–1s→0–4s（batchJitterMax），目标间隔=基础间隔+随机抖动、扣除距上一请求完成已过时间；单线程/缓存/403·429 立停暂停 10 分钟翻倍/间隔翻倍封顶 60 秒等其他规则不变（翻倍后实际间隔=翻倍后基础值再加 0–4 秒随机）；Wiki/README/CHANGELOG/进度条文案同步，TestBatchRateLimit 间隔与翻倍断言同步（1s/2s/4s）

追加：「相对稳妥的做法是单线程、低频率请求，做好缓存；一旦出现 403 或 429 就立刻停下并延长间隔。」（2026-12-30 16:49；1632 已发，本批在其上叠加。背景：复核确认 1632 批量搜索无冷却无限速——逐部间隔 0 秒、插件并发、429 不识别继续打；方案 B 均衡口径落地）

- [x] 单线程低频：批量搜索插件改顺序执行（fetchResourcesBatch/fetchOptions.batch，命中限流连下一个源也不启动）；batchLimiter 全局单请求闸门（跨插件/跨部同时只有一个页面请求），每个网络请求完成后随机间隔 1–5 秒再发下一个（原定至少 3 秒+0–1 秒抖动，16:58 改随机 1–5 秒）；每部每源关键词上限 5→3、详情页上限 10→3（单部单源上限 55→12 次请求）
- [x] 做好缓存：已有缓存影片 lookupCachedResources 直接回、不发请求不等待（暂停期间也照常完成，排在被延后影片后面的缓存影片不被堵）；成功页面内存缓存 30 分钟/上限 512 页（同 URL 复用不发请求）；被限流结果不写 resource_cache 永久空缓存
- [x] 403/429 立停延长：rateLimitInfo 识别 HTTP 403/429（直连、bypass 详情、CF 拦截、暂停中）；searchPlugin 搜索页/详情页遇 403/429 立刻停该源不试剩余关键词（单部详情搜索同步）；batchLimiter strike 暂停该源 10 分钟翻倍至 60 分钟（Retry-After 优先、最长 2 小时，httpError 新增 RetryAfter 解析秒数/日期），请求间隔翻倍 1→60 秒封顶（实际再加 0–4 秒随机），连续成功 20 次逐步衰减；暂停/间隔落 settings 表 batch_rate_state，重启不立刻再打；暂停中请求直接拒绝不发网络
- [x] 队列延后不丢：被限流影片回 pending 延后（不算 empty/error），暂停结束自动续搜；进度接口加 paused_until/pause_reason/interval_sec，前端进度条写明暂停到几点、间隔几秒（三语），提交 toast 与 Wiki/README/CHANGELOG 同步口径与 191 部例子（平均间隔约 3 秒、约 1 小时多）
- [x] 版本号改 2026.12.30-1658 三处（原 1649 未发）（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1632 残留（台账/CHANGELOG 历史除外）；新增 TestBatchRateLimit（间隔/页面缓存/403 暂停不发请求/二次翻倍/429+Retry-After/插件立停不试下一词/详情立停/版号），旧断言同步

追加：「日志写明NAS还是客户端流量，网络错误提示检查NAS或手机代理，日志美观白话化，一起发。」（2026-12-30 16:35）+「批量搜索要进度条和停止任务按钮。」（16:36）；1632 首推后同版补推

- [x] 日志来源：logEntry 加 source（NAS流量/客户端流量/NAS本机），logSourceOf 按关键词分类（手机网络/客户端→客户端流量，TPDB/资源搜索/批量搜索/磁力预览/代理/trawl/115/GitHub→NAS流量，其余 NAS本机）；新增 POST /api/logs/client（登录后、300 字上限、级别白名单、sanitizeLog 打码），前端 reportClientLog 同类 5 分钟去重上报：clientOrNas 直连成功/失败回退、资源搜索手机不通/失败改 NAS 都记日志，客户端流量不再无记录
- [x] 白话化：plainLog 转换 条数=/page=/run=/code=/status=/processed=/found=/empty=/skipped=/errors=/enabled=/force= 等简写与 EOF/peer/DHT/panic；networkHint 给 WARN/ERROR 网络失败自动附检查提示（NAS流量→查 NAS 代理+确认手机代理，客户端流量→查手机代理+确认 NAS 代理）；前端 api()/tpdbFetch 网络错误文案同步写明检查手机/NAS 代理
- [x] 日志美观：弹窗改卡片式 .logrow（时间+级别徽标 正常/提醒/错误+来源徽标 蓝 NAS流量/绿 客户端流量/灰 NAS本机+内容，主题变量、手机换行），导出 txt 带 [级别][来源]；Wiki 客户端网络章加日志标签说明
- [x] 批量进度条+停止：场景页/演员页多选栏下 #batchprogress（进度条 bpfill 百分比、bptext 几/几·还剩·已找到·正在搜，红色「停止任务」bpstop→stopBatchSearch 确认后 POST stop、已缓存不丢）；运行中搜索按钮禁用，搜完 2 分钟内显示汇总；applyBatchSearchState 统一更新，poll 回页面自动恢复；i18n 停止任务/进度行三语，Wiki 同步
- [x] 新增 TestPlainLogsAndBatchProgress（来源分类/白话/提示/客户端日志端点/前端徽标与上报/进度条与停止按钮接线/版号 1632）

追加：「批量搜索的时候让他在后台搜，不管我页面怎么操作都不会停止。不管是切换页面或者锁屏都不会停止。」（2026-12-30 16:27，附截图：1454 已选 191 部、搜索中 28/191；1454 已发，本批在其上叠加）

- [x] 根因：1454 批量搜索跑在手机浏览器 JS 循环里（fetchResourcesClientFirst 逐部），切页丢进度 UI、锁屏被系统挂起/杀掉就停。改 NAS 后台：新增 batchsearch.go，队列落库 batch_search_runs/batch_search_items（initDB DDL，dbpreview 白名单同步），单 worker 逐部 fetchResources（启用插件、NAS 代理/过CF 设置、永久缓存、后台解包，已有缓存直接回不重搜）；启动 startBatchSearchWorker 把 running 残留重置 pending 续跑，容器重启不丢
- [x] 接口：POST /api/resources/batch-search 提交（去重、已在队列 pending/running 的跳过并报 skipped、一次上限 2000 部），GET 同路径查最新 run 进度（按 items 聚合不漂移），POST /api/resources/batch-search/stop 手动停止（pending 取消、正在搜的搜完）；前端只提交+3 秒轮询，按钮显示「后台搜索中 n/总数」（三语），轮询时 refreshResourceMarks 实时更新标记；切回场景页/演员页、pageshow、visibilitychange、页面加载都 pollBatchSearch 恢复进度；锁屏期间搜完的回来 toast 汇总一次（localStorage tps_batch_notified 防重复）
- [x] 口径变化写明：批量搜索改走 NAS 网络（只有 NAS 能在锁屏时继续），单部详情搜索仍手机优先；Wiki 客户端网络章、CHANGELOG、README 同步；旧浏览器批量循环删除（fetchResourcesClientFirst(false,sc) 不再存在，TestBackgroundBatchSearch 断言）
- [x] 版本号改 2026.12.30-1632 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1454 残留（台账/CHANGELOG 历史除外）；TestBatchSearchSelected 断言同步新口径，新增 TestBackgroundBatchSearch（去重/分类口径/DDL/启动续跑/路由/停止/前端轮询接线/旧循环已删）
- [x] 测试 gofmt 无输出、go vet/test/build 通过（go1.23.4 临时下载到 ~/.cache/tps-go 跑，/tmp 空间不足）、前端 2 个 script 块 node --check + batch 前端 JS harness（提交→切页恢复进度→锁屏 hidden 不轮询→解锁汇总一次不重复）通过；不上传（等确认）；NAS 实机待拉新版看：选 191 部提交后锁屏/切页回来进度继续、标记更新、搜完汇总、手动停止、重启续跑

追加：「场景页显示一个按钮，全选或者部分选择的场景影片进行搜索资源的按钮。弄好后给我看预览图。」（2026-12-30 14:52；1444 已发，本批在其上叠加）

- [x] 按钮：场景页多选栏（点「多选」展开，全选整页或只勾几部）加「搜索选中资源」按钮（id=batchsearchbtn，批量下载旁）；演员页场景列表同栏同样加（共 2 处）；i18n 三语
- [x] 搜索：batchSearchResources 逐部走 fetchResourcesClientFirst（重构为可传 sceneObj，详情页仍默认 cur）——手机网络优先、跨域源 NAS 补搜、结果永久缓存 NAS 并后台解包，同详情页口径；已有缓存直接回不重搜（force=false）；没勾选时提示先勾选（全选或部分）；batchSearchBusy 防重复点
- [x] 进度与标记：按钮实时显示「搜索中 n/总数」并禁用；每部搜完 updateSceneResourceCount + renderGridPreservePicks 重渲染（卡片/表格/演员页都保留勾选），标记实时更新；搜完 toast 汇总有资源部数/总条数/没找到/失败/已有缓存部数
- [x] Wiki 客户端网络章加批量搜索说明；版本号改 2026.12.30-1454 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1444 残留（台账/CHANGELOG 历史除外）；新增 TestBatchSearchSelected（按钮 2 处/勾选口径/逐部客户端搜索/进度/标记/汇总/Wiki/版号），旧版号断言同步
- [x] 追加（2026-12-30 14:55「要可以跨页选择，一起发」）：勾选改跨页篮子 pickedScenes（按场景 key 存完整对象，翻页/返回/标记重渲染不丢）；「全选」改「全选本页」逐页累加、取消全选只撤本页；「已选」显示跨页总数、全选框半选态；加「清空选择」按钮，取消多选清篮；搜索选中资源与批量下载都按全部已选；进场景页/演员页时有已选自动恢复多选栏；Wiki/CHANGELOG 同步；新增 TestCrossPageSelection
- [x] 预览图 ~/workspace/tps-select-search-preview.png（手机场景页多选状态：全选框+已选 3+红圈新按钮+3 张勾选卡片；PIL 按真实配色绘制，Chrome headless 被策略拦）；测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check + batchSearchResources JS harness（部分勾选逐部/失败不中断/汇总/标记/没勾选提示）通过（go1.23.4 在 /tmp）；不上传（等确认）；NAS 实机待拉新版看：全选整页搜索进度、部分勾选、标记实时更新、已有缓存秒回


追加：「重试规则加一个，重试三次。三次还没有就不重试。不要等5分钟，太慢了。」（2026-12-30 14:39，附截图：多条资源解包失败、徽标写「约 5 分钟后自动重试」，原因含没找到 peer/DHT 无回应/HTTPS torrent 缓存失败/qB 等元数据超时 pausedDL；1426 已发，本批在其上叠加）

- [x] 重试规则：首次失败后自动重试最多 3 次（previewUnpackMaxRetries=3），间隔 3 秒（previewUnpackRetryDelay，删 5 分钟 previewPrefetchFailCooldown）；第 3 次重试仍失败（attempts=4）停自动重试、删 backlog 行、日志写明「已重试 3 次仍失败，不再自动重试」；调度收口 startPreviewJob（后台/手动共用，手动点击加入正在跑的后台任务不重置）
- [x] 失败次数落库：preview_failures 加 attempts 列（DDL + ALTER ADD COLUMN IF NOT EXISTS 迁移，旧行 attempts=0 且有原因的按已失败 1 次计，升级后还能重试 3 次）；previewFailurePut 每次失败 attempts+1 并返回（DB RETURNING 为准，重启不重新计数）；成功 previewFailureDelete 清除；手动点「预览」新任务重置计数、重新一轮（手动 1 次 + 自动重试 3 次）
- [x] 不再自动排队已耗尽：enrichResourcesFromPreview attempts>3 计 failed（unpack_attempts 下发）、≤3 计 pending/retrying；prefetchPreviewResourcesPrio 查 previewFailureGetMany 跳过已耗尽、跳过已排定快速重试（previewRetryAt 防详情页 1.5 秒轮询绕过 3 秒间隔/重复排队）；旧版 backlog 里等 5 分钟的 not_before 启动时清零立即重试（initDB UPDATE）
- [x] 优先级保留：previewBacklogClaim 返回 priority、previewBacklogRetry 带 high（详情页重试仍高优先级插队，不被自动获取积压堵）；无 DB 时内存定时器回队列（原无 DB 失败不重试）；同 hash 正在解包时 backlog 重复行 3 秒后查（原 30 秒）
- [x] 前端文案：重试中「解包失败，正在自动重试（已失败 N 次，最多重试 3 次，不用等 5 分钟）：<原因>」；耗尽「解包失败，已重试 3 次不再自动重试：<原因>（可点「预览」手动重试）」；汇总行「N 条解包失败（已重试 3 次不再自动重试）」；scheduleResPoll 只在 pending>0 时轮询（耗尽行不再 15 秒一刷）；README/dbpreview 说明同步
- [x] 版本号改 2026.12.30-1444 三处（发版时由本地 1439 改）（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1426 残留（台账/CHANGELOG 历史除外）；新增 TestUnpackRetryThreeTimes（4 次失败只排 3 次重试、间隔秒级、耗尽不排队、手动重置、成功清零），TestPreviewPrefetch/TestUnpackFailureReason/TestPreviewBacklog/TestRealtimeMatchSortMarks 断言同步新规则
- [x] 追加（2026-12-30 14:43「文件名太长无法完整显示，点击选中时滚动显示完整标题」）：场景卡片标题/资源文件名/预览文件清单统一 .mq 一行省略（覆盖手机端卡片标题两行截断、资源名/预览名换行），内容包 .mq-in；toggleMarquee 点击选中滚动（--mq-x 按溢出宽度、速度约 55px/s 封顶 14 秒、两端停顿、往返滚动，再点停、同时只滚一个）；名字放得下时点击穿透（卡片照常进详情）；prefers-reduced-motion 时改横向手动滑；TestLongTitleMarquee 断言 CSS/JS/三处接线
- [x] 追加（2026-12-30 14:45「程序内置wiki页面放顶部导航栏，一起发」）：TABS 加 wiki（书本图标、/wiki 路由、renderTabs 高亮，侧栏/折叠/手机横滚同其他导航），wikiPage 内置使用说明九章（浏览与筛选/资源与解包/客户端网络/插件/115下载/自动获取/数据库/界面与主题/常见问题）+ 目录跳转，内容按现行功能口径（重试三次、客户端网络、解包排序、长标题滚动）；服务端 SPA 路径加 /wiki 直达刷新不 404；CHANGELOG 加 Wiki 条目；TestWikiPage 断言导航/路由/章节/SPA 路径
- [x] 追加（2026-12-30 14:46「设置页底部加直达项目地址和issues按钮」）：renderSettings 底部 .setfoot 两按钮（项目地址 https://github.com/Herman98521/tps 、反馈问题 https://github.com/Herman98521/tps/issues ，新窗口打开，GitHub/感叹号图标，手机换行居中），所有设置子页底部都有；TestWikiPage 断言两链接与 setfoot；CHANGELOG 加条目；同版 1444 补推（首推 7f65b04 后追加）
- [x] 追加（2026-12-30 14:47「wiki按钮也放设置页底部，共三个按钮」）：.setfoot 第三按钮「Wiki 使用说明」（书本图标，navTo(/wiki) 站内跳转），与项目地址/Issues 并排共三个；TestWikiPage 断言 Wiki 按钮；CHANGELOG 同步；同版 1444 再补推
- [x] 追加（2026-12-30 14:49「wiki客户端永久缓存，直到再次更改wiki」）：WIKI_HTML 内容哈希（djb2）作键存 localStorage tps_wiki_cache，wikiPage 命中缓存直接渲染、哈希不一致（Wiki 内容改了）才重渲染并更新缓存；TestWikiPage 断言哈希/缓存读写；CHANGELOG 同步；同版 1444 再补推
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check + toggleMarquee JS harness（长名选中滚动/再点停/短名穿透）+ 重试竞态子集通过（临时下载 go1.23.4 到 /tmp 跑的）；不上传（等确认）；NAS 实机待拉新版看：截图那几条升级后立即重试、3 次失败后徽标变「已重试 3 次不再自动重试」、手动预览可再试、长标题/文件名点选滚动看全名


追加：「能不能改成客户端的网络。然后nas缓存资源。这样服务器就不用再多耗一次上传流量。」（2026-12-30 14:21）+「手机没开代理就访问不了tpdb，开了跟直连一样快。按这个做。」（14:22）+「搜索资源也用手机网络，搜到永久缓存NAS数据库。」（14:22）+「已解包按内容匹配优先排前，无法解包排后。」（14:24）；1419 已发，本批在其上叠加

- [x] 可行性实测（2026-12-30）：TPDB API 预检返回 access-control-allow-origin 回显 Origin + allow-headers authorization，浏览器可带 Key 直连；JavDB/AvGood/SkrBT 搜索页均无 Access-Control-Allow-Origin，浏览器跨域读不到页面，这类源只能 NAS 补搜
- [x] 影片数据客户端直连：新增 /api/client-config（登录后才下发 TPDB Key+base）；前端 tpdbFetch（Bearer、_cb 30 秒分桶/force 唯一、7 秒超时、429/5xx 重试、只读 Token 401/403 降级参数同服务端）+ normScene/normIndex/normPerformerDetail 镜像服务端规范化 + tpdbStitch 镜像分页拼接；列表/演员场景/浏览/详情/演员详情/Similar/筛选联想全部 clientOrNas（直连失败自动 NAS 回退、记住 3 分钟不白等、刷新/重试 force 重试直连）；筛选参数翻译/实体名解析/收藏已收集本地过滤同服务端口径；资源条数+收藏/已收集标记走 /api/resource-counts 小接口（只发场景身份，响应新增 marks），标记轮询同样只发身份
- [x] 资源搜索手机网络：详情页先 POST /api/resources plan_only（带客户端已加载的场景，NAS 不再拉 TPDB；命中缓存直接回缓存不搜索），需搜索时 NAS 下发启用插件+渲染后搜索词，手机并发抓搜索页、NAS 按原 exactDetailMatch 选详情页、手机再抓详情页，页面 gzip 回传（/api/resources/client-pages，会话 token 10 分钟、页数/大小上限）；NAS 用 searchPlugin+页面映射 fetcher 原逻辑提取/匹配，via=client 搜索记录标「手机网络」；抓取失败/Cloudflare/详情失败的源自动 NAS 补搜并在 notes 写明原因，前端记住跨域被拦 host 7 天跳过白试（手动重新搜索再试），TPDB 直连不通（没开代理）时整批改 NAS 搜；结果经 fetchResourcesMode 合并/去重/永久缓存 resource_cache 并后台解包，同 NAS 搜索；自动获取与批量下载仍 NAS 搜索
- [x] 解包排序：sortResources 先按 unpackSortGroup 分组——已解包内容匹配(ok) > 已解包未确认(unknown) > 解包中/重试中 > 无法解包(失败冷却中) > 内容不匹配，组内仍 4K中字>4K>1080p中字>1080p>720p>SD>未知、同级体积大在前；详情页文案同步
- [x] 版本号改 2026.12.30-1426 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目 + README 网络/缓存/排序说明，代码无 1419 残留（台账/CHANGELOG 历史除外）；新增 TestClientDirectLoading（前端接线、客户端场景缓存、插件完整性判定、gzip 解码、解包排序分组），旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check + 客户端 JS 逻辑 harness（normScene/筛选翻译/分页拼接/标记）通过；不上传（等确认）；NAS 实机待拉新版看：开代理列表/详情直连速度、关代理自动 NAS 回退不卡、手机搜索命中源标「手机网络」、跨域源改 NAS 搜并写明、搜到资源永久缓存、解包排序分组

追加：「要实时匹配实时排序。在页面上点击返回后，页面上也要实时显示已有资源的标记。」（2026-12-30 14:16，附截图：7 条资源已解包 0 条、7 条后台解包中；1402 已发，本批在其上叠加）

- [x] 慢因：详情页解包期间 6 秒一轮静默刷新（批量感）、打开预览加载中时整轮推迟不重排、无进展 30 轮后停刷（晚到的解包/失败冷却重试不再上屏）；返回列表要等整页 TPDB 重拉完才有标记（骨架屏期间无标记），停留在列表时标记永不更新
- [x] 详情实时：scheduleResPoll 1.5 秒一轮（无进展 80 轮后 5 秒、仅剩失败等重试 15 秒，但详情开着就不停，隐藏时暂停）；服务端每轮 enrichResourcesFromPreview 用新落地解包重匹配（verifyMatch）+ sortResources 重排，哪条先解完哪条先动；状态（unpacked/pending/failed）变化重置无进展计数；resSeq 防旧响应覆盖、resLoading 防轮询重叠
- [x] 打开的预览不再挡排序：openPreviews 按 magnet 保存已打开预览（已加载走 pvCache 重渲染、加载中恢复等待文案），重排后按 magnet 找回行；togglePreview 计时/完成/失败都按 magnet 定位当前行；手动预览成功后立即 loadRes(false,true) 重匹配重排
- [x] 返回标记秒显：loadRes 每轮把匹配条数（不含 mismatch，与卡片标记口径一致）updateSceneResourceCount 写回 scenes/listCache/perfListCache/cur.similar；场景列表与演员场景列表各存内存缓存（listCache/perfListCache，key=筛选+页码/演员+页码+排序+每页），返回时先瞬间渲染缓存列表（标记已更新）再 silent 后台刷新（不清空、不骨架，失败保留缓存）
- [x] 列表标记持续实时：新增 POST /api/resource-counts（cardmark.go resourceCounts，上限 100 条，只查库不打 TPDB，口径同 applyResourceCounts）；前端每 3 秒 refreshResourceMarks 查当前可见列表/Similar 条数，有变化才重渲染（保留多选勾选）；pageshow persisted（bfcache/安卓手势返回）与 visibilitychange 回前台立即刷新标记+详情资源
- [x] 防轮询打爆 TPDB：sceneDetail 加 60 秒内存缓存（scenes.go，上限 512 条清表），1.5 秒轮询只打本地库
- [x] 版本号改 2026.12.30-1419 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1402 残留（台账/CHANGELOG 历史除外）；新增 TestRealtimeMatchSortMarks（counts 上限/空、sceneDetail 缓存命中、前端实时接线、旧 6 秒/30 轮行为已删），TestUnpackMatchSort 文案断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过（临时下载 go1.23.4 到 /tmp 跑的）；不上传（等确认）；NAS 实机待拉新版看：解包逐条实时重排、打开预览时也重排、返回列表标记秒显、列表停留标记自更新

追加：「UI有问题」（2026-12-30 13:02，附截图：手机上筛选面板展开「网站」后，面板边框在应用按钮下结束，「导演」「持续时间」行溢出边框，与下方「多选」「刷新」按钮及拉取时间文字重叠；1135 已发，本批在其上叠加）

- [x] 根因：桌面高度上限规则选择器权重更高——`body.fest .fpanel{top:108px;max-height:calc(100vh - 124px)}`（节日期间，元旦前后 fest 开）与 `html[data-navpos="side"] .fpanel{top:16px;max-height:calc(100vh - 32px)}` 都压过手机端 `@media(max-width:900px)` 里的 `.fpanel{...max-height:none;overflow:visible}`；面板盒子被限高停在列表中间，行内容 visible 溢出，压到 .content 的多选/刷新 bar 与分页上
- [x] 修复：手机端媒体块内以同等/更高权重重述 `body.fest .fpanel,html[data-navpos="side"] .fpanel,html[data-navpos="side"] body.fest .fpanel{position:static;top:auto;width:100%;max-height:none;overflow:visible}`，面板自然撑高、内容排在其后；桌面吸顶/内部滚动不变
- [x] 版本号改 2026.12.30-1402 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1135 残留（台账/CHANGELOG 历史除外）；TestMobileScrollFix 新增重述规则断言 + 必须位于 fest/side 桌面规则之后的顺序断言，版号断言同步
- [x] 发版 2026.12.30-1402（本地 1302 改版号三处+CHANGELOG+台账）；并行改动文件 dbpreview.go/preview.go/README.md 一并核对纳入本版推送；NAS 实机待拉新版看：手机节日期间展开筛选面板不再与多选/刷新/分页重叠

追加：「每次拉到资源的时候就后台解包，接不了包要写明原因。」（2026-12-30 11:33；0823 已发，本批在其上叠加）

- [x] 拉到即解包全覆盖：搜索新鲜结果/缓存命中（resources.go 高/低优先级）、用户上传（uploads.go）原本已排队；补外部导入（extimport.go 提交后按组低优先级排队）与数据库导入（dbshare.go 提交后逐行低优先级排队，已解包的 worker 经 preview_cache 跳过）
- [x] 解不了写明原因：新增 preview_failures 表（main.go DDL，infohash 主键）+ 内存副本，startPreviewJob 失败 previewFailurePut 存原因、成功 previewFailureDelete 清除（手动预览与后台解包共用）；enrichResourcesFromPreview 返回 (unpacked,pending,failed)，失败行挂 UnpackError，冷却内计 failed（前端不再轮询）、冷却过计 pending 且 UnpackRetrying 保留上次原因；resourceResult 新增 unpack_failed
- [x] 前端：资源行红色徽标「解包失败：<原因>（约 5 分钟后自动重试，也可点「预览」立即重试）」/「上次解包失败，已重新排队重试：<原因>」；汇总行加「N 条解包失败，原因写在每条资源下面」
- [x] 版本号改 2026.12.30-1135 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 0823 残留（台账/CHANGELOG 历史除外）；新增 TestUnpackFailureReason（新鲜失败计 failed 带原因、过期失败计 pending 带 retrying、导入/上传排队与落库接线），TestUnpackMatchSort 签名与前端断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过；不上传（等确认）；NAS 实机待拉新版看：无人做种资源行写明原因、导入后后台解包


追加：「还是没有在后台解包。速度太慢了。要等十几秒甚至一分多钟。」（2026-12-30 08:22，附截图：4 条资源预览都在「正在找 peer 拉文件清单…已等 10-12s（最长约 150 秒）」；0813 已发，本批在其上叠加）

- [x] 慢因一：找 peer 串行等满——中继通道等满 15 秒（除非凑够 12 个 peer）、没 peer 再直连等满 15 秒、之后才拉元数据、HTTPS 缓存兜底又是 3 个源串行各 15 秒。修复：中继/直连/HTTPS 缓存三路并行竞速、谁先拿到元数据谁赢；找 peer 凑够 4 个或有 1 个满 2.5 秒就走（通道预算 15s→10s）；HTTPS 缓存 3 源并行（各 10s）；拉元数据并发 8→16
- [x] 慢因二：后台只有 2 个 worker、单 FIFO 队列，自动获取爬到的磁力排队堵住详情页正在看的资源，看起来像没后台解包。修复：worker 2→6、并发槽 3→8（手动点预览仍有槽）；详情页/上传走高优先级队列插队，自动获取走低优先级
- [x] 慢因三：后台解包失败冷却 30 分钟，失败一次半小时不再后台重试、每次点都现等。修复：冷却 30min→5min；单次预算 150s→90s，前端提示同步「最长约 90 秒」
- [x] 版本号改 2026.12.30-0823 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 0813 残留（台账/CHANGELOG 历史除外）；TestPreviewPrefetch 并发断言同步 6 worker/8 条一批，新增速度断言（冷却/预算/高优先级队列/找 peer 提前走）
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 node --check 通过；不上传（等确认）；NAS 实机待拉新版看：详情页资源后台解包是否秒开、自动获取时详情页是否还被堵

追加：「节日提示去掉。有时候还是一直加载中。优化一下。让他跟直接在tpdb 官网打开一样快。」（2026-12-30 00:16，附截图：元旦快乐大横幅+页脚雪景大图占屏、下面一直加载中；2356 已发，本批在其上叠加）

- [x] UI 遮挡修复（2026-12-30 08:14 追加「UI遮挡修一下，一起发」）：#garland 高度 46→34px、z-index 1→0 收进顶边窄带，body.fest header padding-top 40→42px 内容整体避开灯串，header>*:not(#garland) z-index:1 内容在灯串之上；#logodeco 26×31→19×23px、偏移收小不再盖 TPS 字样
- [x] 节日提示去掉：删 festbanner 大横幅（问候语+节日大图）和 festfoot 页脚大场景图，连带删 sceneSVG/pineTree/clayHouse/giftBox 等只给大图用的 SVG 代码（index 288KB→273KB）；顶栏 garland 灯串 + logodeco 小装饰保留，设置→系统→节日装饰开关照常
- [x] 慢因一：SPA 壳 288KB 未压缩 + Cache-Control:no-store，每次打开全量重下。修复：frontend.go 启动预压缩 gzip（约 77KB）+ ETag，serveIndex 支持 If-None-Match 304（Cache-Control:no-cache 只校验不重下，新版 ETag 变不会卡旧壳）；gzipMiddleware 压缩 HTML/JSON/text 响应（>1KB，BestSpeed），图标/DB 导出 gz/插件 zip 等二进制原样透传
- [x] 慢因二：TPDB 每请求唯一 _cb + no-cache 请求头，全部绕过 CDN 直连源站（官网走 CDN）。修复：_cb 改 30 秒分桶（cacheBustForce，数据最多旧约 30 秒；force 刷新按钮唯一 _cb 强制最新，tpdbScenesChunk 透传 force——以前 force 只记日志没真生效），tpdbHeaders 只留 Authorization
- [x] 慢因三：详情等 Similar 第二请求、loadDirs 串行、设置页串行。修复：/api/scene?similar=0 先回详情，新增 /api/similar（前端传 performer/site/exclude，不重拉详情）异步补 Similar Scenes；detail/performer 页 loadDirs 与详情并行；设置页 settings/rules/dirs Promise.all
- [x] 慢因四：50/100 条分页上游 chunk 串行。修复：stitchPages 首 chunk 落地知 total 后其余 chunk 并行预取（最后一页/越界不浪费请求），组装仍按序、去重补位/部分失败降级不变
- [x] 一直加载中封顶：TPDB 单次超时 15s→8s（列表/详情/演员/browse/suggest），重试退避 0.4/1/2.5s→0.2/0.6/1.5s；前端 api() 支持 timeout（AbortController），列表/browse/详情/演员/Similar 35s 封顶报错+重试按钮，不再无限转
- [x] 其他：getSetting 内存缓存（setSetting 同步更新，env 仍优先；settings 表唯一写入点就是 setSetting）、applyMarks 只查本页 keys（原全表扫描）、骨架占位卡片（场景/browse/演员场景网格）、首屏 10 张封面 eager+fetchpriority=high、preconnect TPDB API/图片 CDN
- [x] 版本号改 2026.12.30-0813 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 0032/0016 残留（台账/CHANGELOG 历史与负断言除外）；2026-12-30 08:13 重新批准发版，按实际发布时间改版号 0813；新增 TestSpeedOptimizations（节日大图已删、gzip 壳往返/304、JSON gzip/二进制透传、_cb 分桶/force 唯一、无 no-cache 头、设置缓存），节日/stitch/旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过；不上传（等确认）；NAS 实机待拉新版看：节日横幅/页脚大图消失（灯串还在）、首次/重复打开速度、列表翻页与刷新按钮新鲜度（30 秒内可能旧、刷新强制最新）、详情先出 Similar 后补、50/100 条速度

追加：「手机版会有一瞬间这样的阴影。怎么去掉？」（2026-12-29 23:55，附截图：Similar Scenes 卡片右半被蓝色选中层盖住、弹出复制/全选/大声朗读/网络搜索/共享菜单；2347 已发，本批在其上叠加）

- [x] 根因：不是程序自己的阴影，是安卓 Chrome 的点按高亮（tap highlight 蓝底闪一下）+ 长按选中文字/图片（蓝色选中层 + 复制/共享菜单）；此前 CSS 无 -webkit-tap-highlight-color / -webkit-touch-callout / user-select 处理
- [x] 修复（web/index.html 样式末尾）：html{-webkit-tap-highlight-color:transparent} 关点按蓝闪；body,body *{-webkit-touch-callout:none;-webkit-user-select:none;user-select:none} 界面长按不选中不弹菜单；img,a{-webkit-user-drag:none} 图片/链接不拖拽；input,textarea,[contenteditable],pre,code,#logbody 恢复 user-select:text + touch-callout:default，输入框和日志仍可选中复制；登录页（main.go loginHTML）同样处理、密码框可选中
- [x] 版本号改 2026.12.29-2356 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 2355 残留（台账/CHANGELOG 历史与负断言除外）；新增 TestMobileTapShadow 断言四条 CSS + 登录页，旧版号断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过（TestMobileTapShadow 新增）；不上传（等确认）；NAS 实机待拉新版后手机点按/长按卡片验证无蓝影、无复制菜单，输入框/日志仍可复制


追加：「演员性别要做好区分。」（2026-12-29 23:44，附 Similar Scenes 截图：男女标签同色）+「女粉、男蓝、跨性别紫、非二元黄、未知灰，全覆盖。」+「手机版表格要修一下（表格只占左半屏、标题截断）。」（2334 已发，本批在其上叠加）

- [x] 根因：.pill.f/.pill.m 两条 CSS 完全相同（都用主题 accent 色），性别只靠小符号区分
- [x] 性别固定配色（十八套主题白天/黑夜一致）：女粉 #ec4899 / 男蓝 #3b82f6 / 跨性别（女/男）紫 #a855f7 / 非二元黄 #ca8a04 / 间性青 #14b8a6 / 未知灰 #9ca3af；标签底色+边框同色系、符号在实心圆里（♀/♂/⚧/◐/⚥/?），悬停显示性别名；genderKind 统一判定（TRANSGENDER_FEMALE 等枚举、空格/连字符写法都认）
- [x] 覆盖位置：场景卡片、Similar Scenes、表格、演员列表/详情标题、场景详情演员卡片（名字旁+底栏）、筛选性别复选框
- [x] 手机表格：根因是表格渲染在 .grid 里只占一列（手机两列网格=左半屏）；.grid>.scenetablewrap 跨满整行；≤900px 取消 min-width:900、table-layout:fixed 列宽、标题完整换行不截断、隐藏时长/片商列、演员标签换行、表头精简；.layout>.content 手机满宽
- [x] 预览图 ~/workspace/tps-gender-colors-preview.png（白天+黑夜）+ ~/workspace/tps-mobile-table-preview.png（390px，真实 CSS 渲染，已目检）
- [x] 版本号改 2026.12.29-2347 三处（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 2334 残留（台账/CHANGELOG 历史与负断言除外）；TestPerformerGenderColors 断言六色/符号/覆盖位置/手机表格，旧 .pill.m 断言同步
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过；不上传（等确认）；NAS 实机待拉新版看性别颜色与手机表格
追加：「还抓不到呢。」（2026-12-29 23:06，Docker Copilot 仍探测不到 TPS 图标；1858 已发，本批在其上叠加）

- [x] 核查：/favicon.ico 路由/Content-Type(image/x-icon)/鉴权白名单/index.html 与登录页 icon link/manifest/OCI logo 标签原本都在且正确（1015 已修真 ICO）；剩余可疑点：ICO 37KB（128 档占 22KB）可能超探测器大小上限、条目 planes=0 不规范、图标响应无跨域头（面板跨域 fetch 会被浏览器拦）、无 /favicon.svg 与 /assets|static|public 别名、标签只有 OCI logo 一种
- [x] 修复：ICO 重做 16/24/32/48/64 五档约 15KB、planes=1；新增 assets/favicon-128.png、assets/favicon.svg，路由补 /favicon.svg、/icon-128.png 及 /assets/、/static/、/public/ 下 favicon.ico/png、logo.png 别名，全部免登录；图标与 manifest 响应加 Access-Control-Allow-Origin:*、Cross-Origin-Resource-Policy:cross-origin、ETag（ServeContent 支持 HEAD/range/条件请求）；index.html 与登录页 head 补 shortcut icon(type=image/x-icon)/svg/192 链接；manifest 图标 64/128/192/512；Dockerfile/workflow/compose 加 org.opencontainers.image.icon + net.unraid.docker.icon 标签；README 图标说明同步（含面板缓存失败时重启面板/手动填直链）
- [x] 版本号改 2026.12.29-2306（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 1858 残留（台账/CHANGELOG 历史除外）；TestFaviconUnauthenticated 断言别名/svg/128 路由、CORS/CORP/ETag、ICO<32KB 与 planes=1、shortcut/svg 链接，OCI 标签断言补 icon/unraid
- [x] 追加：前四个主题也有紫色，弄回原来的（只有紫霞主题紫，其他恢复原配色）+ 前四个主题也加入跟紫色主题一样的光效：--menu-*/--violet-* 默认改主题变量（bar/accent），紫色变量只在 html[data-theme="violet"] 下生效；body 紫背景只留紫霞，其他主题原 bg 加主题色晕染；卡片/开关/滑杆/导航文字/语言菜单改主题色；光带/描边/辉光（header/settabs ::before/::after、glassFloat）改 --glow/--glow2 跟随主题色，五主题都有光效；预览图 ~/workspace/tps-themes-glow-preview.png
- [x] 追加：ThePornDB 请求老失败 EOF，查原因加重试容错：根因多为 LAN 代理关闲置隧道后复用死连接（Transport 无 IdleConnTimeout、自定义 Dial 未开 HTTP/2）；tpdbJSON 重试封装（4 次、0.4/1/2.5s 退避、每次新 cache-bust、重试前 CloseIdleConnections），EOF/ErrUnexpectedEOF/reset/broken pipe/超时/429/5xx 重试、401/404 不重试；列表/详情/演员/tpdbGET 全走 tpdbJSON；Transport 调优 ForceAttemptHTTP2+IdleConnTimeout 30s（代理/direct/httpClient 三处）；TestTPDBRetryEOF 断言掉线两次后成功、503 重试 4 次、401/404 只试 1 次
- [x] 测试 go vet/test/build + node --check 通过；不上传（等确认）；NAS 实机待拉新版后 Copilot 刷新验证，仍抓不到则重启面板清缓存或手动填自定义图标直链

追加：「再加一个红色，黄色，青色，粉色，黑色。」（2026-12-29 23:17，主题；2306 未上传，本批在其上叠加）

- [x] 新增红/黄/青/粉/黑五套主题（共十套，白天+黑夜）：web/index.html 主题变量块（深色玻璃 bar、accent/soft/border/bg 全套）+ 每套 --glow/--glow2 辉光色（红 #ef4444/#f97316、黄 #facc15/#f59e0b、青 #22d3ee/#38bdf8、粉 #ec4899/#f472b6、黑银白 #d4d4d8/#a1a1aa），光带/描边/辉光/毛玻璃卡/背景晕染走通用 --glow 层与紫色主题同款；THEMES 列表加五项（黑色色点灰黑渐变，夜里也看得见），调色板色点 10 个换行 5+5 两排，设置文案「十套主题」；新主题 logo 浅色调（深色 bar 上看得清），黄色选中胶囊文字深棕（白字压黄看不清）；不匹配资源夜模式底色补五主题
- [x] 预览图 ~/workspace/tps-themes-new-preview.png（五新主题夜模式，真实 CSS 渲染，已目检）
- [x] 版本号改 2026.12.29-2317（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，代码无 2306 残留（台账/CHANGELOG 历史除外）；TestThemesAndFestivalFrontend 断言五新主题 day/night 变量/辉光色/THEMES 项/色点换行/黄色胶囊，旧「五套主题」断言改十套
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过；不上传（等确认）；NAS 实机待拉新版后逐套切新主题（白天/黑夜、顶栏/侧栏、调色板两排色点）验证

追加：「追加配色主题：马尔斯绿#01847F+玫瑰粉#F9D2E4、碧绡#C0D392+桃霞粉#FFA6A0、青岚#73AE52+云腴#FBF1D7、青蓝#00B7C7+沧浪#B1D5C9、玫瑰粉#D87888+月白#E8F0F2、沧溟蓝#0E61AC+玉釉杏#FAF2E0、缃云黄#F4DC84+晴川蓝#79BEDF、霜纨白#FCF9E8+岫烟青#00B7C7。每个做一个主题。」（2026-12-29 23:20；2317 未上传，同批叠加，版号不变）

- [x] 八套双色配色主题（共十八套，白天+黑夜）：marsgreen 马尔斯绿·玫瑰粉 / bixiao 碧绡·桃霞粉 / qinglan 青岚·云腴 / qingblue 青蓝·沧浪 / rosepink 玫瑰粉·月白 / cangming 沧溟蓝·玉釉杏 / xiangyun 缃云黄·晴川蓝 / shuangwan 霜纨白·岫烟青；配色按给定两色推导（accent 取饱和色、bar 主色压深、bg/soft 取浅色晕染、--glow/--glow2 两色辉光走通用光效层、色点双色渐变、logo 浅色调、不匹配夜底色补齐）；调色板色点改每排 6 个（18 个三排），设置文案「十八套主题」
- [x] 预览图 ~/workspace/tps-themes-pairs-preview.png（八套双色主题夜模式+十八套调色板，真实 CSS 渲染，已目检）
- [x] 测试断言补八套 day/night/THEMES 双色渐变/辉光，旧十套文案与色点宽度断言同步；gofmt/vet/test/build + node --check 通过（见下）

追加：「你这也不是按照我发给你的配色来的呀。完完全全按照这个配色来。上面的为主色，下面的为强调色。比如青岚色是主色，云萸色是强调色。」（2026-12-29 23:26；2317 未上传，同批叠加，版号改 2326）

- [x] 八套双色主题重做：主色（上）原值 = --bar（顶栏/侧栏/设置菜单）/--deco/--glow，背景/边框/文字由主色推导；强调色（下）原值 = --accent（选中胶囊/按钮/开关/滑杆/角标）/--deco2/--glow2/--accent-soft，logo 用强调色原值（碧绡桃霞粉压浅绿看不清，logo 用压深强调色）；选中胶囊渐变 = 强调色→强调色混主色；浅强调色文字走 --on-accent 深色（通用变量，默认白，其他主题不变）；黑夜版主色压深做 bg/card/bar、强调色原值不变；不匹配夜底色同步
- [x] 预览图 ~/workspace/tps-themes-pairs2-preview.png（八套白天+黑夜，真实 CSS 渲染，已目检主/强调色）
- [x] 版本号改 2026.12.29-2326 三处 + CHANGELOG 条目，代码无 2317 残留；测试断言改主/强调色原值（--bar 主色、--accent 强调色、--glow/--glow2）
- [x] 发版上传适配：push-files 只接受 UTF-8、二进制 favicon.ico/favicon-128.png 推不上去且缺 embed 文件会让 Docker 构建失败，故两图标改 base64 内嵌 favicon_data.go（字节与 assets/ 一致），favicon.svg 照常文本上传
- [x] 发版：版本号改 2026.12.29-2334 三处（main.go const+登录页 / web/index.html / docker.yml）+ main_test.go 断言，CHANGELOG 将未发版的 2306/2317/2326 合并为 2334 一条，代码无 2326 残留（台账/CHANGELOG 历史除外）
- [x] 测试 gofmt 无输出、go vet/test/build + 前端 2 个 script 块 node --check 通过；NAS 实机待拉新版逐套切双色主题（白天/黑夜）验证


用户原话：「然后给我加一个数据库导出和导入功能。应用场景是比如我重新docker或者我的朋友新建docker我可以把我已经缓存的资源分享给他，他就不用再重新搜索了。然后再加一个，每周一8点，自动导出数据库到github。设置里需要可以填写github的key等信息。还有一个功能就是自定义数据库源。默认写我的数据库源。别人安装完新docker之后可以手动触发一次下载更新数据库。然后可以设置多久更新一次数据库。」（2026-12-29 09:42）
追加：「弄好渲染预览图 ~/workspace/tps-dbshare-preview.png 给用户看。」
追加：「改成导入导出数据库。改成自动导出到GitHub，导出时间用cron5位表达式让用户自己设置。不要固定周一。」（2026-12-29 09:47）
前置批次 0939（数据库预览只读页+表头排序+每页 25/50/100）、0942（数据库分享三功能）未上传，本批在其上叠加，一起发。
追加：「以后有什么定时任务都要设置成cron。设置cron的时候可以像图片一样对照设置防止小白不懂。要能实时预览。」+「只要 5 位表达式：分 时 日 月 周，不要秒和年。」（2026-12-29 09:50，附分字段对照截图）默认仓库 Herman98521/tps-cache 已由用户账号建好（公开），Token 待用户自己生成填入 TPS 设置。

- [x] 导入导出数据库（设置 → 系统 → 导入导出数据库）：导出 resource_cache 有资源行（空结果不导，免得挡住对方搜索）+ preview_cache 为 tps-cache-日期.json.gz；不导 settings/密钥/Cookie/目录/规则/任务；导入合并非覆盖（本地空或导入更新才替换，预览同 hash 跳过），TestDBShare 断言格式校验/空行跳过/合并 SQL 条件
- [x] 自动导出到 GitHub，时间用 cron 5 位表达式用户自设（不固定周一）：默认 `0 8 * * 1`（每周一 08:00，容器本地时间）；支持列表/范围/步长/英文月周名、周日 0/7、dom+dow 同限时或逻辑、闰日；设置填 Token（不回显）/仓库（默认 Herman98521/tps-cache）/分支/文件路径/cron+开关，cron 填错保存报错、清空恢复默认，设置页显示下次导出时间；Contents API 提交（已有文件带 sha 更新），容器当时没开下次启动补上一次，失败等下个时间点（不再每分钟重试）；「立即导出到 GitHub」手动验证；公开仓库磁链可被任何人下载的提醒写进设置页（TestDBShareSchedule 断言默认/自定义/非法表达式）
- [x] 自定义数据库源：默认源 https://raw.githubusercontent.com/Herman98521/tps-cache/main/tps-cache.json.gz；「立即下载更新数据库」手动触发合并；自动更新间隔可选 不自动/每天/每3天/每周/每月（sourceUpdateDue 单测，失败也记时间按间隔重试）；源可改自己的直链，私有仓库可填源 Token
- [x] 文案改「导入导出数据库」：系统子页签、卡片标题、错误提示路径同步，无「数据库分享」残留（CHANGELOG/台账历史条目除外）
- [x] 版本号改 2026.12.29-0947（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 0942 残留（CHANGELOG/台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过
- [x] 渲染预览图 ~/workspace/tps-dbshare-preview.png 给用户看
- [x] cron 可视化编辑器（可复用组件 cronEditorHTML，导出/更新两个定时任务共用，以后新定时任务都用它）：分 时 日 月 周 5 格对照填（只要 5 位，不要秒和年），每格标范围、* = 每个；格子↔完整表达式双向同步（改表达式自动反解析回格子）；常用预设一键填（每周一 08:00/每天 08:00/每周五 22:30/每 6 小时/每月 1 日 08:00/工作日 09:00）；实时预览中文意思 + 接下来 3 次执行时间（容器本地时间），填错当场指出第几位（JS 解析器与 Go parseCron 同规则：列表/范围/步长/英文名/周日 0/7/dom+dow 或逻辑）
- [x] 数据库源自动更新间隔下拉改开关 + cron（默认关、0 9 * * 1 每周一 09:00，清空恢复默认）：TPS 定时任务统一 cron，无间隔型定时器；旧间隔 24/72/168/720 小时自动映射 cron（每天 08:00/每 3 天 08:00/每周一 08:00/每月 1 日 08:00）继续生效，保存新设置后清旧间隔防复活（legacyIntervalCron + cronDue 单测）
- [x] 版本号改 2026.12.29-0954（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无旧版号残留（CHANGELOG/台账历史条目除外）
- [x] 渲染预览图 ~/workspace/tps-cron-preview.png 给用户看
追加：「如果我从其他站已经爬了番号和磁力资源。我要怎么才可以导入到这里合并起来？可以通过匹配番号片名等方式去匹配资源吗？」+「你要给我一个导入模板和例子。多举几个例子。」+「例子要详细：哪些能匹配到、哪些不能匹配到，逐个列出来说明原因。」（2026-12-29 09:55-09:57）0954 上传中，本批在其上叠加。

- [x] 外部资源导入（extimport.go）：同一导入按钮自动识别 tps-external-resources JSON / 裸数组 / JSONL / CSV（中英文表头）/ .gz；强组合别名匹配（番号、片商+日期、纯片名完整一致、演员+片名、片商+片名、演员+片商+日期，任意一把对上即合并），资源名可提取番号/点版番号；弱身份（只有演员/片商/日期/片商+演员/只有磁力）跳过计无法匹配，坏磁力（无 btih）单独计；hash 去重、重复导入安全、与已搜索缓存按 hash 合并（已有资源不被清掉，空的当前缓存行不遮挡导入资源）；导入资源不因资源名被重标不一致
- [x] 模板文件 examples/import-template.json（5 例）+ examples/import-template.csv，导入导出页可下载（/api/dbshare/import-template[.csv]）
- [x] 对照例子 examples/import-examples.json 共 26 个逐个说明：能匹配 13（番号、点版番号、片商+日期、片商空格、YY.MM.DD 日期、纯片名、演员+片名、演员+片商+日期、片商+片名、资源名提取番号×2、只写一位演员、一部片多磁力）；不能匹配 13（只有演员/片商/日期/片商+演员/只有磁力=导入跳过；片名少词、中文译名、番号前导零、日期写反、片商简称、演员颠倒+片名不全=对不上目标场景；磁力无 btih=坏磁力；身份对磁力错=会误挂），每例 note/expect 写明原因
- [x] IMPORT.md 详细说明（匹配原理、字段表、26 例逐个原因、A 导入跳过/B 对不上两类）+ 导入导出页说明与下载按钮 + README 入口；TestExternalImport 断言模板/例子/CSV 解析、强组合命中、弱身份无别名、错误身份不命中、hash 合并、文档与页面文案
- [x] 版本号改 2026.12.29-0956（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 0954 残留（CHANGELOG/台账历史条目除外）

追加：「然后再场景页面或者筛选页面。只要是有场景卡片的地方。都加一个区分是否有资源的方式。比如一页25个场景，其中3个场景我已经有资源了，我通过加细亮边框来区分。或者什么其他方式好区分的你给我说一说，我再决定用哪个，最好有预览图让我选择。」（2026-12-29 09:59，预览图 ~/workspace/tps-card-mark-preview.png 六方案）→「这几个我全要。弄成模板，让用户自行选择用哪个。」（2026-12-29 10:03）
追加：「导入页要看到通俗导入说明（IMPORT.md 已通俗化），去掉 JSON 字样只推表格模板，同步更新 main_test.go 断言。版本号改 2026.12.29-1006。」（2026-12-29 10:05）0956 未上传，本批在其上叠加。

- [x] 卡片标记 A-F 六模板全做（cardmark.go + web/index.html）：A 亮边框（3px+辉光）/ B 左上胶囊角标「有资源 · N条」（多选时右移避开勾选框）/ C 右上磁力图标 / D 标题绿点+条数 / E 无资源弱化（变暗去色，悬停恢复）/ F 组合（2px 细边框+右上条数角标，默认）；设置 → 系统「场景卡片有资源标记」下拉自选，即时生效、localStorage tps_cardmark、首屏 dataset 防闪；所有卡片共用 sceneCard（场景/筛选页、演员详情场景、Similar Scenes）一处渲染、CSS 按模板显隐标记件
- [x] 后端批量计数 applyResourceCounts（listScenes + similarScenes，一页一次查询）：后缀模式（已搜索缓存任意版本/模板指纹）+ 外部导入别名精确键，SQL 只取 item hash 身份不取磁链；计数口径与详情页一致（pickCachedCandidate：已有资源任意键计数、导入合并 hash 去重、空当前行遮 legacy 不遮导入、空结果不标记），Scene 新增 resource_count；TestCardResourceMarkTemplates 断言计数 7 例 + 六模板/设置入口/共用渲染
- [x] 导入页通俗说明：导入导出卡直接写明下载模板表格、Excel/WPS 填、一行一条、磁力必填、任意一组身份、认不出的情况、合并不清旧；去掉 JSON 字样（导出/导入行文案同步通俗化），只推表格模板一个下载按钮（表头改中文），对照例子/JSON 模板不再在页面推广（后端导入兼容不变）；IMPORT.md 通俗版（无 JSON 字样，26 例保留）；TestExternalImport 断言同步（通俗文案在、JSON 推广文案不在）
- [x] 版本号改 2026.12.29-1006（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 0956/1003 残留（CHANGELOG/台账历史条目除外）
- [ ] 不上传（等确认）；Token 待用户生成后填入设置，自动导出/默认源才通

追加：「刷新了还是没有。」（2026-12-29 10:13，Docker Copilot 刷新后仍探测不到 TPS 图标）1006 上传中，本批在其上叠加。

- [x] 核查 favicon：未登录 /favicon.ico、/favicon.png、/logo.png、index.html icon link 原本都在，但 /favicon.ico 返回的是 512px PNG（178KB）且 Content-Type=image/png、页面只链了 png——严格校验 ICO 的探测器拒绝，这就是抓不到的原因
- [x] 修复：assets/favicon.ico 真多尺寸 ICO（16/24/32/48/64/128，37KB，image/x-icon）+ favicon-16/32/64/180/192.png 小图，路由 /favicon.ico、/favicon.png(64)、/favicon-16x16.png、/favicon-32x32.png、/apple-touch-icon(-precomposed).png(180)、/icon-192.png、/icon-512.png、/logo.png 全部未登录可达，ServeContent 带 Content-Length、支持 HEAD/range；/site.webmanifest 与 /manifest.json 未登录可达；index.html 与登录页 head 加 ico/png/apple/manifest 链接；TestFaviconUnauthenticated 断言每路由类型/长度/HEAD/ICO 魔数/manifest/登录页链接，API 仍需登录
- [x] 版本号改 2026.12.29-1013（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 1006 残留（CHANGELOG/台账历史条目除外）
- [ ] 不上传（等确认）；NAS 实机待用户拉新版后在 Docker Copilot 刷新验证（面板若缓存探测失败需重启面板/等下次探测）

追加：「一起发这版。更新说明一起写。」（2026-12-29 10:15）0956 外部导入 + 1006 卡片标记/导入页通俗说明 + 1013 favicon 修复合并为同一版 1015 一起发，不再分开发 1006。

- [x] 版本号改 2026.12.29-1015（main.go const+登录页 / web/index.html / docker.yml），CHANGELOG 将外部导入、卡片标记、导入页通俗说明、favicon 修复合并为一条 1015 更新说明（删 0956/1006/1013 独立条目），代码无 1013 残留（台账历史条目除外）

追加：「这个也要优化一下。」（2026-12-29 10:36，附手机截图：cron 编辑器周格提示换行把输入框顶掉行、Cron 表达式和标签挤一行）1015 已发，本批在其上叠加。

- [x] cron 编辑器手机优化（web/index.html）：5 格 grid 改 repeat(5,minmax(0,1fr)) 一行均分，.cronfield min-width:0 + flex 纵排，范围提示 nowrap 不换行（周提示缩短为「0-7·日=0/7」），5 格输入框对齐同一行不掉行；输入框选择器提权（.setrow .ctl .cronfield input）修掉被设置行通用 input 的 padding:11px 14px 挤压；手机 Cron 表达式改标签在上、输入框整行在下（flex-direction:column），预设按钮/预览收紧；桌面布局不变
- [x] 版本号改 2026.12.29-1037（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 1015 残留（CHANGELOG/台账历史条目除外）
- [ ] 不上传（等确认）；渲染手机预览图给用户看

追加：「新增一个用户上传资源功能。用户可以直接在影片详情页上传资源。这样的话你最好做一个用户系统，可以注册用户。最后再加一个积分规则。积分有什么用目前还没定好。你可以帮我想一下。」（2026-12-29 11:39）+ 参考截图（资源卡：分享者/发布时间/ED2K/5 积分标签/标题/4K/字幕/来源/大小；「我来分享」表单：标题/分享链接/资源大小/分辨率/来源/字幕语言/字幕种类/备注/隐藏链接）（2026-12-29 11:40「你参考一下。」）1037 已发，本批在其上叠加。

- [x] 用户系统（users.go）：注册/登录/退出（用户名 2-24 字、密码 6-64 位，PBKDF2-HMAC-SHA256 加盐哈希，tps_user cookie 会话 30 天、服务端只存 token 哈希）；顶栏「登录 / 注册」按钮，登录后显示用户名+积分，点开看积分/已分享条数/积分流水/退出；访问密码会话 = 站长（管理用户与积分规则、不扣积分）
- [x] 详情页上传资源：详情页新增「用户分享」区 +「我来分享」表单照参考截图（标题预填片名/分享链接磁力·ED2K·http/资源大小/分辨率 480P-8K/来源蓝光原盘·REMUX·BDRip·WEB-DL·HDTV·其他/字幕语言/字幕种类外挂·内封·内嵌/备注/隐藏链接/查看定价）；资源卡照参考图（头像首字母/分享者/发布时间/链接类型标签/积分标签/标题/分辨率·字幕·来源·大小标签/备注/已查看人数）；未解锁隐藏链接不发到浏览器，解锁后复制链接、磁力可下载到 115；自己/站长可删除；用户分享计入卡片有资源标记条数（cardmark.go）
- [x] 积分规则（设置 → 系统 → 用户与积分，站长可调，保存即生效）：默认注册送 20、每日登录送 2、分享资源得 5、隐藏链接默认定价 5/最高 50（分享者可改，不隐藏免费）、下载到 115 扣 0（免费，可调，失败自动退回）；查看隐藏链接支付定价并转给分享者、解锁永久可见；同用户同场景同链接重复分享拒绝不重复奖励；积分不足明确报错；每笔变动写 points_ledger；站长可给用户增减积分、停用/启用（停用踢下线）
- [x] 数据库预览新增 users/user_resources/points_ledger 三表（只读白名单，pass_hash 与分享链接服务端打码）
- [x] 版本号改 2026.12.29-1140（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 1037 残留（CHANGELOG/台账历史条目除外）
- [x] 渲染预览图 ~/workspace/tps-users-preview.png 给用户看（真实前端+示例数据，夜间主题，详情页用户分享卡+我来分享表单）
- [ ] 不上传（等确认）；NAS 实机待用户拉新版验证注册/分享/解锁/积分

追加：「上传资源和每天签到得积分，上传资源每个固定都是10积分，下载/查看资源扣10积分，上传者得到百分之90，我得到百分之10（手续费是10%）。每天签到得50积分，注册必得500积分。积分排行榜，贡献多的排前面。」（2026-12-29 11:48）1140 未上传，本批在其上改规则一起发。

- [x] 积分规则改定版（users.go）：注册 500、每日签到 50（POST /api/user/checkin，账号弹窗签到按钮，每天一次、重复签到不重复发，last_checkin 记日；去掉每日登录自动奖励）、上传固定 10、查看/下载固定扣 10（分享者不能定价，隐藏链接固定 10、不隐藏免费查看）；分成 splitPoints 90/10（10 = 上传者 9 + 站长手续费 1，手续费累计 settings points_site_fees、设置页显示「站长手续费累计」）；已查看过的资源再下载不重复扣分，公开用户资源直接下载扣 10 按 90/10 分成，搜索到的资源下载扣 10 归站长，批量下载逐部扣、失败退回（查看者/上传者分成/手续费全退）；纯站长会话不扣、登录用户账号按规则扣（否则人人有访问密码永不扣分）
- [x] 积分排行榜（GET /api/user/leaderboard + 账号弹窗，未登录也能看）：分享条数 desc → 被查看次数 desc → 积分 desc，前 50，停用用户不入榜
- [x] 设置页积分项同步：注册/签到/上传/查看/下载/手续费%（默认 500/50/10/10/10/10，站长可调）；前端文案全同步新规则（注册弹窗、账号弹窗、分享表单去掉定价输入、查看/下载确认框写明 90/10）
- [x] 版本号改 2026.12.29-1148（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1140 未发，条目改 1148 并写新规则），无 1140 残留（台账/CHANGELOG 历史除外，max-width:1140px 是 CSS）
- [x] 测试 go vet/test/build + node --check 通过（TestUserSystemPoints 断言新默认/分成 9+1/固定价忽略定价输入/签到排行榜入口）
- [x] 渲染预览图 ~/workspace/tps-points-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待用户拉新版验证注册 500/签到 50/上传 10/查看下载扣 10 分成/排行榜

追加：「连续签到递增（第1天50逐日+10封顶100，断签重置）、举报失效得积分、积分等级头衔显示用户名旁、邀请注册得积分、资源点赞收藏小火苗计数、收藏页看自己收藏。」（2026-12-29 11:50）1148 未上传，本批在其上叠加。

- [x] 连续签到递增：checkin_streak 记连续天数，昨天签过 +1、断签重置为 1；奖励 50+(天数-1)*10 封顶 100（checkinReward，设置可调递增/封顶），流水写「每日签到（连续第 N 天）」，按钮显示连续天数
- [x] 举报失效得积分：资源卡「举报失效」按钮（自己的不能举报、每条每人一次、重复举报报错），成功 +5（设置可调），卡片显示举报人数，站长可删被举报资源
- [x] 积分等级头衔：新手(<500)/青铜(500)/白银(1000)/黄金(3000)/铂金(6000)/钻石(10000)，显示在顶栏用户名旁、账号弹窗、排行榜、资源卡分享者名旁、站长用户列表
- [x] 邀请注册得积分：每用户邀请码（账号弹窗显示/复制、已邀请人数），注册填邀请码（或链接 ?invite= 预填）邀请人 +100（设置可调），无效码不报错照常注册
- [x] 点赞收藏小火苗：资源卡 🔥 点赞计数（可取消）、☆ 收藏（可取消），账号弹窗「我的收藏」列表（场景名/资源名/分享者/火苗数，可打开场景）
- [x] 版本号改 2026.12.29-1150（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1148 未发，条目改 1150 并补本批），无 1148 残留（台账历史除外）
- [x] 测试 go vet/test/build + node --check 通过（checkinReward 50/60/90/100 封顶、等级阈值、举报/邀请默认、前端入口）
- [x] 渲染预览图 ~/workspace/tps-points-preview.png 更新给用户看
- [ ] 不上传（等确认）；NAS 实机待验证连续签到/举报/邀请/点赞收藏

追加：「还有用户名彩色标。类似pt站那种。」（2026-12-29 11:52）1150 未上传，本批在其上叠加。

- [x] 用户名彩色标（PT 站风格）：按积分等级给用户名上色——新手灰、青铜铜、白银银、黄金金（带辉光）、铂金青（带辉光）、钻石彩色渐变流动发光；等级头衔标签同色系。共用 unameHTML/levelBadgeHTML 一处渲染，顶栏、积分排行榜、资源卡分享者、账号弹窗、我的收藏分享者、站长用户列表一致；日夜主题分别配色保证看得清
- [x] 版本号改 2026.12.29-1152（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1150 未发，条目改 1152 并补彩色标），无 1150 残留（台账历史除外）
- [x] 测试 go vet/test/build + node --check 通过
- [x] 渲染预览图 ~/workspace/tps-uname-color-preview.png 给用户看（六等级用户名+标签日夜对照）
- [ ] 不上传（等确认）；NAS 实机待验证彩色用户名

追加：「再加一个色彩滚动的效果。」（2026-12-29 11:54）+「白银颜色和新手灰重复了，换成区别明显的银蓝色。」1152 未上传，本批在其上叠加。

- [x] 高等级用户名色彩滚动：黄金/铂金/钻石用户名改渐变文字 + unameColorScroll 动画（background-size 200%、位置 0→200% 无缝滚动；黄金金色流光、铂金青色流光 3s 一圈，钻石彩虹渐变更快 2.2s，均带 drop-shadow 发光）；等级标签背景同步滚动；日夜主题分别配更亮的夜间渐变；prefers-reduced-motion 时停动画。共用 unameHTML/levelBadgeHTML 渲染，顶栏、排行榜、资源卡分享者、账号弹窗、收藏、站长用户列表一致
- [x] 白银改银蓝色与新手灰明显区分：用户名日间 #3d7ab8 / 夜间 #8fc1ee（原银灰 #6e7f92/#c3ccd8 与新手灰太像），白银等级标签同步银蓝底色/边框/文字（日夜两套）
- [x] 版本号改 2026.12.29-1154（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1152 未发，条目改 1154 并补色彩滚动/白银银蓝），无 1152 残留（台账历史除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestUserSystemPoints 新增 unameColorScroll/prefers-reduced-motion/白银银蓝断言）
- [ ] 不上传（等确认）；NAS 实机待验证色彩滚动与白银银蓝

追加：「预览图呢？自动给我最高等级自己解锁任何资源都不需要积分的权限。」（2026-12-29 11:59）1154 未上传，本批在其上叠加。

- [x] 站长自动最高等级：adminLevel=钻石（最高级），applyAdminLevel 给站长会话账号强制钻石+is_admin（/api/auth/me 返回 admin_level/admin_free_unlock，注册/登录/账号弹窗/顶栏一致；没登录用户账号时顶栏显示「站长 · 钻石 · 解锁免积分」，登录了显示「站长免积分」）；站长自己分享的资源卡分享者等级显示钻石
- [x] 站长解锁任何资源不需要积分：ownerFree 改为 admin（不再要求没登录用户账号），隐藏链接对站长直接可见、列表价格对站长显示 0；unlock 接口站长 paid=0 不扣分不分成；chargeDownloadPoints 站长直接免费（用户分享+搜索资源、单条+批量下载都免扣，即使同时登录用户账号）；前端查看/下载确认框站长不弹扣分确认
- [x] 版本号改 2026.12.29-1159（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1154 未发，条目改 1159 并补站长最高等级免积分），无 1154 残留（台账历史除外）
- [x] 渲染等级预览图 ~/workspace/tps-levels-preview.png 给用户看（六等级日夜对照+站长钻石免积分行）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestUserSystemPoints 新增 adminLevel/applyAdminLevel/站长下载免费/非站长不免费断言；getSetting/setSetting 加 pool 空保护）
- [ ] 不上传（等确认）；NAS 实机待验证站长钻石标与免积分解锁/下载

追加：「站长管理用户（送积分、送VIP、删用户上传资源等），用户自己可删自己资源。版本号改 2026.12.29-1201。」（2026-12-29 12:01）1159 未上传，本批在其上叠加。

- [x] 站长管理用户（设置 → 系统 → 用户与积分 → 注册用户）：每用户显示等级/VIP 标/积分/VIP 到期/分享条数；送积分（±积分，流水记「站长赠送积分」）、送 VIP（填天数从 max(现在,原到期) 续期、永久 VIP、取消 VIP；users.vip_until，grantVIPUntil/isVIPAt）、查看资源（GET /api/admin/users/resources?user_id=）并逐条删除用户上传资源（DELETE 同路径，连同解锁/点赞/收藏/举报行）、停用/启用、删除用户（DELETE /api/admin/users?id=，连同其资源/会话/流水/点赞收藏举报，invited_by 清零）
- [x] VIP 权益：有效期内解锁/查看/下载任何资源免积分（listUserResources free 参数、unlock free、chargeDownloadPoints VIP 直接免费；前端查看/下载确认框 VIP 不弹），金色 VIP 标显示在顶栏（VIP免积分）、账号弹窗（到期/永久）、排行榜、资源卡分享者、站长用户列表
- [x] 用户自己删自己资源：账号弹窗新增「我的分享」（GET /api/user/my-resources）逐条删除（DELETE /api/user/resources 仅本人/站长，删他人 403），详情页资源卡删除按钮保留
- [x] 版本号改 2026.12.29-1201（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1159 未发，条目改 1201 并补站长管理/VIP/我的分享），无 1159 残留（台账历史除外）
- [ ] 不上传（等确认）；NAS 实机待验证送积分/送 VIP/删用户资源/删用户/我的分享删除

追加：「用户/资源/积分数据存数据库，导出导入一并带上，迁移站点不丢。」（2026-12-29 12:03）1201 未上传，本批在其上叠加，版本号仍 1201。

- [x] 导出一并带上用户/资源/积分（dbshare_users.go，导出格式 v1→v2，旧 v1 文件仍可导入）：users（密码哈希/积分/VIP/签到/邀请/停用）、user_resources 全字段、resource_unlocks/likes/favorites/reports、points_ledger、积分规则 settings+手续费累计（pointsSettingKeys 白名单）；不导登录会话（迁移后重新登录）、密钥/Cookie/目录/规则/任务仍不导
- [x] 导入合并迁移不丢：按用户名合并并重映射 id（新用户完整恢复原密码登录；同名用户保留本地密码、积分/VIP/签到取更高、停用取或、邀请码只补空且不撞车、invited_by 重映射只补空）；用户资源按本人+场景+链接去重（unlocks 取更高）；解锁/点赞/收藏/举报重映射后 ON CONFLICT DO NOTHING；积分流水 ref 重映射后按全字段去重；积分规则只补本地未设置、手续费累计取更高；导入结果计数 users/user_resources/relations/ledger 前端与数据库源文案同步
- [x] 安全拦截：导出含密码哈希+隐藏链接，导入导出页明示只能自己备份不要公开分享；GitHub 自动导出前查仓库 private，有用户且仓库公开（或无法确认私有）直接停止报错，提示改私有/手动导出
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestDBShare 新增 v2 用户/积分往返、v1 兼容、坏用户行拒绝、公开仓库拦截文案断言）
- [ ] 不上传（等确认）；NAS 实机待验证导出→新站导入用户/积分/VIP/资源恢复，及公开仓库自动导出拦截
- [x] 版本号改 2026.12.29-1206（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目（1201 未发，条目改 1206），无 1201 残留（台账历史除外）

追加：「后台弄一个自动化获取资源的功能，从最新的场景爬到最后一个。可以手动控制开关，运行的时候也可以手动关。要可以看到爬取进度，爬取历史。做好防风控措施，比如海盗湾这个站线程3，冷却5分钟。javdb线程多少冷却多少不会被封IP等。关闭用户系统吧，只要输网址自己登陆即可。不需要再登录用户。上传任何人都可以上传，上传者头像，用随机头像，你要弄一个随机生成头像的功能。什么积分系统都一并去掉。用户自己上传的资源也要存在本地数据库，爬到的资源怎么存的他就怎么存。」（2026-12-29 12:34）1206 已发，本批在其上叠加。注：不新增海盗湾等盗版站内置源，只用已启用插件源爬，线程/冷却按插件分别设置（线程 3、冷却 5 分钟可在对应源填）。
追加：「鼠标经过场景卡片时放大图片（hover zoom，参考截图 TPDB 场景页）。版本号改 2026.12.29-1237。」（2026-12-29 12:37）

- [x] 后台自动获取资源（autocrawl.go，设置 → 系统 → 自动获取资源）：TPDB recently_created 从最新场景逐页爬到最后一个场景（可填起始页），已有缓存资源的场景跳过、空结果才搜；手动开始、运行中手动停止（context 取消，当前场景搜完停、冷却等待可打断）；进度实时显示（已处理/总数/百分比、页码、找到部数/条数、没找到、已有跳过、失败、当前场景），爬取历史存 Postgres（crawl_runs 最近运行 + crawl_items 最近场景，数据库预览可看）；只用已启用插件（listPlugins(true)），无内置源、不新增盗版站源
- [x] 防风控每源设置（crawl_source_settings 存数据库，设置页每源填线程 1-8 + 冷却分钟）：默认 JavDB 线程1/冷却2分钟、SkrBT 1/3分钟、AvGood 2/1分钟、其他 1/1分钟，文案明说无设置能保证不被封 IP、越慢越稳、线程3冷却5分钟照填；limiter 每线程槽独立冷却（搜完休息再搜下一部），失败退避 max(冷却,30秒) 逐次翻倍封顶 30 分钟；TestAutoCrawlLimitsAndFrontend 断言默认值/clamp/退避/冷却等待可停止
- [x] 关闭用户系统：删 users.go/dbshare_users.go、/api/auth|user|admin 路由、顶栏登录/注册按钮与账号弹窗、积分/签到/等级/VIP/排行榜/邀请/举报/点赞收藏全部去掉，下载不再扣分；只靠 APP_PASSWORD 登录；TestUploadRandomAvatarNoUserSystem 断言前端无积分/排行榜/VIP/openAuth 残留、users.go 不存在
- [x] 任何人可上传 + 随机头像（uploads.go）：详情页「我来分享」无账号门槛，表单显示本次随机头像+随机昵称、可点换一个（/api/avatar/random，5x5 镜像 identicon SVG 服务端生成），不选则上传时服务端随机生成；上传资源转成普通 Resource 存 resource_cache 同表同 JSON、按 hash 与爬到/导入资源合并，资源行显示头像/昵称/日期/备注/字幕/来源标签，可删除；手动/自动重新搜索保留上传与导入资源（preservedItems 合并回）；旧 user_resources 升级时一次性迁移进 resource_cache（旧表不删），旧 v2 导出导入时上传资源合并进缓存、账号积分忽略；导出不再含账号/密码哈希
- [x] 场景卡片 hover 放大图片：.card:hover img.poster scale(1.12) + .35s 过渡（thumb overflow hidden 裁切），遮罩模式 hover scale(1.22) 保持模糊，prefers-reduced-motion 时关闭
- [x] 版本号改 2026.12.29-1237（main.go const+登录页 / web/index.html / docker.yml）+ CHANGELOG 条目，无 1206/1234 残留（CHANGELOG/台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（见汇报）
- [x] 渲染预览图 ~/workspace/tps-autocrawl-preview.png（自动获取设置页进度/历史/每源线程冷却 + 详情页上传资源随机头像，真实前端+示例数据渲染，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证：真实插件自动爬取进度/停止、每源冷却实际节奏、旧用户资源迁移、上传后详情页显示

追加：「框框的按钮要和tpdb一样，列表样式也要和tpdb一样。然后像这些能改成中文的都帮我换成中文，算了，你在眼睛图标旁边加一个语言选项，选择中文的时候整个网站就是中文，选择英文的时候，整个网站就是英文，弄英文，中文，日文，三版。弄好了之后给我预览一下语言的版本。」（2026-12-29 12:42，附 TPDB Card/Table 截图）1237 未上传，本批在其上叠加，版本号改 2026.12.29-1242。

- [x] Card/Table 开关照 TPDB：开关标签随模式显示 Card/Table、滑钮滑动（off 绿色如 TPDB Table 态）、选择存 localStorage tps_view 刷新记住；Table 列表照 TPDB 列：图片/标题/日期/持续时间/网站/表演者/已收集/操作，已收集有资源绿勾、无资源红叉（resource_count 口径与卡片标记一致），操作列蓝色 View 按钮进详情，标题可点、网站可点筛选、表演者粉色标签、多选勾选保留、遮罩模糊+hover 放大
- [x] 语言选项在眼睛图标旁：顶栏遮罩眼睛按钮后加中文/English/日本語下拉，存 localStorage tps_lang、html lang 同步；词典+DOM 文本/属性翻译整站界面（导航/筛选/排序/分页 Showing 与每页/卡片有资源标记/表格表头 View/设置日志主题等按钮），动态渲染后 MutationObserver 自动重译，片名演员名等内容不译；设置页深处长说明文案以中文源为主、未逐句三语（词典覆盖常用界面词）
- [x] 版本号改 2026.12.29-1242（main.go const+登录页 / web/index.html / docker.yml），CHANGELOG 未发 1237 条目合并改 1242 并补本批两条，无 1237 残留（台账历史/代码注释除外）
- [x] 测试 go vet/test/build + node --check 通过（TestTableViewAndI18n 断言语言下拉在眼睛旁/三语词典/表格列/View/持久化）
- [x] 渲染三语预览图 ~/workspace/tps-lang-preview.png（中文/英文/日文三版场景表格页对照，按真实文案色值绘制，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证表格列表与三语切换

追加：「用户头像不存数据库，前端加载时自动渲染/生成即可。」（2026-12-29 12:43）

- [x] 头像不存数据库：删 Resource.Avatar 字段与服务端 randomAvatarSVG，上传只存随机昵称（旧缓存 JSON 里的 avatar 读入时忽略、下次写入自然消失，导出不再带头像）；前端 avatarSVG(昵称) 确定性生成 5x5 identicon，资源行与分享表单预览加载时自动渲染，表单昵称也前端随机生成（换一个本地重生成），服务端 /api/avatar/random 改 /api/identity/random 只回昵称兜底

- [x] 版本号改 2026.12.29-1245（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / CHANGELOG 条目 / 台账标题同步）

追加：「要把这一条列出来。说明为什么不匹配。」（2026-12-29 13:04，附详情页截图：搜索记录多行「找到 1 条但与本片不匹配，已过滤」，资源列表为空）1245 已发，本批在其上叠加，版本号改 2026.12.29-1304。

- [x] 不匹配条目列出不滤掉：fetchResourcesMode 去掉 below-threshold 过滤，低分命中经 verifyResource 标 mismatch + 逐项原因（lowScoreMismatchReasons 合并 verifyMatch 显式冲突原因，片名/演员/片商/日期/番号逐信号说明），资源行红色边框沉底 + 红色「与本片不一致：…」标签（前端已有样式，badge 无原因时兜底文案）；强组合低分（片商+日期 35 分）经 matchedResource 仍算匹配不误标
- [x] 搜索记录文案改「已列在下方红色标记」（miss 全不匹配 / hit 另有 N 条不匹配），资源列表顶部报匹配/不匹配条数，只有不匹配时搜索记录默认展开
- [x] 只有不匹配不算有资源：usableResourceCount 用于缓存候选计数（模板变更后重搜、自动爬取重搜）、cardmark SQL 排除 match_status=mismatch、autocrawl found/skipped 只数 usable（只找到不匹配记 empty + 说明）
- [x] 版本号改 2026.12.29-1304（main.go const+登录页 / web/index.html / docker.yml / CHANGELOG 条目 / 台账标题同步），无 1245 残留（CHANGELOG/台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestMismatchHitsListedWithReasons，见汇报）
- [ ] 不上传（等确认）；NAS 实机待验证：截图场景重新搜索后不匹配条目列出 + 原因标签

- [x] 版本号改 2026.12.29-1315（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / CHANGELOG 条目 / 台账标题同步）

追加：「什么意思？」（2026-12-29 13:14，附插件页截图：测试搜索显示「命中 1 条磁力（经 direct）样例：No results returned」）1314 正在改版号，本批在其上叠加，版本号保持 2026.12.29-1315 不动；不改动任何具体盗版站插件内容，只做通用校验。

- [x] 插件测试误报修复（通用校验）：validBtihHash 只认 40 位十六进制 / 32 位 base32 且非全同一字符（全零占位 hash 拒绝）；isPlaceholderResourceName 认「No results returned」等无结果占位标题（中英文精确匹配）；extractPluginMagnets（自定义正则分支）与 extractMagnets（通用磁力扫描）都过滤占位/无效 hash，testPluginSearch 再 filterValidResources 兜底，0 条时显示「未命中：没有有效磁力（经 …）」、count 0、无样例，前端 0 条不显示绿色；hasActualContent 改 hasValidMagnet，占位磁力不算过墙页面有内容。正式搜索走同一提取路径，同样不受占位污染
- [x] 测试 go vet/test/build + node --check 通过（新增 TestPluginTestPlaceholderNotHit：全零 hash 占位行、占位标题+有效 hash、全零磁力、hasActualContent、测试未命中文案、真实行仍命中，见汇报）
- [ ] 不上传（等确认）；NAS 实机待验证：截图插件重新点测试搜索应显示未命中

追加：「不管插件有没有开启，爬资源在这里设置起不起用。哪怕插件是关的，这里启用了也可以爬。」（2026-12-29 13:16，附自动获取每源线程/冷却截图：AvGood/AvGood-513 开、JavDB/SkrBT 未启用）1315 上传中，本批在其上叠加下一版，版本号改 2026.12.29-1316。

- [x] 自动获取每源独立开关：crawl_source_settings 加 enabled 列（可空，ALTER TABLE ADD COLUMN IF NOT EXISTS 迁移旧表）；effectiveCrawlEnabled 显式开关优先、未设置（NULL）默认跟随插件开关（现有行为不变）；selectCrawlPlugins 按这里开关选源、与插件 enabled 无关（插件关+这里开照爬、插件开+这里关不爬，单测断言）；startCrawl 无源时报错改「没有在自动获取里启用的源…插件本身关着也可以爬」；fetchResourcesLimited 传 crawl 插件集（cacheKey 指纹按实际爬的源集，爬到的资源详情页照常命中缓存；详情页搜索仍只用插件开关启用的源）；前端每源加「自动获取启用」switch（.switch 样式）、源名后「（插件未启用）」仅提示、标题改「每源开关 / 线程 / 冷却」、说明文案写明两开关互不影响；README 同步
- [x] 版本号改 2026.12.29-1316（main.go const+登录页 / web/index.html / docker.yml / CHANGELOG 条目 / 台账标题同步），无 1315 残留（CHANGELOG/台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（见汇报）
- [ ] 不上传（等确认）；NAS 实机待验证：插件关着的源在这里打开后自动获取能爬、这里关掉的源不爬

追加：「按照页数去爬会漏吧？」（2026-12-29 13:18，附自动获取资源截图）+「不如按照日期去爬」+「有新片怎么办」+「一直爬直到爬完最后一部，不分轮停；新片增量补在持续爬取中处理。」1316 本批在其上叠加，版本号改 2026.12.29-1318。

- [x] 按日期分区防漏：去掉按页码偏移爬（新片插入顶偏页码 + 列表总数上限会漏），改按发布日期一天一天往前（exact date=day 查询，新est/最旧边界探针），每一天复扫到整遍无新场景为止（最多 3 遍），已处理场景记 crawl_seen 表 + 本轮 claim 去重（重复计数显示），Token 不支持日期筛选明确报错停止；起始页输入改起始日期（留空续爬），进度显示阶段/正在爬日期/断点/重复跳过，crawl_seen 进数据库预览白名单，README 同步
- [x] 新片增量补爬 + 持续爬取不分轮停：每轮先补新（最近 N 天，默认 7、可填 1-90，每次重探最新日期边界），再从 crawl_state 保存的断点续爬往前（每爬完一天存断点，停止/重启不丢，手动起始日期重置断点，「清除续爬进度」按钮 + /api/crawl/reset-progress），往前每 30 天回头补新；爬完最后一部后每 30 分钟补新一轮（等待补新阶段显示下次时间，等待可手动停打断），只有手动停/报错才停；seen 每段重置（跨段已有跳过、没搜到的重搜）；顺手修保存每源设置漏传 enabled 开关
- [x] 版本号改 2026.12.29-1318（main.go const+登录页 / web/index.html / docker.yml / CHANGELOG 条目 / 台账标题同步），无 1316 残留（CHANGELOG/台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestAutoCrawlDayPartitionsAntiMiss，见汇报）
- [ ] 不上传（等确认）；NAS 实机待验证：按日期一天一天爬进度/断点、补新、持续爬取手动停

追加：「弄完发版。」（2026-12-29 13:20）1315/1316/1318 均未上传（1315 上传中途停止），本批合并为一版发，版本号改 2026.12.29-1321，更新说明合并未发批次。

- [x] 版本号改 2026.12.29-1321（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 将未发的 1315（不匹配列出+占位修复）/1316（每源独立开关）/1318（按日期防漏+补新持续爬）合并为一条 1321 更新说明，删三个独立条目，代码无 1318 残留（台账历史条目除外）


追加：「帮我把插件开发文档弄成这样的。借鉴他的长处，要符合我们自己的程序。」（2026-12-29 15:28，附 NextSee 模块源开发文档）

- [x] PLUGIN.md 重写：借鉴 NextSee 长处（可运行最小示例先行、表格选结构、完整示例、坑点清单、发布检查），内容以 TPS 声明式 JSON 插件实现为准（字段/变量对照 plugins.go 核对，不 invent 字段）；修正不匹配过滤的过时说法，补每源独立开关/占位不算命中
- [x] 版本号改 2026.12.29-1528（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1528 条目，代码无 1321 残留（台账/CHANGELOG 历史条目除外）

追加：「那就搜到资源的时候同时后台提前解存库。」（2026-12-29 15:30，问 NextFind 种子解包为什么快后）1528 未上传，本批在其上叠加，版本号改 2026.12.29-1530，CHANGELOG 合并 1528 条目。

- [x] 预览提前解包（preview.go prefetchPreviewResources）：fetchResourcesMode 新搜到资源 + 命中资源缓存两条路径都把资源排队后台解包（详情页搜索/自动获取都覆盖，旧缓存资源打开详情页也补解），解出文件清单存 preview_cache，点「预览」走既有缓存命中直接读库秒开；排队不阻塞搜索（非阻塞入队，队列 1024 满了跳过剩余）
- [x] 限并发防打爆：2 个预取工人 + 与手动预览共用 startPreviewJob/previewSem(3)，预取最多占 2 个解包名额、手动点击始终有空位，同 hash 点击接上正在解的任务不重复解；每部片最多排前 30 条（已按排序，不匹配沉底靠后）；同批去重、已存 preview_cache 的工人跳过、占位/无效 hash 与非磁力跳过
- [x] 失败不影响搜索：预取失败只记 30 分钟冷却不再自动排队（防反复打 DHT），搜索结果照常返回，手动点「预览」不受冷却限制立即重试；README 缓存说明同步
- [x] 版本号改 2026.12.29-1530（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 合并未发 1528 条目为 1530，代码无 1528 残留（台账历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestPreviewPrefetch：排队去重/已缓存不重解/占位跳过/失败冷却不重排/4 条排队同时只解 2 条/两条搜索路径都触发预取，见汇报）
- [ ] 不上传（等确认）；NAS 实机待验证：搜到资源后稍等点预览应秒开、自动获取期间预取不拖慢爬取

追加：「就这样，发版」（2026-12-29 15:30）1530 未上传，本批按发版时间改版本号 2026.12.29-1532。

- [x] 版本号改 2026.12.29-1532（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 条目改 1532，代码无 1530 残留（台账历史条目除外）

追加：「api放到网络里面。去掉资源站页面，资源匹配逻辑放到插件页。插件页单独一个分类。目录规则放到115下载里面。右上角有日志，设置分类里面就不需要日志页了。数据库预览和导入导出数据库单独放在数据库分类下面。一级分类和二级分类列紧凑一点美观一点。」（2026-12-29 15:37，附 TPS 设置页 + Yori 设置红框截图）1532 上传中，本批在其上叠加，版本号改 2026.12.29-1537。

- [x] 设置重组（web/index.html SET_TABS/SET_SUB）：一级 网络/115下载/插件/数据库/系统；网络=API（ThePornDB API Key 从数据源挪入）/代理/过 CF/qBittorrent；115下载=115 登录/下载目录/目录规则（规则添加/删除/拖动排序回调改 settingsPage('download','rules')）；插件单独分类=资源站插件/资源匹配逻辑（资源站说明页整页去掉，匹配逻辑卡片原样挪入）；数据库单独分类=数据库预览/导入导出数据库（loadDbPreview 触发条件同步）；系统=系统/自动获取资源，设置内日志页去掉（右上角日志按钮/导出保留）
- [x] 旧链接跳转：/settings/source→网络/API、/settings/source/resource→插件/资源匹配逻辑、/settings/rules→115下载/目录规则、/settings/system/db|dbshare→数据库对应子页、/settings/system/logs→系统；顶栏设置按钮改 /settings/network，/settings 默认网络
- [x] 一二级分类紧凑美观（借 Yori 红框两行分段思路原创样式）：settabs 内边距 14→8、一级 6 格改 5 格均分 gap 4、按钮 padding 14→9 字号 15、二级按子页个数均分（去掉空 span 占位）padding 8 字号 14、选中下划线收窄居中、hover 浅底、窄屏一级 3 列二级 2 列
- [x] README/IMPORT.md 路径文案同步（设置 → 数据库 → 导入导出数据库）
- [x] 版本号改 2026.12.29-1537（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1537 条目，代码无 1532 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestSettingsReorg，见汇报）
- [x] 渲染预览图 ~/workspace/tps-settings-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：五分类切换、旧书签跳转、窄屏排版

追加：「就这样，发版」（2026-12-29 15:40）1537 未上传，本批按发版时间改版本号 2026.12.29-1540。

- [x] 版本号改 2026.12.29-1540（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 条目改 1540，代码无 1537 残留（台账历史条目除外）

追加：「参考这种设计，帮我设计侧边栏顶栏和设置里面的菜单栏。弄好了发预览图给我看。」（2026-12-29 15:44，附 3 张 B 端菜单栏设计截图：深色玻璃拟态、分组标题、图标菜单、选中高亮条、折叠窄栏）1540 上传中，本批在其上叠加，版本号改 2026.12.29-1544。借思路原创设计，不照抄品牌（无 Netflix/BitTorrent 等字样和图形）。
追加：「加头像设置，用户可自定义头像（上传/选择），侧边栏/顶栏显示。」（2026-12-29 15:45）
追加：「首次创建 Docker 后有默认头像，生成一个默认头像内置。」（2026-12-29 15:45）

- [x] 顶栏悬浮深色玻璃条（web/index.html --menu-glass/menu tokens）：毛玻璃 blur+saturate、主题色 color-mix 晕染、圆角 18 描边阴影；导航图标常显、选中玻璃胶囊+inset 主题色高亮条；遮罩/语言/主题/日志/设置玻璃胶囊按钮；筛选面板 sticky 下移避开悬浮栏
- [x] 侧边栏悬浮玻璃栏：left/top/bottom 12 留边、圆角 22、main margin-left 258；头像资料卡（.profilechip）+「菜单」「工具」分组小标题（.navgroup）+图标菜单+选中左侧高亮条（inset 3px）；折叠窄栏 66px（main 90）只剩图标、头像居中、分组标题隐藏、title 提示；<=900px 自动回顶栏（资料卡/分组隐藏、顶栏头像显示）
- [x] 设置菜单深色玻璃面板：.settabs 同款玻璃、「设置」分组标题、一级分类 SVG 图标（SETICONS，替换 emoji）+文字、选中玻璃胶囊+高亮条、二级选中主题色底+下划线条；SET_TABS 标签去 emoji（i18n 可译网络/插件/数据库/系统）
- [x] 自定义头像（设置 → 系统 → 头像）：上传图片前端居中裁 128x128 PNG、8 个预设（preset:N 前端绘制）、恢复默认；存 settings 表 avatar（服务端 validAvatarSetting 校验：preset 0-7 或 png/jpeg/webp data URL <=200KB），换设备可见；顶栏右侧圆形头像按钮 + 侧边栏资料卡显示，点进头像设置；/api/avatar 轻量读取 + localStorage 即时显示；数据库预览 avatar 打码；不进导出分享
- [x] 内置默认头像 assets/default-avatar.svg（原创：深色玻璃渐变底+主题橙圆环+人像剪影+星点），go:embed 内置、/default-avatar.svg 路由（免登录同图标），首次创建 Docker 没设置头像即显示它
- [x] 版本号改 2026.12.29-1544（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1544 条目，代码无 1540 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestMenuGlassAndAvatar，见汇报）
- [x] 渲染预览图 ~/workspace/tps-menu-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：顶栏/侧栏/折叠窄栏/设置菜单玻璃效果、四主题白天黑夜、头像上传/预设/恢复默认、窄屏

追加：「就这样，发版」（2026-12-29 15:52）1544 未上传，本批按发版时间改版本号 2026.12.29-1552。

- [x] 版本号改 2026.12.29-1552（按发版时间定版，main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 条目改 1552，代码无 1544 残留（台账历史条目除外）

追加：「滑动条有bug，侧边栏去掉滑动条，其他有滑动条的位置不要有这种bug，侧边栏一页放完，改紧凑紧凑，改调整间距调整间距。」+「弄好了给我预览。」（2026-12-29 16:15，附侧边栏粗橙滑动条溢出圆角、设置按钮被挤出截图）1552 已发，本批在其上叠加，版本号改 2026.12.29-1615。

- [x] 侧边栏去掉滑动条（web/index.html side header overflow:hidden，原 overflow-y:auto）：间距紧凑一页放完——header gap 10→0 靠 margin 排版、padding 18/14→12、品牌行/头像卡（头像 44→38）/菜单·工具分组/导航项（padding 10→7）/筛选按钮/工具网格/折叠按钮行距全收紧，设置按钮不再被挤出；折叠窄栏同步紧凑；窗口高度 <=680px 再自动收紧一档（头像 32、导航 padding 5、隐藏头像卡小字），仍一页放完无滑动条；窄屏 <=900px 回顶栏布局不变（gap 恢复 10）
- [x] 折叠窄栏溢出修复（追加截图）：工具网格改 minmax(0,1fr) 可收缩、子项 min-width:0/max-width:100%/overflow:hidden，语言下拉窄栏去箭头居中 12px 不挤压、折叠时所有图标（导航/筛选/工具/折叠/头像）强制居中，侧栏 overflow:hidden 后底部横向滑动条一并消失；展开态工具网格同步 minmax(0,1fr) 防挤出
- [x] 其他滑动条位置修 bug：全局滑动条改细条内缩（8px 槽、滑块 2px 透明边 + background-clip:padding-box，四周留空不贴边不溢出圆角、圆头、颜色改主题色 48% 淡色、hover 加深、corner 透明、无按钮；Firefox scrollbar-color 同步淡色），筛选面板/下拉/目录树/预览列表/数据库详情/场景表格/数据库表/日志 overscroll-behavior:contain 不串滚
- [x] 版本号改 2026.12.29-1615（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1615 条目，代码无 1552 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestSidebarNoScrollbar，见汇报）
- [x] 渲染预览图 ~/workspace/tps-sidebar-scrollbar-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：侧边栏一页放完无滑动条、筛选面板等滑动条细条不溢圆角

追加：「占用太多位置了。不好看。」（2026-12-29 16:19，附预览图红框：折叠窄栏工具按钮一列太长）1615 未上传，本批在其上叠加，版本号改 2026.12.29-1619。

- [x] 折叠窄栏工具区紧凑（web/index.html）：工具一列整宽大按钮改两列小图标控制垫（grid repeat(2,26px)、gap 4、按钮 26x30 圆角 9、图标 15/16px 居中，语言格 26x30 显示中文 10px，设置按钮 grid-column 横跨一行 56px 收尾）；筛选/折叠按钮收成同宽 56px 小横条（30/28px 高）居中；窄栏宽 66→68、内边距 12/8→10/6、主区左距 90→92，导航行距 9→7、头像 40→38；底部工具区高度约砍半。展开侧栏/顶栏不变，<=900px 回顶栏时小格宽高重置不串样式
- [x] 版本号改 2026.12.29-1619（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1619 条目，代码无 1615 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（TestSidebarNoScrollbar 断言同步两列小图标垫）
- [x] 渲染预览图 ~/workspace/tps-collapsed-tools-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：折叠窄栏工具区紧凑、图标居中、语言格可点选

追加：「改成这样的」（2026-12-29 16:23，附深色玻璃侧边栏截图：分组小标题、选中整行高亮、折叠窄栏图标居中分组保留、底部紧凑）1619 未上传，本批在其上叠加，版本号改 2026.12.29-1623。借版式思路原创，不照抄品牌/图形。

- [x] 侧边栏深色玻璃面板（web/index.html）：宽 234→228、padding 16/14/12、圆角 22→18、深炭渐变+斜向微光 radial、细描边 rgba(255,255,255,.09)、深阴影；main 左距 258→252（festfoot/themepanel 同步）
- [x] 分组小标题+整行菜单：.navgroup margin 17/10/6、11px/600/字距 .10em/灰 rgba(255,255,255,.42)；nav 项 padding 9/11、圆角 9、图标 17px、文字 rgba(255,255,255,.78)，hover 白 6% 底；选中整行主题色渐变高亮+白字+主题色投影（去掉浅底+左侧 3px 小条）；筛选按钮改同款整行菜单项（透明底、左对齐）
- [x] 底部紧凑：头像资料卡挪栏底（order 9、无卡片框、头像 34px），工具两列小格（高 34、圆角 9、白 4.5% 底、设置横跨一行），语言下拉同格样式，折叠按钮底部一行小字（透明底左对齐）；矮窗口 <=680px 同步收紧
- [x] 折叠窄栏：分组小标题保留（9px 居中、字距 .14em、不换行，菜单/工具都在），导航图标 44x40 整格居中、选中整格主题色高亮，筛选 44x36、折叠 44x32 居中，头像 34px 居中，工具两列 26px 小图标垫不变；<=900px 回顶栏时窄栏宽高/分组/筛选样式重置不串
- [x] 版本号改 2026.12.29-1623（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1623 条目，代码无 1619 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（TestSidebarNoScrollbar/TestMenuGlassAndAvatar 断言同步整行高亮/分组保留/新宽距）
- [x] 渲染预览图 ~/workspace/tps-sidebar-glass-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：展开/折叠侧栏版式、选中整行高亮、底部紧凑、窄屏回顶栏

追加：「中文换成国旗。」（2026-12-29 16:28）1623 未上传，本批在其上叠加，版本号改 2026.12.29-1628。

- [x] 语言选项换国旗（web/index.html）：原生下拉 select 换成国旗按钮+下拉菜单，按钮显示当前语言国旗（内嵌 SVG：中文=中国国旗红底黄星、English=美国国旗星条、日本語=日本国旗白底红日）+名称+▾，菜单三项国旗+名称、当前项整行主题色高亮+✓；国旗不用 emoji（Windows Chrome 不渲染国旗 emoji 会变字母），SVG 各平台一致
- [x] 各布局适配：顶栏胶囊按钮；侧边栏展开工具格内整宽、菜单向上弹出；折叠窄栏只显示国旗图标居中（26x30 格、隐藏名称/箭头），菜单 fixed 定位弹到窄栏右侧不被侧栏 overflow:hidden 裁掉；窄屏回顶栏恢复名称；点菜单外/Esc/缩放关闭；aria-haspopup/expanded、role=listbox/option
- [x] renderLangBtn 防 MutationObserver 循环（语言没变不重写菜单 DOM）；setLang/applyLang/tps_lang 记住选择行为不变
- [x] 版本号改 2026.12.29-1628（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1628 条目，代码无 1623 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（TestTableViewAndI18n/TestSidebarNoScrollbar 断言同步国旗按钮）
- [x] 渲染预览图 ~/workspace/tps-lang-flag-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：顶栏/侧栏/折叠窄栏国旗显示、菜单弹出位置、三语切换

追加：「https://pin.it/mWoi6kgX4顶部导航栏改成这种。预览图给我看。要想他一样丝滑的切换过度。」（2026-12-29 16:25，Pinterest 视频：选中图标在凸起圆钮里、栏体弧形缺口、圆钮连缺口丝滑滑动、图标变色抬起）+「追加：顶部栏语言也只有国旗图标，不要文字。」1628 未上传，本批在其上叠加，版本号改 2026.12.29-1630。借效果思路原创实现，不照抄图形/品牌。

- [x] 顶栏流体导航（web/index.html）：nav.tabs 改圆角栏（menu-chip 底、圆角 22、margin-top 14 给凸起留位），菜单项改图标上/标签下纵排；.navfluid 凸起圆钮（44px 主题色渐变圆 + ::before 58px menu-glass 弧形缺口盘）绝对定位，transform translateX(var(--fx)) .55s cubic-bezier(.34,1.25,.4,1) 弹性滑动；选中图标 translateY(-14px) scale(1.08) 抬进圆钮变白、标签变主题色，同曲线过渡；renderTabs 插入 .navfluid、positionFluid 按 a.on offsetLeft+width/2 写 --fx（--fx 存在 nav 元素上，innerHTML 重渲染后圆钮从旧位置滑到新位置），resize 重定位，无选中项（设置页）nofluid 淡出；prefers-reduced-motion 关动画
- [x] 侧边栏不变：side 布局 nav 透明无栏、菜单横排整行高亮、.navfluid display:none、图标不抬起；<=900px 回顶栏时流体栏/圆钮/抬起恢复（header 提高特异性防 side reset 覆盖）；<=640px 栏横向滚动、菜单项纵排紧凑
- [x] 顶部栏语言只国旗：html[data-navpos="top"] #langbtn 42px 圆形、隐藏 .langlabel/.langcaret、国旗 23x16；<=900px side 回顶栏同样只国旗；侧栏展开仍国旗+名称、折叠窄栏只国旗不变；下拉菜单国旗+名称不变
- [x] 版本号改 2026.12.29-1630（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1630 条目，代码无 1628 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestTopFluidNavFlagOnly，见汇报）
- [x] 渲染预览图 ~/workspace/tps-top-fluid-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：顶栏圆钮滑动丝滑度、缺口观感、语言只国旗、侧栏/窄屏不串样式

追加：「https://www.pinterest.com/pin/936537685025189929/登录页弄成这样的效果。」+「侧栏和顶栏也参考这个效果去做。」（2026-12-29 16:34，Pinterest 视频效果：纯黑背景深色玻璃卡、液态金属虹彩环带穿插、卡片轻微 3D 悬浮摆动）1630 未上传，本批在其上叠加，版本号改 2026.12.29-1634。借效果思路原创实现，不照抄图形/品牌。

- [x] 登录页黑玻璃虹彩（main.go loginHTML）：纯黑背景、两道 conic 虹彩环（mask 环带、rotateX 斜置穿插、hue-rotate 缓转）、深色毛玻璃卡（blur 18、虹彩描边 mask、3D cardFloat 摆动 rotateX/Y+上下浮）、暗色输入框虹彩聚焦圈、虹彩渐变登录按钮；表单 action/name 不变，favicon/manifest 链接保留
- [x] 侧栏/顶栏同效果（web/index.html）：--glass-black 纯黑玻璃底 + --iridescent 虹彩渐变令牌；header::before 虹彩光带斜穿流动（clip-path 圆角裁切不溢出）、header::after 虹彩细描边（mask xor），glassFloat 阴影呼吸悬浮；header 本身不做 transform（内含 fixed 语言菜单，transform 会改其定位基准）；顶栏流体圆钮 .navfluid::after 叠虹彩 soft-light；设置菜单 .settabs 同步黑玻璃+虹彩光带+悬浮阴影；prefers-reduced-motion 关全部新动画
- [x] 版本号改 2026.12.29-1634（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1634 条目，代码无 1630 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 go vet/test/build + node --check 通过（新增 TestGlassIridescent，见汇报）
- [x] 渲染预览图 ~/workspace/tps-glass-iridescent-preview.png 给用户看
- [ ] 不上传（等确认）；NAS 实机待验证：登录页环带/卡片摆动、侧栏顶栏光带流动、窄屏不串样式

追加：「按照这个来吧」（2026-12-29 16:39，附紫蓝渐变玻璃外观设置截图）后改第二张图（深紫音乐 App 风：深紫渐变大圆角面板、侧栏深紫、选中白字、底部头像），用户说这个最好看、以这张为准；追加「加一个这个紫色的主题（主题选择里新增紫色主题）」+「设置的图标用齿轮图标」。1634 未上传，本批在其上叠加，版本号改 2026.12.29-1639。借版式/配色思路原创实现，不照抄品牌/图形。

- [x] 深紫玻璃（web/index.html）：--glass-violet 深紫渐变（#4a208c→#2e1260→#1a0c3a）+ --violet-grad 紫色胶囊渐变令牌；顶栏大圆角 26、侧栏深紫大圆角 28（折叠 24）、光带/描边 clip-path 同步圆角不溢出；侧栏选中紫色胶囊+白字（color:#fff、圆角 999，折叠窄栏圆角 14）；头像资料行沉底（profilechip order:11、玻璃底+紫描边圆角 16，折叠窄栏同样沉底居中）；顶栏流体圆钮紫色渐变、选中标签浅紫；语言菜单深紫底、选中紫色胶囊
- [x] 设置页：.settabs 深紫大圆角 26、一级/二级选中紫色胶囊白字；卡片毛玻璃（.setcard/.fpanel/.showing/.scenetablewrap/.card/.bcard/.dcard/.rescard/.infocard/.sheet/.dirpick .box/#themepanel 半透明渐变+blur 16+紫描边，setcard 圆角 24、场景卡 18）；设置输入框半透明玻璃；页面背景紫蓝云霞晕染（日夜两档浓度）
- [x] 开关/滑杆紫色：.switch 打开紫色渐变+紫辉光、白钮；input[type=range] 紫色渐变轨道+白钮紫边（webkit/moz），accent-color 紫；自动获取进度条紫色渐变
- [x] 登录页（main.go loginHTML）：深紫渐变背景（#2a0a5e→#1c0b45→#241055 + 紫/靛/粉晕染）、大圆角 30 紫色玻璃卡、紫色渐变登录按钮、紫色聚焦圈；表单 action/name 不变
- [x] 主题选择新增紫色主题：第五套「紫霞玻璃」violet（白天 #efeafd 底/紫 accent #7c3aed、黑夜 #17102b 底/#a855f7），THEMES 列表+顶栏调色板圆点+设置页主题按钮同步，文案改「五套主题」；原四套保留、默认仍桔红
- [x] 设置图标齿轮：侧栏/顶栏设置按钮 + 设置页「系统」分类图标换成齿轮 SVG（原太阳放射状图标去掉，2 处）
- [x] 版本号改 2026.12.29-1639（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1639 条目，代码无 1634/--glass-black/--iridescent 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestDeepPurpleGlass 断言深紫面板/选中白字/头像沉底/毛玻璃卡/紫开关滑杆/紫霞主题/齿轮图标×2/无 1634 残留）
- [x] 渲染预览图 ~/workspace/tps-purple-glass-preview.png 给用户看（侧栏/顶栏+设置/登录三格，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证：侧栏深紫大圆角/选中白字/头像沉底、顶栏、设置页毛玻璃卡/开关滑杆、登录页、紫霞玻璃主题切换、齿轮图标、窄屏不串样式


追加：「中文两个字去掉，还有配色跟他差太多了吧。高级一点。」（2026-12-29 16:42，红框侧栏语言格「中文」+ 对比深紫参考图）1639 未上传，本批在其上叠加，版本号改 2026.12.29-1642。

- [x] 侧栏语言只国旗（web/index.html）：侧边栏展开时 #langbtn 也隐藏 .langlabel/.langcaret、只显示国旗（24x17 居中），与顶栏/折叠窄栏一致；下拉菜单仍国旗+名称
- [x] 配色高级化（更接近参考深紫层次光泽）：--glass-violet 提亮（116,64,205→82,40,160→54,27,116→79,40,152）、--violet-grad 更亮（#7c3aed→#a855f7→#6366f1）、新增 --violet-line/--violet-chip 令牌；body 背景改深紫渐变（#4c1d95→#2e1065→#3b1478）+更强紫/靛/粉晕染（白天薰衣草渐变）；header/.settabs 左上高光+右下靛反光+薰衣草描边+blur20/saturate1.55，glassFloat 阴影带紫辉光+内高光+底部暗影；侧栏菜单文字浅薰衣草白、hover 提亮，工具/筛选/折叠按钮半透明玻璃格，头像行玻璃渐变，nav.tabs 内层提亮，设置一二级未选中浅薰衣草白；毛玻璃卡紫浓度提高（#c084fc 24%/#6d28d9 16%/#4338ca 13% 混卡底）+亮描边+内高光；语言菜单提亮深紫
- [x] 追加：眼睛还用原来的图标（eyeOpen/eyeOff 原 SVG 不变，测试断言锁定）；侧栏收窄 228→188（padding 16/14/12→14/12/10，主区/festfoot/themepanel 左距 252→212 同步，折叠窄栏不变）
- [x] 登录页同步提亮（main.go loginHTML）：背景 #5b21b6→#3b1478→#4c1d95，玻璃卡更透亮紫（139,92,246 .46 起）+亮描边+内高光/底部暗影；表单不变
- [x] 版本号改 2026.12.29-1642（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1642 条目，代码无 1639 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestDeepPurpleGlass 断言同步新配色/侧栏语言只国旗/无 1639 残留）
- [x] 渲染预览图 ~/workspace/tps-purple-premium-preview.png 给用户看（侧栏/顶栏+设置/登录三格，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证：配色层次光泽、侧栏语言只国旗、顶栏/设置/登录页、白天模式、窄屏不串样式

追加：「图标去掉，再窄一点，配色用之前的。」（2026-12-29 16:46，红框侧栏菜单图标列）+「登录页白条（环带）也去掉。」+「配色用深紫玻璃主题预览那版（1639）。」1642 未上传，本批在其上叠加，版本号改 2026.12.29-1646。

- [x] 侧栏菜单图标去掉（web/index.html）：展开侧栏 `html[data-navpos="side"]:not([data-navcollapsed="1"]) nav.tabs .navicon{display:none}` 只留文字；折叠窄栏图标保留居中；≤900px 回顶栏流体导航图标恢复显示（原 media 里 side navicon display:none 改 inline-flex，避免流体圆钮没图标）
- [x] 侧栏再收窄 188→164（padding 14/12/10→14/10/10，主区/festfoot/themepanel 左距 212→188 同步，折叠窄栏 68 不变）
- [x] 配色恢复 1639 深紫玻璃：--glass-violet 回 rgba(74,32,140)→(46,18,96)→(26,12,58)（#4a208c→#2e1260→#1a0c3a）、--violet-grad 回 #7c3aed→#9333ea→#6d28d9、--violet-line/chip 压暗；body 背景回深紫（#241055→#170a3d→#1a0c3a + 弱晕染，白天薰衣草弱晕染）；header/.settabs 高光减弱、blur 20/saturate1.55→16/1.3；glassFloat 阴影压暗去底部暗影；毛玻璃卡紫浓度 24/16/13%→13/9/7%、blur 18→16；工具/筛选/折叠按钮、头像行、nav.tabs 内层、语言菜单（回 74,32,140→38,16,84）同步压回深紫。侧栏语言只国旗、眼睛原图标保留
- [x] 登录页（main.go loginHTML）：配色回 1639（背景 #2a0a5e→#1c0b45→#241055、玻璃卡 74,32,140 起、blur16）；白色环带去掉（.ring/.ring1/.ring2/ringSpin CSS + 两个 ring div 全删，测试断言无 ring1/ringSpin）；表单不变
- [x] 版本号改 2026.12.29-1646（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1646 条目，代码无 1642 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestDeepPurpleGlass 断言同步 1639 配色/侧栏无图标/164 窄栏/登录无环带/无 1642 残留）
- [x] 渲染预览图 ~/workspace/tps-purple-1639-preview.png 给用户看（侧栏/顶栏+设置/登录三格，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证：侧栏无图标+164 一页放完、折叠窄栏图标、1639 配色、登录页无白环、窄屏流体图标

追加：「顶部还用图片这样。配色用这版」（2026-12-29 16:50，截图为 NAS 上 1552 版顶栏：横排菜单+工具按钮；配色指 1639 深紫玻璃预览版）1646 未上传，本批在其上叠加，版本号改 2026.12.29-1650。

- [x] 顶栏恢复 1552 版式（web/index.html）：去掉流体导航（.navfluid 凸起圆钮/弧形缺口/positionFluid JS 全删），nav.tabs 改横排图标+文字（padding 8/12、圆角 999、gap 8），选中项紫色胶囊白字（--violet-grad）；工具按钮恢复图标+文字胶囊（.tools .toolicon 顶栏显示，日志/设置带图标），头像/眼睛/国旗（语言仍只国旗）/主题在右；≤900px side 回顶栏同步横排（不再流体），手机 ≤640px 菜单横向滚动 padding 同步
- [x] 配色用 1639 深紫玻璃这版：顶栏深紫渐变面板/光带/描边不变，菜单文字浅薰衣草白、悬停半透明玻璃，工具按钮半透明玻璃格+紫描边；侧栏/设置/登录页不变
- [x] 版本号改 2026.12.29-1650（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1650 条目，代码无 1646/navfluid 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestTopNav1552FlagOnly 断言横排菜单/紫胶囊/工具图标/语言只国旗/无 navfluid）
- [x] 渲染预览图 ~/workspace/tps-top-1552-purple-preview.png 给用户看（顶栏/侧栏/设置三格，已目检）
- [ ] 不上传（等确认）；NAS 实机待验证：顶栏横排菜单+工具按钮、选中紫胶囊、窄屏/手机横滚、侧栏不受影响

追加：「加一个导出插件的按钮。」（2026-12-29 17:14）1650 未上传，本批在其上叠加，版本号改 2026.12.29-1714。只加导出按钮，不动顶栏/配色（用户上一句说顶栏用原来的，保守不动 1650 顶栏版式，待他确认）。

- [x] 导出插件（plugins.go servePluginExport + main.go 路由 GET /api/plugins/export）：插件页每个插件行加「导出」按钮，下载单个插件 .json 文件（文件名=插件名-v版本号.json，特殊字符替换、中文名 UTF-8 文件名；内容与上传格式一致、去掉本地 id、保留启用状态，导出的文件可直接重新上传导入）；插件页下方加「导出全部插件」按钮（有插件时才显示），全部插件打包 tps-plugins-日期时间.zip、每个插件一个 .json（同名自动加序号）；无插件/插件不存在返回 404 提示；导出/导出全部插件文案进三语词典
- [x] 版本号改 2026.12.29-1714（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1714 条目，代码无 1650 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt/vet/test/build + node --check 通过（新增 TestPluginExport：导出可重新导入、文件名、zip 形状、页面按钮/路由断言）
- [ ] 不上传（等确认）；NAS 实机待验证：单个导出下载、导出全部 zip、导出文件重新上传导入

追加：「手机端滑不上去。」（2026-12-29 18:00，附手机截图：1714 版、顶栏换行多排、筛选面板占满整屏）1714 已发，本批在其上叠加，版本号改 2026.12.29-1800。

- [x] 根因：.fpanel 桌面规则 overflow-y:auto + overscroll-behavior:contain 在手机上未解除，面板 max-height:none 整页展开后仍是滚动容器+防串滚，手指在占满屏的面板上滑被锁死、不串到页面；顶栏手机换行约 3 排且 position:sticky 吸顶占屏幕上三分之一；html,body overflow-x:hidden 使 body 成滚动容器（安卓触摸串滚异常）+ body background-attachment:fixed 重绘卡顿
- [x] 修复（web/index.html 样式末尾 @media(max-width:900px) 覆盖块，级联在桌面规则之后）：.fpanel 改 position:static/width:100%/max-height:none/overflow:visible/overscroll-behavior:auto/touch-action:pan-y；header（含 side 回顶栏）position:static 随页滚走；html,body overflow-x:clip；body background-attachment:scroll；nav.tabs 与表格横滚区 touch-action:pan-x pan-y + overscroll-behavior-y:auto（横滚条上竖滑滚页面）；弹窗/预览/日志等内部滚动加 -webkit-overflow-scrolling:touch
- [x] 筛选面板手机默认收起：无保存偏好（tps_filter_collapsed 为空）且宽度 ≤900 时默认 filter-collapsed（只加 class 不写 localStorage，桌面默认展开不受影响）；有保存偏好照旧；点「筛选」展开/收起并保存行为不变
- [x] 版本号改 2026.12.29-1800（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1800 条目，代码无 1714 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt/vet/test/build + node --check 通过（新增 TestMobileScrollFix：面板放行滚动/顶栏不吸顶/overflow-x:clip/横滚竖滑/手机默认收起/覆盖顺序/无旧版号）
- [ ] 不上传（等确认）；NAS 实机待验证：手机在筛选面板上滑页面、顶栏滚走、筛选默认收起后点开、桌面版不变
- [x] 追加「去掉程序所有滚动条显示，但依然可以滑动。」（2026-12-29 18:01）：web/index.html 样式末尾全局 `*{scrollbar-width:none;-ms-overflow-style:none}` + `*::-webkit-scrollbar{display:none;width:0;height:0}`，只隐藏显示、不禁用 overflow，页面/筛选面板/表格/下拉/目录树/预览/日志等滚动照常（滚轮/触摸/触控板）；TestMobileScrollFix 断言同步；同属 1800 版未上传，NAS 实机待验证各处无滚动条且能滑

追加：「抓到资源后自动后台解包。并匹配资源和大小。按照优先级排序。体积大的在前面」（2026-12-29 18:33，附手机截图：同名资源 2.57 GB/448.4 MB/1.72 GB/5.21 GB 乱序，预览总大小已解出但列表顺序/体积没匹配）1800 已发，本批在其上叠加，版本号改 2026.12.29-1833。

- [x] 根因：后台提前解包（1532）只存 preview_cache，资源 SizeBytes 仍是来源站报的（常为 0/不准），sortResources 同级按 SizeBytes 排不到真实体积；且每场景只解前 30 条
- [x] 解包匹配回资源（preview.go previewCacheGetMany 批量查 + enrichResourcesFromPreview）：详情页新鲜搜索/缓存命中都匹配，SizeBytes=解包真实总大小（覆盖来源报的）、Unpacked/FileCount 标记、解包文件名（片名+最大 8 个文件）作 PreviewHint 参与 rank（分辨率/中字）与 verifyMatch 复核（导入/上传不重标）；用户上传后也排队后台解包（uploads.go）
- [x] 排序：不匹配沉底 → 优先级（4K中字＞4K＞1080p中字＞1080p＞720p＞SD中字＞SD＞未知中字＞未知）→ 同级体积降序 → 同体积已解包在前；未解包体积未知排同级后，解完自动升位
- [x] 后台解包范围：每场景上限 30→200 条、队列 1024→4096，仍 2 worker + 预览信号量 3、失败 30 分钟冷却、手动预览可插队/重试（不变）
- [x] 前端（web/index.html loadRes）：说明文案改抓到自动后台解包匹配真实体积+优先级体积降序，显示已解包/待解包进度；unpack_pending>0 时每 6 秒静默刷新重排（最多 30 次），已展开的预览按磁链恢复、正在加载的预览推迟刷新不打断；已解包资源加「已解包 · N 文件」标记
- [x] 版本号改 2026.12.29-1833（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1833 条目，代码无 1800 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（新增 TestUnpackMatchSort：截图同名乱序→1080p 优先、未知级体积降序、解包体积覆盖来源报的、pending 计数、接线/前端文案断言；TestPreviewPrefetch 上限断言同步 200）
- [ ] 不上传（等确认）；NAS 实机待验证：同名资源解包后体积降序、进度文案、自动刷新不打断预览、自动获取抓的资源也解包

追加：复核 1833 小坑——详情页自动刷新重新排序最多 30 次（约 3 分钟），资源多时（最多排队 200 条、2 worker）解不完就停在半排序、要手动刷新。用户确认「就这样，发版」（2026-12-29 18:58）。1833 已发，本批在其上叠加，版本号改 2026.12.29-1858。

- [x] 自动刷新修复（web/index.html loadRes）：30 次上限改为无进展计数——有新解包完成（d.unpacked 增加）就重置 resPollCount 继续每 6 秒静默刷新重排，连续约 3 分钟无新进展才停（如剩余失败冷却）；预览加载推迟逻辑不变
- [x] 版本号改 2026.12.29-1858（main.go const+登录页 / web/index.html / docker.yml / 台账标题同步），CHANGELOG 新增 1858 条目，代码无 1833 残留（台账/CHANGELOG 历史条目除外）
- [x] 测试 gofmt 无输出、go vet/test/build + node --check（2 个 script 块）通过（TestUnpackMatchSort 断言同步 resLastUnpacked 重置逻辑；本机无 Go，临时下载 go1.23.4 到 /tmp）
- [ ] push-files 上传 main + 确认 Actions；NAS 实机待验证：资源多的详情页持续自动重排到解完


## 2027.01.02-0246 最近页封面速度

- [x] 李总：「最近页的封面打开速度还是没有场景页的来的快。绝对有问题。给我优化」根因：最近封面为TPDB原图约2.6MB/张，场景页large约0.29MB/张，差9倍；且最近页无预热/列表缓存/封面预取
- [x] posterLarge/posterLargeURL统一large版（卡片/预取/存回/服务端返回与存储），最近页预热1-2页+列表缓存+翻页预取同场景页
- [ ] NAS实机待验证：最近页封面速度同场景页

## 2027.01.02-1001 详情无感刷新 + 转投通知原场景

- [x] 李总：「解包成功排序，转投成功，要无感刷新，不要等我重新进详情才刷新。通知模板在转投成功后面加一个原场景，点击原场景可以跳转到原来不匹配的场景的详情页。」
- [x] 根因：前端轮询只看 unpack_pending/searching，归零即停；转投后台判定晚于解包时标签不出现。服务端新增 redirect_pending（不匹配行转投判定未记录数），前端轮询条件加入它；静默响应签名未变不重绘、重绘保留滚动位置；annotate 改在解包复核匹配之后（解包后新判不匹配的行也能带标签）
- [x] TG：默认转投模板「✅ 转投成功」后加 {{origin_link}}（原场景：片商.日期 片名，带链接跳原场景详情；原场景未知时整段不显示），旧默认模板自动迁移，变量 origin_link/origin_label/origin_url，测试连接/设置预览/Wiki/README 同步；历史重匹配从 mismatch_redirects+scene_cache 找回原场景
- [x] 顺手修 0953 遗留：main_test dhtQuery 签名、covermask_test pre 断言
- [ ] NAS 实机待验证：详情页停留看解包排序/转投标签自动出现、TG 原场景链接点开跳原详情

## 2027.01.02-1016 历史转投标签/直达按钮

- [x] 李总：「转头成功标签和直达按钮在之前成功匹配的也要出现。」
- [x] backfillRedirectRecordsFromCache：启动扫描 import:slug: 缓存行，来源标「转投」的磁力补 mismatch_redirects matched 记录（backfill-v1，幂等）；annotate hash 从磁力链接兜底解析
- [ ] NAS 实机待验证：旧转投行标签+直达按钮出现

## 2027.01.02-1021 匹配收口（片商+演员按日期/关键词定、多个演员全对上、空格日期、关键词兜底）

- [x] 李总：「片商加演员有可能出现多部。最后还是要根据日期或者关键词判定具体哪一部。多个演员的话要多个演员都匹配上。」另修空格分隔日期解析（Slayed 25 04 29 Angel Youngs And Hazel Heart）和关键词兜底搜索
- [x] rssWesternRe 日期分隔放宽空格/横线/下划线并校验月日，空格名不再误认 JP 番号，NBQ/KTR 发布组标记清掉；matchRSSScene 候选收口：命名演员全部在候选场景内、日期或片名关键词（覆盖≥50%）或精确番号/hash 才能定具体哪部，片商+演员单独不算，并列最高分报「分不出具体哪一部，不猜」不存储；关键词兜底「片商+演员名」+清洗整名，查询上限 8→10
- [x] verifyMatch 演员组合要全部场景演员都命名对上，只对上一个加部分片名判演员不一致；片商/演员单独无日期无片名关键词判片名不一致堵分数过线；片商+日期/完整片名/番号仍单独佐证
- [x] 测试：新增 TestSpaceDateAndCandidateDistinction（Slayed 例子全链路断言）通过，相关匹配/转投测试通过，go vet/build、前端 2 script node --check 通过；全量既有失败（首页箭头 CSS、雪花断言、preview_speed 排队数、torrent 解析）与本批无关未动；Wiki/README/CHANGELOG 同步
- [ ] NAS 实机待验证：该条转投成功、片商+演员多部不误投

## 2027.01.02-1028 去掉番号/编码单独认

- [x] 李总：「第一个去掉。」（排列组合第 1 条番号/编码完全对上）
- [x] verifyMatch corroborated 去 idStrong/codeHit，加演员+日期组合；rssDistinguishScore 去 code/hash/slug 单独定候选（完整片名仍定）；code 分数 100→25 只排序不单独过线；设置匹配逻辑/Wiki/README/CHANGELOG 同步
- [x] TestCodeAloneNotMatched（番号/sku/hash/slug 单独不匹配、演员+日期匹配、番号+片商+日期靠组合匹配）及相关匹配测试通过
- [ ] NAS 实机待验证
- [x] 追加：匹配优先级 12 条列进 Wiki + 设置匹配逻辑页，随本版发
- [x] 追加：Wiki「资源匹配逻辑（完整版）」通俗写全所有逻辑/规则/优先级
- [x] 追加：转投通知旁「全量转投」按钮+进度条（/api/redirect/sweep，后台跑、已匹配跳过、未匹配重判），预览图已给

## 2027.01.02-1040 手机端搜索记录表横向溢出

- [x] 李总截图：手机端搜索记录关键词列被挤断、结果列超出（1028）
- [x] 根因：手机端 .attempts overflow-x:auto + table min-width:520px 横向滚动；改堆叠：表头隐藏、每行 block、资源站/关键词/结果各一行换行，overflow-x:hidden，via 换行，源站单元格去掉 nowrap
- [ ] NAS/手机实机待验证

## 2027.01.02-1044 全量转投成功一个发一个通知

- [x] 李总：「这个成功一个你要发一个通知。」（全量转投 16/771 组、已转投 31 条时无通知）
- [x] 根因：runRedirectSweep 把各场景通知聚合到全部跑完才发（notifyAgg）；改每组存储+判定记录后立刻 markRedirectSearchPending+notifyRedirect，成功一个发一个，不等全部跑完；判定先记录保证原场景链接能找回；转投通知开关仍控制
- [x] Wiki/设置小问号/README 同步「成功一个立刻发一个，全量转投也一样，不等全部跑完」；TestRedirectSweepWiring 加防回归（无 notifyAgg、通知在进度更新前）
- [ ] NAS 实机待验证：全量转投中途 TG 逐条收到转投通知

## 2027.01.02-1049 全量转投提速

- [x] 李总截图：全量转投 6/674 组「这个速度太慢了。」
- [x] 根因：runRedirectSweep 串行逐组 matchRSSScene（每组最多 10 路 TPDB 查询）+ 每组 sleep 200ms + 开始前逐条查库判已匹配
- [x] 10 worker 并发（李总指定并发用10）匹配、去掉 sleep、候选查询缓存 10 分钟+并发同查询合并（tpdbCandidateChunk）、已判定名单一次查询；store/判定/通知 storeMu 串行防同场景覆盖；规则不变
- [x] TestRedirectSweepWiring 防回归（workers/无 sleep/候选缓存）；相关测试通过
- [ ] NAS 实机待验证全量转投速度

## 2027.01.02-1050 全量转投并发改10

- [x] 李总：「并发用10。」workers 8→10，文档同步
- [ ] NAS 实机待验证

## 2027.01.02-1053 转投通知原场景链接补齐

- [x] 有的转投通知没有原场景链接（如 Vixen 那条）：sweep 记 originKeyByHash→resolveOriginScene，notify 带 origin 并补 mismatch_redirects 记录；lookupRedirectOrigin 不再限 status=matched
- [ ] NAS 实机待验证

## 2027.01.02-1056 原场景转投标签缺失 + 全量转投失败列表

- [x] 李总截图：HookupHotshot 已转投成功（TG 已通知），原场景详情不匹配行没有转投成功标签和直达按钮
- [x] 根因：手动搜索快照判定落地前建好、2 分钟内下发旧标注，旧 unmatched 判定让轮询停掉；磁力已存对的场景但判定记录缺失时补记录只在启动跑。修：refreshRedirectAnnotation 每次下发/轮询重新标注、缺失目标当场节流补记录再查、全量转投运行时未定行计 pending 保持轮询、标注查库失败写日志
- [x] 追加：全量转投失败要能看到失败列表和原因，可选重试。进度条下「失败 / 没匹配到列表」逐组名+原因+条数，判定记录存 reason/name 重启可恢复，「重试失败 / 没匹配到的」按钮只重试未匹配/失败、已匹配跳过
- [ ] NAS 实机待验证：原场景标签/直达按钮出现、失败列表与重试

## 2027.01.02-1108 失败列表自动折叠

- [x] 李总截图：「打开后会自动折叠。」（失败 / 没匹配到列表 24 组）
- [x] 根因：pollRedirectSweep 每 1.5 秒 innerHTML 重绘 details，open 状态丢失。修：签名不变不重绘；重绘保留 redirectSweepFailOpen 展开状态与列表 scrollTop；TestRedirectSweepWiring 防回归
- [ ] NAS 实机待验证：打开失败列表保持展开
- [x] 追加缓存复用提速：rssEntityCalls 并发同片商/演员解析合并一次查询，候选缓存 10→60 分钟
- [x] 追加全站场景缓存复用：matchLocalSceneCache 本地优先（日期/片名/番号查 scene_cache，强组合唯一命中不打 TPDB，分不出落回 TPDB），TPDB 候选存回 scene_cache
- [x] 原场景链接还是没有（MILFY）：resolveOriginScene 认 deriveCodes 变体（片商+日期键），originKeysByHash 多行逐试，lookupRedirectOrigin 资源缓存兜底，模板缺 origin_link 自动补

## 2027.01.02-1117 未匹配/失败分开 + 取消按钮 + 原场景链接每条都有

- [x] 李总：「分成两个，一个未匹配，一个失败。」各自重试：redirectSweepFailure 加 kind，失败判定落库（TPDB/写入失败 recordSweepVerdict status=failed），重启两列表恢复；重试按 kind 过滤（旧失败无判定行算失败不算未匹配）；前端 sweepListHTML 两列表各自展开/滚动保持
- [x] 追加取消按钮：state.Cancelled + handler cancel + worker 组前检查 + 前端取消按钮/已取消文案，正在匹配的跑完停
- [x] 原场景链接还是没有（Vixen 两条）：根因 resolveOriginScene 只查 scene_cache 且键形不全。修：import:slug 直接 slug 出链接、originKeyMatches 全键形（site+YYYYMMDD/YYMMDD、site+title、perf+title、perf+site+YYYYMMDD）、候选扩到 collected_scenes/batch_search_items/scene_list_cache；解析不到通知写明+日志。TestOriginKeyMatches
- [x] 追加：没有全量转投任务时不显示进度条（redirectSweepProgress 只在 running 显示，列表保留）
- [ ] NAS 实机待验证：两列表各自重试、取消、无任务无进度条、Vixen 类通知带原场景链接

## 2027.01.02-1125 匹配漏认修（MILFY 三条+月日写反）

- [x] 李总截图：MILFY 2024-04-17 Ellie Taylor 那部明明能对上，资源 Ellie Tay 截断名没认；Heidi Haze 前缀（Hotwife Heidi Haze）；Millie Morgan+Sky Wonderland 全对没认；追加第二条月日写反（24.11.12 vs 2024-12-11）标题演员全对也要认
- [x] 根因：namedPerformersAllInScene 精确比对排除截断/少前缀演员；rssDistinguishScore 日期整串比对，TPDB 日期带时间永远对不上；verifyMatch 月日写反 dateBad 否决标题全对。修：performerNameMatches（截断前缀/连续子串/多中间名）、performerScore 同步、日期只比 dateOnly、本地缓存 SQL left(date,10)、月日写反+片商标题演员全对认、演员段多中间名 first+last 解析、多个演员查询 PerformerAnd、候选上限 250/查询 14 路
- [x] TestMatchMissedMilfyCases 四例；go vet+相关测试通过；Wiki/CHANGELOG 同步
- [ ] NAS 实机待验证：四条重试未匹配能转投

## 2027.01.02-1151 匹配规则页自定义组合

- 李总截图（设置 → 插件 → 资源匹配逻辑）：「把匹配规则加到这里，然后按照标签自动排列组合的方式排序。需要我可以自定义排序和匹配组合规则。好了给我预览。」
- [x] 五个标签（片商/日期/全部演员/标题/番号）全部 31 种组合自动生成排序，默认开启定好的 12 条按原优先级、其余默认关；拖动排序、开关、认/只找候选切换、选标签加组合、删除、按标签自动排序、恢复默认；月日写反/辅助信号开关；全部判定规则说明加到本页
- [x] 后端 matchrules.go：规则存 NAS settings，verifyMatch 按保存的组合判定（同名冲突否决保留），/api/matchrules 读写；TestMatchRulesAutoCombosAndDefaults/TestEvalMatchRules 防回归
- [x] 李总看预览后批准发版

- [x] 追加：日期差一天其余全对也认、括号欧洲日期解析、演员拼写变体（TestDateNearEuroAndSpelling）

- [x] 追加：全量转投并发 10 改默认 8 防 TPDB 限流，并发数可设置（1–20，存 NAS）

- [x] 追加：日期差一天资源排最后，写明早一天/晚一天（DateNote 标签+排序组最后）

## 2027.01.02-1202 日期标签露码 + 差一天排已匹配最后

- [x] 李总截图（1151，LANewGirl Episode 473）：「ui修一下。还有我说的放最后面是放在已匹配的最后面，不是未匹配的最后面。」
- [x] 根因：web/index.html 资源行 class 属性里塞了 date_note 的 span 标签 HTML，属性被截断露代码，标签又在标签行和按钮行重复两次。修：class 只加 datenote-row 类名，标签只留标签行一个，按钮行不再放标签
- [x] 排序：unpackSortGroup 日期差一天组 5→4、不匹配 4→5，差一天排已匹配最后、不匹配之前；Wiki 同步
- [x] TestDateOffByOneNoteAndSortLastOfMatched 防回归（顺序 ok→差一天→不匹配、标签只渲染一次、不在 class 属性里）；前端 script node --check 通过；真实 CSS 手机端渲染核对标签一个、无露码、按钮整齐
- [ ] NAS 实机待验证：拉 latest 重建后 Episode 473 详情差一天行无露码、排在已匹配最后

## 2027.01.02-1212 115 已下载状态 + 下载记录

- [x] 李总：「点击下载到115，下载成功后要变成已下载。数据库要有下载记录。已下载的要再次下载就再点一次已下载按钮即可。变成已下载之后鼠标经过已下载按钮已下载三个字要变成再次下载。tps可以判断有没有下载成功吗？」
- [x] 判断口径：add115Task 以 115 add_task_url 返回 state=true 为成功，TPS 能确认提交被接受；115 后台离线下载完成与否 TPS 看不到，Wiki/悬停提示写明进度去 115 看
- [x] tasks 表加 infohash/scene_slug/resource_name + 索引，启动回填历史 infohash（旧下载也认已下载）；doDownload（单条+批量共用）每次尝试落记录，成功返回 downloaded/downloaded_at/download_count
- [x] annotateDownloaded 在缓存命中/新搜索/轮询快照三条下发路径标注（base32/hex 同哈希认同一条，失败不标）；前端按钮已下载（绿）/悬停再次下载/点击再提交，立即变态+无感轮询 sig 含 downloaded；Wiki/README/CHANGELOG 同步
- [x] TestDownloaded115ButtonAndRecord 防回归；前端 2 script node --check 通过；本机无 Go 工具链，Go 测试靠 CI
- [ ] NAS 实机待验证：拉 latest 重建后点下载变已下载、悬停再次下载、历史下载过的显示已下载
