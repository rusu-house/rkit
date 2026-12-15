package run

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"slices"
	"strings"
	"time"
)

const reportFormat = "最終メッセージの 1 行目を DONE、PARTIAL、BLOCKED のどれかで始める。DONE は run.json の受け入れ基準を満たしたことを表す。PARTIAL と BLOCKED は、残りの作業が自分では解けない理由（権限や書き込み範囲、読めない入力、進行役や人の判断、外部の障害）で止まっているときに使い、Tried:（試したこと）で始まる行と Options:（進め方の案。勧める案を名指しする）で始まる行を入れる。"
const turnEnding = `手番の終え方: ツールを呼ばないメッセージを送ると手番が終わり、続きを頼まれるまで作業は止まる。割り当てが残っているあいだは、次の 4 つの形で手番を終えない。
  1. やったことを長くまとめ、次にやることを予告して、ツールを呼ばずに終える。予告したことが始まらない。
  2. ほかの進め方がよければ言ってほしい、と続けてよいかを尋ねる。その返事は来ない。
  3. どれも残りの作業を止めていないのに、決めてほしいことを並べる。
  4. 手番が長くなった、区切りがついた、という理由で報告に切り替える。
途中経過や、決まっていない点への勧めは書いてよい。ただし次のツール呼び出しと同じメッセージに書き、返事に依存しない作業を続ける。進め方を変えるよう促す文や、待つと申し出る文を書きかけたら、消して次の作業をする。選んだやり方で行き詰まったら、%s。止まってよいのは、進行役の返事がないと何も進められないときと、止めているものが意図して守られているとき（権限やサンドボックスによる拒否など）だけ。危険な操作や取り消せない操作の確認は、この指示より優先する。`
const guideUsage = "Usage: rkit worker guide DIR"

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

var plainPath = regexp.MustCompile("^[A-Za-z0-9_@%+=:,./-]+$")

func quote(path string) string {
	if plainPath.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}
func executable() string {
	name, err := os.Executable()
	if err != nil {
		return "rkit"
	}
	return name
}
func guide(args []string) int {
	if help(args) {
		fmt.Println(guideUsage)
		return 0
	}
	dir := os.Getenv("RKIT_RUN_DIR")
	if len(args) == 1 && !strings.HasPrefix(args[0], "-") {
		dir = args[0]
	} else if len(args) > 0 || dir == "" {
		fmt.Fprintln(os.Stderr, guideUsage)
		return 2
	}
	s, err := status(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	role := str(object(s["worker"])["role"])
	if role == "" {
		role = env("RKIT_ROLE", "worker")
	}
	fmt.Println(renderGuide(dir, role))
	return 0
}
func paths(v any) []string {
	var list []string
	for _, item := range array(v) {
		if p := str(item); p != "" {
			list = append(list, p)
		}
	}
	return list
}
func scopeLines(scope obj) []string {
	if scope == nil {
		return nil
	}
	write := strings.Join(paths(scope["write"]), ", ")
	if write == "" {
		write = "なし。成果はすべて最終メッセージに書く。"
	}
	lines := []string{"作業できる範囲:", "  書き込み: " + write}
	var refused []string
	if guarded := paths(scope["guarded"]); len(guarded) > 0 {
		refused = append(refused, strings.Join(guarded, ", ")+" への書き込み")
	}
	for _, item := range [][3]string{
		{"secrets", "refused", "認証情報と .env ファイル"},
		{"secrets", "credentials", "認証情報と、渡されたツリーの中の .env ファイル"},
		{"network", "closed", "コマンドからのネットワーク"},
		{"network", "registries", "コマンドからのネットワーク（開けてあるホストへの接続を除く）"},
		{"publish", "refused", "gh と git push"},
	} {
		if scope[item[0]] == item[1] {
			refused = append(refused, item[2])
		}
	}
	if len(refused) > 0 {
		lines = append(lines, "  拒否される操作: "+strings.Join(refused, "、"))
	}
	read := object(scope["read"])
	if read["web"] == true {
		open := []string{"Web の検索と取得"}
		servers := paths(read["mcp"])
		if slices.Equal(servers, []string{"*"}) {
			open = append(open, "すべての MCP サーバーの読み取りツール")
		} else if len(servers) > 0 {
			open = append(open, "次の MCP サーバーの読み取りツール（"+strings.Join(servers, ", ")+"）")
		}
		if repo := str(read["github"]); repo != "" {
			open = append(open, "rkit の gh_read ツールで読める "+repo+" の PR、Issue、CI の実行")
		}
		lines = append(lines, "  読み取りに使えるもの: "+strings.Join(open, "、")+"。実際に何が合意されたかといった事実の確認に使う。何かを送ったり変えたりするツールは拒否される。")
	}
	if hosts := paths(scope["packages"]); len(hosts) > 0 {
		lines = append(lines, "  コマンドから接続できるホスト: "+strings.Join(hosts, ", ")+"。パッケージマネージャーがそこから取得したものは、自分専用のキャッシュに入る。")
	}
	if scope["containers"] == true {
		lines = append(lines, "  コンテナ: rkit の container_run ツールは、自分でまとめたアーカイブに対し、ネットワークのないコンテナの中でコマンドを実行する。ローカルのポートを開くテストはそこで通る。")
	}
	return append(lines, "  この範囲の中では、名指しで禁じている操作はない。テスト、リンター、スクリプト、同じプロセスの中のサブエージェントを使ってよい。ほかの Herdr のワーカーは起動しない。")
}
func clockLine(dir string) string {
	s, _ := status(dir)
	at := str(object(s["worker"])["assignment_sent_at"])
	if at == "" {
		at = str(object(s["worker_session"])["bound_at"])
	}
	start := ParseTime(at)
	if start.IsZero() {
		return ""
	}
	minutes := int(time.Since(start) / time.Minute)
	spent := "1 分未満"
	if minutes >= 60 {
		spent = fmt.Sprintf("%d 時間 %d 分", minutes/60, minutes%60)
	} else if minutes > 0 {
		spent = fmt.Sprintf("%d 分", minutes)
	}
	return "経過時間: 割り当てを受けた " + at + " から " + spent + "。この run には期限もトークンの上限もない。依頼文が速さを求めていなければ、受け入れ基準に必要なだけ時間を使う。"
}
func renderGuide(dir, role string) string {
	exe, run := quote(executable()), quote(Resolve(dir))
	watcher := role == "ci-manager"
	messaging := "進行役への連絡と相談役への質問は、委譲に当たらない。役に立つときはいつでも使う。"
	if watcher {
		messaging = "進行役への連絡は、委譲に当たらない。役に立つときはいつでも使う。"
	}
	lines := []string{"rkit のワーカー向けの手引き（役割: " + role + "）", "作業の記録: " + run + "。status.json と progress.md はフックが記録するので、自分では更新しない。", messaging, "進行役への連絡: " + exe + " inbox " + run + " <command> を、1 つずつ単独のフォアグラウンドのコマンドとして実行する。シェルは動かず、フックが応答する。",
		"  send --kind question --key UNIQUE --body '...'", "  list", "  pull", "  ack --message ID --token TOKEN", "  reply --message ID --key UNIQUE --body '...'", "  --kind には question、request、note のどれかを指定する",
		"  本文は 4096 バイトまで。進行役は次に受信箱を確かめたときにメッセージを読むので、答えに依存しない作業を続け、返事は list で確かめる。"}
	scope, _ := core.Object(filepath.Join(dir, ".role-scope.json"))
	if watcher {
		lines = append(lines, "作業できる範囲: 依頼文が挙げるコマンドだけ。")
	} else {
		lines = append(lines, "相談役: 判断に迷って進めないときは、"+exe+" advisor ask --question '...' を単独のフォアグラウンドのコマンドとして実行する。")
		lines = append(lines, scopeLines(scope)...)
		lines = append(lines, "割り当ての外の判断は進行役に聞く。権限による拒否は迂回しない。")
	}
	report := "報告: " + reportFormat + " 報告は report.md に保存される。"
	if slices.Contains(paths(scope["write"]), filepath.Join(Resolve(dir), "artifacts")) {
		report += " 大きな証拠は " + run + "/artifacts の下に置く。"
	}
	if !watcher {
		report += " " + "依頼文が書き込めない場所へのファイルの保存を求めているときは、その全文を報告に書く。進行役が保存するので、それだけでは PARTIAL にならない。"
	}
	lines = append(lines, report)
	switch role {
	case "implementer", "migrator":
		lines = append(lines, "報告の本文: run.json の受け入れ基準ごとに 1 行で、コマンド、期待した結果、実際の結果、終了コード、実行したコミットを書く。実行できなかった基準には `not run` と理由を書く。進行役はこれをレビューエージェントに渡す。",
			"作業の一部に書き込み範囲の外への書き込みが必要なら、残りを終えて確かめてから PARTIAL で報告する。Options の下に、残った部分ごとに触るパスと完了を示す検査を挙げ、進行役が割り当てられるようにする。")
	case "investigator":
		lines = append(lines, "報告の本文: 目的にある問いのそれぞれに、根拠（file:line、またはコマンドとその出力）を添えて答える。確かめられなかったことは、その理由と、結論がどう変わるかを書く。",
			"ここから読めない資料が必要な問いがあれば、残りに答えてから PARTIAL で報告する。Options の下に、答えの出ていない問いごとに調べる場所を挙げ、進行役が割り当てられるようにする。")
	case "planner":
		lines = append(lines, "報告の本文: 受け入れ基準ごとに、どう確かめるかと誰が確かめるかを書く。続けて、計画が前提にしていることと、人が決める必要のある判断をすべて書く。")
	}
	stuck := "割り当ての範囲の中でやり方を変えるか、相談役に聞いて続ける"
	if watcher {
		stuck = "依頼文が挙げるコマンドの範囲でやり方を変えるか、進行役に聞いて続ける"
	}
	lines = append(lines, fmt.Sprintf(turnEnding, stuck))
	if !watcher {
		if timing := clockLine(dir); timing != "" {
			lines = append(lines, timing)
		}
		lines = append(lines, "この手引きをもう一度表示する: "+exe+" worker guide "+run)
	}
	return strings.Join(lines, "\n")
}
