#!/usr/bin/env python3
"""TPS (ThePornStash) - self-hosted western scene browser + 115 offline downloader.

Stdlib only. Data: ThePornDB REST + StashDB GraphQL.
Resources: AvGood / JavDB magnet search by derived code.
Download: 115 offline task API with cookie or QR-code login.
"""
import hashlib, hmac, html, json, os, re, sqlite3, time
import urllib.parse, urllib.request, urllib.error
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from http.cookies import SimpleCookie

DATA_DIR = os.environ.get("DATA_DIR", "/data")
PORT = int(os.environ.get("PORT", "8080"))
APP_PASSWORD = os.environ.get("APP_PASSWORD", "")
os.makedirs(DATA_DIR, exist_ok=True)
DB = os.path.join(DATA_DIR, "tps.db")
UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"

def db():
    c = sqlite3.connect(DB); c.row_factory = sqlite3.Row
    c.executescript("""
    CREATE TABLE IF NOT EXISTS settings(k TEXT PRIMARY KEY, v TEXT);
    CREATE TABLE IF NOT EXISTS dirs(id INTEGER PRIMARY KEY, name TEXT, path_id TEXT, path_name TEXT, is_default INTEGER DEFAULT 0);
    CREATE TABLE IF NOT EXISTS rules(id INTEGER PRIMARY KEY, name TEXT, field TEXT, operator TEXT, value TEXT, dir_id INTEGER, priority INTEGER DEFAULT 100, enabled INTEGER DEFAULT 1);
    CREATE TABLE IF NOT EXISTS tasks(id INTEGER PRIMARY KEY, created INTEGER, title TEXT, magnet TEXT, dir_name TEXT, status TEXT, message TEXT);
    CREATE TABLE IF NOT EXISTS scene_cache(source TEXT, sid TEXT, data TEXT, PRIMARY KEY(source,sid));
    CREATE TABLE IF NOT EXISTS resource_cache(code TEXT PRIMARY KEY, data TEXT, created INTEGER);
    """)
    return c

def get_setting(k, env=""):
    if env and os.environ.get(env): return os.environ[env]
    c = db(); r = c.execute("SELECT v FROM settings WHERE k=?", (k,)).fetchone(); c.close()
    return r["v"] if r else ""

def set_setting(k, v):
    c = db(); c.execute("INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v", (k, v)); c.commit(); c.close()

def http(url, data=None, headers=None, timeout=30, raw=False):
    h = {"User-Agent": UA, "Accept": "application/json,text/html,*/*"}
    if headers: h.update(headers)
    body = None
    if data is not None:
        if isinstance(data, dict):
            body = urllib.parse.urlencode(data).encode(); h.setdefault("Content-Type", "application/x-www-form-urlencoded")
        elif isinstance(data, str): body = data.encode()
        else: body = data
    req = urllib.request.Request(url, data=body, headers=h, method="POST" if body is not None else "GET")
    with urllib.request.urlopen(req, timeout=timeout) as r:
        b = r.read()
        return b if raw else b.decode("utf-8", "replace")

def http_json(url, data=None, headers=None, timeout=30):
    return json.loads(http(url, data, headers, timeout))

# ---------- scene normalisation ----------
def norm_tpdb(s):
    site = s.get("site") or {}
    bg = s.get("background") or {}
    poster = s.get("poster") or s.get("poster_image") or s.get("image") or (bg.get("large") if isinstance(bg, dict) else "")
    return {
        "source": "tpdb", "id": s.get("id") or s.get("slug"), "title": s.get("title") or "",
        "date": s.get("date") or "", "duration": s.get("duration"), "poster": poster or "",
        "site": site.get("name") or "", "site_short": site.get("short_name") or "",
        "code": s.get("sku") or "", "description": s.get("description") or "",
        "url": s.get("url") or "", "rating": s.get("rating"),
        "performers": [p.get("name") for p in s.get("performers") or [] if p.get("name")],
        "tags": [t.get("name") for t in s.get("tags") or [] if t.get("name")],
    }

def norm_stash(s):
    studio = s.get("studio") or {}
    imgs = s.get("images") or []
    return {
        "source": "stash", "id": s.get("id"), "title": s.get("title") or "",
        "date": s.get("release_date") or "", "duration": s.get("duration"),
        "poster": (imgs[0].get("url") if imgs else "") or "",
        "site": studio.get("name") or "", "site_short": re.sub(r"[^A-Za-z0-9]", "", studio.get("name") or ""),
        "code": s.get("code") or "", "description": s.get("details") or "",
        "url": ((s.get("urls") or [{}])[0].get("url") if s.get("urls") else "") or "",
        "rating": None,
        "performers": [(p.get("performer") or {}).get("name") for p in s.get("performers") or [] if (p.get("performer") or {}).get("name")],
        "tags": [t.get("name") for t in s.get("tags") or [] if t.get("name")],
    }

def cache_scene(sc):
    c = db(); c.execute("INSERT INTO scene_cache VALUES(?,?,?) ON CONFLICT(source,sid) DO UPDATE SET data=excluded.data",
                        (sc["source"], str(sc["id"]), json.dumps(sc, ensure_ascii=False))); c.commit(); c.close()

def cached_scene(source, sid):
    c = db(); r = c.execute("SELECT data FROM scene_cache WHERE source=? AND sid=?", (source, str(sid))).fetchone(); c.close()
    return json.loads(r["data"]) if r else None

def tpdb_scenes(q, page):
    key = get_setting("tpdb_key", "TPDB_API_KEY")
    if not key: raise ValueError("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
    params = {"page": page, "per_page": 24, "orderBy": "recently_released"}
    if q: params["q"] = q
    d = http_json("https://api.theporndb.net/scenes?" + urllib.parse.urlencode(params),
                  headers={"Authorization": "Bearer " + key})
    items = [norm_tpdb(s) for s in d.get("data") or []]
    for i in items: cache_scene(i)
    meta = d.get("meta") or {}
    return items, meta.get("last_page") or page, meta.get("total")

STASH_FIELDS = """id title details release_date duration code urls{url} images{url}
studio{id name} performers{performer{id name}} tags{id name}"""

def stash_graphql(query, variables=None):
    key = get_setting("stashdb_key", "STASHDB_API_KEY")
    if not key: raise ValueError("未设置 StashDB API Key（设置页或 STASHDB_API_KEY）")
    d = http_json("https://stashdb.org/graphql",
                  data=json.dumps({"query": query, "variables": variables or {}}),
                  headers={"ApiKey": key, "Content-Type": "application/json"})
    if d.get("errors"): raise ValueError("StashDB: " + d["errors"][0].get("message", "error"))
    return d.get("data") or {}

def stash_scenes(q, page):
    query = """query($input:SceneQueryInput!){queryScenes(input:$input){count scenes{%s}}}""" % STASH_FIELDS
    inp = {"page": page, "per_page": 24, "sort": "DATE", "direction": "DESC"}
    if q: inp["text"] = q
    d = stash_graphql(query, {"input": inp})["queryScenes"]
    items = [norm_stash(s) for s in d.get("scenes") or []]
    for i in items: cache_scene(i)
    total = d.get("count") or 0
    return items, max(1, (total + 23) // 24), total

def scene_detail(source, sid):
    if source == "tpdb":
        key = get_setting("tpdb_key", "TPDB_API_KEY")
        if key:
            try:
                d = http_json("https://api.theporndb.net/scenes/" + urllib.parse.quote(str(sid)),
                              headers={"Authorization": "Bearer " + key})
                sc = norm_tpdb(d.get("data") or {}); cache_scene(sc); return sc
            except Exception:
                pass
    elif source == "stash":
        try:
            d = stash_graphql("query($id:ID!){findScene(id:$id){%s}}" % STASH_FIELDS, {"id": sid})
            if d.get("findScene"):
                sc = norm_stash(d["findScene"]); cache_scene(sc); return sc
        except Exception:
            pass
    sc = cached_scene(source, sid)
    if not sc: raise ValueError("找不到该影片（缓存已失效，请从首页重新进入）")
    return sc

# ---------- code derivation + resource ranking ----------
JP_CODE = re.compile(r"\b([A-Za-z]{2,10})[-_ ]?(\d{2,5})\b")

def derive_codes(sc):
    codes = []
    def add(x):
        x = (x or "").strip()
        if x and x.lower() not in [c.lower() for c in codes]: codes.append(x)
    add(sc.get("code"))
    site = re.sub(r"[^A-Za-z0-9]", "", sc.get("site_short") or sc.get("site") or "")
    date = sc.get("date") or ""
    m = re.match(r"(\d{4})-(\d{2})-(\d{2})", date)
    if site and m:  # western release naming: BrazzersExxtra.21.02.01
        add(f"{site}.{m.group(1)[2:]}.{m.group(2)}.{m.group(3)}")
        add(f"{site} {m.group(1)[2:]} {m.group(2)} {m.group(3)}")
    for text in (sc.get("title") or "", sc.get("code") or ""):
        for a, b in JP_CODE.findall(text):
            if a.lower() not in ("mp4", "xxx", "hd", "4k"): add(f"{a.upper()}-{b}")
    if site and sc.get("title"): add(f"{site} {sc['title']}")
    return codes[:6]

def parse_size(text):
    m = re.search(r"(\d+(?:\.\d+)?)\s*(TB|GB|MB|G|M)\b", text or "", re.I)
    if not m: return 0
    n = float(m.group(1)); u = m.group(2).upper()
    return int(n * {"TB": 1 << 40, "GB": 1 << 30, "G": 1 << 30, "MB": 1 << 20, "M": 1 << 20}[u])

def rank_resource(r):
    """User priority: 4K+中字 > 4K > 1080p+中字 > 1080p > 720p > 其他."""
    t = (r.get("name", "") + " " + r.get("context", "")).lower()
    sub = bool(re.search(r"中字|中文字幕|中文|字幕|chinese\s*sub|-c\b|_c\b|\[c\]|chs|cht", t))
    if re.search(r"2160|4k|uhd", t): res, label = 2160, "4K"
    elif re.search(r"1080|fhd|full\s*hd", t): res, label = 1080, "1080p"
    elif re.search(r"720|(?<![a-z])hd(?![a-z])", t): res, label = 720, "720p"
    else: res, label = 0, "未知"
    cat = {(2160, True): 0, (2160, False): 1, (1080, True): 2, (1080, False): 3,
           (720, True): 4, (720, False): 4, (0, True): 5, (0, False): 6}[(res, sub)]
    r["resolution"] = label; r["subtitle"] = sub; r["rank"] = cat
    return (cat, -r.get("size_bytes", 0))

MAGNET_RE = re.compile(r"magnet:\?xt=urn:btih:([A-Za-z0-9]{32,40})(?:&amp;|&)[^\s\"'<>]*|magnet:\?xt=urn:btih:([A-Za-z0-9]{32,40})", re.I)

def extract_magnets(page_html, source, page_url):
    out, seen = [], set()
    text = re.sub(r"<[^>]+>", " ", page_html)
    text = html.unescape(re.sub(r"\s+", " ", text))
    for m in MAGNET_RE.finditer(html.unescape(page_html)):
        magnet = m.group(0).replace("&amp;", "&").rstrip(").,")
        h = (m.group(1) or m.group(2) or "").lower()
        if not h or h in seen: continue
        seen.add(h)
        dn = urllib.parse.parse_qs(urllib.parse.urlparse(magnet).query).get("dn", [""])[0]
        # context window from visible text around the hash / name
        idx = text.lower().find(h[:16])
        ctx = text[max(0, idx - 160):idx + 220] if idx >= 0 else ""
        if dn and dn.lower()[:20] in text.lower():
            i2 = text.lower().find(dn.lower()[:20]); ctx = text[max(0, i2 - 80):i2 + 260]
        out.append({"magnet": magnet, "hash": h, "name": dn or h, "source": source,
                    "page": page_url, "context": ctx.strip(),
                    "size_bytes": parse_size(ctx + " " + dn)})
    return out

def anchors(page_html, base):
    res = []
    for href, inner in re.findall(r'<a[^>]+href=["\']([^"\']+)["\'][^>]*>(.*?)</a>', page_html, re.I | re.S):
        txt = html.unescape(re.sub(r"<[^>]+>", " ", inner)).strip()
        res.append((urllib.parse.urljoin(base, html.unescape(href)), re.sub(r"\s+", " ", txt)))
    return res

def norm_key(s): return re.sub(r"[^a-z0-9]", "", (s or "").lower())

def fetch_resources(sc, force=False):
    codes = derive_codes(sc)
    cache_key = norm_key(codes[0]) if codes else norm_key(sc.get("title"))
    if not force:
        c = db(); r = c.execute("SELECT data,created FROM resource_cache WHERE code=?", (cache_key,)).fetchone(); c.close()
        if r and time.time() - r["created"] < 6 * 3600:
            d = json.loads(r["data"]); d["cached"] = True; return d
    found, errors = {}, []
    avgood = (get_setting("avgood_base", "AVGOOD_BASE") or "https://avgood.com").rstrip("/")
    javdb = (get_setting("javdb_base", "JAVDB_BASE") or "https://javdb.com").rstrip("/")
    javdb_cookie = get_setting("javdb_cookie", "JAVDB_COOKIE")
    for term in codes[:3]:
        # --- JavDB ---
        try:
            h = {"Referer": javdb + "/"}
            if javdb_cookie: h["Cookie"] = javdb_cookie
            search_url = f"{javdb}/search?q={urllib.parse.quote(term)}&f=all"
            page = http(search_url, headers=h, timeout=25)
            for r in extract_magnets(page, "javdb", search_url): found.setdefault(r["hash"], r)
            detail = [u for u, t in anchors(page, javdb) if "/v/" in u]
            for u in list(dict.fromkeys(detail))[:3]:
                dp = http(u, headers=h, timeout=25)
                for r in extract_magnets(dp, "javdb", u): found.setdefault(r["hash"], r)
                if found: break
        except Exception as e:
            errors.append(f"JavDB({term}): {e}")
        # --- AvGood (欧美分类 c/513) ---
        try:
            cands = [f"{avgood}/search?q={urllib.parse.quote(term)}",
                     f"{avgood}/search/?q={urllib.parse.quote(term)}",
                     f"{avgood}/search/?keyword={urllib.parse.quote(term)}",
                     f"{avgood}/c/513/?q={urllib.parse.quote(term)}"]
            got = False
            for u in cands:
                try: page = http(u, headers={"Referer": avgood + "/c/513/"}, timeout=20)
                except Exception: continue
                ms = extract_magnets(page, "avgood", u)
                for r in ms: found.setdefault(r["hash"], r)
                if ms: got = True; break
                links = [(url, t) for url, t in anchors(page, avgood)
                         if norm_key(term) and norm_key(term) in norm_key(t + url)
                         and url.startswith(avgood) and "/c/" not in url]
                for url, _t in links[:3]:
                    try: dp = http(url, headers={"Referer": u}, timeout=20)
                    except Exception: continue
                    ms = extract_magnets(dp, "avgood", url)
                    for r in ms: found.setdefault(r["hash"], r)
                    if ms: got = True
                if got: break
            if not got: errors.append(f"AvGood({term}): 未找到匹配详情页（站点搜索结构可能已变）")
        except Exception as e:
            errors.append(f"AvGood({term}): {e}")
        if found and term == codes[0]:
            # still try second term only if nothing from first; otherwise stop early
            break
    items = sorted(found.values(), key=rank_resource)
    for r in items: r.pop("context", None) if len(r.get("context", "")) > 300 else None
    result = {"codes": codes, "items": items, "errors": errors, "cached": False}
    c = db(); c.execute("INSERT INTO resource_cache VALUES(?,?,?) ON CONFLICT(code) DO UPDATE SET data=excluded.data,created=excluded.created",
                        (cache_key, json.dumps(result, ensure_ascii=False), int(time.time()))); c.commit(); c.close()
    return result

# ---------- 115 ----------
def cookie115():
    return get_setting("cookie115", "COOKIE_115").strip().rstrip(";")

def uid115(cookie):
    m = re.search(r"UID=([^;]+)", cookie or "")
    return m.group(1).split("_")[0] if m else ""

def headers115(cookie):
    return {"Cookie": cookie, "Referer": "https://115.com/?cid=0&offset=0&mode=wangpan",
            "Origin": "https://115.com"}

def list_115_folders(cid="0"):
    cookie = cookie115()
    if not cookie: raise ValueError("未登录 115（设置页填 Cookie 或扫码）")
    q = urllib.parse.urlencode({"aid": 1, "cid": cid, "o": "user_ptime", "asc": 1, "offset": 0,
                                "show_dir": 1, "limit": 200, "format": "json", "natsort": 1})
    d = http_json("https://webapi.115.com/files?" + q, headers=headers115(cookie))
    if not d.get("state"): raise ValueError("115 目录读取失败: " + str(d.get("error") or d.get("msg") or d)[:200])
    folders = []
    for it in d.get("data") or []:
        if not it.get("fid"):  # no file id => folder, cid is its own id
            folders.append({"id": str(it.get("cid")), "name": it.get("n") or ""})
    return folders

def add_115_task(magnet, path_id):
    cookie = cookie115()
    if not cookie: raise ValueError("未登录 115（设置页填 Cookie 或扫码）")
    uid = uid115(cookie)
    space = http_json("https://115.com/?ct=offline&ac=space", headers=headers115(cookie))
    sign, t = space.get("sign"), space.get("time")
    if not sign: raise ValueError("115 Cookie 可能已失效（拿不到离线 sign），请重新扫码/填 Cookie")
    form = {"url": magnet, "savepath": "", "wp_path_id": str(path_id or "0"),
            "uid": uid, "sign": sign, "time": t}
    last = None
    for url in ("https://115.com/web/lixian/?ct=lixian&ac=add_task_url",
                "https://webapi.115.com/offline/add_task_url"):
        try:
            d = http_json(url, data=form, headers=headers115(cookie))
            last = d
            if d.get("state"): return d
            msg = str(d.get("error_msg") or d.get("msg") or d.get("error") or "")
            if "验证码" in msg or "captcha" in msg.lower():
                raise ValueError("115 触发验证码，请先在 115 网页端手动添加一次离线任务过验证后再试")
        except ValueError:
            raise
        except Exception as e:
            last = {"error": str(e)}
    raise ValueError("115 离线添加失败: " + json.dumps(last, ensure_ascii=False)[:300])

QR_APPS = ["web", "android", "ios", "ipad", "tv", "os_windows", "os_mac"]

def qr_start(app):
    if app not in QR_APPS: app = "web"
    d = http_json(f"https://qrcodeapi.115.com/api/1.0/{app}/1.0/token")
    data = d.get("data") or {}
    if not data.get("uid"): raise ValueError("115 二维码获取失败: " + json.dumps(d)[:200])
    return {"app": app, "uid": data["uid"], "time": data.get("time"), "sign": data.get("sign"),
            "image": f"/api/115/qr/image?uid={urllib.parse.quote(str(data['uid']))}"}

def qr_status(uid, t, sign):
    q = urllib.parse.urlencode({"uid": uid, "time": t, "sign": sign, "_": int(time.time() * 1000)})
    d = http_json("https://qrcodeapi.115.com/get/status/?" + q)
    return (d.get("data") or {}).get("status")

def qr_finish(uid, app):
    if app not in QR_APPS: app = "web"
    d = http_json(f"https://passportapi.115.com/app/1.0/{app}/1.0/login/qrcode",
                  data={"account": uid, "app": app})
    ck = d.get("cookie") or (d.get("data") or {}).get("cookie") or {}
    if not ck.get("UID"): raise ValueError("扫码换取 Cookie 失败: " + json.dumps(d, ensure_ascii=False)[:200])
    cookie = "; ".join(f"{k}={ck[k]}" for k in ("UID", "CID", "SEID", "KID") if ck.get(k))
    set_setting("cookie115", cookie)
    return {"user_name": d.get("user_name") or (d.get("data") or {}).get("user_name") or "", "uid": uid115(cookie)}

# ---------- dirs & rules ----------
def list_dirs():
    c = db(); rows = [dict(r) for r in c.execute("SELECT * FROM dirs ORDER BY is_default DESC,id")]; c.close(); return rows

def default_dir():
    ds = list_dirs()
    return next((d for d in ds if d["is_default"]), ds[0] if ds else {"id": None, "name": "115 根目录", "path_id": "0", "path_name": "/"})

def match_rule(sc, resource=None):
    c = db(); rules = [dict(r) for r in c.execute(
        "SELECT * FROM rules WHERE enabled=1 ORDER BY priority,id")]; c.close()
    fields = {"site": sc.get("site", ""), "title": sc.get("title", ""), "code": " ".join(derive_codes(sc)),
              "tag": " ".join(sc.get("tags") or []), "performer": " ".join(sc.get("performers") or []),
              "resolution": (resource or {}).get("resolution", ""),
              "subtitle": "中字" if (resource or {}).get("subtitle") else "",
              "source": sc.get("source", "")}
    for r in rules:
        val = fields.get(r["field"], "")
        ok = (r["value"].lower() in val.lower()) if r["operator"] == "contains" else (val.lower() == r["value"].lower())
        if ok:
            d = next((x for x in list_dirs() if x["id"] == r["dir_id"]), None)
            if d: return d, r
    return None, None

def do_download(sc, magnet, dir_id=None, resource=None):
    if dir_id:
        d = next((x for x in list_dirs() if x["id"] == int(dir_id)), None) or default_dir()
        rule = None
    else:
        d, rule = match_rule(sc, resource)
        d = d or default_dir()
    try:
        res = add_115_task(magnet, d["path_id"])
        status, msg = "ok", json.dumps(res, ensure_ascii=False)[:300]
    except Exception as e:
        status, msg = "error", str(e)
    c = db(); c.execute("INSERT INTO tasks(created,title,magnet,dir_name,status,message) VALUES(?,?,?,?,?,?)",
                        (int(time.time()), sc.get("title", ""), magnet, d["name"], status, msg)); c.commit(); c.close()
    return {"status": status, "message": msg, "dir": d["name"],
            "rule": rule["name"] if rule else None, "title": sc.get("title", "")}

# ---------- frontend ----------
HTML = r"""<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>TPS</title><link rel="icon" href="/logo.png">
<style>
*{box-sizing:border-box}body{margin:0;background:#14161a;color:#e8eaf0;font-family:-apple-system,"PingFang SC","Microsoft YaHei",sans-serif}
header{position:sticky;top:0;background:#1c1f26;border-bottom:1px solid #2c3038;padding:10px 16px;display:flex;gap:10px;align-items:center;z-index:5;flex-wrap:wrap}
.logo{font-weight:800;font-size:20px;color:#ff5c7a}.logo span{color:#e8eaf0}
input,select,textarea{background:#262a33;border:1px solid #3a3f4b;color:#e8eaf0;border-radius:8px;padding:8px 10px}
button{background:#ff5c7a;color:#fff;border:0;border-radius:8px;padding:8px 14px;cursor:pointer}
button.ghost{background:#2c3038}button:disabled{opacity:.5}
#q{flex:1;min-width:180px}
main{padding:16px;max-width:1500px;margin:auto}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(240px,1fr));gap:14px}
.card{background:#1c1f26;border:1px solid #2c3038;border-radius:12px;overflow:hidden;cursor:pointer;position:relative}
.card img{width:100%;aspect-ratio:16/10;object-fit:cover;background:#262a33;display:block}
.card .b{padding:10px}.card h3{margin:0 0 6px;font-size:14px;line-height:1.35;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.meta{color:#9aa3b2;font-size:12px}.tags{margin-top:6px}.tag{display:inline-block;background:#262a33;border-radius:20px;padding:2px 8px;font-size:11px;margin:2px 2px 0 0;color:#c6ccd8}
.pick{position:absolute;top:8px;left:8px;width:20px;height:20px;accent-color:#ff5c7a;z-index:2}
.bar{display:flex;gap:10px;align-items:center;margin:0 0 14px;flex-wrap:wrap}
.modal{position:fixed;inset:0;background:rgba(0,0,0,.7);display:none;z-index:10;overflow:auto}
.modal.open{display:block}.sheet{background:#1c1f26;max-width:900px;margin:30px auto;border-radius:14px;padding:20px}
.sheet img.hero{width:100%;max-height:420px;object-fit:cover;border-radius:10px}
.res{border:1px solid #2c3038;border-radius:10px;padding:10px;margin:8px 0;display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.badge{background:#ff5c7a;border-radius:6px;padding:2px 7px;font-size:12px}.badge.sub{background:#2e9e6b}.badge.src{background:#3a3f4b}
small{color:#9aa3b2}.row{display:flex;gap:8px;flex-wrap:wrap;align-items:center;margin:8px 0}
label{font-size:13px;color:#c6ccd8}textarea{width:100%}h2{margin:18px 0 8px}
#toast{position:fixed;bottom:20px;left:50%;transform:translateX(-50%);background:#262a33;border:1px solid #3a3f4b;padding:10px 18px;border-radius:10px;display:none;z-index:20;max-width:90vw}
</style></head><body>
<header><img src="/logo.png" alt="TPS" style="width:38px;height:38px;border-radius:9px"><div class="logo">TPS</div>
<select id="source"><option value="tpdb">ThePornDB</option><option value="stash">StashDB</option><option value="all">合并</option></select>
<input id="q" placeholder="搜索标题 / 演员 / 片商 / 番号…">
<button onclick="load(1)">搜索</button><button class="ghost" onclick="openSettings()">设置</button></header>
<main>
<div class="bar"><label><input type="checkbox" id="all" onchange="toggleAll(this)"> 全选本页</label>
<span id="selinfo">已选 0</span>
<select id="batchdir"><option value="">批量目录：按规则/默认</option></select>
<button onclick="batchDownload()">批量离线到 115（每部取最佳资源）</button>
<span style="flex:1"></span><button class="ghost" onclick="load(page-1)" id="prev">上一页</button>
<span id="pageinfo"></span><button class="ghost" onclick="load(page+1)" id="next">下一页</button></div>
<div id="err" style="color:#ffb3c0;margin-bottom:10px"></div>
<div class="grid" id="grid"></div>
</main>
<div class="modal" id="detail"><div class="sheet" id="detailbody"></div></div>
<div class="modal" id="settings"><div class="sheet" id="settingsbody"></div></div>
<div id="toast"></div>
<script>
let page=1,lastPage=1,scenes=[],dirs=[],cur=null,curRes=[];
const $=id=>document.getElementById(id);
const esc=s=>String(s??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
function toast(m){const t=$('toast');t.textContent=m;t.style.display='block';setTimeout(()=>t.style.display='none',4500)}
async function api(url,opt){const r=await fetch(url,opt);const d=await r.json().catch(()=>({}));if(r.status===401){location.reload();throw new Error('未登录，请刷新重新登录')}if(!r.ok)throw new Error(d.error||r.status);return d}
async function loadDirs(){dirs=await api('/api/dirs');$('batchdir').innerHTML='<option value="">批量目录：按规则/默认</option>'+dirs.map(d=>`<option value="${d.id}">${esc(d.name)}${d.is_default?'（默认）':''}</option>`).join('')}
async function load(p){if(p<1||p>lastPage&&p>1)return;page=p;$('err').textContent='加载中…';
 try{const d=await api(`/api/scenes?source=${$('source').value}&q=${encodeURIComponent($('q').value)}&page=${page}`);
 scenes=d.items;lastPage=d.last_page;$('err').textContent=d.errors?d.errors.join('；'):'';
 $('pageinfo').textContent=`第 ${page} / ${lastPage} 页`+(d.total?` · 共 ${d.total}`:'');
 $('grid').innerHTML=scenes.map((s,i)=>`<div class="card" onclick="openDetail(${i})">
  <input class="pick" type="checkbox" data-i="${i}" onclick="event.stopPropagation();selInfo()">
  ${s.poster?`<img loading="lazy" src="${esc(s.poster)}">`:'<img>'}
  <div class="b"><h3>${esc(s.title)}</h3><div class="meta">${esc(s.site)} · ${esc(s.date)} · ${s.source==='tpdb'?'TPDB':'Stash'}</div>
  <div class="meta">${esc((s.performers||[]).slice(0,3).join(', '))}</div>
  <div class="tags">${(s.tags||[]).slice(0,4).map(t=>`<span class="tag">${esc(t)}</span>`).join('')}</div></div></div>`).join('')||'没有结果';
 selInfo();}catch(e){$('err').textContent=e.message}}
function toggleAll(c){document.querySelectorAll('.pick').forEach(x=>x.checked=c.checked);selInfo()}
function selInfo(){$('selinfo').textContent='已选 '+document.querySelectorAll('.pick:checked').length}
async function openDetail(i){cur=scenes[i];$('detail').classList.add('open');
 $('detailbody').innerHTML=`<button class="ghost" onclick="closeM('detail')">关闭</button>
 ${cur.poster?`<img class="hero" src="${esc(cur.poster)}">`:''}<h2>${esc(cur.title)}</h2>
 <div class="meta">${esc(cur.site)} · ${esc(cur.date)} · ${cur.duration?Math.round(cur.duration/60)+' 分钟':''}</div>
 <p>${esc(cur.performers.join(', '))}</p><div class="tags">${cur.tags.map(t=>`<span class="tag">${esc(t)}</span>`).join('')}</div>
 <p><small>${esc((cur.description||'').slice(0,600))}</small></p>
 <h2>磁力资源 <small>（AvGood / JavDB，按 4K中字＞4K＞1080中字＞1080＞720 排序）</small></h2>
 <div class="row"><select id="dldir"><option value="">下载目录：按规则/默认</option>${dirs.map(d=>`<option value="${d.id}">${esc(d.name)}</option>`).join('')}</select>
 <button class="ghost" onclick="loadRes(true)">重新搜索资源</button></div><div id="res">搜索中…</div>`;
 loadRes(false)}
async function loadRes(force){try{const d=await api(`/api/resources?source=${cur.source}&id=${encodeURIComponent(cur.id)}&force=${force?1:0}`);
 curRes=d.items;$('res').innerHTML=`<small>搜索番号：${esc(d.codes.join(' / '))}${d.cached?'（缓存）':''}</small>`+
 (d.errors.length?`<div style="color:#ffb3c0"><small>${esc(d.errors.join('；'))}</small></div>`:'')+
 (d.items.map((r,i)=>`<div class="res"><span class="badge">${esc(r.resolution)}</span>${r.subtitle?'<span class="badge sub">中字</span>':''}
  <span class="badge src">${esc(r.source)}</span><span style="flex:1;min-width:200px">${esc(r.name)}<br><small>${r.size_bytes?(r.size_bytes/1073741824).toFixed(2)+' GB':''}</small></span>
  <button class="ghost" onclick="navigator.clipboard.writeText(curRes[${i}].magnet);toast('磁力已复制')">复制磁力</button>
  <button onclick="downloadOne(${i})">离线到 115</button></div>`).join('')||'<p>没找到资源，可换番号手动搜或稍后重试。</p>');
 }catch(e){$('res').textContent=e.message}}
async function downloadOne(i){toast('正在添加 115 离线任务…');
 try{const d=await api('/api/download',{method:'POST',headers:{'Content-Type':'application/json'},
 body:JSON.stringify({scene:cur,magnet:curRes[i].magnet,resource:curRes[i],dir_id:$('dldir').value||null})});
 toast(d.status==='ok'?`已添加 → ${d.dir}${d.rule?'（规则：'+d.rule+'）':''}`:'失败：'+d.message)}catch(e){toast(e.message)}}
async function batchDownload(){const idx=[...document.querySelectorAll('.pick:checked')].map(x=>+x.dataset.i);
 if(!idx.length)return toast('先勾选影片');toast(`批量处理 ${idx.length} 部，逐部找最佳资源…`);
 try{const d=await api('/api/download/batch',{method:'POST',headers:{'Content-Type':'application/json'},
 body:JSON.stringify({items:idx.map(i=>scenes[i]),dir_id:$('batchdir').value||null})});
 toast(d.results.map(r=>`${r.status==='ok'?'✓':'✗'} ${r.title} → ${r.dir||''} ${r.status==='ok'?'':r.message}`).join('\n'))}catch(e){toast(e.message)}}
function closeM(id){$(id).classList.remove('open')}
document.querySelectorAll('.modal').forEach(m=>m.onclick=e=>{if(e.target===m)m.classList.remove('open')});
$('q').addEventListener('keydown',e=>{if(e.key==='Enter')load(1)});
$('source').onchange=()=>load(1);
async function openSettings(){$('settings').classList.add('open');$('settingsbody').innerHTML='加载中…';
 let s,rules;try{s=await api('/api/settings');rules=await api('/api/rules');await loadDirs()}catch(e){$('settingsbody').innerHTML=`<button class="ghost" onclick="closeM('settings')">关闭</button><p style="color:#ffb3c0">设置加载失败：${esc(e.message)}</p><p><small>请刷新页面重新登录后再试；仍失败请看容器日志。</small></p>`;return}
 $('settingsbody').innerHTML=`<button class="ghost" onclick="closeM('settings')">关闭</button><h2>数据源</h2>
 <label>ThePornDB API Key ${s.tpdb_key_set?'（已设置）':''}</label><input id="tpdb_key" style="width:100%" placeholder="留空不改">
 <label>StashDB API Key ${s.stashdb_key_set?'（已设置）':''}</label><input id="stashdb_key" style="width:100%" placeholder="留空不改">
 <label>JavDB 镜像地址</label><input id="javdb_base" style="width:100%" value="${esc(s.javdb_base)}">
 <label>AvGood 地址</label><input id="avgood_base" style="width:100%" value="${esc(s.avgood_base)}">
 <h2>115 登录</h2><p><small>当前：${s.cookie115_set?'已登录（UID '+esc(s.uid115)+'）':'未登录'}。Cookie 只存在本容器 /data。</small></p>
 <textarea id="cookie115" rows="2" placeholder="粘贴 115 Cookie（UID=...; CID=...; SEID=...; KID=...），留空不改"></textarea>
 <div class="row"><label>扫码终端</label><select id="qrapp"><option value="web">网页端</option><option value="android">安卓</option>
 <option value="ios">iOS</option><option value="ipad">iPad</option><option value="tv">电视</option>
 <option value="os_windows">Windows（可能已下架）</option><option value="os_mac">Mac（可能已下架）</option></select>
 <button onclick="qrLogin()">扫码登录</button><span id="qrbox"></span></div>
 <button onclick="saveSettings()">保存设置</button>
 <h2>下载目录（可多个）</h2><div id="dirlist">${dirs.map(d=>`<div class="res"><span style="flex:1">${esc(d.name)} <small>${esc(d.path_name)} · id=${esc(d.path_id)}${d.is_default?' · 默认':''}</small></span>
 <button class="ghost" onclick="setDefault(${d.id})">设默认</button><button class="ghost" onclick="delDir(${d.id})">删除</button></div>`).join('')||'<small>暂无目录，默认下到 115 根目录。先登录 115 再浏览添加。</small>'}</div>
 <div class="row"><button class="ghost" onclick="browse115('0','/')">浏览 115 文件夹添加目录</button><span id="folders"></span></div>
 <div class="row"><input id="dirname" placeholder="目录名（如 欧美4K）"><input id="dirpathid" placeholder="115 文件夹 id（wp_path_id）">
 <input id="dirpathname" placeholder="路径名（备注）"><button onclick="addDir()">手动添加</button></div>
 <h2>自定义规则（按优先级从小到大，命中即用该目录）</h2>
 <div>${rules.map(r=>`<div class="res"><span style="flex:1">[${r.priority}] ${esc(r.name)}：${esc(r.field)} ${r.operator==='contains'?'包含':'等于'} “${esc(r.value)}” → ${esc((dirs.find(d=>d.id===r.dir_id)||{}).name||r.dir_id)}</span>
 <button class="ghost" onclick="delRule(${r.id})">删除</button></div>`).join('')||'<small>暂无规则。例：site 包含 Brazzers → 欧美目录；resolution 等于 4K → 4K目录；subtitle 包含 中字 → 中字目录；tag 包含 MILF → …</small>'}</div>
 <div class="row"><input id="rulename" placeholder="规则名"><select id="rulefield">
 <option value="site">片商 site</option><option value="title">标题</option><option value="code">番号</option>
 <option value="tag">标签</option><option value="performer">演员</option><option value="resolution">分辨率(4K/1080p/720p)</option>
 <option value="subtitle">中字</option><option value="source">来源(tpdb/stash)</option></select>
 <select id="ruleop"><option value="contains">包含</option><option value="equals">等于</option></select>
 <input id="rulevalue" placeholder="值"><select id="ruledir">${dirs.map(d=>`<option value="${d.id}">${esc(d.name)}</option>`).join('')}</select>
 <input id="ruleprio" type="number" value="100" style="width:80px"><button onclick="addRule()">添加规则</button></div>`}
async function saveSettings(){await api('/api/settings',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({
 tpdb_key:$('tpdb_key').value,stashdb_key:$('stashdb_key').value,cookie115:$('cookie115').value,
 javdb_base:$('javdb_base').value,avgood_base:$('avgood_base').value})});toast('已保存');load(1)}
async function qrLogin(){const app=$('qrapp').value;const d=await api('/api/115/qr/start',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({app})});
 $('qrbox').innerHTML=`<img src="${d.image}" style="width:180px;background:#fff;padding:6px;border-radius:8px"><br><small>用 115 App 扫码确认（${app} 端）…</small>`;
 const timer=setInterval(async()=>{try{const s=await api(`/api/115/qr/status?uid=${d.uid}&time=${d.time}&sign=${encodeURIComponent(d.sign)}`);
 if(s.status===2){clearInterval(timer);const f=await api('/api/115/qr/finish',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({uid:d.uid,app})});
 toast('115 登录成功 '+(f.user_name||f.uid));openSettings()}
 else if(s.status===-2){clearInterval(timer);toast('二维码已取消/失效，请重试')}}catch(e){}},2500)}
async function browse115(cid,path){try{const fs=await api('/api/115/folders?cid='+cid);
 $('folders').innerHTML=`<div><small>当前 ${esc(path)}</small></div>`+fs.map(f=>`<div class="row"><span style="flex:1">📁 ${esc(f.name)}</span>
 <button class="ghost" onclick="browse115('${f.id}','${esc(path+f.name+'/')}')">进入</button>
 <button onclick="addDirPreset('${esc(f.name)}','${f.id}','${esc(path+f.name)}')">添加为下载目录</button></div>`).join('')||'<small>无子文件夹</small>'}
 catch(e){toast(e.message)}}
async function addDirPreset(n,id,p){await api('/api/dirs',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:n,path_id:id,path_name:p})});toast('目录已添加');openSettings()}
async function addDir(){await addDirPreset($('dirname').value,$('dirpathid').value,$('dirpathname').value)}
async function delDir(id){await api('/api/dirs?id='+id,{method:'DELETE'});openSettings()}
async function setDefault(id){await api('/api/dirs/default',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({id})});openSettings()}
async function addRule(){await api('/api/rules',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({
 name:$('rulename').value,field:$('rulefield').value,operator:$('ruleop').value,value:$('rulevalue').value,
 dir_id:+$('ruledir').value,priority:+$('ruleprio').value})});openSettings()}
async function delRule(id){await api('/api/rules?id='+id,{method:'DELETE'});openSettings()}
loadDirs().catch(e=>{$('err').textContent='目录加载失败：'+e.message}).finally(()=>load(1));
</script></body></html>"""

LOGIN = """<!DOCTYPE html><html lang="zh-CN"><meta charset="utf-8"><title>TPS 登录</title>
<body style="background:#14161a;color:#eee;font-family:sans-serif;display:grid;place-items:center;height:100vh">
<form method="post" action="/login"><h2>TPS</h2>
<input type="password" name="password" placeholder="访问密码" style="padding:10px;border-radius:8px">
<button style="padding:10px 18px;border-radius:8px">登录</button></form></body></html>"""

# ---------- server ----------
def session_token():
    return hmac.new(APP_PASSWORD.encode(), b"tps", hashlib.sha256).hexdigest()

class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def send_json(self, obj, code=200):
        b = json.dumps(obj, ensure_ascii=False).encode()
        self.send_response(code); self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def authed(self):
        if not APP_PASSWORD: return True
        c = SimpleCookie(self.headers.get("Cookie", ""))
        return "session" in c and hmac.compare_digest(c["session"].value, session_token())
    def body_json(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}") if n else {}
    def do_GET(self):
        u = urllib.parse.urlparse(self.path); q = urllib.parse.parse_qs(u.query)
        g = lambda k, d="": (q.get(k) or [d])[0]
        try:
            if u.path == "/healthz": return self.send_json({"ok": True})
            if u.path in ("/logo.png", "/favicon.ico"):
                p = os.path.join(os.path.dirname(os.path.abspath(__file__)), "assets", "logo.png")
                b = open(p, "rb").read()
                self.send_response(200); self.send_header("Content-Type", "image/png")
                self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b); return
            if not self.authed():
                if u.path.startswith("/api/"): return self.send_json({"error": "未登录"}, 401)
                b = LOGIN.encode(); self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8"); self.end_headers(); self.wfile.write(b); return
            if u.path == "/":
                b = HTML.encode(); self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b); return
            if u.path == "/api/scenes":
                source, query, page = g("source", "tpdb"), g("q"), max(1, int(g("page", "1")))
                if source == "all":
                    items, errors, last = [], [], 1
                    for fn in (tpdb_scenes, stash_scenes):
                        try:
                            it, lp, _ = fn(query, page); items += it; last = max(last, lp)
                        except Exception as e: errors.append(str(e))
                    items.sort(key=lambda x: x.get("date") or "", reverse=True)
                    return self.send_json({"items": items, "last_page": last, "errors": errors})
                fn = stash_scenes if source == "stash" else tpdb_scenes
                items, last, total = fn(query, page)
                return self.send_json({"items": items, "last_page": last, "total": total})
            if u.path == "/api/resources":
                sc = scene_detail(g("source", "tpdb"), g("id"))
                return self.send_json(fetch_resources(sc, force=g("force") == "1"))
            if u.path == "/api/settings":
                return self.send_json({
                    "tpdb_key_set": bool(get_setting("tpdb_key", "TPDB_API_KEY")),
                    "stashdb_key_set": bool(get_setting("stashdb_key", "STASHDB_API_KEY")),
                    "cookie115_set": bool(cookie115()), "uid115": uid115(cookie115()),
                    "javdb_base": get_setting("javdb_base", "JAVDB_BASE") or "https://javdb.com",
                    "avgood_base": get_setting("avgood_base", "AVGOOD_BASE") or "https://avgood.com"})
            if u.path == "/api/dirs": return self.send_json(list_dirs())
            if u.path == "/api/rules":
                c = db(); rows = [dict(r) for r in c.execute("SELECT * FROM rules ORDER BY priority,id")]; c.close()
                return self.send_json(rows)
            if u.path == "/api/115/folders": return self.send_json(list_115_folders(g("cid", "0")))
            if u.path == "/api/115/qr/image":
                img = http("https://qrcodeapi.115.com/api/1.0/web/1.0/qrcode?qrfrom=1&client=0&uid="
                           + urllib.parse.quote(g("uid")), raw=True)
                self.send_response(200); self.send_header("Content-Type", "image/png")
                self.send_header("Content-Length", str(len(img))); self.end_headers(); self.wfile.write(img); return
            if u.path == "/api/115/qr/status":
                return self.send_json({"status": qr_status(g("uid"), g("time"), g("sign"))})
            if u.path == "/api/tasks":
                c = db(); rows = [dict(r) for r in c.execute("SELECT * FROM tasks ORDER BY id DESC LIMIT 100")]; c.close()
                return self.send_json(rows)
            return self.send_json({"error": "not found"}, 404)
        except Exception as e:
            return self.send_json({"error": str(e)}, 400)
    def do_POST(self):
        u = urllib.parse.urlparse(self.path)
        try:
            if u.path == "/login":
                n = int(self.headers.get("Content-Length") or 0)
                form = urllib.parse.parse_qs(self.rfile.read(n).decode())
                if APP_PASSWORD and hmac.compare_digest((form.get("password") or [""])[0], APP_PASSWORD):
                    self.send_response(302); self.send_header("Location", "/")
                    self.send_header("Set-Cookie", f"session={session_token()}; Path=/; HttpOnly; SameSite=Lax")
                    self.end_headers(); return
                self.send_response(401); self.end_headers(); self.wfile.write("密码错误".encode()); return
            if not self.authed(): return self.send_json({"error": "未登录"}, 401)
            d = self.body_json()
            if u.path == "/api/settings":
                for k in ("tpdb_key", "stashdb_key", "cookie115"):
                    if d.get(k): set_setting(k, d[k].strip())
                for k in ("javdb_base", "avgood_base"):
                    if d.get(k): set_setting(k, d[k].strip().rstrip("/"))
                return self.send_json({"ok": True})
            if u.path == "/api/download":
                return self.send_json(do_download(d["scene"], d["magnet"], d.get("dir_id"), d.get("resource")))
            if u.path == "/api/download/batch":
                results = []
                for sc in d.get("items") or []:
                    try:
                        res = fetch_resources(sc)
                        if not res["items"]:
                            results.append({"status": "error", "title": sc.get("title", ""),
                                            "message": "未找到磁力资源 " + "；".join(res["errors"][:2]), "dir": ""})
                        else:
                            best = res["items"][0]
                            results.append(do_download(sc, best["magnet"], d.get("dir_id"), best))
                    except Exception as e:
                        results.append({"status": "error", "title": sc.get("title", ""), "message": str(e), "dir": ""})
                return self.send_json({"results": results})
            if u.path == "/api/dirs":
                if not d.get("name") or not str(d.get("path_id", "")).strip():
                    raise ValueError("目录名和文件夹 id 必填")
                c = db(); first = c.execute("SELECT COUNT(*) n FROM dirs").fetchone()["n"] == 0
                c.execute("INSERT INTO dirs(name,path_id,path_name,is_default) VALUES(?,?,?,?)",
                          (d["name"], str(d["path_id"]), d.get("path_name", ""), 1 if first else 0))
                c.commit(); c.close(); return self.send_json({"ok": True})
            if u.path == "/api/dirs/default":
                c = db(); c.execute("UPDATE dirs SET is_default=0")
                c.execute("UPDATE dirs SET is_default=1 WHERE id=?", (d["id"],)); c.commit(); c.close()
                return self.send_json({"ok": True})
            if u.path == "/api/rules":
                c = db(); c.execute("INSERT INTO rules(name,field,operator,value,dir_id,priority) VALUES(?,?,?,?,?,?)",
                                    (d.get("name", ""), d["field"], d.get("operator", "contains"),
                                     d.get("value", ""), d["dir_id"], int(d.get("priority", 100))))
                c.commit(); c.close(); return self.send_json({"ok": True})
            if u.path == "/api/115/qr/start": return self.send_json(qr_start(d.get("app", "web")))
            if u.path == "/api/115/qr/finish": return self.send_json(qr_finish(d["uid"], d.get("app", "web")))
            return self.send_json({"error": "not found"}, 404)
        except Exception as e:
            return self.send_json({"error": str(e)}, 400)
    def do_DELETE(self):
        u = urllib.parse.urlparse(self.path); q = urllib.parse.parse_qs(u.query)
        if not self.authed(): return self.send_json({"error": "未登录"}, 401)
        table = {"/api/dirs": "dirs", "/api/rules": "rules"}.get(u.path)
        if not table: return self.send_json({"error": "not found"}, 404)
        c = db(); c.execute(f"DELETE FROM {table} WHERE id=?", ((q.get("id") or ["0"])[0],)); c.commit(); c.close()
        return self.send_json({"ok": True})

if __name__ == "__main__":
    print(f"TPS listening on :{PORT}, data={DATA_DIR}", flush=True)
    ThreadingHTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
