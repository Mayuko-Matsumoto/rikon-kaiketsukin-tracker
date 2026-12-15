import * as path from "node:path";
import { fileURLToPath } from "node:url";
import * as cdk from "aws-cdk-lib";
import * as apigwv2 from "aws-cdk-lib/aws-apigatewayv2";
import { HttpLambdaIntegration } from "aws-cdk-lib/aws-apigatewayv2-integrations";
import * as iam from "aws-cdk-lib/aws-iam";
import * as lambda from "aws-cdk-lib/aws-lambda";
import * as logs from "aws-cdk-lib/aws-logs";
import * as scheduler from "aws-cdk-lib/aws-scheduler";
import { Construct } from "constructs";

export interface RikonTrackerStackProps extends cdk.StackProps {
  /**
   * Lambda バイナリ（bootstrap）の配置コード。
   * 省略時は `../backend/dist/lambda`（クロスコンパイル済みディレクトリ）を参照する。
   */
  readonly lambdaCode?: lambda.Code;
}

export class RikonTrackerStack extends cdk.Stack {
  public readonly apiFunction: lambda.Function;
  public readonly httpApi: apigwv2.HttpApi;
  public readonly dailyNotifySchedule: scheduler.CfnSchedule;

  constructor(scope: Construct, id: string, props: RikonTrackerStackProps = {}) {
    super(scope, id, props);

    // 機密情報（DATABASE_URL / BATCH_SECRET / LINE_CHANNEL_ACCESS_TOKEN）をテンプレートにハードコードしないよう NoEcho パラメータで受け取る
    const databaseUrlParam = new cdk.CfnParameter(this, "DatabaseUrl", {
      type: "String",
      noEcho: true,
      minLength: 1,
      description:
        "PostgreSQL connection string (recommended to point to a connection pooler such as Supabase Pooler or RDS Proxy)",
    });

    const batchSecretParam = new cdk.CfnParameter(this, "BatchSecret", {
      type: "String",
      noEcho: true,
      default: "",
      description:
        "Shared secret for POST /api/v1/batch/notify X-Batch-Secret authentication (leave empty to keep batch endpoint fail-closed with 503)",
    });

    const lineChannelAccessTokenParam = new cdk.CfnParameter(
      this,
      "LineChannelAccessToken",
      {
        type: "String",
        noEcho: true,
        default: "",
        description:
          "LINE Messaging API Channel Access Token (leave empty to keep batch endpoint fail-closed with 503)",
      },
    );

    const apiLogGroup = new logs.LogGroup(this, "ApiFunctionLogGroup", {
      retention: logs.RetentionDays.TWO_WEEKS,
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    const currentDir = path.dirname(fileURLToPath(import.meta.url));
    const defaultCodePath = path.resolve(currentDir, "../../backend/dist/lambda");

    // Go カスタムランタイム（provided.al2023 / Graviton2 ARM64）で高速コールドスタート＆低コストを実現
    this.apiFunction = new lambda.Function(this, "ApiFunction", {
      runtime: lambda.Runtime.PROVIDED_AL2023,
      architecture: lambda.Architecture.ARM_64,
      handler: "bootstrap",
      code: props.lambdaCode ?? lambda.Code.fromAsset(defaultCodePath),
      memorySize: 256,
      // バッチ処理期限（24秒）＋結果保存（最大3秒）を上回り、かつ API Gateway HTTP API (v2) 上限（30秒）内に収める
      timeout: cdk.Duration.seconds(30),
      logGroup: apiLogGroup,
      environment: {
        GIN_MODE: "release",
        DATABASE_URL: databaseUrlParam.valueAsString,
        BATCH_SECRET: batchSecretParam.valueAsString,
        LINE_CHANNEL_ACCESS_TOKEN: lineChannelAccessTokenParam.valueAsString,
        // Lambda 並列起動時の RDB コネクション枯渇を防ぐため上限を 2 に絞る
        DB_MAX_CONNS: "2",
      },
    });

    // REST API (v1) より低コスト・低レイテンシな HTTP API (v2) を採用
    const lambdaIntegration = new HttpLambdaIntegration(
      "ApiLambdaIntegration",
      this.apiFunction,
    );

    this.httpApi = new apigwv2.HttpApi(this, "RikonTrackerHttpApi", {
      apiName: "rikon-kaiketsukin-tracker-api",
      defaultIntegration: lambdaIntegration,
    });

    // EventBridge Scheduler（毎日 09:00 JST 実行用スケジュール）
    // ※ Issue #16（通知バッチエンドポイント実装）完了後に State を ENABLED へ切り替える
    const schedulerRole = new iam.Role(this, "DailyNotifySchedulerRole", {
      assumedBy: new iam.ServicePrincipal("scheduler.amazonaws.com"),
    });
    this.apiFunction.grantInvoke(schedulerRole);

    this.dailyNotifySchedule = new scheduler.CfnSchedule(
      this,
      "DailyNotifySchedule",
      {
        description:
          "Triggers daily payment reminder check at 09:00 JST (enable after Issue #16)",
        flexibleTimeWindow: { mode: "OFF" },
        scheduleExpression: "cron(0 9 * * ? *)",
        scheduleExpressionTimezone: "Asia/Tokyo",
        state: "DISABLED",
        target: {
          arn: this.apiFunction.functionArn,
          roleArn: schedulerRole.roleArn,
        },
      },
    );

    new cdk.CfnOutput(this, "ApiEndpoint", {
      value: this.httpApi.apiEndpoint,
      description: "Base URL of the HTTP API Gateway",
    });
  }
}
