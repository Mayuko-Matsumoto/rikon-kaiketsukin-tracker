import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import * as cdk from "aws-cdk-lib";
import { Match, Template } from "aws-cdk-lib/assertions";
import * as lambda from "aws-cdk-lib/aws-lambda";
import { afterAll, beforeAll, describe, it } from "vitest";
import { RikonTrackerStack } from "../lib/rikon-tracker-stack.js";

describe("RikonTrackerStack", () => {
  let tmpAssetDir: string;
  let template: Template;

  beforeAll(() => {
    tmpAssetDir = fs.mkdtempSync(path.join(os.tmpdir(), "rikon-lambda-asset-"));
    fs.writeFileSync(path.join(tmpAssetDir, "bootstrap"), "#!/bin/sh\n");

    const app = new cdk.App();
    const stack = new RikonTrackerStack(app, "TestRikonTrackerStack", {
      lambdaCode: lambda.Code.fromAsset(tmpAssetDir),
    });
    template = Template.fromStack(stack);
  });

  afterAll(() => {
    fs.rmSync(tmpAssetDir, { recursive: true, force: true });
  });

  it("Go ARM64 (provided.al2023) の Lambda 関数とコネクション上限設定が定義されている", () => {
    template.hasResourceProperties("AWS::Lambda::Function", {
      Runtime: "provided.al2023",
      Architectures: ["arm64"],
      Handler: "bootstrap",
      MemorySize: 256,
      Timeout: 30,
      Environment: {
        Variables: {
          GIN_MODE: "release",
          DB_MAX_CONNS: "2",
          DATABASE_URL: { Ref: "DatabaseUrl" },
          BATCH_SECRET: { Ref: "BatchSecret" },
          LINE_CHANNEL_ACCESS_TOKEN: { Ref: "LineChannelAccessToken" },
        },
      },
    });
  });

  it("DATABASE_URL / BATCH_SECRET / LINE_CHANNEL_ACCESS_TOKEN パラメータに NoEcho が設定され平文ハードコードされていない", () => {
    template.hasParameter("DatabaseUrl", {
      Type: "String",
      NoEcho: true,
    });
    template.hasParameter("BatchSecret", {
      Type: "String",
      NoEcho: true,
      Default: "",
    });
    template.hasParameter("LineChannelAccessToken", {
      Type: "String",
      NoEcho: true,
      Default: "",
    });
  });

  it("API Gateway HTTP API (v2) とエンドポイント出力が定義されている", () => {
    template.hasResourceProperties("AWS::ApiGatewayV2::Api", {
      ProtocolType: "HTTP",
      Name: "rikon-kaiketsukin-tracker-api",
    });

    template.hasOutput("ApiEndpoint", {
      Value: Match.anyValue(),
    });
  });

  it("毎日朝9時(Asia/Tokyo)の EventBridge Scheduler が定義されている", () => {
    template.hasResourceProperties("AWS::Scheduler::Schedule", {
      ScheduleExpression: "cron(0 9 * * ? *)",
      ScheduleExpressionTimezone: "Asia/Tokyo",
      State: "DISABLED",
      FlexibleTimeWindow: { Mode: "OFF" },
    });
  });
});
