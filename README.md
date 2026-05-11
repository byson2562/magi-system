# MAGI SYSTEM

マギシステム — 1つの質問を OpenAI / Claude / Gemini の3モデルに並列で投げ、統合判定を返すローカル Web アプリ。

```
MELCHIOR  (OpenAI)   ─┐
BALTHASAR (Claude)   ─┼─→  FINAL JUDGE
CASPER    (Gemini)   ─┘
```

## アーキテクチャ

```
Browser (localhost:3000)
    │  HTTP POST /api/ask
    ▼
[Next.js Frontend]  ──────────────────────────────
    │  fetch http://localhost:8080/api/ask
    ▼
[Go Backend]
    ├── goroutine → OpenRouter (OpenAI model)
    ├── goroutine → OpenRouter (Claude model)
    ├── goroutine → OpenRouter (Gemini model)
    └── Judge call → OpenRouter (Judge model)
```

- **Frontend**: Next.js 14 (App Router)
- **Backend**: Go 1.22 (標準ライブラリのみ)
- **LLM プロバイダ**: OpenRouter API（OpenAI Chat Completions 互換）
- **コンテナ**: Docker / Docker Compose

## 必要なもの

- Docker & Docker Compose
- OpenRouter アカウントと API キー（https://openrouter.ai/keys）
- クレジット残高（各モデルの呼び出しごとにトークン料金が発生します）

## セットアップ

### 1. OpenRouter API キーを取得する

https://openrouter.ai/keys にアクセスしてキーを生成してください。

### 2. `.env` ファイルを作成する

```bash
cp .env.example .env
```

`.env` を開き、`OPENROUTER_API_KEY` に取得したキーを設定します：

```
OPENROUTER_API_KEY=sk-or-xxxxxxxxxxxxxxxxxxxx
```

> **重要**: `.env` は `.gitignore` に含まれています。絶対に Git にコミットしないでください。

### 3. Docker Compose で起動する

```bash
docker compose up --build
```

初回はイメージビルドに数分かかります。

### 4. ブラウザで開く

http://localhost:3000

質問を入力して「ASK」を押すと、3モデルの回答と統合判定が表示されます。

## モデル ID の変更方法

`.env` の以下の変数を OpenRouter のモデル ID で書き換えてください。

```
OPENROUTER_MODEL_OPENAI=openai/gpt-4o-mini
OPENROUTER_MODEL_CLAUDE=anthropic/claude-3.5-haiku
OPENROUTER_MODEL_GEMINI=google/gemini-flash-1.5
OPENROUTER_MODEL_JUDGE=openai/gpt-4o-mini
```

利用可能なモデル ID は https://openrouter.ai/models で確認してください。
変更後は `docker compose up --build` で再起動が必要です。

## API エンドポイント

| Method | Path       | 説明                         |
|--------|------------|------------------------------|
| POST   | /api/ask   | 3モデルに質問して統合判定を返す |
| GET    | /healthz   | ヘルスチェック               |

### POST /api/ask

**Request:**
```json
{ "prompt": "質問テキスト" }
```

**Response:**
```json
{
  "answers": [
    {
      "role": "openai",
      "label": "MELCHIOR / OpenAI",
      "model": "openai/gpt-4o-mini",
      "content": "...",
      "error": "",
      "latency_ms": 1234
    }
  ],
  "judge": {
    "model": "openai/gpt-4o-mini",
    "content": "## 統合結論\n..."
  }
}
```

## よくあるエラー

### APIキー未設定
```
OPENROUTER_API_KEY is not set
```
`.env` に `OPENROUTER_API_KEY` が設定されているか確認してください。

### OpenRouter のクレジット不足
```
API error (status 402): ...
```
https://openrouter.ai/credits でクレジットを追加してください。

### モデル ID が存在しない
```
API error (status 404): ...
```
https://openrouter.ai/models でモデル ID を確認し、`.env` を修正してください。

### CORS エラー
ブラウザのコンソールに `CORS` エラーが出る場合：
- バックエンドが `http://localhost:8080` で起動しているか確認
- `FRONTEND_ORIGIN` が `http://localhost:3000` になっているか確認

## 今後の拡張案

- **ストリーミング対応** — SSE (Server-Sent Events) でリアルタイム表示
- **会話履歴の保存** — SQLite / PostgreSQL にセッションを永続化
- **モデルの ON/OFF** — UI からモデルを選択して呼び出す
- **Judge を任意実行に** — Judge ボタンを別途設けて任意タイミングで実行
- **LiteLLM への移行** — バックエンドを LiteLLM Proxy に置き換えて多プロバイダ対応
- **認証** — JWT / セッション管理の追加
- **レート制限** — バックエンドに IP ベースのレートリミット実装
