# Settlement Tracker（分割債務・解決金 進捗管理＆自動リマインダーシステム）

個人間の分割合意金（離婚解決金・示談金・個人間融資など）における「毎月の支払期日管理」「入金実績の可視化」「期日到来・延滞時の自動リマインド通知」を一元管理するWebアプリケーションです。

> 📄 **詳細設計書（ER図・テーブル定義・全4API・ワイヤーフレーム・バッチ冪等設計）**: [docs/design.md](./docs/design.md)

## 📌 背景・解決したい課題（Why this project?）

個人間の分割支払い合意において、以下のような課題が頻繁に発生します。

1. **「給料日（月末営業日）」と「法的支払期限（暦上の月末日）」のズレによる認識差・振込忘れ**
   - 調停調書上の法的期限は「毎月末日限り（暦上の月末日 23:59 JST）」である一方、給与支給日は「月末営業日（土日祝の場合は直前の平日）」であり、この2軸の日付を正確に分離して管理する必要がある。
2. **支払進捗・残高と法定充当の不透明さ**
   - 「総額のうちいくら支払済みで、残り何回（何ヶ月）なのか」や、延滞後に一部入金があった場合の充当内訳（民法第489条：遅延損害金 → 元本）を正確に追跡しづらい。
3. **手動での催促・代理人連絡における心理的コストと計算負荷**
   - 期日当日や延滞発生時の確認・督促コストが大きく、延滞日数に応じた遅延損害金（日割り計算）を端数誤差なく算出したり、代理人弁護士へ状況を正確に共有したりする手間がかかる。

これらを解決するため、**2軸日付モデル（`payday` / `legal_due_date`）**、**整数演算による遅延損害金・民法第489条法定充当エンジン**、および**冪等性を担保した自動通知バッチ**を備えた管理システムを構築しています。

---

## 🛠 技術スタック

| カテゴリ | 使用技術 | 選定理由 |
| :--- | :--- | :--- |
| **Frontend** | Next.js (App Router), TypeScript, Tailwind CSS | ダッシュボードUIの高速な構築と型安全なフロントエンド開発のため |
| **Backend** | **Go (Gin)** | 金額計算（`math/big.Int` 整数演算による遅延損害金・法定充当）・日付/営業日計算の厳密性と、定期バッチ処理の高速・軽量な実行のため |
| **Database** | PostgreSQL 16, Docker Compose | トランザクション整合性と、複合ユニーク制約・CHECK制約による二重通知防止（冪等性担保）のため |
| **Testing** | Go standard `testing` (`-race`) | 閏年・土日祝・タイムゾーン跨ぎ・法定充当・オーバーフロー等の境界値単体テスト徹底のため |
| **CI/CD & Batch** | GitHub Actions | `main` への Push/PR のうち `backend/**` または `.github/workflows/backend-ci.yml` 変更時の `gofmt`・`go vet`・`go test -race` 自動実行（CI）、および毎日 9:00 JST 実行の定期リマインドバッチ（`.github/workflows/daily-notify.yml`）のため |
| **External API** | LINE Messaging API | 給料日・法的期限当日・延滞発生時のプッシュ通知配信（`X-Line-Retry-Key` 冪等対応）のため |

---

## ✨ 開発進捗・主な機能（MVP）

- [x] **システム基本設計・2軸日付モデル定義**（[docs/design.md](./docs/design.md)）
- [x] **Go バックエンド基盤 ＆ GitHub Actions CI**（`gofmt` / `go vet` / `go test -v -race ./...`）
- [x] **給料日（月末営業日・土日祝前倒し）算出エンジン＆単体テスト**（`domain.CalculateDueDate`）
- [x] **遅延損害金（日割り整数演算）＆民法第489条法定充当エンジン＆単体テスト**（`domain.CalculateLateFee` / `domain.ApplyPayment`）
- [x] **ローカル PostgreSQL 16 環境（Docker Compose）＆ 3テーブル初期マイグレーションSQL**
- [x] **リアル契約条件（全20回・総額200万円）の冪等 Seed データ投入スクリプト**
- [x] **REST API 実装（Gin）**: ヘルスチェック・サマリー取得・振込完了報告・着金承認/差し戻し
- [x] **LINE 自動リマインド通知バッチ（原子的予約・再試行・回復対応）＆ GitHub Actions Cron 構築**
- [ ] **Next.js 返済進捗ダッシュボード・延滞レッドアラート・弁護士送付用レポートコピーUI**

---

## 📐 コアロジック設計（実装済みドメイン層）

### 1. 給料日（月末営業日・土日祝前倒し）算出：`domain.CalculateDueDate`
```text
関数 CalculateDueDate(対象年, 対象月, タイムゾーン, 祝日判定関数):
  1. 不正な年・月をバリデーションする（loc が nil の場合は JST を既定値とする）
  2. 対象年・対象月の「暦上の最終日（月末日）」を生成する
  3. ループ処理:
     もし 判定日 が「土曜日」または「日曜日」または「祝日」である場合:
       判定日 を 1日前（前日）にずらす（前月へ跨いだらエラーで無限ループ防止）
     そうでなければ（平日の場合）:
       ループを抜ける
  4. 確定した給料日（payday）を返す
```

### 2. 遅延損害金（日割り・整数演算）：`domain.CalculateLateFee`
```text
関数 CalculateLateFee(未払元本, 年利率[万分率bps], 法的支払期限, 現在日時):
  1. 負の元本・範囲外の利率・ゼロ日時をバリデーションする
  2. 現在日時を法的支払期限（legal_due_date）のタイムゾーンに揃え、年月日単位に正規化する
  3. もし 現在日 <= 法的支払期限 または 未払元本 == 0 ならば (0円, 0日) を返す
  4. 延滞日数 = (現在日 - 法的支払期限) の暦日数差（Unix秒差分で算出）
  5. 遅延損害金 = Floor(未払元本 × 年利率[bps] × 延滞日数 ÷ (365 × 10000)) ※math/big.Int 整数演算
  6. (遅延損害金, 延滞日数) を返す
```

### 3. 民法第489条 法定充当＆ステータス判定：`domain.ApplyPayment`
```text
関数 ApplyPayment(予定元本, 発生遅延損害金, 累計支払額, 法的支払期限, 現在日時):
  1. 累計支払額を ①遅延損害金 → ②元本 の順に充当し、各充当済額・未払残額・過払い額を算出する
  2. 遅延損害金と元本がともに完済（合計未払残額 == 0）した場合のみ PAID とする
  3. 未払残額が残る場合は、現在日 > 法的支払期限 なら OVERDUE、期限内なら PENDING とする
```

---

## 📂 ディレクトリ構成

```text
.
├── .github/
│   └── workflows/
│       ├── backend-ci.yml                  # Go CI（gofmt / go vet / go test -race）
│       └── daily-notify.yml                # 毎日 09:00 JST 実行の定期通知バッチ（Cron + 手動実行）
├── backend/
│   ├── cmd/
│   │   ├── api/main.go                     # ローカル / コンテナ向け HTTP API サーバー
│   │   └── lambda/main.go                  # AWS Lambda (API Gateway HTTP API v2) アダプタ
│   ├── internal/
│   │   ├── config/                         # 環境変数ローダー・バリデーション
│   │   ├── db/                             # PostgreSQL コネクションプール（pgxpool）
│   │   ├── domain/
│   │   │   ├── due_date.go / due_date_test.go           # 月末営業日（給料日）算出ロジック＆テスト
│   │   │   ├── late_fee.go / late_fee_test.go           # 遅延損害金（整数演算）ロジック＆テスト
│   │   │   └── appropriation.go / appropriation_test.go # 民法第489条 法定充当ロジック＆テスト
│   │   ├── handler/                        # HTTP ハンドラ・X-Batch-Secret 認証ミドルウェア
│   │   ├── line/                           # LINE Messaging API クライアント（X-Line-Retry-Key 対応）
│   │   ├── repository/                     # PostgreSQL データアクセス（行ロック・原子的予約）
│   │   ├── router/                         # Gin ルーティング定義
│   │   └── service/                        # サマリー・報告/承認・日次通知バッチのユースケース
│   ├── migrations/
│   │   ├── 000001_init_schema.{up,down}.sql
│   │   ├── 000002_add_payment_appropriation_columns.{up,down}.sql
│   │   ├── 000003_add_payment_late_fee_carryover.{up,down}.sql
│   │   └── 000004_add_notification_log_lease_and_retry_expiry.{up,down}.sql
│   ├── seeds/                              # リアル契約条件（全20回・200万円）冪等 Seed SQL
│   └── go.mod
├── docs/
│   └── design.md                           # システム基本設計書（DB・API・UI・バッチ）
├── infra/                                  # AWS CDK (TypeScript) インフラ定義
├── frontend/                               # Next.js ダッシュボードUI（構築予定）
├── .coderabbit.yaml                        # CodeRabbit AIレビュー設定
├── .env.example                            # 環境変数テンプレート
├── AGENTS.md                               # AI開発アシスタント行動ルール
├── docker-compose.yml                      # ローカル開発用 PostgreSQL 16
└── README.md
```

---

## 🚀 開発・テスト・マイグレーション手順

### 1. バックエンド単体テスト・静的解析（Go）

```bash
cd backend
go vet ./...
go test -v -race ./...
cd ..
```

### 2. ローカルDB環境（PostgreSQL）の起動・疎通確認

```bash
# 1. 環境変数ファイルをテンプレートから作成（ポート衝突時やパスワード変更時は .env を編集）
cp .env.example .env

# 2. PostgreSQL コンテナを起動（healthy になるまで待機）
docker compose up -d --wait

# 3. 起動・ヘルスチェック状態を確認
docker compose ps

# 4. psql で疎通確認
docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT version();"'

# 停止する場合（データはボリュームに保持されます）
docker compose down
```

### 3. DB マイグレーションの適用・ロールバック

#### 新規環境（初期構築時：全マイグレーションを順番に適用）
```bash
# 000001 -> 000002 -> 000003 -> 000004 の順に適用
for f in \
  backend/migrations/000001_init_schema.up.sql \
  backend/migrations/000002_add_payment_appropriation_columns.up.sql \
  backend/migrations/000003_add_payment_late_fee_carryover.up.sql \
  backend/migrations/000004_add_notification_log_lease_and_retry_expiry.up.sql; do
  docker compose exec -T postgres sh -c 'psql -v ON_ERROR_STOP=1 -1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < "$f"
done

# テーブル・列確認
docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "\d payments" -c "\d notification_logs"'
```

#### 既存環境（`000003` まで適用済みの場合：新版アプリ起動前に `000004` を適用）
```bash
# 新版の起動前に retry_key_issued_at / lease_owner / lease_expires_at 列を追加
docker compose exec -T postgres sh -c 'psql -v ON_ERROR_STOP=1 -1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < backend/migrations/000004_add_notification_log_lease_and_retry_expiry.up.sql
```

#### ロールバック（down：適用と逆順に実行）
```bash
for f in \
  backend/migrations/000004_add_notification_log_lease_and_retry_expiry.down.sql \
  backend/migrations/000003_add_payment_late_fee_carryover.down.sql \
  backend/migrations/000002_add_payment_appropriation_columns.down.sql \
  backend/migrations/000001_init_schema.down.sql; do
  docker compose exec -T postgres sh -c 'psql -v ON_ERROR_STOP=1 -1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < "$f"
done
```

### 4. ローカル API 起動・日次通知バッチ実行・本番設定手順

#### 4-1. ローカル API サーバー起動と手動実行
1. `.env` にランダム生成した `BATCH_SECRET`（例：`openssl rand -hex 32`）と `LINE_CHANNEL_ACCESS_TOKEN` を設定します（すでに固有の値を設定済みの場合はそのまま利用してください）。
2. `config.Load` はプロセス環境変数を参照するため、起動前に `.env` を読み込んでから API サーバーを起動します：
```bash
set -a
source .env
set +a
cd backend && go run ./cmd/api
```
3. 別ターミナルで `.env` を読み込んだうえで `POST /api/v1/batch/notify` を実行します（`target_date` は省略時は当日 JST、過去日の再実行可・未来日は 400 で拒否）：
```bash
set -a
source .env
set +a
curl -X POST http://127.0.0.1:8080/api/v1/batch/notify \
  -H "Content-Type: application/json" \
  -H "X-Batch-Secret: ${BATCH_SECRET}" \
  -d '{}'
```

#### 4-2. 通知先 LINE ユーザー ID の登録と送信結果確認
- Seed データ（`backend/seeds/001_seed_contract.sql`）の `contracts.line_user_id` は初期値 `NULL` です。**`line_user_id` が未登録の契約は通知対象からスキップ（`skipped_count` 加算）され、非 `SENT` の送信結果が発生しないため `daily-notify.yml` も成功終了します。**
- 実配信を行う前に、対象契約へ LINE ユーザー ID を登録してください：
```bash
docker compose exec postgres sh -c 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "UPDATE contracts SET line_user_id = '\''Uxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx'\'' WHERE id = '\''c1a2b3c4-0000-4000-8000-000000000001'\'';"'
```
- 実行後は API レスポンスの `processed_count` / `skipped_count` / `sent_notifications`（または GitHub Actions のログ）および `notification_logs` テーブルで配信結果を確認できます：
```bash
docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT payment_id, notified_date, notification_type, delivery_status, retry_count, updated_at FROM notification_logs ORDER BY created_at DESC LIMIT 20;"'
```

#### 4-3. 本番環境（AWS CDK Lambda ＆ GitHub Actions Cron）の設定
- **GitHub Actions Secrets は Lambda の環境変数へ自動反映されません。** 以下の双方に同じ `BATCH_SECRET` 等を設定してください：
  1. **AWS CDK デプロイ時（Lambda 側）**：`cdk deploy` の `NoEcho` パラメータ `DatabaseUrl`・`BatchSecret`・`LineChannelAccessToken` を渡してデプロイします（`BatchSecret` / `LineChannelAccessToken` を空のままデプロイした場合は安全側 fail-closed としてバッチ API は `503` を返します）。
  2. **GitHub リポジトリ Secrets（Cron 側：Settings → Secrets and variables → Actions）**：
     - `BATCH_API_URL`：CDK 出力 `ApiEndpoint`（デプロイ済み API のベース URL）
     - `BATCH_SECRET`：Lambda の `BatchSecret` パラメータと同じ認証シークレット
