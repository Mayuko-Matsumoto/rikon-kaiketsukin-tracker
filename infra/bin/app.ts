#!/usr/bin/env node
import * as cdk from "aws-cdk-lib";
import { RikonTrackerStack } from "../lib/rikon-tracker-stack.js";

const app = new cdk.App();

new RikonTrackerStack(app, "RikonTrackerStack", {
  description:
    "Serverless stack (API Gateway HTTP API + Go Lambda + EventBridge Scheduler) for rikon-kaiketsukin-tracker",
});
