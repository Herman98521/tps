# TPS 插件开发文档

TPS 的资源站插件是一个 **声明式 JSON 文件**：只描述「怎么搜一个站、怎么从结果页/详情页提取磁力链接」，
不执行任何代码——没有脚本、没有表达式求值。上传到后台即可新增资源站，启用的插件一起并发搜索。

> 插件定规则，TPS 执行：搜索词、进详情页的规则由插件声明；
> 抓取、匹配判断、去重、排序、缓存都由 TPS 完成，插件不参与。

TPS **没有内置资源源**。仓库 `plugins/` 保留了 AvGood / JavDB / SkrBT 三个现成插件 JSON，
需要时在 **设置 → 🧩 插件** 上传并启用即可。没有启用任何插件时，详情页会提示未启用任何资源源。

## 第一个插件（最小可运行示例）

把下面保存为 UTF-8 编码的 `example.json`，在 TPS **设置 → 🧩 插件**（`/settings/plugins`）
上传，或粘贴到文本框点「保存插件」。列表里打开启用开关，在测试框输入一个番号点「测试搜索」，
能命中磁力就说明通了。

```json
{
  "name": "示例站",
  "version": "1.0.0",
  "search_url": "https://example.com/search?q={keyword}",
  "keyword_templates": ["{code}"]
}
```

就这四个字段也能跑：

- `name` 标识插件，更新时保留原值——**同名再次上传会覆盖更新**（按 `name` 去重）。
  搜索记录和资源来源标签显示这个名字。
- `search_url` 是搜索网址模板，必须含 `{keyword}`，关键词会 URL 编码后替换进去。
- `keyword_templates` 决定这个源用什么格式搜，模板写什么搜什么，TPS 不自动补词。
- 没写提取正则时，TPS 自动扫描结果页里所有 `magnet:?xt=urn:btih:...` 链接，
  多数站点这样就够了。

插件存在 Postgres 里，重启容器不丢失；停用/删除在插件列表里操作。
上传/启停/删除插件需要先登录 TPS（`APP_PASSWORD`）。

## 先选结构：你的站属于哪种

| 站点情况 | 插件怎么写 | TPS 的行为 |
|---|---|---|
| 搜索结果页直接有磁力链接 | 只写 `search_url` + `keyword_templates` | 自动扫描页面全部 magnet 链接 |
| 磁力在详情页，搜索页只有标题 | 加 `detail_regex` | 先搜搜索页，再进名称精确匹配的详情页抓磁力合并 |
| 磁力不是标准 magnet 写法（如裸 hash、藏在属性里） | 加 `magnet_regex`（或 `result_regex`） | 按正则提取，捕获组 1 可为完整 magnet 或裸 btih hash |
| 资源名/大小抓不准 | 加 `title_regex` / `size_regex` | 在每条磁力附近文本里提取资源名和大小 |
| 站点有 Cloudflare 拦截 | `"use_bypass": true` | 拦截时自动走设置里配置的 trawl / FlareSolverr 过墙重试 |
| 需要带 Referer / Cookie 才能搜 | 加 `headers` | 请求时带上这些头，只发给该插件声明的站点 |

## 完整示例

```json
{
  "name": "示例站",
  "version": "1.0.0",
  "description": "示例资源站搜索（example.com）",
  "type": "resource",
  "search_url": "https://example.com/search?q={keyword}",
  "keyword_templates": [
    "{code}",
    "{site} {performer}",
    "{site} {title_keywords}"
  ],
  "magnet_regex": "magnet:\\?xt=urn:btih:([A-Fa-f0-9]{40})",
  "detail_regex": "/detail/\\d+\\.html",
  "max_detail_pages": 10,
  "title_regex": "<h3>([^<]+)</h3>",
  "size_regex": "([0-9.]+\\s*(?:GB|MB))",
  "headers": {
    "Referer": "https://example.com/"
  },
  "use_bypass": false,
  "enabled": true
}
```

### 字段说明

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | 是 | 插件/资源站名称，最多 64 字；同名覆盖更新 |
| `version` | 否 | 版本号，默认 `1.0.0`，列表里显示；更新插件时建议递增 |
| `description` | 否 | 一句话说明 |
| `type` | 否 | 只能是 `"resource"`（资源站插件），可省略 |
| `search_url` | 是 | 搜索网址模板，必须含 `{keyword}`；必须是 http/https |
| `keyword_templates` | 是 | 搜索词模板数组，1–12 个，按顺序渲染，实际取渲染后前 5 个逐个搜（渲染为空的不占位） |
| `magnet_regex` | 否 | 提取磁力的正则；捕获组 1（或整个匹配）可为完整 magnet 或裸 btih hash（40 位十六进制 / 32 位 base32） |
| `result_regex` | 否 | 同 `magnet_regex`，二者填一个即可；都填时用 `magnet_regex` |
| `title_regex` | 否 | 在每条磁力附近文本里提取资源名（捕获组 1）；不填则用 magnet 的 `dn` 参数 |
| `size_regex` | 否 | 在每条磁力附近文本里提取大小，如 `4.2 GB`；不填则自动扫描附近文本 |
| `detail_regex` | 否 | 从搜索页提取详情页链接的正则，见下「详情页抓取」 |
| `max_detail_pages` | 否 | 每词最多进几个精确匹配详情页，默认 10，上限 10（填 1–10，超范围上传时报错） |
| `headers` | 否 | 额外请求头，如 `Referer`、`Cookie`；最多 20 个 |
| `use_bypass` | 否 | `true` 时遇 Cloudflare 拦截走 trawl / FlareSolverr 重试 |
| `enabled` | 否 | 是否启用，默认 `true`；也可在列表里开关 |

校验失败会在页面上明确提示哪个字段有问题。注意 JSON 里正则的反斜杠要双写，如 `\\?`、`\\s`、`\\d`。

## 搜索词模板

`keyword_templates` 里可用以下变量，按当前场景填充；未知变量会在上传时报错。

| 变量 | 含义 | 示例 |
|---|---|---|
| `{code}` | 番号（欧美为点版 `Site.YY.MM.DD`，日韩为 `ABC-123`） | `vixen.26.09.29` |
| `{code_space}` | 空格版番号 | `vixen 26 09 29` |
| `{code_dash}` | 连字符版番号 | `vixen-26-09-29` |
| `{code_compact}` | 无分隔番号 | `vixen260929` |
| `{western_code_dot}` | 仅欧美：点版番号；日韩场景渲染为空（跳过） | `BrazzersExxtra.20.11.11` |
| `{western_code_space}` | 仅欧美：空格版番号；日韩为空 | `vixen 26 09 29` |
| `{jp_code}` | 仅日韩：番号；欧美场景为空 | `ABC-123` |
| `{jp_compact}` / `{jp_underscore}` / `{jp_space}` | 仅日韩：番号紧凑/下划线/空格版；欧美为空 | `ABC123` / `ABC_123` / `ABC 123` |
| `{site}` | 片商名 | `vixen` |
| `{site_compact}` | 片商名去空格/标点 | `brazzersexxtra` |
| `{title}` | 完整标题 | `Horny Babe Needs Cum` |
| `{title_keywords}` | 标题关键词（去停用词，最多 4 个） | `horny babe needs cum` |
| `{title_keywords2}` / `{title_keywords3}` | 标题关键词最多 2 / 3 个 | `horny babe` |
| `{performer}` | 第一位演员 | `Haley Spades` |
| `{date}` | 场景日期 | `2026-09-29` |
| `{date_compact}` | 日期紧凑版 YYMMDD | `260929` |
| `{date_dotted}` | 日期点版 YY.MM.DD | `20.11.11` |
| `{year}` | 年份 | `2026` |
| `{western_site_title}` | 仅欧美：片商+完整标题；日韩为空 | `vixen Horny Babe Needs Cum` |
| `{western_performer_site}` / `{western_site_performer}` | 仅欧美：演员+片商 / 片商+演员；日韩为空 | `Haley Spades vixen` |
| `{western_site_title_keywords}` | 仅欧美：片商+标题关键词；日韩为空 | `vixen horny babe needs cum` |
| `{jp_site_title_keywords3}` | 仅日韩：片商+标题关键词（3 个）；欧美为空 | `Studio some title here` |

组合示例：`"{site} {performer}"`、`"{code_dash} {title_keywords}"`、
`"{site_compact}.{date_dotted}"`（如 `brazzersexxtra.20.11.11`）。

规则：

- 变量为空时该词会被跳过/合并空格，渲染为空的模板不占 5 个搜索词名额；
  重复的搜索词只搜一次，每源最多搜 5 个词。
- 模板写什么就搜什么，TPS 不会再自动补词。想搜哪种格式，就把哪种写进模板。
- 用 `{western_*}` / `{jp_*}` 变量可以让一个插件同时适配欧美和日韩场景，
  不适用的模板自动跳过，不浪费名额。

### 仓库保留插件的默认模板（上传启用后生效）

- **AvGood**（`plugins/avgood.json` v1.4.0）：只用点版番号搜索
  `["{western_code_dot}", "{jp_code}"]`，如 `BrazzersExxtra.20.11.11`；
  日韩场景用番号兜底。想多搜几种格式，改模板后重新上传同名插件即可。
- **JavDB**（v1.3.0）：日韩番号四种写法 + 纯片名；欧美走点版番号 →
  片商+标题 → 纯片名 → 演员+片商 → 空格版番号。
- **SkrBT**（v1.5.0）：片商+演员 → 片商+标题关键词 → 纯片名 → 点版番号 →
  演员+标题关键词；日韩走番号两种写法 + 纯片名等。

## 详情页抓取

很多站搜索页只有标题、磁力在详情页里。插件填 `detail_regex` 后，
TPS 先搜搜索页提取磁力，再按名称精确匹配（番号日期顺序正确 /
标题一模一样，归一化后比较）挑详情页：有几个一模一样的就进几个
（最多 `max_detail_pages` 个，默认/上限 10，超出在搜索记录注明），
不完全匹配的不进，逐个抓取提取磁力合并：

- `detail_regex` 捕获组 1（没有捕获组时整匹配）是详情页 href；
  相对链接（如 `/c/123.html`）按 `search_url` 域名补全，
  只进与 `search_url` 同域名的链接。
- 详情页遇 Cloudflare 拦截同样按 `use_bypass` 走 trawl / FlareSolverr。
- 搜索记录每行会注明「进详情页 N 个」；测试搜索也会进详情页。
- 示例：AvGood `"/c/\\d+\\.html"`、JavDB `"/v/[^\"' ]+"`。

## 搜索流程：插件定规则，TPS 执行

1. **插件定搜索词模板**：`keyword_templates` 决定该源用什么格式搜，模板写什么搜什么，TPS 不自动补词。
2. **TPS 搜索**：TPS 按模板渲染搜索词（每源最多 5 个），逐个请求 `search_url`；启用的插件并发搜索。
3. **插件定进详情页抓磁力的规则**：`detail_regex` 定提取哪些详情页链接，`magnet_regex` / `title_regex` / `size_regex` 定抓哪块磁力、资源名和大小。
4. **TPS 执行抓取**：TPS 按上述规则进详情页（只进名称精确匹配的，最多 `max_detail_pages` 个）、提取全部磁力并合并。
5. **TPS 做匹配判断**：由 TPS 按强组合规则做：纯片名完全对上、片商+日期完全对上、
   演员+片名、演员+片商+日期、番号精确命中等任一强组合命中即匹配；
   缺演员一项不单独判不一致。不匹配的照常列出、标红并逐项注明原因、沉底展示，
   仍可预览/复制磁链/下载；只有不匹配的结果不算「有资源」。
6. **TPS 排序展示**：按磁力 hash 去重（多站同一条标注全部来源），
   按 4K中字＞4K＞1080p中字＞1080p＞720p 排序，同级大小降序。
   结果永久缓存：新增/启用/停用插件、改搜索模板后，原来没搜到的场景旧空结果自动按新搜索词重搜；原来已有资源的场景模板变了也不自动重搜，
   只有手动点「重新搜索资源」才重搜。详情页「搜索记录」里
   每个源每个关键词一行，含命中数和失败原因。

后台「自动获取资源」也用同一套插件搜索：每源在自动获取设置里有独立开关，
与插件本身的启用开关互不影响（插件关着、自动获取里打开也能爬）。

## 坑点清单

- **正则反斜杠没双写**：JSON 里要写 `\\d`、`\\s`、`\\?`，写成 `\d` 会校验失败或匹配不到。
- **模板超过 5 个不生效**：`keyword_templates` 最多写 12 个，但实际只搜渲染后前 5 个，
  把命中率最高的格式排前面。
- **变量写错名**：未知变量上传时直接报错，对照上表检查拼写。
- **欧美/日韩混搜浪费名额**：欧美站用 `{western_*}`、日韩站用 `{jp_*}`，
  不适用的模板自动跳过；用通用变量则两种场景都会搜。
- **详情页进不去**：`detail_regex` 只进名称精确匹配、同域名的链接；
  正则抓到的链接先在浏览器里核对是不是详情页 href。
- **`max_detail_pages` 填超范围**：只能 1–10，超了上传报错，不会自动截断。
- **测试 0 条先查页面**：在浏览器打开 `search_url` 把 `{keyword}` 换成测试词，
  确认结果页 HTML 里真有 magnet 链接；磁力在详情页就填 `detail_regex`；
  有磁力却抓不到，检查 `magnet_regex` 或删掉它用自动扫描。
- **无结果占位不算命中**：站点返回的「No results returned」类占位、全零 hash
  会被 TPS 过滤，测试显示未命中是正常的，不是插件坏了。
- **被 Cloudflare 拦截**：插件设 `"use_bypass": true`，并在设置 → 网络里
  填好 trawl / FlareSolverr 地址；两边缺一都不行。
- **搜到了但标红不匹配**：看资源行上的不匹配原因，调整 `keyword_templates`
  让结果标题更贴近本片（如加上片商/日期/演员组合）。
- **改了模板旧场景没变化**：已有资源的场景不自动重搜，手动点「重新搜索资源」；
  没搜到过的会自动按新词重搜。
- **`headers` 里有 Cookie**：会存在 Postgres 里，只发给该插件声明的站点；
  不要上传来源不明的插件。

## 安全说明

- 插件是纯声明式 JSON，**不执行任意代码**，没有脚本引擎。
- 限制：文件 ≤ 256KB；`search_url` 必须是 http/https 且含 `{keyword}`；
  所有正则上传时编译校验；`headers` 字段名/长度校验、禁止换行注入。
- 插件只能让 TPS 请求它声明的搜索网址及同域名详情页（经你配置的代理/过墙通道），
  响应只被正则提取磁力链接，不会被当作页面执行。

## 发布与更新检查

分享插件就是分享这个 `.json` 文件（UTF-8，≤ 256KB）。更新时保留 `name` 不变、
递增 `version`，同名上传即覆盖；改了 `name` 会变成一个新插件，旧的要手动删。

发布前逐项检查：

- [ ] 首次上传校验通过，列表里名称/版本显示正确
- [ ] 测试搜索用一个真实番号能命中磁力（或确认该站确实无结果）
- [ ] 欧美、日韩各开一个场景详情页，搜索记录里每行结果符合预期
- [ ] 磁力在详情页的站，搜索记录注明「进详情页 N 个」且抓到了磁力
- [ ] 有 Cloudflare 的站，`use_bypass` 打开后能过墙（或明确知道过不了）
- [ ] `headers` 里没有不该分享的 Cookie 等凭据
