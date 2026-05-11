// MAGIシステム バックエンドサーバー
// ユーザーの質問を3つのAIモデル（MELCHIOR / BALTHASAR / CASPER）に並列で投げ、
// 各モデルの賛否判定を集計して最終裁定（Judge）を返すHTTP APIサーバー。
package main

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
// `json:"prompt"` タグにより、JSONの "prompt" キーとこのフィールドが対応する。
type askRequest struct {
	Prompt string `json:"prompt"` // ユーザーが入力した質問文
}

// modelAnswer は各MAGIユニット（MELCHIOR / BALTHASAR / CASPER）1つ分の判定結果。
// Verdict は APPROVED / REJECTED / PENDING / ERROR のいずれか。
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
// `omitempty` タグにより、nil のフィールドはJSONに含まれない。
type askResponse struct {
	Answers   []modelAnswer    `json:"answers"`             // 3ユニット分の判定結果の配列
	Consensus *consensusResult `json:"consensus,omitempty"` // 多数決集計（全員エラー時はnil）
	Judge     *judgeResult     `json:"judge,omitempty"`     // 最終裁定（全員エラー時はnil）
}

// ─────────────────────────────────────────────
// OpenRouter API との通信用の型定義
// OpenRouter は OpenAI Chat Completions API と互換の形式でリクエストを受け付ける
// ─────────────────────────────────────────────

// orMessage は会話の1ターン分を表す。
// role には "system"（AIへの指示）または "user"（ユーザーの発言）を指定する。
type orMessage struct {
	Role    string `json:"role"`    // メッセージの送信者ロール
	Content string `json:"content"` // メッセージの本文
}

// orRequest は OpenRouter API へ送るリクエストボディの構造体。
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
// 実際のAPIレスポンスにはほかにも多くのフィールドがあるが、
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
func loadConfig() config {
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
func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// requestID はリクエストごとに一意なIDを生成する。
// time.Now().UnixNano() はナノ秒単位のUnixタイムスタンプを返すため、
// 同時リクエストが来ない限り衝突しない簡易実装。
func requestID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

// ─────────────────────────────────────────────
// OpenRouter API 呼び出し
// ─────────────────────────────────────────────

// callOpenRouter は OpenRouter API に対してチャット補完リクエストを送り、
// AIの回答テキストを返す。エラー時は空文字とエラーを返す。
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
	b, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}

	// HTTPリクエストを作成する。
	// context付きにすることで、タイムアウトが来たら自動的にリクエストがキャンセルされる。
	// bytes.NewReader(b) で []byte を io.Reader に変換している（http.NewRequestの引数の型に合わせるため）。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.baseURL, bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("new request: %w", err)
	}

	// 認証ヘッダーを設定する。
	// OpenRouter は Bearer トークン形式でAPIキーを受け付ける。
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	// リクエストボディがJSON形式であることをサーバーに伝える。
	req.Header.Set("Content-Type", "application/json")

	// HTTPリクエストを実際に送信する。
	// http.DefaultClient はGoが用意するデフォルトのHTTPクライアント。
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("http do: %w", err)
	}
	// 関数が終了するとき（return時）に必ずレスポンスボディを閉じる。
	// 閉じないとネットワーク接続やメモリがリークする。
	defer resp.Body.Close()

	// レスポンスボディを全て読み取ってバイト列に変換する。
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}

	// HTTPステータスコードが200（成功）でなければエラーとして扱う。
	// レスポンス本文もエラーメッセージに含めることでデバッグしやすくする。
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(respBytes))
	}

	// レスポンスのJSONを orResponse 構造体にデコード（デシリアライズ）する。
	var orResp orResponse
	if err := json.Unmarshal(respBytes, &orResp); err != nil {
		return "", fmt.Errorf("unmarshal: %w", err)
	}

	// choicesが空の場合はAPIが回答を返さなかったことを意味するのでエラーにする。
	if len(orResp.Choices) == 0 {
		return "", fmt.Errorf("no choices in response")
	}

	// choices[0] がAIの回答本文。複数の候補を返すこともできるが、今回は1件のみ使う。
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
// 返り値:
//   - verdict: "APPROVED" / "REJECTED" / "PENDING"（1行目に見つからなければ "PENDING"）
//   - reasoning: 判定を除いた理由のテキスト
func parseVerdict(content string) (verdict, reasoning string) {
	// 最初の改行文字の位置を探す。
	idx := strings.Index(content, "\n")

	var firstLine, rest string
	if idx == -1 {
		// 改行がない場合（1行だけの回答）はテキスト全体を1行目として扱う。
		firstLine = content
	} else {
		// 改行より前が1行目、それ以降が残りの理由テキスト。
		firstLine = content[:idx]
		rest = strings.TrimSpace(content[idx+1:]) // 前後の空白・改行を取り除く
	}

	// 大文字に統一してから判定キーワードを検索する。
	// 大文字変換することで "approved" や "Approved" も正しく検出できる。
	upper := strings.ToUpper(firstLine)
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
//   - どれも過半数でなければ "DEADLOCK"（3者3様など理論上は起きないが保険として）
func calcConsensus(answers []modelAnswer) *consensusResult {
	var approved, rejected, pending int

	// 各ユニットの判定を数える。
	// ERROR は判断不能として pending 扱いにする。
	for _, a := range answers {
		switch a.Verdict {
		case "APPROVED":
			approved++
		case "REJECTED":
			rejected++
		default: // PENDING または ERROR
			pending++
		}
	}

	// 多数決の勝者を決定する。
	// 3ユニットの場合、2票以上を取ればその判定が勝つ。
	verdict := "DEADLOCK" // デフォルトは決定不能
	if approved > rejected && approved > pending {
		verdict = "APPROVED"
	} else if rejected > approved && rejected > pending {
		verdict = "REJECTED"
	} else if pending > approved && pending > rejected {
		verdict = "PENDING"
	}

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
	// 投票サマリー文字列を作る（例: "APPROVED 2票 / REJECTED 1票 / PENDING 0票"）
	votes := fmt.Sprintf("APPROVED %d票 / REJECTED %d票 / PENDING %d票", cs.Approved, cs.Rejected, cs.Pending)

	// strings.Builder は文字列を効率よく連結するためのバッファ。
	// 繰り返し + 演算子で文字列を連結するよりメモリ効率が良い。
	var sb strings.Builder
	for _, a := range answers {
		if a.Error != "" {
			// エラーが発生したユニットはエラーとして記録する。
			fmt.Fprintf(&sb, "%s: [エラー]\n", a.Label)
		} else {
			// 正常なユニットは判定と理由を記録する。
			fmt.Fprintf(&sb, "%s の判定: %s\n%s\n\n", a.Label, a.Verdict, a.Content)
		}
	}

	// バッククォート（`）で囲んだ文字列はGoの生文字列リテラル。
	// バックスラッシュのエスケープが不要で、改行もそのまま書ける。
	// %s は fmt.Sprintf によって実際の値に置き換えられる。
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
// ハンドラーを関数で返す理由: cfg（設定）をクロージャでキャプチャするため。
// これにより、ハンドラー内で毎回設定を取得する必要がなくなる。
func handleAsk(cfg config) http.HandlerFunc {
	// 3ユニット分のタスク定義。サーバー起動時に1度だけ作成され、以後は使い回す。
	tasks := []modelTask{
		{role: "melchior", label: "MELCHIOR-1", model: cfg.modelMelchior},
		{role: "balthasar", label: "BALTHASAR-2", model: cfg.modelBalthasar},
		{role: "casper", label: "CASPER-3", model: cfg.modelCasper},
	}

	// http.HandlerFunc は func(ResponseWriter, *Request) 型の関数エイリアス。
	// ここで返す無名関数が実際にリクエストを受け取るハンドラー本体。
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest) // 400 Bad Request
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

		// 3ユニット分の回答を格納するスライス。インデックスでアクセスするため固定長。
		// goroutine から並列で書き込むが、各goroutineが異なるインデックスを使うので競合しない。
		answers := make([]modelAnswer, len(tasks))

		// sync.WaitGroup は「複数のgoroutineが全て終わるまで待つ」ための同期機構。
		// Add(1) で待機カウントを増やし、Done() で減らす。Wait() はカウントが0になるまでブロックする。
		var wg sync.WaitGroup

		// 3ユニット分のAPIコールを goroutine で並列起動する。
		// 直列だと最大180秒（60秒×3）かかるところを、並列なら最大60秒で完了する。
		for i, task := range tasks {
			wg.Add(1) // goroutineを1つ増やすのでカウントを+1

			// goroutine（軽量スレッド）として無名関数を非同期実行する。
			// idx と t を引数で渡しているのは、ループ変数 i と task をコピーするため。
			// コピーしないと goroutine が実行される時点でループが進んでしまい
			// 全goroutineが同じ変数を参照する「クロージャのバグ」が発生する。
			go func(idx int, t modelTask) {
				defer wg.Done() // この goroutine が終わったら必ずカウントを-1する

				// このユニット専用のタイムアウト付きコンテキストを作る。
				// 60秒経過するか、リクエスト自体がキャンセルされると ctx が終了する。
				// cancel() を defer で呼ぶことでタイムアウト前に終わった場合もリソースを解放する。
				ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
				defer cancel()

				// このユニットの人格プロンプトを取得する。
				system := systemPromptFor(t.role)

				// API呼び出し前に時刻を記録してレイテンシ計測を開始する。
				start := time.Now()
				content, err := callOpenRouter(ctx, cfg, t.model, system, req.Prompt)
				// time.Since(start) で経過時間を取得し、ミリ秒に変換する。
				latency := time.Since(start).Milliseconds()

				// 回答構造体を初期化する（共通フィールドを設定）。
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
					ans.Error = err.Error()
				} else {
					// 成功した場合：回答テキストから VERDICT を抽出する。
					verdict, reasoning := parseVerdict(content)
					log.Printf("[%s] %s verdict=%s latency=%dms", rid, t.label, verdict, latency)
					ans.Verdict = verdict
					ans.Content = reasoning
				}

				// 結果を answers スライスの対応するインデックスに書き込む。
				// 各goroutineが別のインデックスを使うため排他制御（mutex）は不要。
				answers[idx] = ans
			}(i, task) // ループ変数 i と task をコピーして渡す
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
				break
			}
		}

		// 3ユニットの判定を多数決で集計する。
		cs := calcConsensus(answers)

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
// 具体的には:
//   - フロントエンド（localhost:3000）からバックエンド（localhost:8080）への
//     リクエストを許可するために必要
//   - ブラウザは実際のリクエストの前に OPTIONS リクエスト（プリフライト）を送って確認する
//
// ミドルウェアパターン: ハンドラーを受け取り、前後に処理を追加した新しいハンドラーを返す。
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
		next(w, r)
	}
}

// handleHealthz はサーバーの死活監視用エンドポイント GET /healthz を処理する。
// Docker や監視ツールがサーバーの生存確認に使う。
// 常に {"status": "ok"} を返す。
func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// ─────────────────────────────────────────────
// エントリーポイント
// ─────────────────────────────────────────────

// main はプログラムのエントリーポイント（最初に実行される関数）。
// サーバーの初期化とルーティング設定を行い、HTTPサーバーを起動する。
func main() {
	// 環境変数から設定を読み込む。
	cfg := loadConfig()

	// APIキーが未設定の場合は起動を中断する。
	// log.Fatal はメッセージを出力してプロセスを終了する（exit code 1）。
	if cfg.apiKey == "" {
		log.Fatal("OPENROUTER_API_KEY is not set")
	}

	// ServeMux はURLパスとハンドラー関数を対応付けるルーター（URLディスパッチャー）。
	mux := http.NewServeMux()

	// /api/ask: CORSミドルウェアで包んだAsk処理ハンドラーを登録する。
	// corsMiddleware(cfg.frontendOrigin, handleAsk(cfg)) の評価順:
	//   1. handleAsk(cfg) が呼ばれ、タスク定義済みのハンドラー関数が返る
	//   2. corsMiddleware がそのハンドラーをCORSヘッダー付きでラップする
	mux.HandleFunc("/api/ask", corsMiddleware(cfg.frontendOrigin, handleAsk(cfg)))

	// /healthz: 死活監視用エンドポイント（CORSミドルウェアは不要）
	mux.HandleFunc("/healthz", handleHealthz)

	addr := ":" + cfg.port
	log.Printf("Starting MAGI backend on %s", addr)

	// HTTPサーバーを起動する。正常終了することはなく、エラー時のみ返る。
	// nil を渡すと http.DefaultServeMux を使うが、ここでは自分で作った mux を渡す。
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
