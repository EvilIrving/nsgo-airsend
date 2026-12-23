## Summary

Describe what changed and why.

## Verification

- [ ] `go tool nsgo i18n` (if `locales/` changed)
- [ ] `go tool nsgo test -v . ./internal/airpipe`
- [ ] `go vet ./...`
- [ ] `go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web`
- [ ] `diff -ru resources/airsend-skill site/airsend-skill` (if skill files changed)
- [ ] No hardcoded personal paths, device IDs, emails, certificates, or keys added
