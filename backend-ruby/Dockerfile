# [Go との対応] Go の Dockerfile と同じ構造だが、
# Go はコンパイルしてバイナリを作るのに対し、Ruby はソースコードをそのまま実行する。

FROM ruby:3.3-alpine

WORKDIR /app

# 依存gem のインストール（Go の go mod download に相当）
COPY Gemfile ./
RUN bundle install --without development test

COPY server.rb ./

EXPOSE 8080

# [Go との対応] Go は ./server という単一バイナリを実行するが、
# Ruby は ruby コマンドでソースファイルを直接実行する。
CMD ["ruby", "server.rb"]
