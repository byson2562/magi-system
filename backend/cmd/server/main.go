package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type config struct {
	apiKey         string
	baseURL        string
	modelMelchior  string
	modelBalthasar string
	modelCasper    string
	modelJudge     string
	port           string
	frontendOrigin string
}

type askRequest struct {
	Prompt string `json:"prompt"`
}

// verdict is one of: APPROVED / REJECTED / PENDING / ERROR
type modelAnswer struct {
	Role      string `json:"role"`
	Label     string `json:"label"`
	Model     string `json:"model"`
	Verdict   string `json:"verdict"`
	Content   string `json:"content"`
	Error     string `json:"error"`
	LatencyMS int64  `json:"latency_ms"`
}

type consensusResult struct {
	Verdict  string `json:"verdict"` // APPROVED / REJECTED / PENDING / DEADLOCK
	Approved int    `json:"approved"`
	Rejected int    `json:"rejected"`
	Pending  int    `json:"pending"`
}

type judgeResult struct {
	Model   string `json:"model"`
	Content string `json:"content"`
}

type askResponse struct {
	Answers   []modelAnswer    `json:"answers"`
	Consensus *consensusResult `json:"consensus,omitempty"`
	Judge     *judgeResult     `json:"judge,omitempty"`
}

type orMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type orRequest struct {
	Model       string      `json:"model"`
	Messages    []orMessage `json:"messages"`
	Temperature float64     `json:"temperature"`
}

type orChoice struct {
	Message orMessage `json:"message"`
}

type orResponse struct {
	Choices []orChoice `json:"choices"`
}

type modelTask struct {
	role   string
	label  string
	model  string
	system string
}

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

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func requestID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func callOpenRouter(ctx context.Context, cfg config, model, systemPrompt, userPrompt string) (string, error) {
	body := orRequest{
		Model: model,
		Messages: []orMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0.7,
	}

	b, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.baseURL, bytes.NewReader(b))
	if err != nil {
		return "", fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("http do: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(respBytes))
	}

	var orResp orResponse
	if err := json.Unmarshal(respBytes, &orResp); err != nil {
		return "", fmt.Errorf("unmarshal: %w", err)
	}
	if len(orResp.Choices) == 0 {
		return "", fmt.Errorf("no choices in response")
	}
	return orResp.Choices[0].Message.Content, nil
}

// parseVerdict extracts APPROVED/REJECTED/PENDING from the first line and
// returns the verdict and the remaining reasoning text separately.
func parseVerdict(content string) (verdict, reasoning string) {
	idx := strings.Index(content, "\n")
	var firstLine, rest string
	if idx == -1 {
		firstLine = content
	} else {
		firstLine = content[:idx]
		rest = strings.TrimSpace(content[idx+1:])
	}

	upper := strings.ToUpper(firstLine)
	switch {
	case strings.Contains(upper, "APPROVED"):
		return "APPROVED", rest
	case strings.Contains(upper, "REJECTED"):
		return "REJECTED", rest
	case strings.Contains(upper, "PENDING"):
		return "PENDING", rest
	default:
		// Verdict not found in first line — treat full content as reasoning
		return "PENDING", content
	}
}

func calcConsensus(answers []modelAnswer) *consensusResult {
	var approved, rejected, pending int
	for _, a := range answers {
		switch a.Verdict {
		case "APPROVED":
			approved++
		case "REJECTED":
			rejected++
		default:
			pending++
		}
	}

	verdict := "DEADLOCK"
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

func buildJudgePrompt(prompt string, answers []modelAnswer, cs *consensusResult) string {
	votes := fmt.Sprintf("APPROVED %d票 / REJECTED %d票 / PENDING %d票", cs.Approved, cs.Rejected, cs.Pending)

	var sb strings.Builder
	for _, a := range answers {
		if a.Error != "" {
			fmt.Fprintf(&sb, "%s: [エラー]\n", a.Label)
		} else {
			fmt.Fprintf(&sb, "%s の判定: %s\n%s\n\n", a.Label, a.Verdict, a.Content)
		}
	}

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

// systemPromptFor returns a MAGI personality prompt for each unit.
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

func handleAsk(cfg config) http.HandlerFunc {
	tasks := []modelTask{
		{role: "melchior", label: "MELCHIOR-1", model: cfg.modelMelchior},
		{role: "balthasar", label: "BALTHASAR-2", model: cfg.modelBalthasar},
		{role: "casper", label: "CASPER-3", model: cfg.modelCasper},
	}

	return func(w http.ResponseWriter, r *http.Request) {
		rid := requestID()
		log.Printf("[%s] POST /api/ask", rid)

		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req askRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid JSON"})
			return
		}

		if strings.TrimSpace(req.Prompt) == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "prompt is required"})
			return
		}

		answers := make([]modelAnswer, len(tasks))
		var wg sync.WaitGroup

		for i, task := range tasks {
			wg.Add(1)
			go func(idx int, t modelTask) {
				defer wg.Done()

				ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
				defer cancel()

				system := systemPromptFor(t.role)
				start := time.Now()
				content, err := callOpenRouter(ctx, cfg, t.model, system, req.Prompt)
				latency := time.Since(start).Milliseconds()

				ans := modelAnswer{
					Role:      t.role,
					Label:     t.label,
					Model:     t.model,
					LatencyMS: latency,
				}
				if err != nil {
					log.Printf("[%s] %s error: %v", rid, t.label, err)
					ans.Verdict = "ERROR"
					ans.Error = err.Error()
				} else {
					verdict, reasoning := parseVerdict(content)
					log.Printf("[%s] %s verdict=%s latency=%dms", rid, t.label, verdict, latency)
					ans.Verdict = verdict
					ans.Content = reasoning
				}
				answers[idx] = ans
			}(i, task)
		}

		wg.Wait()

		allFailed := true
		for _, a := range answers {
			if a.Verdict != "ERROR" {
				allFailed = false
				break
			}
		}

		cs := calcConsensus(answers)

		var judge *judgeResult
		if !allFailed {
			judgePrompt := buildJudgePrompt(req.Prompt, answers, cs)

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
			judge = &judgeResult{Model: cfg.modelJudge, Content: "全MAGIシステムが応答不能のため、最終裁定を実行できませんでした。"}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(askResponse{Answers: answers, Consensus: cs, Judge: judge})
	}
}

func corsMiddleware(origin string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func main() {
	cfg := loadConfig()
	if cfg.apiKey == "" {
		log.Fatal("OPENROUTER_API_KEY is not set")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ask", corsMiddleware(cfg.frontendOrigin, handleAsk(cfg)))
	mux.HandleFunc("/healthz", handleHealthz)

	addr := ":" + cfg.port
	log.Printf("Starting MAGI backend on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
