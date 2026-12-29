# TPS 插件开发文档

TPS 支持**声明式资源站插件**：一个 JSON 文件描述「怎么搜一个站、怎么从结果页/详情页提取磁力链接」，
上传到后台即可新增资源站，启用的插件一起并发搜索。
**每个源怎么搜完全由其插件定义的 `keyword_templates` 控制**，没有写死的搜索词组。

TPS **没有内置资源源**：AvGood / JavDB / SkrBT 已去掉内置，只靠上传插件搜索。
仓库 `plugins/` 保留了 AvGood / JavDB / SkrBT 三个插件 JSON 文件，
需要时在 **设置 → 插件** 上传并启用即可加回，搜索词以插件模板为准。
没有启用任何插件时详情页会提示未启用任何资源源。
改模板/启停插件后，原来没搜到的场景旧空结果自动按新搜索词重搜；原来已有资源的场景不重搜（模板变了也不重搜），只有手动点「重新搜索资源」才重搜。

插件**不执行任何代码**——没有脚本、没有表达式求值。TPS 只会按插件声明的
`search_url` 发起 HTTP 请求，再用正则从返回的 HTML 里提取磁力链接。

## 搜索流程：插件定规则，TPS 执行

插件只声明规则、不执行代码；搜索、抓取、匹配判断、排序都由 TPS 完成：

1. **插件定搜索词模板**：`keyword_templates` 决定该源用什么格式搜
   （如 AvGood 只用点版番号 `BrazzersExxtra.20.11.11`），模板写什么搜什么，
   TPS 不自动补词。
2. **TPS 搜索**：TPS 按模板渲染搜索词（每源最多 5 个），逐个请求
   `search_url` 搜索；启用的插件并发搜索（TPS 无内置源）。
3. **插件定进详情页抓磁力的规则**：`detail_regex` 定从搜索页提取哪些
   详情页链接，`magnet_regex` / `title_regex` / `size_regex` 等选择器
   定从结果页/详情页抓哪块磁力、资源名和大小。
4. **TPS 执行抓取**：TPS 按上述规则进详情页（只进名称精确匹配的，
   最多 `max_detail_pages` 个）、提取全部磁力并合并。
5. **TPS 做匹配判断**：抓到的所有磁力是不是本片资源，由 TPS 按强组合
   规则判断——纯片名完全对上、片商+日期完全对上、演员+片名、
   演员+片商+日期、番号精确命中等任一强组合命中即匹配；
   缺演员一项不单独判不一致。不匹配的标红并注明原因、沉底展示，
   仍可下载。插件不参与匹配判断。
6. **TPS 排序展示**：按磁力 hash 去重（多站同一条标注全部来源），
   按 4K中字＞4K＞1080p中字＞1080p＞720p 排序，同级大小降序，
   结果永久缓存：原来已有资源的场景，模板变了也不自动重搜，
   只有手动点「重新搜索资源」才重搜；原来没搜到的，模板/源变更后
   自动按新词重搜。

## 快速开始

1. 打开 TPS → 设置 → **🧩 插件**（`/settings/plugins`）。
2. 上传 `.json` 插件文件，或把 JSON 粘贴到文本框点「保存插件」。
   校验失败会在页面上明确提示哪个字段有问题。
3. 列表里打开启用开关（默认启用），在测试框输入关键词点「测试搜索」，
   确认能命中磁力。
4. 之后打开任意场景详情页，启用的插件会一起搜索，
   结果统一匹配打分、hash 去重、按 4K中字＞4K＞1080p中字＞1080p＞720p 排序；
   详情页「搜索记录」里每个源每个关键词一行，含失败原因。

同名插件再次上传会覆盖更新（按 `name` 去重）。插件存在 Postgres 里，
重启容器不丢失。停用/删除在插件列表里操作。

## 插件格式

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
| `name` | 是 | 插件/资源站名称，最多 64 字；搜索记录和资源来源标签显示这个名字；同名覆盖 |
| `version` | 否 | 版本号，默认 `1.0.0`，列表里显示 |
| `description` | 否 | 一句话说明 |
| `type` | 否 | 只能是 `"resource"`（资源站插件），可省略 |
| `search_url` | 是 | 搜索网址模板，必须含 `{keyword}` 占位符；关键词会 URL 编码后替换；必须是 http/https |
| `keyword_templates` | 是 | 搜索词模板数组，1–12 个，按顺序渲染，实际搜索取渲染后前 5 个逐个尝试（渲染为空的模板不占位）；可用下表变量组合 |
| `magnet_regex` | 否 | 从结果页提取磁力的正则；捕获组 1（或整个匹配）可以是完整 magnet 链接或裸 btih hash（40 位十六进制 / 32 位 base32） |
| `result_regex` | 否 | 同 `magnet_regex`，二者填一个即可；都填时用 `magnet_regex` |
| `title_regex` | 否 | 在每条磁力附近文本里提取资源名（捕获组 1）；不填则用 magnet 的 `dn` 参数 |
| `size_regex` | 否 | 在每条磁力附近文本里提取大小，如 `4.2 GB`；不填则自动扫描附近文本 |
| `detail_regex` | 否 | 从搜索页提取详情页链接的正则；捕获组 1（或整匹配）为 href，相对链接按 `search_url` 域名补全。配了就进详情页抓磁力，见下「详情页抓取」 |
| `max_detail_pages` | 否 | 每词最多进几个精确匹配详情页，默认 10，上限 10（填 1–10，超范围上传时报错） |
| `headers` | 否 | 额外请求头，如 `Referer`、`Cookie`；最多 20 个 |
| `use_bypass` | 否 | `true` 时遇 Cloudflare 拦截自动走设置里配置的 trawl / FlareSolverr 过墙重试 |
| `enabled` | 否 | 是否启用，默认 `true`；也可在列表里开关 |

不填 `magnet_regex`/`result_regex` 时，TPS 会自动扫描结果页里所有
`magnet:?xt=urn:btih:...` 链接，多数站点这样就够了。

注意 JSON 里正则的反斜杠要双写，如 `\\?`、`\\s`、`\\d`。

### 关键词变量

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
变量为空时该词会被跳过/合并空格，渲染为空的模板不占 5 个搜索词名额，
重复的搜索词只搜一次，每源最多搜 5 个词。模板写什么就搜什么，
TPS 不会再自动补词（旧版自动补纯片名的行为已去掉）。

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
TPS 会先搜搜索页提取磁力，再按名称精确匹配（番号日期顺序正确 /
标题一模一样，归一化后比较）挑详情页：有几个一模一样的就进几个
（最多 `max_detail_pages` 个，默认/上限 10，超出在搜索记录注明），
不完全匹配的不进，逐个抓取提取磁力合并：

- `detail_regex` 捕获组 1（没有捕获组时整匹配）是详情页 href；
  相对链接（如 `/c/123.html`）按 `search_url` 域名补全，
  只进与 `search_url` 同域名的链接。
- 详情页遇 Cloudflare 拦截同样按 `use_bypass` 走 trawl / FlareSolverr。
- 搜索记录每行会注明「进详情页 N 个」；测试搜索也会进详情页。
- 示例：AvGood `"/c/\\d+\\.html"`、JavDB `"/v/[^\"' ]+"`；
  仓库 `plugins/` 目录有 AvGood / JavDB / SkrBT 三个现成插件可直接上传。

## 匹配与排序

插件搜到的磁力走同一套规则：

- **匹配打分**：番号归一化精确命中（点/空格/连字符/下划线等价、
  日期多格式）最高，其次标题词覆盖率、演员名（全名/省中间名/姓）、
  日期、片商；合集打包、带其他番号的名字会扣分。低于阈值的结果被过滤，
  搜索记录里会写「找到 N 条但与本片不匹配，已过滤」。
- **去重**：按磁力 btih hash 去重，同一条多站都有时标注全部来源。
- **排序**：4K中字＞4K＞1080p中字＞1080p＞720p，同级大小降序；
  分辨率/中字只影响排序，不影响匹配分。
- **缓存**：磁力结果永久缓存；新增/启用/停用插件、改搜索模板后，
  原来没搜到的场景旧空结果自动按新搜索词重搜；原来已有资源的场景
  不自动重搜（模板变了也不重搜），只有手动点「重新搜索资源」才重搜。

## 安全说明

- 插件是纯声明式 JSON，**不执行任意代码**，没有脚本引擎。
- 限制：文件 ≤ 256KB；`search_url` 必须是 http/https 且含 `{keyword}`；
  所有正则上传时编译校验；`headers` 字段名/长度校验、禁止换行注入。
- 插件只能让 TPS 请求它声明的搜索网址及同域名详情页（经你配置的代理/过墙通道），
  响应只被正则提取磁力链接，不会被当作页面执行。
- `headers` 里如果填了 Cookie 等凭据，会存在 Postgres 里，
  只发给该插件声明的站点；不要上传来源不明的插件。
- 上传/启停/删除插件需要先登录 TPS（`APP_PASSWORD`）。

## 常见问题

- **测试搜索 0 条**：先在浏览器打开 `search_url` 把 `{keyword}` 换成测试词，
  确认结果页 HTML 里有 magnet 链接；磁力在详情页的话填 `detail_regex`
  进详情页抓；有的话检查 `magnet_regex` 是否写对（或删掉正则用自动扫描）。
- **被 Cloudflare 拦截**：插件里设 `"use_bypass": true`，并在
  设置 → 网络里填好 trawl / FlareSolverr 地址。
- **搜到了但详情页不显示**：匹配分低于阈值被过滤，看详情页搜索记录的
  失败原因；调整 `keyword_templates` 让结果标题更贴近本片。
