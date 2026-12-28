# TPS 插件开发文档

TPS 支持**声明式资源站插件**：一个 JSON 文件描述「怎么搜一个站、怎么从结果页/详情页提取磁力链接」，
上传到后台即可新增资源站，和启用的内置 AvGood / JavDB / SkrBT 一起并发搜索。

仓库 `plugins/` 有 AvGood / JavDB / SkrBT 三个现成插件。装了同名插件后，
到 **设置 → 数据源 → 资源站** 关掉对应内置源（默认全开），即可避免同一站
被内置源和插件重复搜索；关掉的内置源不会出现在搜索记录里，
改开关后磁力缓存会按新源组合自动重搜。

插件**不执行任何代码**——没有脚本、没有表达式求值。TPS 只会按插件声明的
`search_url` 发起 HTTP 请求，再用正则从返回的 HTML 里提取磁力链接。

## 快速开始

1. 打开 TPS → 设置 → **🧩 插件**（`/settings/plugins`）。
2. 上传 `.json` 插件文件，或把 JSON 粘贴到文本框点「保存插件」。
   校验失败会在页面上明确提示哪个字段有问题。
3. 列表里打开启用开关（默认启用），在测试框输入关键词点「测试搜索」，
   确认能命中磁力。
4. 之后打开任意场景详情页，启用的插件会和启用的内置源一起搜索，
   结果统一匹配打分、hash 去重、按 4K中字＞4K＞1080p中字＞1080p＞720p 排序；
   详情页「搜索记录」里每个插件每个关键词一行，含失败原因。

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
| `keyword_templates` | 是 | 搜索词模板数组，1–8 个，实际搜索取前 5 个逐个尝试；可用下表变量组合 |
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
| `{site}` | 片商名 | `vixen` |
| `{site_compact}` | 片商名去空格/标点 | `brazzersexxtra` |
| `{title}` | 完整标题 | `Horny Babe Needs Cum` |
| `{title_keywords}` | 标题关键词（去停用词，最多 4 个） | `horny babe needs cum` |
| `{performer}` | 第一位演员 | `Haley Spades` |
| `{date}` | 场景日期 | `2026-09-29` |
| `{date_compact}` | 日期紧凑版 YYMMDD | `260929` |
| `{year}` | 年份 | `2026` |

组合示例：`"{site} {performer}"`、`"{code_dash} {title_keywords}"`、
`"{site_compact} {date_compact}"`。变量为空时该词会被跳过/合并空格，
重复的搜索词只搜一次，每插件最多搜 5 个词。内置 AvGood / SkrBT 插件的
模板在片商+片名之后带了纯片名 `{title}`，只按片名收录的资源也能搜到。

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

插件搜到的磁力与内置源走同一套规则：

- **匹配打分**：番号归一化精确命中（点/空格/连字符/下划线等价、
  日期多格式）最高，其次标题词覆盖率、演员名（全名/省中间名/姓）、
  日期、片商；合集打包、带其他番号的名字会扣分。低于阈值的结果被过滤，
  搜索记录里会写「找到 N 条但与本片不匹配，已过滤」。
- **去重**：按磁力 btih hash 去重，同一条多站都有时标注全部来源。
- **排序**：4K中字＞4K＞1080p中字＞1080p＞720p，同级大小降序；
  分辨率/中字只影响排序，不影响匹配分。
- **缓存**：磁力结果永久缓存；新增/启用/停用插件、开关内置源后，
  缓存按新源组合自动失效重搜。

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
