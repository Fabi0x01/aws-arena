## Summary
Describe what this PR changes and why.

## Checklist
- [ ] `cd backend && go vet ./... && go test -count=1 -race ./...` passes
- [ ] Frontend checks pass (`apps/arena-web` tests/build and `bash scripts/verify-ui-parity.sh` for `console-web`)
- [ ] New AWS operations are recorded accurately in `registry/capabilities.yaml`
- [ ] No secrets, personal paths, or copyrighted exam dumps were committed
- [ ] Docs/CHANGELOG updated if user-facing behavior changed
