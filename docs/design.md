# システム基本設計書（DB・API・画面仕様・エッジケース定義）

関連Issue: `#1`, `#18`

本ドキュメントでは、MVP開発におけるデータ構造（DB）、APIインターフェース、画面ワイヤーフレーム、およびエッジケース（営業日計算・ステータス遷移・二重通知防止）の仕様を定義する。

> **ドメインモデルの2軸日付設計（実運用要件）**:
> 調停調書上の法的支払期限は「毎月末日限り（暦上の月末日 23:59 JST）」である一方、支払者の給与支給日は「月末営業日（土日祝の場合は直前の平日）」である。この実運用上の差異を正確に表現するため、各月の支払いに対して以下の2つの日付を分離して管理する。
> - **`payday`（給料日・月末営業日）**: 先行リマインド通知（`PAYDAY_REMIND`）および「給料日経過・未入金」可視化の基準日
> - **`legal_due_date`（法的支払期限・暦上の月末日）**: 法的延滞（`OVERDUE`）の判定基準および遅延損害金の起算基準日（翌日以降から発生）

---

## 1. DB設計（ER図・テーブル定義）

### 1.1 ER図

```mermaid
erDiagram
    contracts ||--o{ payments : "1対多（月次分割）"
    payments ||--o{ notification_logs : "1対多（日次通知履歴）"

    contracts {
        uuid id PK "契約ID"
        varchar title "契約名称（例：離婚解決金分割合意）"
        bigint total_amount "解決金総額（円）"
        bigint monthly_amount "月額支払額（円）"
        numeric late_fee_rate "遅延損害金年利（例：0.1460 = 14.6%）"
        int total_installments "総支払回数（ヶ月）"
        date start_date "支払開始年月（月初日）"
        varchar line_user_id "通知先LINEユーザーID"
        timestamp created_at "作成日時"
        timestamp updated_at "更新日時"
    }

    payments {
        uuid id PK "支払ID"
        uuid contract_id FK "契約ID"
        int installment_number "第N回（1〜総回数）"
        int target_year "対象年（例：2026）"
        int target_month "対象月（例：11）"
        date payday "給料日（土日祝前倒し計算済の月末営業日）"
        date legal_due_date "法的支払期限（暦上の月末日・調停調書基準）"
        bigint expected_amount "予定支払額（円）"
        bigint paid_amount "実支払額（円・デフォルト0）"
        varchar status "PENDING | REPORTED | PAID | OVERDUE"
        text report_note "支払者による振込報告メモ"
        timestamp reported_at "振込報告日時（支払者操作）"
        timestamp approved_at "着金承認日時（債権者操作）"
        timestamp created_at "作成日時"
        timestamp updated_at "更新日時"
    }

    notification_logs {
        uuid id PK "通知ログID"
        uuid payment_id FK "支払ID"
        date notified_date "通知実行日（YYYY-MM-DD）"
        varchar notification_type "PAYDAY_REMIND | DUE_TODAY | OVERDUE_REMIND"
        varchar delivery_status "PENDING | SENT | FAILED | UNKNOWN"
        uuid line_retry_key "LINE API冪等リトライキー（X-Line-Retry-Key）"
        int retry_count "再試行回数（デフォルト0）"
        text message_body "送信メッセージ本文"
        timestamp created_at "作成日時"
        timestamp updated_at "更新日時"
    }
```

---

### 1.2 テーブル定義・制約

#### ① `contracts`（契約マスタ）
契約全体の基本条件を保持するテーブル。

| カラム名 | データ型 | NULL | デフォルト | 制約・説明 |
| :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | NO | `gen_random_uuid()` | PRIMARY KEY |
| `title` | `VARCHAR(255)` | NO | - | 契約タイトル（例：`離婚解決金支払合意書`） |
| `total_amount` | `BIGINT` | NO | - | `CHECK (total_amount > 0)` 総額（円） |
| `monthly_amount` | `BIGINT` | NO | - | `CHECK (monthly_amount > 0)` 月々の支払額（円） |
| `late_fee_rate` | `NUMERIC(5, 4)` | NO | `0.1460` | 遅延損害金年利率（デフォルト年14.6% = `0.1460`） |
| `total_installments` | `INT` | NO | - | `CHECK (total_installments > 0)` 総支払回数 |
| `start_date` | `DATE` | NO | - | 初回支払対象月の1日 |
| `line_user_id` | `VARCHAR(128)` | YES | `NULL` | LINE Messaging API 送信先UserID |
| `created_at` | `TIMESTAMPTZ` | NO | `NOW()` | 作成日時 |
| `updated_at` | `TIMESTAMPTZ` | NO | `NOW()` | 更新日時 |

#### ② `payments`（月次支払い履歴・ステータス）
各月の給料日・法的支払期限と入金・承認ステータスを管理するテーブル。

| カラム名 | データ型 | NULL | デフォルト | 制約・説明 |
| :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | NO | `gen_random_uuid()` | PRIMARY KEY |
| `contract_id` | `UUID` | NO | - | FOREIGN KEY (`contracts.id`) ON DELETE CASCADE |
| `installment_number` | `INT` | NO | - | 第N回支払（`1`〜`total_installments`） |
| `target_year` | `INT` | NO | - | 対象年（例：`2026`） |
| `target_month` | `INT` | NO | - | `CHECK (target_month BETWEEN 1 AND 12)` |
| `payday` | `DATE` | NO | - | **月末営業日ロジック（土日祝前倒し）で算出された給料日** |
| `legal_due_date` | `DATE` | NO | - | **調停調書上の法的支払期限（暦上の月末日）** |
| `expected_amount` | `BIGINT` | NO | - | 当月の請求元本（円） |
| `paid_amount` | `BIGINT` | NO | `0` | 承認済みの累計支払額（円） |
| `status` | `VARCHAR(32)` | NO | `'PENDING'` | `'PENDING'`, `'REPORTED'`, `'PAID'`, `'OVERDUE'` |
| `report_note` | `TEXT` | YES | `NULL` | 支払者が振込報告時に入力したメモ（`POST /report` で保存） |
| `reported_at` | `TIMESTAMPTZ` | YES | `NULL` | 支払者が「振込完了報告」を行った日時 |
| `approved_at` | `TIMESTAMPTZ` | YES | `NULL` | 債権者が「着金確認・承認」を行った日時 |
| `created_at` | `TIMESTAMPTZ` | NO | `NOW()` | 作成日時 |
| `updated_at` | `TIMESTAMPTZ` | NO | `NOW()` | 更新日時 |

* **複合ユニーク制約**: `UNIQUE (contract_id, target_year, target_month)` （同一契約で同じ年月のレコード重複を防止）
* **日付整合性制約**: `CHECK (payday <= legal_due_date)` （給料日は常に法的支払期限以前であることを保証）

#### ③ `notification_logs`（通知履歴・二重送信防止テーブル）
CronバッチによるLINE通知の送信権予約と送信履歴を記録し、**同日の二重通知（冪等性）をDBレベルで担保**するテーブル。

| カラム名 | データ型 | NULL | デフォルト | 制約・説明 |
| :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | NO | `gen_random_uuid()` | PRIMARY KEY |
| `payment_id` | `UUID` | NO | - | FOREIGN KEY (`payments.id`) ON DELETE CASCADE |
| `notified_date` | `DATE` | NO | - | 通知実行日（JSTの `YYYY-MM-DD`） |
| `notification_type` | `VARCHAR(32)` | NO | - | `'PAYDAY_REMIND'`（給料日先行通知） / `'DUE_TODAY'`（法的期限当日） / `'OVERDUE_REMIND'`（延滞督促） |
| `delivery_status` | `VARCHAR(32)` | NO | `'PENDING'` | `'PENDING'`（送信予約） / `'SENT'`（送信成功） / `'FAILED'`（送信失敗） / `'UNKNOWN'`（結果不明） |
| `line_retry_key` | `UUID` | NO | `gen_random_uuid()` | LINE Messaging API の `X-Line-Retry-Key` に指定する冪等キー |
| `retry_count` | `INT` | NO | `0` | 再試行回数 |
| `message_body` | `TEXT` | NO | - | 実際に送信するメッセージ内容 |
| `created_at` | `TIMESTAMPTZ` | NO | `NOW()` | 作成日時 |
| `updated_at` | `TIMESTAMPTZ` | NO | `NOW()` | 更新日時 |

* **複合ユニーク制約（冪等性の要）**: `UNIQUE (payment_id, notified_date, notification_type)`
  * LINE API呼び出し前に `delivery_status = 'PENDING'` で原子的に送信権を予約することで、バッチ多重起動時の二重送信を防止する。

---

## 2. API設計（エンドポイント一覧）

ベースパス: `/api/v1`

| メソッド | パス | 概要 | 実行主体 |
| :--- | :--- | :--- | :--- |
| `GET` | `/api/v1/contracts/:id/summary` | ダッシュボード用の進捗サマリー・当月ステータス・支払履歴一覧を取得 | Frontend |
| `POST` | `/api/v1/payments/:id/report` | 支払者が「振込完了」を報告する（`PENDING`/`OVERDUE` → `REPORTED`） | Frontend (支払者) |
| `PATCH` | `/api/v1/payments/:id/approve` | 債権者が着金を確認し「承認」または「差し戻し」を行う | Frontend (債権者) |
| `POST` | `/api/v1/batch/notify` | 給料日・法的期限当日・延滞中の支払いを検知し、LINE催促通知を送信する | GitHub Actions (Cron) |

---

### 2.1 `GET /api/v1/contracts/:id/summary`（サマリー取得）

> **契約条件（実データ基準）**: 令和8年（2026年）3月末日〜令和9年（2027年）10月末日まで、毎月末日10万円（全20回・総額200万円）

#### Response (`200 OK`)
```json
{
  "contract": {
    "id": "c1a2b3c4-0000-4000-8000-000000000001",
    "title": "離婚解決金分割支払合意（令和8年3月〜令和9年10月）",
    "total_amount": 2000000,
    "monthly_amount": 100000,
    "late_fee_rate": 0.146,
    "paid_total_amount": 800000,
    "remaining_amount": 1200000,
    "progress_percentage": 40.0,
    "total_installments": 20,
    "paid_installments": 8,
    "remaining_installments": 12,
    "start_date": "2026-03-01",
    "estimated_completion_date": "2027-10-31"
  },
  "current_payment": {
    "id": "d1a2b3c4-0000-4000-8000-000000000009",
    "installment_number": 9,
    "target_year": 2026,
    "target_month": 11,
    "payday": "2026-11-30",
    "legal_due_date": "2026-11-30",
    "expected_amount": 100000,
    "paid_amount": 0,
    "late_fee_paid_amount": 0,
    "principal_paid_amount": 0,
    "remaining_principal_amount": 100000,
    "status": "OVERDUE",
    "overdue_days": 3,
    "late_fee_amount": 120,
    "total_billing_amount": 100120,
    "remaining_billing_amount": 100120,
    "report_note": null,
    "reported_at": null
  },
  "payments": [
    {
      "id": "d1a2b3c4-0000-4000-8000-000000000009",
      "installment_number": 9,
      "target_year": 2026,
      "target_month": 11,
      "payday": "2026-11-30",
      "legal_due_date": "2026-11-30",
      "expected_amount": 100000,
      "paid_amount": 0,
      "status": "OVERDUE",
      "report_note": null,
      "reported_at": null,
      "approved_at": null
    },
    {
      "id": "d1a2b3c4-0000-4000-8000-000000000008",
      "installment_number": 8,
      "target_year": 2026,
      "target_month": 10,
      "payday": "2026-10-30",
      "legal_due_date": "2026-10-31",
      "expected_amount": 100000,
      "paid_amount": 100000,
      "status": "PAID",
      "report_note": "10月分振込完了",
      "reported_at": "2026-10-31T18:00:00+09:00",
      "approved_at": "2026-10-31T19:00:00+09:00"
    }
  ]
}
```
※債権者は本エンドポイント（`GET /api/v1/contracts/:id/summary`）の `current_payment.report_note` および `payments[].report_note` から、支払者が報告時に入力したメモ（承認前・承認後とも保持）を取得・確認できる。

---

### 2.2 `POST /api/v1/payments/:id/report`（支払い報告）

リクエストで受け取った `note` は `payments.report_note` カラムに永続化される。

#### Request Body
```json
{
  "note": "11月分（第9回）、給与口座より振込完了しました"
}
```

#### Response (`200 OK`)
```json
{
  "id": "d1a2b3c4-0000-4000-8000-000000000009",
  "status": "REPORTED",
  "report_note": "11月分（第9回）、給与口座より振込完了しました",
  "reported_at": "2026-11-30T10:15:00+09:00",
  "message": "振込報告を受け付けました。債権者の着金確認をお待ちください。"
}
```

---

### 2.3 `PATCH /api/v1/payments/:id/approve`（着金承認・差し戻し）

#### 承認および充当ルール
1. **充当順序**: 承認された入金額（`paid_amount`）は、民法第489条（法定充当）に準拠し、**① 遅延損害金（`late_fee_amount`） → ② 元本（`expected_amount`）** の順で充当する。
2. **完済判定と未払残額の追跡**:
   - 累計支払額（`payments.paid_amount`）が承認時点の合計請求額（`total_billing_amount = expected_amount + late_fee_amount`）に達し、**遅延損害金と元本がともに完済した場合のみ `PAID` へ遷移**する。
   - 充当後に未払い残額（`remaining_billing_amount = total_billing_amount - paid_amount > 0`）が残る一部入金の場合は、`payments.paid_amount` に着金額を加算記録した上で **`PAID` へは遷移させず**、現在日が `legal_due_date` 内であれば `PENDING`、超過していれば `OVERDUE` に遷移させて未払残額を引き続き追跡する。
3. **差し戻し（`REJECT`）**: 着金が確認できない虚偽報告等の場合は `"action": "REJECT"` を指定し、`PENDING`（`legal_due_date` 超過時は `OVERDUE`）へ差し戻す。

#### Request Body
```json
{
  "action": "APPROVE",
  "paid_amount": 100000
}
```

#### Response (`200 OK`)
```json
{
  "id": "d1a2b3c4-0000-4000-8000-000000000009",
  "status": "PAID",
  "paid_amount": 100000,
  "remaining_billing_amount": 0,
  "approved_at": "2026-11-30T15:00:00+09:00"
}
```

---

### 2.4 `POST /api/v1/batch/notify`（Cron通知バッチ）

GitHub Actions の定期実行（毎日朝 9:00 JST）から叩かれるバッチ用エンドポイント。ヘッダー `X-Batch-Secret` で認証を行う。

#### Request Body (Optional)
```json
{
  "target_date": "2026-10-30"
}
```
※省略時はサーバー現在日（JST）を使用。テスト時に任意の日付を渡せる設計とする。

#### Response (`200 OK`)
```json
{
  "executed_date": "2026-10-30",
  "processed_count": 1,
  "sent_notifications": [
    {
      "payment_id": "d1a2b3c4-0000-4000-8000-000000000008",
      "notification_type": "PAYDAY_REMIND",
      "delivery_status": "SENT"
    }
  ],
  "skipped_count": 0
}
```

---

## 3. 画面構成・ワイヤーフレーム

### 3.1 ダッシュボード画面（通常時 / 延滞時レッドアラート）

```text
+---------------------------------------------------------------------------------+
|  ⚖️ Rikon Kaiketsukin Tracker                                [デモ/実戦モード切替] |
+---------------------------------------------------------------------------------+
|  🚨 【延滞警告】法的支払期限（2026-11-30）を 3日 超過しています！（OVERDUE時赤背景） |
|  現在発生している遅延損害金（年14.6%・日割り）: +¥120                             |
|  本日の合計請求額: ¥100,120          [ 📋 弁護士送付用レポートをコピー ]          |
+---------------------------------------------------------------------------------+
|                                                                                 |
|  📊 返済進捗サマリー（令和8年3月末〜令和9年10月末 / 全20回・総額200万円）          |
|  +----------------------+  +----------------------+  +------------------------+ |
|  | 支払済総額            |  | 残高（未払元本）      |  | 残り支払回数            | |
|  | ¥800,000             |  | ¥1,200,000           |  | あと 12 ヶ月            | |
|  +----------------------+  +----------------------+  +------------------------+ |
|                                                                                 |
|  進捗率: 40.0% (8 / 20回 完了)             法的完済期限: 2027年10月31日(日)       |
|  [████████████████░░░░░░░░░░░░░░░░░░░░]   （最終回給料日: 2027年10月29日(金)）    |
|                                                                                 |
+---------------------------------------------------------------------------------+
|  📅 今月の支払ステータス（2026年11月分 / 第9回）                                  |
|  +---------------------------------------------------------------------------+  |
|  | 給料日（月末営業日）: 2026-11-30 (月) / 法的支払期限: 2026-11-30 (月)       |  |
|  | ステータス: [ 延滞中 (OVERDUE) ]  請求額: ¥100,000 (+損害金 ¥120)           |  |
|  |                                                                           |  |
|  |  [ 💸 振込完了を報告する（元旦那用） ]   [ ✅ 着金を承認する（まゆこ用） ]   |  |
|  +---------------------------------------------------------------------------+  |
|                                                                                 |
|  📜 支払いスケジュール・履歴一覧（2026年3月〜2027年10月）                         |
|  | 回数 | 年月    | 給料日(営業日)  | 法的期限(月末日) | 金額     | 状態       | |
|  | #10  | 2026/12 | 2026-12-31 (木) | 2026-12-31 (木)  | ¥100,000 | PENDING    | |
|  | #9   | 2026/11 | 2026-11-30 (月) | 2026-11-30 (月)  | ¥100,000 | OVERDUE 🔥 | |
|  | #8   | 2026/10 | 2026-10-30 (金) | 2026-10-31 (土)  | ¥100,000 | PAID ✅    | |
|  | ...  | ...     | ...             | ...              | ...      | ...        | |
|  | #1   | 2026/03 | 2026-03-31 (火) | 2026-03-31 (火)  | ¥100,000 | PAID ✅    | |
+---------------------------------------------------------------------------------+
```

### 3.2 支払い報告モーダル（支払者アクション）

```text
+---------------------------------------------------+
|  💸 振込完了の報告（2026年11月分・第9回 / 全20回）  |
+---------------------------------------------------+
|  給料日（営業日）: 2026-11-30                      |
|  法的支払期限    : 2026-11-30                      |
|  振込予定額      : ¥100,000                        |
|                                                   |
|  ※注意: 虚偽の報告を行った場合、債権者により       |
|  差し戻され、法的支払期限超過分には遅延損害金が     |
|  加算されます。                                    |
|                                                   |
|  メモ（任意）:                                     |
|  [ 11/30 振込手続き完了しました                  ] |
|                                                   |
|           [ キャンセル ]    [ 振込完了を報告する ] |
+---------------------------------------------------+
```

### 3.3 弁護士送付用「延滞・履行勧告依頼レポート」コピー仕様

双方に代理人弁護士が付いており直接督促しづらい実運用を踏まえ、ダッシュボードの延滞警告バナー内の **`[ 📋 弁護士送付用レポートをコピー ]`** ボタンから、`GET /api/v1/contracts/:id/summary` の取得データをもとにクライアント側（Clipboard API）で定型文を生成・コピーする（MVPでは専用API追加不要）。

#### 生成ルール（サマリー応答との対応）
- **未払元本**: `current_payment.remaining_principal_amount`（法定充当後の `expected_amount - principal_paid_amount`）を使用する。
- **遅延損害金の年利率表記**: 固定値（`14.6%` 等）は使用せず、`contract.late_fee_rate`（DBの `contracts.late_fee_rate` からサマリー応答へ伝播）を百分率フォーマット（例：`0.146` → `年14.6%`）して表示する。
- **導入文面の出し分け（全額未入金 vs 一部入金・残額あり）**:
  - `current_payment.paid_amount == 0` の場合：「下記の通り法的支払期限を超過しても着金が確認できておりません。」
  - `current_payment.paid_amount > 0` かつ `current_payment.remaining_billing_amount > 0` の場合：「下記の通り一部入金は確認できておりますが、法的支払期限を超過した現在も未払残額が残っております。」（あわせて `■ 一部入金済額（充当内訳）` 行を出力する）

#### 出力テンプレート例（全額未入金時）
```text
【離婚解決金 支払遅延のご報告およびご確認依頼】

お世話になっております。
調停調書に基づく解決金の分割支払いについて、下記の通り法的支払期限を超過しても着金が確認できておりません。相手方代理人へのご確認・ご連絡をお願いできますでしょうか。

■ 対象支払回：第9回（2026年11月分 / 全20回中）
■ 給与支給基準日（月末営業日）：2026年11月30日
■ 法的支払期限（調停調書記載）：2026年11月30日 23:59
■ 確認基準日：2026年12月03日（延滞 3日目）
■ 未払元本：100,000円（= current_payment.remaining_principal_amount）
■ 遅延損害金（年14.6%・日割り計算）：120円（年利率は contract.late_fee_rate から算出）
■ 本日時点の合計未払額：100,120円（= current_payment.remaining_billing_amount）
■ 累計支払実績：8 / 20回 完了（支払済 800,000円 / 残元本 1,200,000円）
```

#### 出力テンプレート例（一部入金・未払残額あり時）
```text
【離婚解決金 支払遅延（一部未払）のご報告およびご確認依頼】

お世話になっております。
調停調書に基づく解決金の分割支払いについて、下記の通り一部入金は確認できておりますが、法的支払期限を超過した現在も未払残額が残っております。相手方代理人へのご確認・ご連絡をお願いできますでしょうか。

■ 対象支払回：第9回（2026年11月分 / 全20回中）
■ 給与支給基準日（月末営業日）：2026年11月30日
■ 法的支払期限（調停調書記載）：2026年11月30日 23:59
■ 確認基準日：2026年12月03日（延滞 3日目）
■ 一部入金済額：50,000円（遅延損害金充当：120円 / 元本充当：49,880円）
■ 未払元本：50,120円（= current_payment.remaining_principal_amount）
■ 遅延損害金（年14.6%・日割り計算）：発生額 120円（充当済 120円 / 未払 0円、年利率は contract.late_fee_rate から算出）
■ 本日時点の合計未払額：50,120円（= current_payment.remaining_billing_amount）
■ 累計支払実績：8 / 20回 完了（支払済 800,000円 / 残元本 1,200,000円）
```

---

## 4. エッジケース仕様の明文化

### 4.1 2軸の日付計算ルール（給料日 `payday` と 法的支払期限 `legal_due_date`）

1. **法的支払期限（`legal_due_date`）**
   - 対象年月の**暦上の最終日**（28日 / 29日 / 30日 / 31日）とする（調停調書の「毎月末日限り」に準拠）。
   - 例：`2026年10月` → `2026-10-31（土）`、最終回 `2027年10月` → `2027-10-31（日）`。
2. **給料日（`payday`：月末営業日・土日祝前倒し）**
   - 対象年月の暦上の最終日を初期値とし、以下のいずれかに該当する場合は**1日前**にシフトする処理を平日に当たるまで繰り返す（`domain.CalculateDueDate` で実装済み）。
     - 土曜日（`Weekday == Saturday`）
     - 日曜日（`Weekday == Sunday`）
     - 内閣府が定める「国民の祝日」（振替休日・国民の休日を含む）
     - ※オプション拡張：12月31日が平日の場合でも銀行休業日（12/31〜1/3）として12月30日以前の営業日に前倒し可能とする（標準ルールでは `2026-12-31 (木)`、銀行休業日拡張を有効にした場合は `2026-12-30 (水)`）。

#### 給料日（`payday`）境界値テストケース（Unit Test で検証必須のケース）
- **通常月末平日**: `2026年11月` → 11月30日（月）が平日のため **`2026-11-30`**（`payday == legal_due_date`）
- **月末が日曜**: `2026年5月` → 5月31日（日）、5月30日（土）のため **`2026-05-29（金）`**（`legal_due_date` は `2026-05-31`）
- **月末が土曜**: `2026年10月` → 10月31日（土）のため **`2026-10-30（金）`**（`legal_due_date` は `2026-10-31`）
- **閏年の2月**: `2028年2月` → 閏年のため最終日は **`2028-02-29（火）`**（平年2026年2月は2/28が土曜のため **`2026-02-27（金）`**）
- **月末が祝日＋週末の連休**: 月末の金曜日である `2026年7月31日（金）` を祝日として注入したテストケースにおいて、前倒し日数1日で前日の木曜日である **`2026-07-30（木）`** が期待値として返ること。

---

### 4.2 ステータス遷移ルール（未承認・虚偽報告・延滞時の扱い）

#### 状態遷移図

```mermaid
stateDiagram-v2
    [*] --> PENDING : 月次レコード生成
    PENDING --> REPORTED : 支払者が「振込報告」
    PENDING --> OVERDUE : 法的期限超過（現在日 > legal_due_date）
    OVERDUE --> REPORTED : 延滞後に支払者が「振込報告」
    REPORTED --> PAID : 債権者が「承認 (APPROVE)」(損害金＋元本が完済)
    REPORTED --> PENDING : 債権者が「差し戻し」または「一部入金承認」(法的期限内・残額あり)
    REPORTED --> OVERDUE : 債権者が「差し戻し」または「一部入金承認」(法的期限超過・残額あり)
    PAID --> [*]
```

#### エッジケース1：「振込報告（`REPORTED`）」のまま法的支払期限を過ぎた場合
- **仕様**: 支払者がボタンだけ押して実際には振り込んでいない（または着金が確認できない）ケースを防ぐため、**`PAID`（承認完了）にならない限り債務履行完了とはみなさない**。
- `legal_due_date` 超過後に債権者が口座を確認し、着金していなければ `REJECT`（差し戻し）を実行することで即座に `OVERDUE`（延滞状態）へ遷移し、**本来の `legal_due_date` の翌日から起算した遅延損害金**が発生する。
- また、`REPORTED` 状態であっても `legal_due_date` から24時間以上未承認が続く場合は、ダッシュボード上に「⚠️ 未承認のまま法的支払期限を超過しています（着金確認または差し戻しを行ってください）」と警告を表示する。

#### エッジケース2：遅延損害金の計算式と端数処理
- **起算日**: `legal_due_date`（暦上の月末日）の**翌日**から1日単位で加算する。
  - ※`payday`（月末営業日）を過ぎていても `legal_due_date` 当日 23:59 JST までは法的延滞ではないため遅延損害金は `0円` とし、UI上は「給料日経過・本日（または月末日）までに入金待ち」の注意表示に留める。
- **計算式（疑似コード）**:
  ```text
  もし status == "PAID" または 現在日 <= legal_due_date の場合:
      延滞日数 = 0
      遅延損害金 = 0
  それ以外の場合:
      延滞日数 = (現在日 - legal_due_date) の日数
      未払元本 = Max(0, expected_amount - 元本充当済額)
      // 整数演算で浮動小数点誤差を防ぐ: (未払元本 * 年利(万分率) * 延滞日数) / (365 * 10000)
      遅延損害金 = Floor(未払元本 * late_fee_rate * 延滞日数 / 365) // 1円未満切り捨て
  ```

#### エッジケース3：Cron通知バッチの二重送信防止・再試行・回復設計（冪等性疑似コード）
- **給料日と法的期限が同一日の場合の重複通知防止ルール**:
  - `payday == legal_due_date` の月（例：`2026-11-30（月）`）は、同日に `PAYDAY_REMIND` と `DUE_TODAY` が二重送信されないよう、**`DUE_TODAY` の1通のみ** を送信する。
  - `PAYDAY_REMIND` は **`payday < legal_due_date`** の月（月末日が土日祝の月、例：5/29(金)給料日・5/31(日)法的期限）にのみ送信する。
- **未完了 `PAYDAY_REMIND` の翌日以降における回復対象期間**:
  - 給料日当日の `PAYDAY_REMIND` が `FAILED` または `UNKNOWN` のまま完了しなかった場合、**`payday <= 実行日 < legal_due_date`** の期間内（給料日当日〜法的支払期限の前日まで）の後続日次実行において、`notified_date == payment.payday` かつ `notification_type == 'PAYDAY_REMIND'` の既存ログ（`delivery_status IN ('FAILED', 'UNKNOWN')`）を回復・再試行対象として選出する（支払いが依然 `status == 'PENDING'` の場合のみ）。
  - 法的支払期限当日（`実行日 == legal_due_date`）以降は、`PAYDAY_REMIND` の回復を打ち切り、**法的期限当日の `DUE_TODAY`（超過後は `OVERDUE_REMIND`）通知を維持・優先**する（同日に `PAYDAY_REMIND` と `DUE_TODAY` が重複送信されるのを防止）。
- **原子的予約と状態区別**: LINE Messaging API を呼び出す**前**に、`notification_logs` の複合ユニーク制約 `UNIQUE (payment_id, notified_date, notification_type)` を利用して `delivery_status = 'PENDING'` で送信権を原子的に確保する。
- **既存ログの状態別ハンドリング**:
  - `SENT`（送信成功済）または `PENDING`（他ワーカーが送信処理中）: 二重送信防止のため**スキップ**する。
  - `FAILED`（4xx 等の明示的な拒否・リダイレクト応答）: **再試行対象**として扱い、`WHERE id = log.id AND delivery_status = 'FAILED'` の条件付きUPDATEで `delivery_status = 'PENDING'`, `retry_count = retry_count + 1`, `line_retry_key = 新規UUID`, `retry_key_issued_at = NOW()`, `updated_at = NOW()` に更新して送信権を再確保する。
  - `UNKNOWN`（HTTP 5xx や通信タイムアウト等で送信受理可否が不明）およびリース期限切れの `PENDING`（異常終了したワーカーの残留）: **回復対象**として扱い、初回発行時刻（`retry_key_issued_at`）から **24 時間以内** の場合に限り、新規キーを発行せず**既存ログに保存されている同一の `line_retry_key`（UUID）と本文を維持**したまま再送する。LINE Messaging API 呼び出し時に `X-Line-Retry-Key: <line_retry_key>` ヘッダーを付与することで、LINE API側の冪等性保証により「前回すでに到達していた場合は二重配信せず `409 Conflict`（到達済として `SENT` へ回復）、未到達だった場合は通常配信（`200 OK` で `SENT` へ更新）」と安全に復旧できる。24 時間を超過した `UNKNOWN` / 期限切れ `PENDING` は自動再送せず `NEEDS_RECONCILIATION` として手動照合を促す。
- **延滞ステータス更新時の競合防止**: 取得時の状態だけで更新せず、書き込み時点でも `WHERE id = payment.id AND status = 'PENDING' AND legal_due_date < 実行日` の条件付き更新（または `SELECT ... FOR UPDATE` 行ロック）で検証する。報告・承認により `PAID`（または `REPORTED`）へ遷移していた支払いは、延滞更新および督促通知の対象から除外する。

```text
関数 ExecuteDailyNotificationBatch(実行日):
  1. 通知候補の支払レコードを取得する:
     条件A-1 (給料日先行通知・初回/同日再試行):
       payday == 実行日 かつ payday < legal_due_date かつ status == 'PENDING'
     条件A-2 (未完了PAYDAY_REMINDの期間内回復):
       payday < 実行日 かつ 実行日 < legal_due_date かつ status == 'PENDING'
       かつ notification_logs に (payment_id, notified_date=payment.payday, notification_type='PAYDAY_REMIND', delivery_status IN ('FAILED', 'UNKNOWN')) が存在する
     条件B (法的期限当日):
       legal_due_date == 実行日 かつ status == 'PENDING'
     条件C (法的延滞督促):
       legal_due_date < 実行日 かつ status IN ('PENDING', 'OVERDUE')

  2. 各候補レコード payment についてループ:
     a. (notification_type, target_notified_date) を決定する（優先度順・1支払1日1種別）:
        - もし payment.legal_due_date < 実行日  -> ('OVERDUE_REMIND', 実行日)
        - もし payment.legal_due_date == 実行日 -> ('DUE_TODAY', 実行日)
        - それ以外（条件A-1 または A-2）        -> ('PAYDAY_REMIND', payment.payday)

     b. [送信権の原子的予約 / 再試行・回復判定]
        - notification_logs に (payment.id, target_notified_date, notification_type) で新規 INSERT (delivery_status='PENDING', line_retry_key=新規UUID) を試みる
        - UNIQUE制約競合（既存ログあり）の場合、既存ログの delivery_status を確認:
          * 'SENT' または 'PENDING' -> スキップ（二重送信防止）
          * 'FAILED' -> WHERE delivery_status = 'FAILED' で delivery_status='PENDING', retry_count=retry_count+1, line_retry_key=新規UUID に条件付きUPDATE（更新0件ならスキップ）
          * 'UNKNOWN' -> WHERE delivery_status = 'UNKNOWN' で delivery_status='PENDING', retry_count=retry_count+1 に条件付きUPDATE（既存の line_retry_key を維持、更新0件ならスキップ）

     c. [支払ステータスの最新検証と条件付き延滞更新]
        - トランザクション内で payments レコードを再検証（SELECT ... FOR UPDATE）:
          * もし最新 status が 'PAID' または 'REPORTED' に遷移していた場合:
              予約した notification_logs を削除（またはキャンセル）し、更新・督促対象から除外してスキップ
          * もし payment.legal_due_date < 実行日 かつ 最新 status == 'PENDING' の場合:
              UPDATE payments SET status = 'OVERDUE', updated_at = NOW()
              WHERE id = payment.id AND status = 'PENDING' AND legal_due_date < 実行日

     d. [外部API呼び出し（外部冪等キー付与）と結果記録]
        - ヘッダー X-Line-Retry-Key に log.line_retry_key を設定し、LINE Messaging API でメッセージを送信
        - レスポンスが 200 OK または 409 Conflict（同一Retry-Keyで到達済）の場合:
            UPDATE notification_logs SET delivery_status = 'SENT', updated_at = NOW() WHERE id = log.id
        - レスポンスが 3xx / 4xx（409 除く）等の明示的拒否の場合:
            UPDATE notification_logs SET delivery_status = 'FAILED', updated_at = NOW() WHERE id = log.id
        - レスポンスが 5xx またはネットワークタイムアウト等で受理可否が不明な場合:
            UPDATE notification_logs SET delivery_status = 'UNKNOWN', updated_at = NOW() WHERE id = log.id
```

---

## 5. 実装フェーズへのタスク分解（子Issue化リスト）

本設計書に基づき、以下の粒度で子Issueを切り出して順次実装を進める。

1. **Issue #3 / #4 / #5 [Domain/Go]**: Go初期セットアップ、給料日（月末営業日）算出ロジック、遅延損害金・法定充当ロジックの実装とUnit Test作成
2. **Issue #9 / #10 / #11 [DB/Infra]**: Docker Compose（PostgreSQL）環境構築、3テーブル（`contracts`, `payments`, `notification_logs`）のマイグレーション、リアル契約条件（全20回・200万円）のSeedデータ作成
3. **Issue #13 / #14 / #15 [API/Go]**: GinによるREST API実装（ヘルスチェック・サマリー取得・支払い報告・着金承認エンドポイント）
4. **Issue #16 [Batch/Go]**: LINE Messaging API連携＆原子的予約付きCron通知バッチの実装
5. **Phase 4 [Frontend/Next.js]**: ダッシュボードUI・進捗プログレスバー・延滞レッドアラート・弁護士送付用レポートコピー・報告/承認モーダルの実装
6. **Issue #7 [CI/CD]**: GitHub Actions による Go 自動テスト（CI）ワークフローの構築
