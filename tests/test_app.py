import os, sys, tempfile, unittest
os.environ["DATA_DIR"] = tempfile.mkdtemp()
sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
import app

class TestCore(unittest.TestCase):
    def test_derive_western_code(self):
        sc = {"site": "Brazzers Exxtra", "site_short": "BrazzersExxtra",
              "date": "2021-02-01", "title": "X", "code": ""}
        self.assertIn("BrazzersExxtra.21.02.01", app.derive_codes(sc))

    def test_ranking_priority(self):
        items = [
            {"name": "a 720p", "context": "", "size_bytes": 9 << 30},
            {"name": "b 1080p", "context": "", "size_bytes": 9 << 30},
            {"name": "c 1080p 中字", "context": "", "size_bytes": 1 << 30},
            {"name": "d 2160p", "context": "", "size_bytes": 1 << 30},
            {"name": "e 4K 中文字幕", "context": "", "size_bytes": 1 << 30},
        ]
        items.sort(key=app.rank_resource)
        self.assertEqual([i["name"][0] for i in items], list("edcba"))

    def test_extract_magnets(self):
        h = "0123456789abcdef0123456789abcdef01234567"
        page = f'<a href="magnet:?xt=urn:btih:{h}&dn=Test.1080p">x</a> 2.5 GB'
        ms = app.extract_magnets(page, "javdb", "https://javdb.com/v/x")
        self.assertEqual(len(ms), 1)
        self.assertEqual(ms[0]["hash"], h)

    def test_rule_match(self):
        c = app.db()
        c.execute("INSERT INTO dirs(name,path_id,path_name,is_default) VALUES('欧美','111','/欧美',1)")
        c.execute("INSERT INTO dirs(name,path_id,path_name,is_default) VALUES('4K','222','/4K',0)")
        c.execute("INSERT INTO rules(name,field,operator,value,dir_id,priority) VALUES('4K规则','resolution','equals','4K',2,10)")
        c.commit(); c.close()
        sc = {"site": "Brazzers", "title": "T", "tags": [], "performers": [], "source": "tpdb", "code": "", "date": ""}
        d, r = app.match_rule(sc, {"resolution": "4K", "subtitle": False})
        self.assertEqual(d["path_id"], "222")
        d2, _ = app.match_rule(sc, {"resolution": "1080p", "subtitle": False})
        self.assertIsNone(d2)

if __name__ == "__main__":
    unittest.main()
