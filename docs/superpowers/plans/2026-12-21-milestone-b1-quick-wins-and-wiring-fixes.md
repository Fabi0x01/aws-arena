# Milestone B1: Quick Wins, Silent Bugs & Disconnected Wiring

**Branch:** `feat/backend-parity-b1` (worktree `.worktrees/feat-backend-parity-b1`, based on `main` `8c3fb22`)
**Boundary:** Backend/runtime/registry/scripts only. Zero edits under `apps/console-web/**`, `apps/arena-web/**`, `docs/aws-ui-specs/**`, `scenarios/**`, or `backend/internal/study/**`.

## Checklist

- [x] **Step 0**: Create isolated worktree from `main` and save roadmap & B1 plans.
- [x] **Step 1**: ELBv2 NLB L4 TCP live wiring (`CreateListener`, `ModifyListener`, `DeleteLoadBalancer`, `RehydrateNLBListeners`, `main.go` resume/restore) + `nlb_b1_test.go`.
- [x] **Step 2**: Route 53 `SetAliasIPResolver` wiring, `HTTP_STR_MATCH`/`SearchString`, per-check `RequestInterval`, weighted determinism, `MX`/`SRV`/`CAA`/`PTR` in `RecordsForVPC` & `dnsmasq` + `route53/b1_test.go`.
- [x] **Step 3**: IAM same-account direct resource policy vs permissions boundary order, `Put/DeleteUserPermissionsBoundary`, `aws:CurrentTime`/`aws:EpochTime`/`aws:SecureTransport`/`aws:PrincipalOrgID`/`aws:SourceVpc`, STS `GetFederationToken` implicit deny when Policy omitted, SSM `CheckSSMReadiness` supporting `AmazonSSMManagedInstanceCore` + caller `ssm:StartSession` check in `ServeSSM` + unit tests.
- [x] **Step 4**: EBS `CopySnapshot` real volume copy hook, default NACL auto-association on `CreateSubnet` / cleanup on `DeleteSubnet`, `buildNATScriptScoped` helper (preserving M18 `TestM18NATGatewayScopedToEgressRequiresIGWRouteAndCleansUp` contract), EC2 `ModifyInstanceAttribute` reapply of `InstanceType`/changed `UserData` on start + unit tests.
- [x] **Step 5**: Resource Groups/Tagging IAM `"tags"` map bug fix & region filter, Lambda `pollSQS` decoded `LogTail` & qualified alias/version ESM resolution, real `PostResponseEvent.Duration` for `AWS/Lambda Duration` & `SendMessageBatch` SQS metric count + unit tests.
- [x] **Step 6**: Security Hub & RAM `protocol_m20.go` classification, Security Hub enabled-standard filtering & `EC2.8` & inline `IAM.1` & `POST /findings` filters/MaxResults, Billing Budgets notification cross-account guard, CE member-account isolation, `WithExtraItems` wired without cold-starting emulator + unit tests.
- [x] **Step 7**: Honest `emulator-controlplane` tiers in `registry/capabilities.yaml` (+4 verified ops), expanded `doctor.go` (DynamoDB/SQS/Secrets Manager), `scripts/verify-b1.sh`, full `go test -count=1 -race ./...` + `CGO_ENABLED=0 go build ./...`, boundary verification, clean commit (no merge/push).
