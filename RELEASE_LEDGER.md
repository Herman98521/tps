# Release ledger — 2026.12.29-0853（暂定，发版时按发布时间定版）

用户原话：「把搜索资源的方式移动到插件系统用插件来控制怎么搜索。比如a v good用BrazzersExxtra.20.11.11的格式搜索即可。」（2026-12-29 08:46）

- [x] 每源搜索词由插件 JSON 的 keyword_templates 控制，删写死词组（avgoodTerms/javdbTerms/skrbtTerms/buildSearchTerms）
- [x] 内置三源走内嵌 plugins/*.json 定义（go:embed），与上传插件同一套渲染
- [x] AvGood 默认只搜点版番号 BrazzersExxtra.20.11.11（日韩番号兜底）
- [x] JavDB / SkrBT 默认模板复刻原顺序（含纯片名），条件变量区分欧美/日韩
- [x] 上传同名插件覆盖内置源搜索词、不重复搜索；内置关掉时同名插件按普通插件跑
- [x] 不再自动给插件补纯片名，模板写什么搜什么
- [x] 缓存 v14：旧空结果按新词重搜，已有资源不重搜；模板变更进缓存指纹
- [x] PLUGIN.md / 设置页文案同步新口径
- [ ] 先汇报设计，不上传（等用户确认）
