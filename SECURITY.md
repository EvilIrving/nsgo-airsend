# Security policy

## Supported versions

Security fixes target the latest released version (`1.0.x`) on `main`.

## Reporting a vulnerability

Report vulnerabilities privately through [GitHub Security Advisories](https://github.com/EvilIrving/nsgo-airsend/security/advisories/new). Please do not open a public issue with exploit details, proofs of concept, or private data.

Include the AirSend version, affected platform, reproduction steps, and the impact you observed. We will acknowledge the report and coordinate a fix before public disclosure.

## Security model

AirSend is designed for direct transfers between devices on the same local Wi-Fi network or personal hotspot:

- Transport encryption uses TCP with mutual TLS 1.3 (`tls.VersionTLS13`, `RequireAnyClientCert`, hybrid post-quantum `X25519MLKEM768` with `X25519` fallback, ALPN `airpipe/3`) on port `53319`. Certificates carry an empty X.509 Subject, each node derives its `NodeID` directly from the peer certificate's Ed25519 public key inside the encrypted TLS 1.3 handshake, and short clipboard/control frames are padded to 64-byte boundaries.
- Untrusted nearby peers cannot write files to disk or overwrite the clipboard silently: transfers from untrusted peers require an explicit one-tap `FrameTransferOffer` / `FrameTransferReply` acceptance (`Accept` or `Trust & Accept`) before payload streaming begins, automatic clipboard sync only pushes to explicitly trusted devices, and users on public networks can enable `Only receive from trusted devices` to reject untrusted offers automatically.
- Peer discovery uses opaque 22-byte salted UDP beacons (`AP03`, with zero cleartext alias or static `NodeID`), Bonjour/NSD (`_airpipe._tcp`), cached endpoints, encrypted peer-mesh endpoint exchange, passive local Tailscale LocalAPI lookup, and `/24` subnet scanning on non-virtual interfaces.
- Received files write to mode-`0600` `.part` temporary files (with SHA-256 verified prefix checkpoints for resumable large transfers), pass full SHA-256 verification, and then atomically move into Downloads.
- Desktop control IPC (`ctl.sock`) binds a local Unix domain socket with mode `0600` inside the application data directory.
- On Android, the optional host accessibility service (`AirSendA11yService`) fills editor fields on supported apps and stops before the publish button.
- The app and static website contain no accounts, cloud relay, or analytics.
