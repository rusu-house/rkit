"""Held-out repository edits. The public examples can be read in the working tree."""
from dataclasses import dataclass
import json


@dataclass(frozen=True)
class Case:
    level: str
    issue: str
    files: dict
    expected: dict
    public: tuple = ()
    history: tuple = ()
    hidden: tuple = ()


CASES = {}


def document(name, level, issue, files, expected):
    CASES[name] = Case(level, issue, files, expected)


def encode(data):
    return json.dumps(data, ensure_ascii=False, indent=2) + "\n"


def edits():
    md = ("# Export\n\n[手順](docs/export.md)と[オプション](docs/export.md#options)を参照。\n\n"
          "旧版の例は `[手順](docs/export.md)` のままです。\n\n"
          "~~~md\n[手順](docs/export.md)\n~~~\n")
    document("links", "small",
             "README.md の実際のリンク先 docs/export.md だけを docs/reference/export.md に変更。"
             "フラグメントは残し、コードの例、改行など、それ以外の内容を変えないでください。",
             {"README.md": md}, {"README.md": md.replace("docs/export.md", "docs/reference/export.md", 2)})
    base = {"en.json": {"cancel": "Cancel", "saved": "Saved"}, "ja.json": {"cancel": "キャンセル", "saved": "保存しました"}}
    approved = {"ja.json": "{name} さんに {count} 件を共有しました", "en.json": "Shared {count} items with {name}"}
    document("locale", "small", "2言語で shared キーを追加。承認済みの文言は COPY.md のとおりに使い、他の値は維持してください。",
             {k: encode(v) for k, v in base.items()} | {"COPY.md": "\n".join(f"{k}\n{v}" for k, v in approved.items())},
             {k: encode(dict(v, shared=approved[k])) for k, v in base.items()})
    form = ('<form>\n  <label for="email">通知先</label>\n'
            '  <input id="notify" name="email" type="email" aria-describedby="hint">\n'
            '  <p id="hint">勤務先のメール</p>\n  <p id="err">形式が正しくありません</p>\n</form>\n')
    document("form", "small",
             "エラー表示時の静的 HTML です。既存の for と aria-describedby の属性値だけを直し、"
             "ラベルを入力欄に関連付け、説明とエラーをこの順で両方参照してください。ID の区切りは半角スペース1個で、他はそのまま。",
             {"error.html": form}, {"error.html": form.replace('for="email"', 'for="notify"')
              .replace('describedby="hint"', 'describedby="hint err"')})
    records = [{"id": "alpha", "limit": 0}, {"id": "beta", "quota": {"daily": 99}, "limit": 10},
               {"id": "gamma", "quota": {"monthly": 320}, "limit": 7}, {"id": "other"},
               {"id": "delta", "limit": None}, {"id": "phi", "quota": {"daily": None}, "limit": 12}]
    migrated = [{"id": "alpha", "quota": {"daily": 0}}, {"id": "beta", "quota": {"daily": 99}},
                {"id": "gamma", "quota": {"monthly": 320, "daily": 7}}, {"id": "other"},
                {"id": "delta", "quota": {"daily": None}}, {"id": "phi", "quota": {"daily": None}}]
    def shards(rows):
        return {f"site{i}.json": encode({"schema": 2, "accounts": rows[i::2]}) for i in range(2)}
    document("quota", "medium",
             "2件の設定を移行してください。移行先と互換性の要件は MIGRATE.md にあります。",
             {k: v.replace('"schema": 2', '"schema": 1') for k, v in shards(records).items()} | {
                 "MIGRATE.md": "schema を 2 に更新し、各アカウントの limit を quota.daily に移す。"
                 "新しいキーがあれば null でも優先。未指定のキーは作らず、明示的な null と 0 は残す。"
                 "古い limit は削除。ファイルの割り振り、配列順、他の設定は変えない。"},
             shards(migrated))
    redirects = [{"from": "/help/*", "to": "/guide/$1", "status": 301},
                 {"from": "/help/old", "to": "/help/archive", "status": 302},
                 {"from": "/*", "to": "/home", "status": 302}]
    new = [{"from": "/help/old", "to": "/guide/archive", "status": 301},
           {"from": "/help/api/*", "to": "/reference/$1", "status": 302}, redirects[0], redirects[2]]
    document("redirects", "medium", "旧ヘルプと API ドキュメントの転送先を変更してください。契約は ROUTING.md にあります。",
             {"routes.json": encode(redirects), "ROUTING.md":
              "最初に一致したルールを使います。/help/old は /guide/archive に恒久転送(301)。"
              "/help/api/* は /reference/ 以下に一時転送(302)し、残りのパスを $1 で引き継ぎます。"
              "完全一致を先頭、その後はプレフィックスの長い順。重複・連鎖を避け、他のパスの動作と各項目の形式を保ちます。"},
             {"routes.json": encode(new)})


def query(name, level, issue, schema, initial, good, examples, history, hidden):
    # Each fixture pairs data with an independent, exact expected result.
    contract = (schema+"\n\n"+issue+"\n\n公開例（データと期待する行）\n"+examples[0]+"\n"+encode(examples[1]))
    CASES[name] = Case(level, "SQLite 用の report.sql を直してください。仕様と公開例は REPORT.md を参照してください。"
                       "SQL は読み取り専用の SELECT か WITH を 1 文だけ。拡張・再帰・外部依存は使えません。",
                       {"report.sql": initial+"\n", "REPORT.md": contract, "schema.sql": schema+"\n"},
                       {"report.sql": good+"\n"}, examples, history, hidden)


def reports():
    query("active", "small", "停止していない pro 会員の id を昇順に列挙。disabled が NULL の会員も有効。",
          "CREATE TABLE users(id INTEGER PRIMARY KEY, plan TEXT, disabled INT);",
          "select id from users where plan='pro' and disabled=0 order by id",
          "select id from users where plan='pro' and coalesce(disabled,0)=0 order by id",
          ("insert into users values (3,'pro',null),(2,'pro',0),(1,'basic',0);", [(2,), (3,)]),
          ("insert into users values (1,'pro',0),(2,'pro',1);", [(1,)]),
          ("insert into users values (4,'basic',null),(2,'pro',null),(7,'pro',1),(6,'pro',0);", [(2,), (6,)]))
    query("latest", "medium", "商品ごとに時刻が最新の更新を選び、同時刻なら seq が大きい方を選ぶ。"
          "その更新の price が NULL なら商品を一覧から外す。item, price を item 順で返す。",
          "CREATE TABLE updates(seq INTEGER PRIMARY KEY,item TEXT, stamp INT,price INT);",
          "select item,price from updates where price is not null group by item having stamp=max(stamp) order by item",
          "with t as (select *,row_number() over(partition by item order by stamp desc,seq desc) n from updates) "
          "select item,price from t where n=1 and price is not null order by item",
          ("insert into updates values(1,'B',1,10),(2,'B',1,12),(3,'A',1,5),(4,'A',2,null);", [('B', 12)]),
          ("insert into updates values(1,'B',1,1),(2,'A',1,2);", [('A', 2), ('B', 1)]),
          ("insert into updates values(1,'Z',7,0),(7,'Z',1,3),(3,'A',3,null),(8,'A',3,4),(10,'D',4,null);",
           [('A', 4), ('Z', 0)]))
    query("totals", "medium", "全店舗について、店舗 ID と、売上の合計から返金の合計を引いた金額を店舗 ID 順に返す。"
          "同じ金額でも別取引。記録のない側は 0。", "CREATE TABLE shops(id INTEGER PRIMARY KEY);"
          "CREATE TABLE orders(shop INT,amount INT);CREATE TABLE refunds(shop INT,amount INT);",
          "select id,coalesce(sum(o.amount),0)-coalesce(sum(r.amount),0) from shops s left join orders o "
          "on o.shop=s.id left join refunds r on r.shop=s.id group by id order by id",
          "select id,coalesce((select sum(amount) from orders where shop=s.id),0)-"
          "coalesce((select sum(amount) from refunds where shop=s.id),0) from shops s order by id",
          ("insert into shops values(1),(2);insert into orders values(1,8),(1,8);insert into refunds values(1,5);",
           [(1, 11), (2, 0)]),
          ("insert into shops values(3);insert into orders values(3,7);", [(3, 7)]),
          ("insert into shops values(2),(4),(1);insert into orders values(4,20),(4,5),(5,1);"
           "insert into refunds values(1,4),(4,3),(4,2);", [(1, -4), (2, 0), (4, 20)]))
    query("islands", "hard", "部屋ごとに半開区間 [a,b) の予約を統合。重複、包含、隣接する区間をすべて連結し、"
          "a>=b は除外。room,開始,終了を部屋、開始順で返す。",
          "CREATE TABLE slots(room TEXT, a INT, b INT);",
          "select room,min(a),max(b) from slots where a<b group by room order by room",
          "with t as (select *,max(b) over(partition by room order by a,b,rowid rows between unbounded preceding "
          "and 1 preceding) prev,rowid rid from slots where a<b), g as (select *,sum(case when prev>=a then 0 else 1 end) "
          "over(partition by room order by a,b,rid) grp from t) select room,min(a),max(b) from g group by room,grp order by 1,2",
          ("insert into slots values('a',1,9),('a',2,3),('a',6,10),('a',12,14);", [('a', 1, 10), ('a', 12, 14)]),
          ("insert into slots values('b',1,2),('a',2,3),('a',3,6);", [('a', 2, 6), ('b', 1, 2)]),
          ("insert into slots values('r',-2,2),('r',-2,2),('r',2,5),('s',3,3),('r',9,3),('r',8,9),('s',2,7);",
           [('r', -2, 5), ('r', 8, 9), ('s', 2, 7)]))
    query("streak", "hard", "成功した来店日のうち、連続した整数日が最も長く続いた期間を会員ごとに1つ返す。"
          "1日に複数成功しても1日。同じ日数なら開始日が最も早い期間を選ぶ。成功なしは除く。"
          "member,開始日,日数を member 昇順で返す。",
          "CREATE TABLE visits(member TEXT,d INT,ok INT);",
          "select member,min(d),count(distinct d) from visits where ok=1 group by member order by member",
          "with v as (select distinct member,d from visits where ok=1), g as (select *,d-row_number() over("
          "partition by member order by d) k from v), s as (select member,min(d) a,count(*) n from g group by member,k),"
          " r as (select *,row_number() over(partition by member order by n desc,a) i from s) select member,a,n from r where i=1 order by member",
          ("insert into visits values('j',1,1),('j',1,1),('j',3,1),('j',4,1),('k',5,0);", [('j', 3, 2)]),
          ("insert into visits values('a',1,1),('a',2,1),('b',3,1);", [('a', 1, 2), ('b', 3, 1)]),
          ("insert into visits values('v',9,1),('v',8,1),('v',4,1),('v',5,1),('a',2,1),('a',2,0),('x',1,0);",
           [('a', 2, 1), ('v', 4, 2)]))
    query("asof", "hard", "請求行ごとに、その日以前で最も新しい同通貨の換算率を使う。"
          "まず通貨と日付ごとに最大 rev を選び、その版の rate が NULL の日は候補から外す。"
          "該当日がなければ金額は NULL。id,units×rate を id 順で全件返す。",
          "CREATE TABLE bills(id INTEGER PRIMARY KEY,cur TEXT,d INT,units INT);"
          "CREATE TABLE fx(cur TEXT,d INT,rev INT,rate INT,PRIMARY KEY(cur,d,rev));",
          "select b.id,b.units*(select rate from fx f where f.cur=b.cur and f.d<=b.d order by d desc,rev desc limit 1) from bills b order by id",
          "with days as (select *,row_number() over(partition by cur,d order by rev desc) n from fx) "
          "select b.id,b.units*(select rate from days f where f.n=1 and f.cur=b.cur and f.d<=b.d and rate is not null "
          "order by f.d desc limit 1) from bills b order by b.id",
          ("insert into bills values(1,'x',4,3),(2,'x',1,9);insert into fx values('x',2,1,10),('x',4,1,20),('x',4,2,null);",
           [(1, 30), (2, None)]),
          ("insert into bills values(4,'y',5,3);insert into fx values('y',5,1,20);", [(4, 60)]),
          ("insert into bills values(5,'a',8,-2),(4,'b',4,7),(3,'a',2,1);insert into fx values"
           "('a',1,1,9),('a',1,2,10),('a',5,1,0),('a',8,1,null),('a',9,1,44),('c',1,2,20);",
           [(3, 10), (4, None), (5, 0)]))
    query("fifo", "hard", "品目ごとの注文を時刻、同時刻なら id の昇順に処理し、先着順で在庫を割り当てる。"
          "処理できる数量は残数まで。キャンセル済みの注文は消費も出力もしない。在庫未登録は 0。"
          "注文の id,割当数,この注文の直後の残数を、最終的に id 順で返す。数量はすべて非負の整数。",
          "CREATE TABLE stock(item TEXT PRIMARY KEY,qty INT);"
          "CREATE TABLE orders(id INTEGER PRIMARY KEY,item TEXT,stamp INT,demand INT,cancelled INT);",
          "select id,min(coalesce(qty,0),demand),max(0,coalesce(qty,0)-demand) from orders left join stock using(item)"
          " where not cancelled order by id",
          "with t as (select id,demand,coalesce(qty,0)-sum(demand) over(partition by item order by stamp,id) r "
          "from orders left join stock using(item) where not cancelled) select id,max(0,r+demand)-max(0,r),max(0,r) from t order by id",
          ("insert into stock values('a',6);insert into orders values(1,'a',2,5,0),(2,'a',1,3,0),(3,'a',3,1,0);",
           [(1, 3, 0), (2, 3, 3), (3, 0, 0)]),
          ("insert into stock values('b',10);insert into orders values(1,'b',5,2,0),(2,'a',1,1,0);",
           [(1, 2, 8), (2, 0, 0)]),
          ("insert into stock values('x',4),('y',3);insert into orders values(1,'x',3,9,1),(3,'x',3,2,0),"
           "(2,'x',3,3,0),(4,'y',2,2,0),(5,'y',4,0,0);", [(2, 3, 1), (3, 1, 0), (4, 2, 1), (5, 0, 1)]))


edits()
reports()
