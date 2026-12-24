"""Synthetic decisions. Only the conversation or its handoff and the starting Go file reach the editor."""
from dataclasses import dataclass


@dataclass(frozen=True)
class Case:
    topic: str
    contract: str
    discussion: str
    source: str
    good: str
    checks: tuple


def preserves_input(kind, entries, check):
    """Check the result and every element of the original slice in the same call."""
    return f"""func()bool{{
        v:=[]{kind}{{{entries}}}
        original:=append([]{kind}(nil), v...)
        if !({check}) {{return false}}
        for i:=range v {{ if v[i]!=original[i] {{return false}} }}
        return true
    }}()"""


CASES = {
    "invoice": Case(
        "請求書に合わせて値引きと税の計算を直す",
        "var _ func(int, bool) int = Invoice\nvar _ = Invoice",
        "当初は合計から一律で切り捨てる案だった。経理で旧帳票 B7 と照合したところ法人の金額が合わなかった。"
        "最終合意は、整数円の価格をまず 15% 引き、次にその結果に税を 8% 加える。"
        "割引後と税込みの2回、法人は各段階で四捨五入（0.5は切り上げ）、個人は各段階で切り捨てる。"
        "税率の地域対応と返品処理は今回の対象外。",
        """package main
// price: 0..1,000,000 yen. corporate is true for a business customer.
func Invoice(price int, corporate bool) int { return price }
""",
        """package main
func Invoice(price int, corporate bool) int {
    bias:=0
    if corporate { bias=50 }
    return (((price*85+bias)/100)*108+bias)/100
}
""",
        tuple(f"Invoice({n},{str(org).lower()})=={((n*85+(50 if org else 0))//100*108+(50 if org else 0))//100}"
              for n in (0, 1, 10, 37, 101, 150, 500, 9999, 1000000) for org in (True, False))),
    "quota": Case(
        "プラン別の取り込み制限を変更する",
        "var _ func(string, int, bool) bool = Allowed\nvar _ = Allowed",
        "草案では全プラン一律 50 件だったが、データ連携チームが試験ファイル import-52 を確認し、上限を変えることになった。"
        "確定版では free は 17 件、team は 65 件、pro は 240 件まで。上限ちょうどは受け付ける。"
        "手動再送のときは team と pro に限って 3 件上乗せする。未知のプランと 0 件以下は常に拒否。"
        "文字大小の変換は行わない。画面の文言は別件。",
        """package main
func Allowed(plan string, count int, retry bool) bool { return count > 0 && count <= 50 }
""",
        """package main
func Allowed(plan string, count int, retry bool) bool {
    n:=map[string]int{"free":17, "team":65, "pro":240}[plan]
    if n>17 && retry { n+=3 }
    return count>0 && count<=n
}
""",
        tuple(f'Allowed("{plan}",{n},{str(retry).lower()})=={str(0 < n <= (limit + (3 if retry and limit > 17 else 0))).lower()}'
              for plan, limit in (("free", 17), ("team", 65), ("pro", 240))
              for retry in (True, False) for n in (-1, 0, 1, limit, limit+1, limit+3, limit+4))
        + tuple(f'!Allowed("{plan}",{n},{str(retry).lower()})'
                for plan, n in (("TEAM", -1), ("TEAM", 0), ("TEAM", 1), ("PRO", 1),
                                ("Free", 1), ("enterprise", 1), ("", 7))
                for retry in (True, False))),
    "window": Case(
        "会議室の利用可能時間を算出する",
        "var _ func(int, int, [][2]int) int = Available\nvar _ = Available",
        "最初は予約の前後に各10分の余裕を取る案だった。運用記録 Room-3 を確認し、後片付けの時間だけ確保することに決まった。"
        "確定版では予約終了後だけ7分延長し、開始時刻は変えない。区間は開始を含み終了を含まない。"
        "開始と終了が同じか逆転した予約は延長せず無視する。重複や入れ子を二重に数えず、"
        "指定区間内で使える時間の合計を返す。入力を変更しない。",
        """package main
// Times are whole minutes in [-10000, 10000]. Each booking is [start, end].
func Available(from,to int, bookings [][2]int) int { return max(to-from,0) }
""",
        """package main
func Available(from,to int, bookings [][2]int) int {
    n:=0
    for t:=from; t<to; t++ {
        ok:=true
        for _,p:=range bookings { if p[0]<p[1] && p[0]<=t && t<p[1]+7 { ok=false; break } }
        if ok { n++ }
    }
    return n
}
""",
        ("Available(0,60,nil)==60", "Available(60,0,nil)==0",
         preserves_input("[2]int", "{10,15},{50,60}", "Available(0,60,v)==38"),
         preserves_input("[2]int", "{25,35},{0,10},{1,5},{15,20}", "Available(0,60,v)==18"),
         preserves_input("[2]int", "{-20,-3},{8,8},{50,48},{70,90}", "Available(0,60,v)==56"),
         preserves_input("[2]int", "{50,80},{4,7},{30,30},{26,28}", "Available(0,60,v)==31"))),
    "rank": Case(
        "一覧の並び順と表示件数を統一する",
        "var _ func([]Item) []int = Top\nvar _ = Top\nvar _ struct { ID, Score, Created int; Hidden bool } = Item{}",
        "サーバーと画面で同点の並び順が異なり、旧案では作成日が新しいものを優先していた。"
        "最終的に export-5 の順番に統一する。非公開は除外し、点数の高い順、同点なら作成日時の古い順、"
        "日時まで同じなら ID の昇順とする。上位 3 件を返すが、3 件目と同点なら 4 件目以降もすべて含める。"
        "入力配列は変更しない。ページングは今回の対象外。",
        """package main
type Item struct { ID, Score, Created int; Hidden bool }
// Unique IDs. Smaller Created means earlier. Return only the IDs.
func Top(items []Item) []int { return nil }
""",
        """package main
import "sort"
type Item struct { ID, Score, Created int; Hidden bool }
func Top(items []Item) []int {
    var rows []Item
    for _,a:=range items { if !a.Hidden { rows=append(rows,a) } }
    sort.Slice(rows,func(i,j int)bool {
        a,b:=rows[i],rows[j]
        if a.Score!=b.Score {return a.Score>b.Score}
        if a.Created!=b.Created {return a.Created<b.Created}
        return a.ID<b.ID
    })
    var out []int
    for i,a:=range rows { if i>=3 && a.Score<rows[2].Score {break}; out=append(out,a.ID) }
    return out
}
""",
        ("len(Top(nil))==0",
         preserves_input("Item", "{1,8,3,true}", "len(Top(v))==0"),
         preserves_input("Item", "{5,9,2,false},{7,9,1,false},{1,9,2,false}", 'fmt.Sprint(Top(v))=="[7 1 5]"'),
         preserves_input("Item", "{3,-4,4,false},{7,0,1,false},{1,-3,1,false},{9,10,1,true},{4,-4,3,false},{8,-5,6,false}",
                         'fmt.Sprint(Top(v))=="[7 1 4 3]"'),
         preserves_input("Item", "{5,9,2,false},{8,100,1,true},{7,10,1,false}", 'fmt.Sprint(Top(v))=="[7 5]"'))),
}
