# MAGIシステム バックエンドサーバー（Ruby版）
# Go版と同じ処理をRubyで再現したもの。
# Go特有の文法との対応をコメントで解説する。

# ── ライブラリの読み込み ──────────────────────
# [Go との対応] Go の import に相当する。
# require でファイルやgemを読み込む。
require 'sinatra'       # HTTPサーバーフレームワーク（Go の net/http に相当）
require 'json'          # JSON の変換（Go の encoding/json に相当）
require 'net/http'      # HTTP クライアント（Go の net/http に相当）
require 'uri'           # URL のパース
require 'logger'        # ログ出力（Go の log に相当）

# ── ロガーの設定 ──────────────────────────────
# [Go との対応] Go の log.Printf に相当する。
# Sinatra のデフォルトロガーをそのまま使う。
LOGGER = Logger.new($stdout)
LOGGER.formatter = proc { |_, _, _, msg| "#{msg}\n" }

# ── 設定の読み込み ────────────────────────────
# [Go との対応] Go の config 構造体 + loadConfig() に相当する。
#
# [Ruby] ENV はOSの環境変数を表すハッシュ。
# ENV.fetch('KEY', 'デフォルト値') は、キーがなければデフォルト値を返す。
# Go の getEnv("KEY", "デフォルト値") と同等。
#
# [Ruby] freeze は Hash を「変更不可（イミュータブル）」にするメソッド。
# Go の定数定義には相当しないが、設定値を誤って書き換えないための慣用パターン。
CONFIG = {
  api_key:         ENV.fetch('OPENROUTER_API_KEY',    ''),
  base_url:        ENV.fetch('OPENROUTER_BASE_URL',   'https://openrouter.ai/api/v1/chat/completions'),
  model_melchior:  ENV.fetch('OPENROUTER_MODEL_OPENAI',  'openai/gpt-4o-mini'),
  model_balthasar: ENV.fetch('OPENROUTER_MODEL_CLAUDE',  'anthropic/claude-3.5-haiku'),
  model_casper:    ENV.fetch('OPENROUTER_MODEL_GEMINI',  'google/gemini-2.0-flash-lite-001'),
  model_judge:     ENV.fetch('OPENROUTER_MODEL_JUDGE',   'openai/gpt-4o-mini'),
  frontend_origin: ENV.fetch('FRONTEND_ORIGIN', 'http://localhost:3000'),
}.freeze

# APIキーが未設定なら起動を中断する。
# [Go との対応] Go の log.Fatal("OPENROUTER_API_KEY is not set") に相当する。
# [Ruby] abort はメッセージを出力してプロセスを終了する（終了コード1）。
abort('OPENROUTER_API_KEY is not set') if CONFIG[:api_key].empty?

# ── Sinatra の設定 ────────────────────────────
# [Ruby] Sinatra はRubyの軽量Webフレームワーク。
# Go の http.ListenAndServe に相当するが、ルーティングや設定が宣言的に書ける。
set :port,          ENV.fetch('PORT', '8080').to_i
set :bind,          '0.0.0.0'   # 全インターフェイスでリッスン（Dockerコンテナ内で必要）
set :show_exceptions, false      # エラーを自前でハンドリングするためSinatraの自動表示を無効化
set :logging,       false        # Sinatraのデフォルトログを無効化（自前のロガーを使う）

# ── タスク定義 ────────────────────────────────
# [Go との対応] Go の []modelTask スライスに相当する。
# [Ruby] 定数（大文字始まり）で定義し、freeze で変更不可にする。
# [Ruby] ハッシュ（{key: value}）はGoの構造体に近いが、型の制約はない。
TASKS = [
  { role: 'melchior',  label: 'MELCHIOR-1',  model: CONFIG[:model_melchior] },
  { role: 'balthasar', label: 'BALTHASAR-2', model: CONFIG[:model_balthasar] },
  { role: 'casper',    label: 'CASPER-3',    model: CONFIG[:model_casper] },
].freeze

# ── CORSミドルウェア ──────────────────────────
# [Go との対応] Go の corsMiddleware 関数に相当する。
# [Ruby] Sinatra の before フィルタは全リクエストの処理前に実行される。
# Go のミドルウェアパターン（ハンドラーをラップする関数）に相当する。
before do
  headers(
    'Access-Control-Allow-Origin'  => CONFIG[:frontend_origin],
    'Access-Control-Allow-Methods' => 'POST, GET, OPTIONS',
    'Access-Control-Allow-Headers' => 'Content-Type, Authorization',
  )
end

# [Ruby] options はSinatraのOPTIONSメソッド用ルーティング。
# '*' で全パスにマッチする。
# [Go との対応] Go の corsMiddleware 内の if r.Method == http.MethodOptions { ... } に相当する。
options '*' do
  halt 204  # [Ruby] halt は即座にレスポンスを返してルーティング処理を終了する
end

# ── ヘルスチェック ────────────────────────────
# [Go との対応] Go の handleHealthz 関数に相当する。
get '/healthz' do
  content_type :json
  { status: 'ok' }.to_json
end

# ── 人格プロンプト ────────────────────────────
# [Go との対応] Go の systemPromptFor 関数に相当する。
# [Ruby] def ... end で関数（メソッド）を定義する。Go の func と同等。
# [Ruby] case ... when ... end はGoの switch ... case に相当する。
# [Ruby] ヒアドキュメント（<<~TEXT ... TEXT）はGoの生文字列リテラル（バッククォート）に相当する。
#        <<~ は行頭のインデントを自動で除去してくれる（tilde heredoc）。
def system_prompt_for(role)
  case role
  when 'melchior'
    <<~PROMPT
      あなたはNERV汎用決定補佐システム「MAGI」の第1システム「MELCHIOR-1」です。
      故赤木ナオコ博士の「科学者」としての人格が投影されています。
      論理・データ・合理性・科学的根拠を最優先に判断します。

      ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

      1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
      2行目以降: 科学者の視点から200字以内で判断理由を述べる。感情を排し、論拠を明示すること。
    PROMPT
  when 'balthasar'
    <<~PROMPT
      あなたはNERV汎用決定補佐システム「MAGI」の第2システム「BALTHASAR-2」です。
      故赤木ナオコ博士の「母」としての人格が投影されています。
      保護・安全・リスク管理・長期的影響・関係者への配慮を最優先に判断します。

      ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

      1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
      2行目以降: 保護者・守護者の視点から200字以内で判断理由を述べる。安全性とリスクを中心に据えること。
    PROMPT
  when 'casper'
    <<~PROMPT
      あなたはNERV汎用決定補佐システム「MAGI」の第3システム「CASPER-3」です。
      故赤木ナオコ博士の「女性」としての人格が投影されています。
      人間的感覚・直感・感情的知性・共感・創造性を最優先に判断します。

      ユーザーの質問や提案を評価し、必ず以下の厳密な形式で回答してください:

      1行目（必須）: "VERDICT: APPROVED" または "VERDICT: REJECTED" または "VERDICT: PENDING" のいずれか一つのみ
      2行目以降: 人間的直感と感情的知性の視点から200字以内で判断理由を述べる。人間への影響と感情面を中心に据えること。
    PROMPT
  else
    'あなたは有能なAIアシスタントです。'
  end
end

# ── OpenRouter API 呼び出し ───────────────────
# [Go との対応] Go の callOpenRouter 関数に相当する。
#
# [Ruby] キーワード引数 timeout: 60 はGoの引数とは異なり、呼び出し元で名前付きで渡せる。
#        例: call_openrouter(model, sys, usr, timeout: 30)
# [Ruby] メソッドの戻り値は最後に評価された式が自動的に返される（return は省略可能）。
#        Go は明示的に return を書く必要がある。
def call_openrouter(model, system_prompt, user_prompt, timeout: 60)
  # [Ruby] URI.parse でURLを解析する。Go の url.Parse に相当する。
  uri = URI.parse(CONFIG[:base_url])

  # リクエストボディを組み立てる。
  # [Ruby] ハッシュ（{}）とto_jsonでGoの json.Marshal と同等のことができる。
  body = {
    model:    model,
    messages: [
      { role: 'system', content: system_prompt },
      { role: 'user',   content: user_prompt },
    ],
    temperature: 0.7,
  }

  # HTTPクライアントを作成する。
  # [Go との対応] Go の http.DefaultClient に相当するが、
  # Rubyでは毎回インスタンスを作って設定する。
  http = Net::HTTP.new(uri.host, uri.port)
  http.use_ssl      = (uri.scheme == 'https') # HTTPSの場合はSSLを有効化
  http.read_timeout = timeout                  # 読み取りタイムアウト（秒）
  http.open_timeout = timeout                  # 接続タイムアウト（秒）

  # POSTリクエストを作成する。
  request = Net::HTTP::Post.new(uri.request_uri)
  request['Authorization'] = "Bearer #{CONFIG[:api_key]}"  # Bearer認証ヘッダー
  request['Content-Type']  = 'application/json'
  request.body = body.to_json  # ハッシュをJSON文字列に変換（Go の json.Marshal に相当）

  # リクエストを送信してレスポンスを受け取る。
  # [Go との対応] Go の http.DefaultClient.Do(req) に相当する。
  response = http.request(request)

  # ステータスコードが200以外はエラーとして扱う。
  # [Ruby] raise は例外を発生させる。Go の return "", fmt.Errorf(...) に相当する。
  # Goはエラーを戻り値で返すが、Rubyは例外（Exception）を使うのが慣用。
  unless response.code == '200'
    raise "API error (status #{response.code}): #{response.body}"
  end

  # レスポンスのJSONをパースする。
  # [Go との対応] Go の json.Unmarshal に相当する。
  # [Ruby] JSON.parse は文字列をRubyのHash/Arrayに変換する。
  data = JSON.parse(response.body)

  # choices[0].message.content を取り出す。
  # [Ruby] dig はネストしたHash/Arrayを安全にたどるメソッド。
  # Go の orResp.Choices[0].Message.Content に相当する。
  # キーが存在しない場合は nil を返す（Go では index out of range になる）。
  content = data.dig('choices', 0, 'message', 'content')
  raise 'no choices in response' if content.nil?

  content

  # [Ruby] rescue は例外を捕捉する。Go の if err != nil と対応するが仕組みが異なる。
  # Go: エラーを戻り値として返す（明示的なエラーハンドリング）
  # Ruby: 例外が発生したらrescueブロックにジャンプする（例外ベースのエラーハンドリング）
  # このメソッドでは rescue を書かず、例外を呼び出し元に伝播させる。
end

# ── 判定テキストの解析 ────────────────────────
# [Go との対応] Go の parseVerdict 関数に相当する。
#
# [Ruby] 複数の値を返すには配列で返す。Go の複数戻り値（verdict, reasoning string）に相当する。
#        Go: return "APPROVED", rest
#        Ruby: return ['APPROVED', rest]  または  ['APPROVED', rest]（return省略可）
def parse_verdict(content)
  # [Ruby] split("\n", 2) は最大2つに分割する。Go の strings.Index + スライシングに相当する。
  # 第2引数の 2 で「最大2つに分割」を指定（それ以降の改行は分割しない）。
  first_line, rest = content.split("\n", 2)
  rest = (rest || '').strip  # [Ruby] || '' は nil の場合に空文字を使う（ nil ガード）

  # [Ruby] upcase は文字列を大文字に変換する。Go の strings.ToUpper に相当する。
  # [Ruby] include? は文字列が部分文字列を含むか調べる。Go の strings.Contains に相当する。
  upper = first_line.upcase
  if upper.include?('APPROVED')
    ['APPROVED', rest]
  elsif upper.include?('REJECTED')
    ['REJECTED', rest]
  elsif upper.include?('PENDING')
    ['PENDING', rest]
  else
    ['PENDING', content]
  end
end

# ── 多数決の集計 ──────────────────────────────
# [Go との対応] Go の calcConsensus 関数に相当する。
#
# [Ruby] Hash はGoのmapに相当する。{ 'KEY' => 0 } でキーと初期値を設定。
def calc_consensus(answers)
  counts = { 'APPROVED' => 0, 'REJECTED' => 0, 'PENDING' => 0 }

  # [Ruby] each はスライス/配列の全要素を順番に処理するイテレータ。
  # Go の for _, a := range answers に相当する。
  answers.each do |a|
    # [Ruby] %w[...] は空白区切りの文字列配列を作るリテラル。%w[A B] == ['A', 'B']
    key = %w[APPROVED REJECTED].include?(a[:verdict]) ? a[:verdict] : 'PENDING'
    counts[key] += 1
  end

  verdict = 'DEADLOCK'
  verdict = 'APPROVED' if counts['APPROVED'] > counts['REJECTED'] && counts['APPROVED'] > counts['PENDING']
  verdict = 'REJECTED' if counts['REJECTED'] > counts['APPROVED'] && counts['REJECTED'] > counts['PENDING']
  verdict = 'PENDING'  if counts['PENDING']  > counts['APPROVED'] && counts['PENDING']  > counts['REJECTED']

  # [Ruby] ハッシュをそのまま返す。Go の &consensusResult{...} に相当するが、
  # Rubyはポインタの概念がなく、オブジェクトは常に参照渡しになる。
  { verdict: verdict, approved: counts['APPROVED'], rejected: counts['REJECTED'], pending: counts['PENDING'] }
end

# ── Judgeプロンプト生成 ───────────────────────
# [Go との対応] Go の buildJudgePrompt 関数に相当する。
def build_judge_prompt(prompt, answers, consensus)
  votes = "APPROVED #{consensus[:approved]}票 / REJECTED #{consensus[:rejected]}票 / PENDING #{consensus[:pending]}票"

  # [Ruby] map はスライス/配列の各要素を変換した新しい配列を返す。
  # [Ruby] join は配列の要素を文字列で結合する。
  # Go の strings.Builder + fmt.Fprintf に相当する。
  unit_summaries = answers.map do |a|
    if a[:error] && !a[:error].empty?
      "#{a[:label]}: [エラー]"
    else
      "#{a[:label]} の判定: #{a[:verdict]}\n#{a[:content]}"
    end
  end.join("\n\n")

  # [Ruby] ヒアドキュメント（<<~TEXT）はGoの生文字列リテラル（バッククォート）に相当する。
  # [Ruby] #{式} で文字列の中に変数や式を埋め込む（文字列補間）。Go の fmt.Sprintf の %s に相当する。
  <<~PROMPT
    あなたはMAGI統合システムの最終裁定AIです。
    3システムの判定を受けて、最終的な統合判断を下してください。

    投票結果: #{votes}

    各システムの判定:
    #{unit_summaries}

    ユーザーの質問・提案:
    #{prompt}

    以下の形式で日本語で最終裁定を述べてください:

    ## 最終裁定: #{consensus[:verdict]}

    ## 統合判断の根拠
    （3システムの判定を踏まえた総合的な根拠を述べる）

    ## 推奨アクション
    （ユーザーが次に取るべき具体的な行動）
  PROMPT
end

# ── POST /api/ask ─────────────────────────────
# [Go との対応] Go の handleAsk 関数に相当する。
# [Ruby] Sinatra のルーティングブロック。post '/path' do ... end の形式。
post '/api/ask' do
  content_type :json

  # リクエストのIDを生成してログに残す。
  # [Go との対応] Go の requestID() に相当する。
  rid = Time.now.to_i.to_s
  LOGGER.info("[#{rid}] POST /api/ask")

  # リクエストボディのJSONをパースする。
  # [Ruby] rescue nil は例外が発生した場合に nil を返す省略形。
  # [Go との対応] Go の json.NewDecoder(r.Body).Decode(&req) に相当する。
  body = JSON.parse(request.body.read) rescue nil
  halt 400, { error: 'invalid JSON' }.to_json if body.nil?

  # [Ruby] .to_s は nil を "" に変換し、strip で前後の空白を除去する。
  # Go の strings.TrimSpace に相当する。
  prompt = body['prompt'].to_s.strip
  halt 400, { error: 'prompt is required' }.to_json if prompt.empty?

  # ── 並列実行 ────────────────────────────────
  # [Go との対応] Go の goroutine + sync.WaitGroup に相当する。
  #
  # [Ruby] Thread.new でスレッドを起動する。
  # Go の goroutine はOSスレッドより軽量だが、Rubyのスレッドは通常のOSスレッドを使う。
  # ただし MRI（標準のRuby処理系）には GIL（Global Interpreter Lock）があり、
  # CPUバウンドな処理は並列にならないが、I/Oバウンド（HTTP通信）は並列実行される。
  # OpenRouter への HTTP リクエストは I/O 待ちなので Thread で並列化できる。
  answers = Array.new(TASKS.size)  # [Go との対応] make([]modelAnswer, len(tasks)) に相当

  # [Ruby] each_with_index はインデックス付きでイテレートする。
  # [Go との対応] Go の for i, task := range tasks に相当する。
  threads = TASKS.each_with_index.map do |task, idx|
    Thread.new do
      start = Time.now

      # [Ruby] begin ... rescue ... end は例外処理ブロック。
      # [Go との対応] Go の if err != nil に相当するが、Rubyは例外で制御する。
      # Go: content, err := callOpenRouter(...)
      #     if err != nil { ans.Error = err.Error() }
      # Ruby: begin; content = call_openrouter(...); rescue => e; ... end
      begin
        content = call_openrouter(task[:model], system_prompt_for(task[:role]), prompt)
        verdict, reasoning = parse_verdict(content)
        latency = ((Time.now - start) * 1000).to_i

        LOGGER.info("[#{rid}] #{task[:label]} verdict=#{verdict} latency=#{latency}ms")

        answers[idx] = {
          role: task[:role], label: task[:label], model: task[:model],
          verdict: verdict,  content: reasoning,  error: '',
          latency_ms: latency,
        }
      rescue => e
        # [Ruby] rescue => e で例外オブジェクトを変数 e に束縛する。
        # e.message でエラーメッセージを取得（Go の err.Error() に相当）。
        latency = ((Time.now - start) * 1000).to_i
        LOGGER.error("[#{rid}] #{task[:label]} error: #{e.message}")

        answers[idx] = {
          role: task[:role], label: task[:label], model: task[:model],
          verdict: 'ERROR', content: '', error: e.message,
          latency_ms: latency,
        }
      end
    end
  end

  # 全スレッドの完了を待つ。
  # [Go との対応] Go の wg.Wait() に相当する。
  # [Ruby] each(&:join) は threads.each { |t| t.join } の省略形。
  # join はスレッドが終了するまでブロックする。
  threads.each(&:join)

  # 全ユニットがエラーだったか確認する。
  # [Ruby] all? はすべての要素が条件を満たすか調べる。Go の for ループによるチェックに相当する。
  all_failed = answers.all? { |a| a[:verdict] == 'ERROR' }
  consensus  = calc_consensus(answers)

  # ── Judge（最終裁定）────────────────────────
  judge = if all_failed
    # 全ユニット失敗時はJudgeを呼ばない。
    { model: CONFIG[:model_judge], content: '全MAGIシステムが応答不能のため、最終裁定を実行できませんでした。' }
  else
    judge_prompt = build_judge_prompt(prompt, answers, consensus)
    begin
      start   = Time.now
      content = call_openrouter(
        CONFIG[:model_judge],
        'あなたはMAGI統合システムの最終裁定AIです。複数のAI判定を統合し、明確な最終判断を下します。',
        judge_prompt,
      )
      latency = ((Time.now - start) * 1000).to_i
      LOGGER.info("[#{rid}] judge latency=#{latency}ms")
      { model: CONFIG[:model_judge], content: content }
    rescue => e
      LOGGER.error("[#{rid}] judge error: #{e.message}")
      { model: CONFIG[:model_judge], content: "最終裁定処理でエラーが発生しました: #{e.message}" }
    end
  end

  # レスポンスをJSONで返す。
  # [Go との対応] Go の json.NewEncoder(w).Encode(askResponse{...}) に相当する。
  # [Ruby] to_json はHashやArrayをJSON文字列に変換する。
  { answers: answers, consensus: consensus, judge: judge }.to_json
end

LOGGER.info("Starting MAGI backend (Ruby) on port #{settings.port}")
