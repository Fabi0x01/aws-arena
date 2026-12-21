# M31 — Developer Tools, SES & Final Parity Gate UI Specs

## Scope (5 Service Pages + ReachabilityAnalyzerPanel + QA Script)
1. **AWS CodeCommit (`CodeCommitPage.tsx`)**: Repositories table (multi-select, PropertyFilter, AwsCopyableValue for Clone URL/ARN, bulk Delete modal, SplitPanel file browser preserved).
2. **AWS CodeBuild (`CodeBuildPage.tsx`)**: Projects & Builds tables (PropertyFilter, AwsCopyableValue for ARN/Build ID, bulk Delete modal on projects, inline `"Start build"` & SplitPanel preserved).
3. **AWS CodePipeline (`CodePipelinePage.tsx`)**: Pipelines table (multi-select, PropertyFilter, AwsCopyableValue for Role ARN, bulk Delete modal, inline `"Release change"` & SplitPanel stages/executions/definition preserved).
4. **AWS CodeDeploy (`CodeDeployPage.tsx`)**: Elevated — Applications & Deployments tables (multi-select, PropertyFilter, SplitPanel detail, AwsCopyableValue for Deployment ID, bulk Delete modal on applications).
5. **Amazon SES (`SESPage.tsx`)**: Elevated — Verified Identities & Configuration Sets tables (multi-select, PropertyFilter, SplitPanel detail, AwsCopyableValue for Identity, bulk Delete modal on identities).
6. **Reachability Analyzer (`components/ReachabilityAnalyzerPanel.tsx`)**: Upgrade `pathsCol` & `analysesCol` from legacy `useResourceCollection` to `useAwsCollection`.
7. **Final Parity Gate (`scripts/verify-ui-parity.sh`)**: Audits all 57 service pages for `useAwsCollection`, `AwsInfoLink`, zero legacy `useResourceCollection` outside `ResourceTable.tsx`, plus `tsc --noEmit`, `npm test`, and `npm run build`.

## Critical Test Contracts
- `M14AnalyticsDevOpsIaC.test.tsx`: `CodeCommitPage`, `CodeBuildPage`, `CodePipelinePage`.
- `M20EmulatorServices.test.tsx`: `SESPage` (`"noreply@arena.local"`), `CodeDeployPage` (`"web-service-app"`).
- `M20NativeServices.test.tsx`: `ReachabilityAnalyzerPanel` (`"nip-1"` >= 2 occurrences, `"ACL_RULE_DENIES"`).
- Keep `useResourceCollection` exported in `components/ResourceTable.tsx` for `M6VisualPolish.test.tsx` and `M16DeepLinking.test.tsx`.
