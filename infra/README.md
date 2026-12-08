# Infra（AWS CDK / TypeScript）

`rikon-kaiketsukin-tracker` の AWS サーバーレス構成を TypeScript（AWS CDK v2）で定義する IaC パッケージです。

## 構成リソース（`RikonTrackerStack`）
- **AWS Lambda (`provided.al2023` / ARM64)**: `backend/cmd/lambda` をクロスコンパイルした `bootstrap` バイナリを実行（`DB_MAX_CONNS=2`, `GIN_MODE=release`）
- **Amazon API Gateway (HTTP API v2)**: REST API (v1) より低コスト・低レイテンシな HTTP API で Lambda へプロキシ
- **Amazon EventBridge Scheduler**: 毎日 09:00（`Asia/Tokyo`）の定期起動スケジュール定義（※Issue `#16` の通知バッチ実装後に `ENABLED` へ切替）
- **CloudWatch Logs**: 2週間保持（開発環境向け `DESTROY` ポリシー）

## ローカル検証手順（AWSアカウント不要）

```bash
cd infra
npm install

# 1. Go Lambda バイナリ（Linux ARM64 / bootstrap）をビルド
npm run build:lambda

# 2. TypeScript 型チェック ＆ CDK アサーションテスト
npm run build
npm test

# 3. CloudFormation テンプレート生成（構文検証）
npm run synth
cd ..
```
