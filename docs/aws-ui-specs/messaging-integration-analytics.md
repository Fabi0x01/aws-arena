# M30 — Messaging, Integration & Analytics UI Specs

## Scope (10 Services + EventBridge Pipes Panel)
1. **SQS (`SQSPage.tsx`)**: Queues (multi-select, PropertyFilter, SplitPanel tabs Details & DLQ / Send & receive / Access policy / Tags, AwsCopyableValue for Queue URL/ARN, bulk Delete modal).
2. **SNS (`SNSPage.tsx`)**: Topics (multi-select, PropertyFilter, SplitPanel tabs Overview / Subscriptions / Publish / Tags, AwsCopyableValue for Topic ARN, bulk Delete modal).
3. **EventBridge (`EventBridgePage.tsx` + `EventBridgePipesPanel.tsx`)**: Event buses/rules, Schedules, Pipes (multi-select, PropertyFilter, AwsCopyableValue, bulk Delete modal).
4. **Step Functions (`StepFunctionsPage.tsx`)**: State machines (multi-select, PropertyFilter, SplitPanel, AwsCopyableValue, bulk Delete modal).
5. **Amazon MQ (`MQPage.tsx`)**: Elevated — Brokers (multi-select, PropertyFilter, SplitPanel detail, AwsCopyableValue, bulk Delete modal).
6. **Amazon Kinesis (`KinesisPage.tsx`)**: Data streams & Firehose delivery streams (multi-select, PropertyFilter, AwsCopyableValue, bulk Delete modal).
7. **AWS Glue (`GluePage.tsx`)**: Databases, Tables, Crawlers, Jobs (multi-select, PropertyFilter, AwsCopyableValue, bulk Delete modal).
8. **Amazon Athena (`AthenaPage.tsx`)**: Query editor, Workgroups (PropertyFilter, AwsCopyableValue).
9. **Amazon OpenSearch (`OpenSearchPage.tsx`)**: Domains (multi-select, PropertyFilter, SplitPanel, AwsCopyableValue, bulk Delete modal).
10. **Amazon MSK (`MSKPage.tsx`)**: Elevated — Clusters (multi-select, PropertyFilter, SplitPanel detail, AwsCopyableValue).

## Critical Test Contracts
- `MSKPage.tsx` (`M20EmulatorServices.test.tsx:99-147`):
  1. Do **NOT** render a second `"Create cluster"` button inside `emptyAction`.
  2. Keep placeholder `"events-msk"` and button `"Create"` in create modal sending `Serverless.ClientAuthentication.Sasl.Iam.Enabled = true`.
  3. Keep `ListClustersV2` action and inline row `"Delete"` button calling `DELETE /v1/clusters/${encodeURIComponent(arn)}` immediately.
- `M10DataMessaging.test.tsx`: `SQS`, `SNS`, `EventBridge`, `StepFunctions`, `Kinesis`.
- `M14AnalyticsDevOpsIaC.test.tsx`: `Glue`, `Athena`, `OpenSearch`.
