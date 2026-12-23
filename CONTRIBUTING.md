# Contributing

Thank you for contributing to AirSend.

## Prerequisites

- Go (`1.27.5` or newer matching `go.mod`).
- Android SDK, build-tools, and JDK only when building `android/build.sh`.
- Xcode and an Apple development profile only when running `ios-install.sh`.

NSGo is declared as a Go module `tool` dependency in `go.mod`, so `go tool nsgo` works without a separate global install.

## Local checks

Run these commands from the repository root before opening a pull request:

```sh
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go vet ./...
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web
```

If you change `resources/airsend-skill/`, copy the same changes into `site/airsend-skill/` so the bundled skill and website download stay identical.

```sh
diff -ru resources/airsend-skill site/airsend-skill
```

## Localization

User-facing strings live in `locales/en.yaml` and `locales/zh-Hans.yaml`. After editing either catalog, run `go tool nsgo i18n` and commit the updated `locales/catalog_gen.go`.

## Scope and safety rules

- Never add hardcoded personal paths, device UDIDs, emails, certificates, provisioning profiles, or signing team IDs.
- Keep AirSend local-only with no analytics, telemetry, or cloud relay.
- Any publishing automation stops before the final publish button and leaves submission to the user.
- Keep protocol changes in `internal/airpipe/` backwards-compatible where possible and cover them with tests.

## Reporting bugs and security issues

- Use the [issue templates](https://github.com/EvilIrving/nsgo-airsend/issues/new/choose) for bugs and feature requests.
- Follow [SECURITY.md](SECURITY.md) for security vulnerabilities. Do not post exploit details in public issues.

## License

Contributions are submitted under the [MIT License](LICENSE).
