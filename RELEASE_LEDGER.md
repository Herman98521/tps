# Release ledger — 2026.12.29-0930（暂定，发版时按发布时间定版）

用户原话：「内置的三个搜索源去掉吧。去掉之后后面可以再加回来吗？」（2026-12-29 09:27）
「确认去掉。」（2026-12-29 09:27）
前置批次（0926，未上传）：插件页/PLUGIN.md 搜索流程说明（插件定规则、TPS 执行，
「程序」改「TPS」）+ 缓存规则修复（已有资源模板变了也不重搜），随本批一起发。

- [x] AvGood / JavDB / SkrBT 不再作为内置源：fetchResources 只跑启用插件（pluginSourceJobs），无插件时提示未启用任何资源源
- [x] plugins/avgood.json、javdb.json、skrbt.json 文件保留（不再 go:embed 内嵌），上传启用即可加回；插件描述文案同步
- [x] 设置页同步：资源站去掉内置开关/站点地址、插件页与详情页文案改只靠上传插件；设置 API 不再收发 builtin_*/*_base
- [x] PLUGIN.md / README 同步无内置源说明
- [x] 缓存已有资源不重搜、不删缓存：缓存键不变（v14+插件指纹），旧键（含旧 builtin 指纹/旧版本）有资源照常命中迁移显示，无插件时也显示；空结果按当前插件重搜（TestBuiltinRemovalKeepsCachedResources 断言）
- [x] 单测覆盖：插件-only jobs、无插件提示、前端无内置 UI、保留插件文件模板、旧缓存命中
- [x] 版本号改 2026.12.29-0930（main.go / web/index.html / docker.yml）+ CHANGELOG 条目，无旧版号残留
- [x] 测试 go vet/test/build + node --check 通过
- [ ] 不上传（等用户确认发版）
