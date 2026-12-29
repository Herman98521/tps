# Release ledger — 2026.12.29-1037（暂定，发版时按发布时间定版）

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
