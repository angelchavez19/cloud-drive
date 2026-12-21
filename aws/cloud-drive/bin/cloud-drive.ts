#!/usr/bin/env node
import * as cdk from 'aws-cdk-lib/core';
import { CloudDriveStack } from '../lib/cloud-drive-stack';

const app = new cdk.App();
const account = process.env.CDK_DEFAULT_ACCOUNT;
const region = process.env.AWS_REGION || process.env.CDK_DEFAULT_REGION;

new CloudDriveStack(app, 'CloudDriveStack', {
  ...(account && region ? { env: { account, region } } : {}),
});
