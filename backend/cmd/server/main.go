// MAGIシステム バックエンドサーバー
// ユーザーの質問を3つのAIモデル（MELCHIOR / BALTHASAR / CASPER）に並列で投げ、
// 各モデルの賛否判定を集計して最終裁定（Judge）を返すHTTP APIサーバー。

// [Go] "package main" はこのファイルが実行可能プログラムのエントリーポイントであることを示す。
// Goのコードは必ずいずれかのパッケージに属し、"main" パッケージだけが `go run` / `go build` で
// 直接実行できるバイナリになる。ライブラリとして使うパッケージは "main" 以外の名前にする。
package main

// [Go] import はこのファイルで使う外部パッケージを宣言する。
// 丸括弧でまとめて書く「グループインポート」が慣用的なスタイル。
// 宣言したのに使っていないパッケージがあるとコンパイルエラーになる（未使用インポートの禁止）。
import (
	"bytes"         // HTTPリクエストのボディをバイト列として扱うため
	"context"       // タイムアウトやキャンセルを制御するコンテキスト機能
	"encoding/json" // Go構造体 ↔ JSON文字列の変換
	"fmt"           // 文字列フォーマット（Sprintf, Errorf など）
	"io"            // レスポンスボディの読み取り
	"log"           // サーバーログの出力
	"net/http"      // HTTPサーバー・クライアント機能
	"os"            // 環境変数の読み取り
	"strings"       // 文字列操作（TrimSpace, Contains など）
	"sync"          // goroutine間の同期（WaitGroup）
	"time"          // 時刻・タイムアウト計測
)

// ─────────────────────────────────────────────
// 設定・リクエスト・レスポンスの型定義
// ─────────────────────────────────────────────

// [Go] "type 名前 struct { ... }" で構造体（複数のフィールドをまとめたデータ型）を定義する。
// 他の言語のクラスに似ているが、メソッドや継承は別の仕組みで表現する。
// フィールド名が大文字始まり（例: Model）→ パッケージ外から参照可能（公開）
// フィールド名が小文字始まり（例: apiKey）→ 同パッケージ内のみ参照可能（非公開）

// config はサーバー起動時に環境変数から読み込む設定値をまとめた構造体。
// 各フィールドは .env ファイルの環境変数に対応している。
type config struct {
	apiKey         string // OpenRouter APIキー（必須）
	baseURL        string // OpenRouter APIのエンドポイントURL
	modelMelchior  string // MELCHIOR-1 が使うAIモデルのID
	modelBalthasar string // BALTHASAR-2 が使うAIモデルのID
	modelCasper    string // CASPER-3 が使うAIモデルのID
	modelJudge     string // 最終裁定（Judge）が使うAIモデルのID
	port           string // このサーバーがリッスンするポート番号
	frontendOrigin string // CORSで許可するフロントエンドのオリジン
}

// askRequest は POST /api/ask のリクエストボディに対応する構造体。
//
// [Go] バッククォートで囲んだ `json:"prompt"` は「構造体タグ」と呼ばれるメタデータ。
// encoding/json パッケージが実行時にリフレクションでこのタグを読み取り、
// JSONキー名（"prompt"）とGoフィールド名（Prompt）を対応付ける。
// タグがない場合はフィールド名がそのままJSONキーになる。
type askRequest struct {
	Prompt string `json:"prompt"` // ユーザーが入力した質問文
}

// modelAnswer は各MAGIユニット（MELCHIOR / BALTHASAR / CASPER）1つ分の判定結果。
//
// [Go] int64 は64ビット整数型。通常の int はプラットフォーム依存（32bit or 64bit）だが、
// int64 は常に64ビットなので、ミリ秒のような大きな数値や外部APIとの互換性が必要な場面で使う。
type modelAnswer struct {
	Role      string `json:"role"`       // 内部識別子（例: "melchior"）
	Label     string `json:"label"`      // 表示名（例: "MELCHIOR-1"）
	Model     string `json:"model"`      // 使用したAIモデルのID
	Verdict   string `json:"verdict"`    // 判定結果（APPROVED / REJECTED / PENDING / ERROR）
	Content   string `json:"content"`    // VERDICTを除いた判断理由のテキスト
	Error     string `json:"error"`      // エラーが発生した場合のメッセージ（正常時は空文字）
	LatencyMS int64  `json:"latency_ms"` // API呼び出しにかかった時間（ミリ秒）
}

// consensusResult は3ユニットの投票を集計した多数決の結果。
// Verdict は過半数を取った判定、またはどれも過半数でなければ "DEADLOCK"。
type consensusResult struct {
	Verdict  string `json:"verdict"`  // 多数決の結論（APPROVED / REJECTED / PENDING / DEADLOCK）
	Approved int    `json:"approved"` // APPROVED を出したユニット数
	Rejected int    `json:"rejected"` // REJECTED を出したユニット数
	Pending  int    `json:"pending"`  // PENDING / ERROR を出したユニット数
}

// judgeResult は最終裁定AIの出力をまとめた構造体。
type judgeResult struct {
	Model   string `json:"model"`   // 最終裁定に使用したAIモデルのID
	Content string `json:"content"` // 最終裁定の本文テキスト
}

// askResponse は POST /api/ask のレスポンスボディ全体に対応する構造体。
//
// [Go] *consensusResult の * はポインタ型を意味する。
// ポインタはデータそのものではなく「データが置かれているメモリのアドレス」を持つ。
// ポインタ型にすると nil（値なし）を表現できるため、「エラー時は含めない」という状態を作れる。
// 値型（consensusResult）は nil にできず、常に何らかの値が必要になる。
//
// [Go] `json:"...,omitempty"` タグの omitempty オプションは、
// フィールドがゼロ値（ポインタなら nil、数値なら 0、文字列なら ""）のとき
// そのフィールドをJSONの出力から省略する指示。
type askResponse struct {
	Answers   []modelAnswer    `json:"answers"`             // 3ユニット分の判定結果の配列
	Consensus *consensusResult `json:"consensus,omitempty"` // 多数決集計（全員エラー時はnil → JSON省略）
	Judge     *judgeResult     `json:"judge,omitempty"`     // 最終裁定（全員エラー時はnil → JSON省略）
}

// ─────────────────────────────────────────────
// OpenRouter API との通信用の型定義
// ─────────────────────────────────────────────

// orMessage は会話の1ターン分を表す。
// role には "system"（AIへの指示）または "user"（ユーザーの発言）を指定する。
type orMessage struct {
	Role    string `json:"role"`    // メッセージの送信者ロール
	Content string `json:"content"` // メッセージの本文
}

// orRequest は OpenRouter API へ送るリクエストボディの構造体。
//
// [Go] []orMessage は「orMessage 型のスライス（可変長配列）」を表す型。
// スライスはGoで最もよく使う配列型で、長さが動的に変わる。
// [] の中に数字を書くと固定長配列（例: [3]orMessage）になるが、通常はスライスを使う。
type orRequest struct {
	Model       string      `json:"model"`       // 使用するAIモデルのID
	Messages    []orMessage `json:"messages"`    // 会話履歴（systemプロンプト＋ユーザー入力）
	Temperature float64     `json:"temperature"` // 回答のランダム性（0.0=決定論的, 1.0=ランダム）
}

// orChoice は OpenRouter API レスポンスの choices 配列の1要素。
type orChoice struct {
	Message orMessage `json:"message"` // AIが生成したメッセージ
}

// orResponse は OpenRouter API から返ってくるJSONレスポンス全体の構造体。
// 実際のAPIレスポンスには他にも多くのフィールドがあるが、
// ここでは必要な choices だけを定義している（余分なフィールドは自動的に無視される）。
type orResponse struct {
	Choices []orChoice `json:"choices"` // AIの回答候補リスト（通常は1件）
}

// modelTask は goroutine に渡す「1ユニット分のタスク情報」。
// handleAsk 内で3つのタスクを作成し、それぞれを並列実行する。
type modelTask struct {
	role   string // 内部識別子（例: "melchior"）
	label  string // 表示名（例: "MELCHIOR-1"）
	model  string // 使用するAIモデルのID
	system string // このユニット専用のシステムプロンプト（人格設定）
}

// ─────────────────────────────────────────────
// 設定の読み込み
// ─────────────────────────────────────────────

// loadConfig は環境変数から設定を読み込んで config 構造体を返す。
// 環境変数が設定されていない場合は第2引数のデフォルト値を使う。
//
// [Go] Goの関数は複数の戻り値を返せる。ここは config 1つだけだが、
// 慣用的には (config, error) のように「結果とエラー」をセットで返すことが多い。
// この関数はエラーが起きない前提なので error は省略している。
func loadConfig() config {
	// [Go] 構造体リテラル: "型名 { フィールド名: 値, ... }" で構造体の値を作る。
	// フィールド名を明示する書き方（キー付き）は、フィールドの順番を気にしなくてよく、
	// 後からフィールドが追加されても安全なので、こちらが推奨スタイル。
	return config{
		apiKey:         getEnv("OPENROUTER_API_KEY", ""),
		baseURL:        getEnv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1/chat/completions"),
		modelMelchior:  getEnv("OPENROUTER_MODEL_OPENAI", "openai/gpt-4o-mini"),
		modelBalthasar: getEnv("OPENROUTER_MODEL_CLAUDE", "anthropic/claude-3.5-haiku"),
		modelCasper:    getEnv("OPENROUTER_MODEL_GEMINI", "google/gemini-2.0-flash-lite-001"),
		modelJudge:     getEnv("OPENROUTER_MODEL_JUDGE", "openai/gpt-4o-mini"),
		port:           getEnv("PORT", "8080"),
		frontendOrigin: getEnv("FRONTEND_ORIGIN", "http://localhost:3000"),
	}
}

// getEnv は環境変数 key の値を返す。
// 未設定または空文字の場合は def（デフォルト値）を返す。
//
// [Go] 引数で同じ型が連続する場合、"key, def string" のように型を1回だけ書ける。
// これは "key string, def string" と同じ意味。
func getEnv(key, def string) string {
	// [Go] if の条件式の前にセミコロン区切りで初期化文を書ける（if初期化文）。
	// "if v := 式; 条件" という形で、v はこの if ブロック内だけで有効なスコープを持つ。
	// 外側のスコープを汚さずに一時変数を使えるGoらしい書き方。
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// requestID はリクエストごとに一意なIDを生成する。
// time.Now().UnixNano() はナノ秒単位のUnixタイムスタンプを返すため、
// 同時リクエストが来ない限り衝突しない簡易実装。
func requestID() string {
	// [Go] fmt.Sprintf は書式文字列でフォーマットした文字列を返す（printではなく文字列として返す点がPrintfと違う）。
	// %d は整数を10進数で文字列に変換するフォーマット指定子。
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

// ─────────────────────────────────────────────
// OpenRouter API 呼び出し
// ─────────────────────────────────────────────

// callOpenRouter は OpenRouter API に対してチャット補完リクエストを送り、
// AIの回答テキストを返す。エラー時は空文字とエラーを返す。
//
// [Go] 戻り値が "(string, error)" のように複数ある。
// Goでは例外（try/catch）を使わず、エラーを戻り値として返す。
// 呼び出し側は必ずエラーを受け取って処理するよう強制される（無視するとバグになりやすい）。
//
// 引数:
//   - ctx: タイムアウトやキャンセルを制御するコンテキスト
//   - cfg: APIキーやURLなどの設定
//   - model: 使用するAIモデルのID（例: "openai/gpt-4o-mini"）
//   - systemPrompt: AIに役割や制約を与えるシステムプロンプト
//   - userPrompt: ユーザーからの質問文
func callOpenRouter(ctx context.Context, cfg config, model, systemPrompt, userPrompt string) (string, error) {
	// リクエストボディを構築する。
	// systemプロンプトでAIの人格・制約を設定し、userプロンプトで実際の質問を渡す。
	//
	// [Go] スライスリテラル "[]型{ 要素, ... }" でスライスをその場で作れる。
	// ここでは []orMessage{ {...}, {...} } で2要素のスライスを直接作っている。
	body := orRequest{
		Model: model,
		Messages: []orMessage{
			{Role: "system", Content: systemPrompt}, // AIへの指示（人格設定など）
			{Role: "user", Content: userPrompt},     // ユーザーの質問
		},
		Temperature: 0.7, // 0.7: ある程度ランダムで自然な回答になる値
	}

	// 構造体をJSON形式のバイト列に変換する（シリアライズ）。
	// HTTPリクエストのボディはバイト列で送る必要があるため。
	//
	// [Go] ":=" は短変数宣言。型を書かず、右辺の式から型を自動推論して変数を宣言＆代入する。
	// "var b []byte; b, err = json.Marshal(body)" と書くのと同等だが、より簡潔。
	// すでに宣言済みの変数には "=" を使う（:= で再宣言するとコンパイルエラー）。
	// ただし左辺に1つでも新しい変数があれば := が使える（ここでは b と err が両方新変数）。
	b, err := json.Marshal(body)
	// [Go] Goでは "if err != nil" というエラーチェックが至るところに現れる。
	// nil はポインタ・スライス・マップ・チャネル・関数・インターフェイスの「空（値なし）」を表す。
	// error はインターフェイス型で、nil なら「エラーなし」、non-nil なら「何らかのエラーあり」を意味する。
	if err != nil {
		// [Go] fmt.Errorf の %w はエラーを「ラップ（包む）」する特殊な書式。
		// ラップすることで元のエラー情報を保持しながら、説明文を付け加えられる。
		// errors.Is() や errors.As() で後からラップ前のエラーを取り出せる。
		// "marshal: %w" の "marshal:" はどこで失敗したかを示す文脈情報。
		return "", fmt.Errorf("marshal: %w", err)
	}

	// HTTPリクエストを作成する。
	// context付きにすることで、タイムアウトが来たら自動的にリクエストがキャンセルされる。
	// bytes.NewReader(b) で []byte を io.Reader に変換している（http.NewRequestの引数の型に合わせるため）。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.baseURL, bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("new request: %w", err)
	}

	// 認証ヘッダーを設定する。OpenRouter は Bearer トークン形式でAPIキーを受け付ける。
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	// リクエストボディがJSON形式であることをサーバーに伝える。
	req.Header.Set("Content-Type", "application/json")

	// HTTPリクエストを実際に送信する。
	// http.DefaultClient はGoが用意するデフォルトのHTTPクライアント。
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("http do: %w", err)
	}

	// [Go] defer は「この関数が終わるときに実行する」という予約をする。
	// return が何箇所あっても、関数を抜ける直前に必ず defer した処理が走る。
	// ここでは resp.Body（ネットワーク接続）を確実に閉じるために使う。
	// 閉じ忘れるとコネクションやメモリがリークするため、defer で宣言直後に書くのが慣用。
	// 複数の defer がある場合は「後に書いたものが先に実行」（スタック順）される。
	defer resp.Body.Close()

	// レスポンスボディを全て読み取ってバイト列に変換する。
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}

	// HTTPステータスコードが200（成功）でなければエラーとして扱う。
	// レスポンス本文もエラーメッセージに含めることでデバッグしやすくする。
	//
	// [Go] http.StatusOK は net/http パッケージで定義された定数で、値は整数の 200。
	// マジックナンバー（200）を直接書くより意図が明確になる。
	if resp.StatusCode != http.StatusOK {
		// [Go] string(respBytes) は []byte（バイト列）を string（文字列）に型変換する。
		// Goでは型変換を "型名(値)" という形で書く。キャストとも呼ばれる。
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(respBytes))
	}

	// レスポンスのJSONを orResponse 構造体にデコード（デシリアライズ）する。
	//
	// [Go] "var 変数名 型" は変数を宣言してゼロ値で初期化する。
	// ゼロ値とはGoが型ごとに定めた初期値（int→0, string→"", bool→false, struct→全フィールドがゼロ値）。
	// ここでは orResp を「空の orResponse 構造体」として初期化している。
	var orResp orResponse
	// [Go] &orResp は変数 orResp のメモリアドレス（ポインタ）を取得する演算子。
	// json.Unmarshal はポインタを受け取り、そのアドレスのメモリに直接デコード結果を書き込む。
	// ポインタを渡さないと関数内でコピーが変更されるだけで、呼び出し元の変数が変わらない。
	if err := json.Unmarshal(respBytes, &orResp); err != nil {
		return "", fmt.Errorf("unmarshal: %w", err)
	}

	// choicesが空の場合はAPIが回答を返さなかったことを意味するのでエラーにする。
	// [Go] len() はスライス・文字列・マップなどの要素数を返す組み込み関数。
	if len(orResp.Choices) == 0 {
		return "", fmt.Errorf("no choices in response")
	}

	// choices[0] がAIの回答本文。[0] はスライスの0番目（先頭）の要素にアクセスするインデックス演算子。
	// [Go] 最後の return では "nil" をエラーとして返す。nil は「エラーなし（正常）」を意味する。
	return orResp.Choices[0].Message.Content, nil
}

// ─────────────────────────────────────────────
// 判定テキストの解析と集計
// ─────────────────────────────────────────────

// parseVerdict はAIの回答テキストから判定（VERDICT）を抽出する。
//
// AIには「1行目に VERDICT: APPROVED / REJECTED / PENDING のいずれかを書く」と指示している。
// この関数で1行目を検査して判定を取り出し、残りの行を判断理由として返す。
//
// [Go] "(verdict, reasoning string)" は「名前付き戻り値」。
// 戻り値に名前をつけると、ドキュメントとして何を返すかが明確になる。
// 同じ型が連続する場合は "verdict string, reasoning string" を "verdict, reasoning string" と省略できる。
// 名前付き戻り値は関数内で通常の変数として使え、"return" だけで現在の値を返す「裸のreturn」もできる
// （ただし裸のreturnは可読性を下げるため、この関数では使っていない）。
func parseVerdict(content string) (verdict, reasoning string) {
	// 最初の改行文字の位置を探す。見つからなければ -1 が返る。
	idx := strings.Index(content, "\n")

	// [Go] "var 変数1, 変数2 型" で同じ型の複数変数をまとめて宣言できる。
	// 宣言時に値を指定しないと string のゼロ値（空文字 ""）で初期化される。
	var firstLine, rest string
	if idx == -1 {
		// 改行がない場合（1行だけの回答）はテキスト全体を1行目として扱う。
		firstLine = content
	} else {
		// [Go] "スライス[開始:終了]" はスライシング（部分切り出し）。
		// content[:idx]  → インデックス0からidx-1まで（改行より前の部分）
		// content[idx+1:] → インデックスidx+1から末尾まで（改行より後の部分）
		// 元のデータはコピーされず、同じメモリを参照するビューが作られる（効率的）。
		firstLine = content[:idx]
		rest = strings.TrimSpace(content[idx+1:]) // 前後の空白・改行を取り除く
	}

	// 大文字に統一してから判定キーワードを検索する。
	// 大文字変換することで "approved" や "Approved" も正しく検出できる。
	upper := strings.ToUpper(firstLine)

	// [Go] "switch { case 条件: ... }" は条件式のない switch。
	// 各 case に bool 式を書き、最初に true になった case が実行される。
	// if-else if のチェーンより読みやすく整理できる。
	// Goの switch は case を通過しない（他言語のような fallthrough が不要）。
	switch {
	case strings.Contains(upper, "APPROVED"):
		return "APPROVED", rest
	case strings.Contains(upper, "REJECTED"):
		return "REJECTED", rest
	case strings.Contains(upper, "PENDING"):
		return "PENDING", rest
	default:
		// 1行目に VERDICT キーワードが見つからなかった場合。
		// 回答全体を理由テキストとして扱い、判定は PENDING にフォールバックする。
		return "PENDING", content
	}
}

// calcConsensus は3ユニットの判定結果を多数決で集計し、全体の合意結果を返す。
//
// 多数決ルール:
//   - いずれか1つが他の2つより多ければその判定が勝つ（2-1 でも過半数）
//   - どれも過半数でなければ "DEADLOCK"
//
// [Go] 戻り値の型 "*consensusResult" はポインタ型。
// & 演算子で構造体のアドレスを取って返すことで、呼び出し元は大きな構造体をコピーせず
// 参照（ポインタ）経由でアクセスできる。また nil を返せるため「値なし」を表現できる。
func calcConsensus(answers []modelAnswer) *consensusResult {
	// [Go] "var 変数 型" の宣言。int のゼロ値は 0 なので、3つとも 0 で初期化される。
	var approved, rejected, pending int

	// [Go] "for 変数, 変数 := range スライス" はスライスの全要素を順番に取り出すループ。
	// 1番目の変数にインデックス（0, 1, 2, ...）、2番目に要素のコピーが入る。
	// インデックスが不要な場合は "_"（ブランク識別子）で捨てる。
	// _ に代入することで「この変数は使わない（意図的に無視する）」とコンパイラに伝える。
	// _ を使わず変数を宣言して使わないとコンパイルエラーになる（未使用変数の禁止）。
	for _, a := range answers {
		// [Go] "switch 変数 { case 値: ... }" は変数の値で分岐する。
		// 他言語と違い、Goの switch は一致した case だけ実行して自動的に抜ける（break 不要）。
		switch a.Verdict {
		case "APPROVED":
			approved++ // [Go] ++ はインクリメント演算子（値を1増やす）。Goでは文として単独で使い、式としては使えない。
		case "REJECTED":
			rejected++
		default: // PENDING または ERROR のどちらも pending 扱い
			pending++
		}
	}

	// 多数決の勝者を決定する。3ユニットの場合、2票以上を取ればその判定が勝つ。
	verdict := "DEADLOCK" // デフォルトは決定不能
	if approved > rejected && approved > pending {
		verdict = "APPROVED"
	} else if rejected > approved && rejected > pending {
		verdict = "REJECTED"
	} else if pending > approved && pending > rejected {
		verdict = "PENDING"
	}

	// [Go] "&構造体リテラル" でヒープ上に構造体を確保してそのポインタを返す。
	// 戻り値の型が *consensusResult（ポインタ）なので、& で「アドレスを取る」必要がある。
	// Goのガベージコレクタが参照が続く限りメモリを解放しないため、関数を抜けてもデータは生き続ける。
	return &consensusResult{
		Verdict:  verdict,
		Approved: approved,
		Rejected: rejected,
		Pending:  pending,
	}
}

// ─────────────────────────────────────────────
// プロンプト生成
// ─────────────────────────────────────────────

// buildJudgePrompt は最終裁定AIへ渡すプロンプトを組み立てる。
// 3ユニットの判定と投票結果を要約して、統合的な最終判断を求める。
func buildJudgePrompt(prompt string, answers []modelAnswer, cs *consensusResult) string {
	// 投票サマリー文字列を作る（例: "APPROVED 2票 / REJECTED 1票 / PENDING 0票"）。
	// [Go] cs.Approved のように、ポインタ型の変数もドット演算子でフィールドにアクセスできる。
	// 他言語では cs->Approved のようにアロー演算子が必要な場合があるが、Goは自動で参照を解決する。
	votes := fmt.Sprintf("APPROVED %d票 / REJECTED %d票 / PENDING %d票", cs.Approved, cs.Rejected, cs.Pending)

	// [Go] strings.Builder は文字列を効率よく連結するためのバッファ（可変長バイト列）。
	// 文字列を + で繰り返し連結すると毎回新しいメモリが確保されてコストがかかるが、
	// Builder はバッファに追記していくためメモリ効率が良い。
	// var で宣言するだけで使える（ゼロ値が「空のバッファ」として機能する）。
	var sb strings.Builder
	for _, a := range answers {
		if a.Error != "" {
			// [Go] fmt.Fprintf は第1引数の io.Writer に書式付き文字列を書き込む。
			// &sb で Builder のポインタを渡している（Builder は Write メソッドを持つ io.Writer）。
			fmt.Fprintf(&sb, "%s: [エラー]\n", a.Label)
		} else {
			fmt.Fprintf(&sb, "%s の判定: %s\n%s\n\n", a.Label, a.Verdict, a.Content)
		}
	}

	// [Go] バッククォート（`）で囲んだ文字列は「生文字列リテラル（raw string literal）」。
	// 通常の文字列リテラル（ダブルクォート）では \n や \" のエスケープが必要だが、
	// 生文字列リテラルはバッククォート以外をすべてそのまま扱う。改行も文字通り改行になる。
	// 長い文章や複数行のテンプレートを書くときに便利。
	// [Go] sb.String() で Builder に蓄積された文字列を取り出す。
	return fmt.Sprintf(`あなたはMAGI統合システムの最終裁定AIです。
3システムの判定を受けて、最終的な統合判断を下してください。

投票結果: %s

各システムの判定:
%s
ユーザーの質問・提案:
%s

以下の形式で日本語で最終裁定を述べてください:

## 最終裁定: %s

## 統合判断の根拠
（3システムの判定を踏まえた総合的な根拠を述べる）

## 推奨アクション
（ユーザーが次に取るべき具体的な行動）`, votes, sb.String(), prompt, cs.Verdict)
}

// systemPromptFor は各MAGIユニットの「人格」を定義するシステムプロンプトを返す。
// エヴァンゲリオンのMAGIシステムに倣い、赤木ナオコ博士の3つの人格を模している。
//   - melchior:  科学者としての人格（論理・データ・合理性）
//   - balthasar: 母としての人格（保護・安全・リスク管理）
//   - casper:    女性としての人格（直感・感情・共感）
func systemPromptFor(role string) string {
	// [Go] "switch 変数 { case "値": ... }" は文字列の値で分岐できる。
	// 他の言語では整数しか switch できないことが多いが、Goは文字列も使える。
	switch role {
	case "melchior":
		return `あなたはNERV汎用決定補佐システム「MAGI」の第1システム「MELCHIOR-1」です。
故赤木ナオコ博士の「科学者」としての人格が投影されています。
論理・データ・合理性・科学的根拠を最優先に判断します。

ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
2行目以降: 科学者の視点から200字以内で判断理由を述べる。感情を排し、論拠を明示すること。`

	case "balthasar":
		return `あなたはNERV汎用決定補佐システム「MAGI」の第2システム「BALTHASAR-2」です。
故赤木ナオコ博士の「母」としての人格が投影されています。
保護・安全・リスク管理・長期的影響・関係者への配慮を最優先に判断します。

ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
2行目以降: 保護者・守護者の視点から200字以内で判断理由を述べる。安全性とリスクを中心に据えること。`

	case "casper":
		return `あなたはNERV汎用決定補佐システム「MAGI」の第3システム「CASPER-3」です。
故赤木ナオコ博士の「女性」としての人格が投影されています。
人間的感覚・直感・感情的知性・共感・創造性を最優先に判断します。

ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
2行目以降: 人間的直感と感情的知性の視点から200字以内で判断理由を述べる。人間への影響と感情面を中心に据えること。`

	default:
		return "あなたは有能なAIアシスタントです。"
	}
}

// ─────────────────────────────────────────────
// HTTPハンドラー
// ─────────────────────────────────────────────

// handleAsk は POST /api/ask を処理するHTTPハンドラーを返す関数。
//
// 処理の流れ:
//  1. リクエストボディのJSONをパースして質問文を取り出す
//  2. 3ユニット（MELCHIOR / BALTHASAR / CASPER）に goroutine で並列問い合わせ
//  3. 全goroutineの完了を待って多数決を集計
//  4. 最終裁定AIに統合判断を依頼
//  5. 全結果をJSONでレスポンス
//
// [Go] この関数の戻り値の型は "http.HandlerFunc"。
// http.HandlerFunc は "type HandlerFunc func(ResponseWriter, *Request)" と定義された
// 「関数型」の型エイリアス。つまり関数そのものが値として扱われる（第一級関数）。
// 関数を返す関数（高階関数）にすることで、cfg をクロージャにキャプチャできる。
func handleAsk(cfg config) http.HandlerFunc {
	// 3ユニット分のタスク定義。ハンドラーが呼ばれるたびではなく、
	// handleAsk(cfg) が評価される時（サーバー起動時）に一度だけ作られる。
	tasks := []modelTask{
		{role: "melchior", label: "MELCHIOR-1", model: cfg.modelMelchior},
		{role: "balthasar", label: "BALTHASAR-2", model: cfg.modelBalthasar},
		{role: "casper", label: "CASPER-3", model: cfg.modelCasper},
	}

	// [Go] "func(引数) { ... }" は無名関数（関数リテラル）。名前をつけずにその場で関数を定義する。
	// ここでは handleAsk の戻り値として直接返している。
	// この無名関数は外側のスコープの変数（cfg, tasks）を参照できる。
	// これを「クロージャ（closure）」と呼ぶ。クロージャは参照した変数を「閉じ込めて」保持する。
	return func(w http.ResponseWriter, r *http.Request) {
		// このリクエスト専用のIDを生成してログに記録する。
		// これにより複数の並列リクエストのログを区別できる。
		rid := requestID()
		log.Printf("[%s] POST /api/ask", rid)

		// POST以外のメソッド（GET, PUT など）はここで弾く。
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// リクエストボディのJSONを askRequest 構造体にデコードする。
		// json.NewDecoder はストリーミング形式でJSONを読むため、大きなボディでも効率的。
		var req askRequest
		// [Go] &req で req のポインタを渡す。Decode は受け取ったポインタのアドレスに
		// デコード結果を書き込むため、呼び出し後に req の値が更新されている。
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest) // 400 Bad Request
			// [Go] map[string]string{"error": "..."} はマップリテラル。
			// "map[キーの型]値の型{キー: 値, ...}" の形式で、その場でマップを作れる。
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid JSON"})
			return
		}

		// 質問文が空（スペースのみも含む）の場合は400エラーを返す。
		// strings.TrimSpace で前後の空白を除去してから空チェックする。
		if strings.TrimSpace(req.Prompt) == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "prompt is required"})
			return
		}

		// 3ユニット分の回答を格納するスライス。インデックスでアクセスするため固定長で作る。
		// goroutine から並列で書き込むが、各goroutineが異なるインデックスを使うので競合しない。
		//
		// [Go] make([]型, 長さ) はスライスを動的に確保する組み込み関数。
		// 配列リテラル（[]T{...}）と違い、長さを変数で指定できる。
		// ここでは len(tasks)==3 なので、3要素のスライスが作られる（各要素はゼロ値で初期化）。
		answers := make([]modelAnswer, len(tasks))

		// [Go] sync.WaitGroup はgoroutineの完了を待つカウンター。
		// var で宣言するとゼロ値（カウント0）で初期化される。
		// Add(n): カウントをnだけ増やす（goroutine起動前に呼ぶ）
		// Done():  カウントを1減らす（goroutine終了時に呼ぶ、defer と組み合わせることが多い）
		// Wait():  カウントが0になるまでブロック（全goroutine完了を待つ）
		var wg sync.WaitGroup

		// 3ユニット分のAPIコールを goroutine で並列起動する。
		// 直列だと最大180秒（60秒×3）かかるところを、並列なら最大60秒で完了する。
		for i, task := range tasks {
			wg.Add(1) // goroutineを1つ起動するのでカウントを+1

			// [Go] "go 関数呼び出し" でgoroutine（軽量スレッド）を起動する。
			// goroutineはOSスレッドより遥かに軽量で、Goランタイムが管理する。
			// 数千〜数百万個のgoroutineを同時に動かすことも可能。
			//
			// [Go] 末尾の (i, task) は無名関数をその場で呼び出す引数。
			// "go func(idx int, t modelTask) { ... }(i, task)" という構文で、
			// goroutine の起動と引数渡しを同時に行っている。
			//
			// なぜ引数で渡すのか：
			// ループ変数 i と task を直接クロージャ内で参照すると、goroutineが実際に
			// 実行される時点（ループの後）での値（最後の値）を全goroutineが共有してしまう。
			// 引数としてコピーを渡すことでこの「クロージャのバグ」を防ぐ。
			go func(idx int, t modelTask) {
				// [Go] defer は関数スコープで動く。この goroutine 関数を抜けるとき Done() が呼ばれる。
				defer wg.Done() // このgoroutineが終わったら必ずカウントを-1する

				// このユニット専用のタイムアウト付きコンテキストを作る。
				// context.WithTimeout は「派生コンテキスト」を返す。
				// 60秒経つか、親の r.Context() がキャンセルされると自動的にキャンセルされる。
				//
				// [Go] context.WithTimeout は (ctx, cancel) の2値を返す。
				// cancel は「明示的にキャンセルする」関数。defer で必ず呼ぶことでリソースリークを防ぐ。
				ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
				defer cancel()

				// このユニットの人格プロンプトを取得する。
				system := systemPromptFor(t.role)

				// API呼び出し前に時刻を記録してレイテンシ計測を開始する。
				start := time.Now()
				content, err := callOpenRouter(ctx, cfg, t.model, system, req.Prompt)
				// time.Since(start) は time.Now() - start と等価な経過時間を返す。
				// .Milliseconds() で time.Duration 型をミリ秒の int64 に変換する。
				latency := time.Since(start).Milliseconds()

				// 回答構造体を初期化する（全ユニット共通のフィールドを先に設定）。
				ans := modelAnswer{
					Role:      t.role,
					Label:     t.label,
					Model:     t.model,
					LatencyMS: latency,
				}

				if err != nil {
					// API呼び出しが失敗した場合：エラー情報を記録する。
					// 1ユニットの失敗で全体を止めず、他のユニットの結果は返す。
					log.Printf("[%s] %s error: %v", rid, t.label, err)
					ans.Verdict = "ERROR"
					// [Go] err.Error() は error インターフェイスのメソッド。
					// error インターフェイスは "Error() string" という1つのメソッドを持つ。
					// このメソッドを呼ぶことでエラーの文字列表現を取得できる。
					ans.Error = err.Error()
				} else {
					// 成功した場合：回答テキストから VERDICT を抽出する。
					verdict, reasoning := parseVerdict(content)
					log.Printf("[%s] %s verdict=%s latency=%dms", rid, t.label, verdict, latency)
					ans.Verdict = verdict
					ans.Content = reasoning
				}

				// 結果を answers スライスの対応するインデックスに書き込む。
				// 各goroutineが別のインデックス（0, 1, 2）を使うため mutex は不要。
				answers[idx] = ans
			}(i, task) // ループ変数 i と task の値をコピーして引数として渡す
		}

		// 全goroutineが Done() を呼ぶまでここでブロックして待つ。
		// これ以降は全ユニットの結果が answers に揃っている。
		wg.Wait()

		// 全ユニットがエラーだった場合は Judge を呼ばない。
		// 判定材料がないのに最終裁定を求めても意味がないため。
		allFailed := true
		for _, a := range answers {
			if a.Verdict != "ERROR" {
				allFailed = false
				// [Go] break はループを即座に抜ける。
				// 1つでも成功していれば確認完了なのでループを打ち切る。
				break
			}
		}

		// 3ユニットの判定を多数決で集計する。
		cs := calcConsensus(answers)

		// [Go] "var judge *judgeResult" でポインタ変数を宣言する。
		// ポインタのゼロ値は nil（何も指していない状態）。
		// 後の if-else で必ず代入されるが、var で nil 初期化しておくことで
		// 「まだ値が決まっていない」状態を明示している。
		var judge *judgeResult
		if !allFailed {
			// 少なくとも1ユニットが成功していれば最終裁定AIを呼ぶ。
			judgePrompt := buildJudgePrompt(req.Prompt, answers, cs)

			// Judge用にも独立したタイムアウトコンテキストを作成する。
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			defer cancel()

			start := time.Now()
			content, err := callOpenRouter(ctx, cfg, cfg.modelJudge,
				"あなたはMAGI統合システムの最終裁定AIです。複数のAI判定を統合し、明確な最終判断を下します。",
				judgePrompt)
			latency := time.Since(start).Milliseconds()

			if err != nil {
				log.Printf("[%s] judge error: %v", rid, err)
				// [Go] &judgeResult{...} で構造体のポインタを作り、judge 変数に代入する。
				// judge の型は *judgeResult（ポインタ）なので & が必要。
				judge = &judgeResult{Model: cfg.modelJudge, Content: fmt.Sprintf("最終裁定処理でエラーが発生しました: %v", err)}
			} else {
				log.Printf("[%s] judge latency=%dms", rid, latency)
				judge = &judgeResult{Model: cfg.modelJudge, Content: content}
			}
		} else {
			// 全ユニットが失敗した場合はエラーメッセージを返す。
			judge = &judgeResult{Model: cfg.modelJudge, Content: "全MAGIシステムが応答不能のため、最終裁定を実行できませんでした。"}
		}

		// レスポンスヘッダーに Content-Type を設定してからJSONを書き出す。
		// Header().Set() は WriteHeader() や Write() より前に呼ぶ必要がある。
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(askResponse{Answers: answers, Consensus: cs, Judge: judge})
	}
}

// corsMiddleware はCORS（Cross-Origin Resource Sharing）を処理するミドルウェア。
//
// ブラウザはセキュリティ上の理由から、異なるオリジン（ドメイン:ポート）への
// リクエストをデフォルトでブロックする。CORSヘッダーを返すことで許可を与える。
//
// [Go] ミドルウェアパターン: "func(引数) 戻り値型" を引数に取り、同じ型を返す関数。
// corsMiddleware(origin, next) は next ハンドラーを「ラップ」して新しいハンドラーを返す。
// これにより、実際のハンドラーを変更せずに共通処理（ここではCORSヘッダー付与）を挟める。
func corsMiddleware(origin string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 許可するオリジン（例: "http://localhost:3000"）を指定する。
		w.Header().Set("Access-Control-Allow-Origin", origin)
		// 許可するHTTPメソッドを指定する。
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
		// 許可するリクエストヘッダーを指定する。
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		// OPTIONS はブラウザが送る「プリフライトリクエスト」。
		// 実際のリクエストを送る前に「このリクエストは許可されますか？」と確認するもの。
		// 204 No Content を返してOKと伝える（ボディは不要）。
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// プリフライトでなければ本来のハンドラーに処理を委譲する。
		// [Go] next は http.HandlerFunc 型の変数（関数値）。
		// next(w, r) のように関数値を呼び出せる（第一級関数）。
		next(w, r)
	}
}

// handleHealthz はサーバーの死活監視用エンドポイント GET /healthz を処理する。
// Docker や監視ツールがサーバーの生存確認に使う。常に {"status": "ok"} を返す。
func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// ─────────────────────────────────────────────
// エントリーポイント
// ─────────────────────────────────────────────

// main はプログラムのエントリーポイント（最初に実行される関数）。
// サーバーの初期化とルーティング設定を行い、HTTPサーバーを起動する。
//
// [Go] main 関数は引数も戻り値も持たない。コマンドライン引数は os.Args で取得する。
// プログラムを終了させるには os.Exit(コード) または log.Fatal（内部で os.Exit(1) を呼ぶ）を使う。
func main() {
	// 環境変数から設定を読み込む。
	cfg := loadConfig()

	// APIキーが未設定の場合は起動を中断する。
	// [Go] log.Fatal はメッセージをログ出力した後 os.Exit(1) でプロセスを終了する。
	// defer した処理は log.Fatal では実行されない（os.Exit が直接プロセスを終了するため）。
	if cfg.apiKey == "" {
		log.Fatal("OPENROUTER_API_KEY is not set")
	}

	// [Go] http.NewServeMux() でルーター（マルチプレクサ）を作成する。
	// ServeMux はURLパスとハンドラー関数を対応付ける「ディスパッチャー」。
	// http.DefaultServeMux というグローバルなデフォルト ServeMux もあるが、
	// 明示的に作成することでテストしやすく、意図しない登録を避けられる。
	mux := http.NewServeMux()

	// [Go] mux.HandleFunc(パス, ハンドラー関数) でルーティングを登録する。
	// ハンドラー関数は func(ResponseWriter, *Request) のシグネチャを持つ。
	//
	// 評価の順番（内側から外側へ）:
	//   1. handleAsk(cfg)  → cfg をキャプチャしたクロージャ（ハンドラー関数）を返す
	//   2. corsMiddleware(...) → そのハンドラーをCORSヘッダー付きでラップして返す
	//   3. mux.HandleFunc → ラップ済みのハンドラーを "/api/ask" に登録する
	mux.HandleFunc("/api/ask", corsMiddleware(cfg.frontendOrigin, handleAsk(cfg)))

	// /healthz: 死活監視用エンドポイント（CORSミドルウェアは不要）
	mux.HandleFunc("/healthz", handleHealthz)

	addr := ":" + cfg.port
	log.Printf("Starting MAGI backend on %s", addr)

	// [Go] http.ListenAndServe(アドレス, ハンドラー) でHTTPサーバーを起動する。
	// この関数は通常は戻ってこない（サーバーが動き続ける）。
	// エラー（ポートが使用中など）が発生した場合のみ error を返す。
	// [Go] if err := 式; err != nil { ... } の形で、エラーチェックと変数宣言を1行にまとめている。
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
