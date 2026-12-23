# Security policy

## Supported versions

Security fixes target the latest released minor version (`0.4.x`) on `main`.

## Reporting a vulnerability

Report vulnerabilities privately through [GitHub Security Advisories](https://github.com/EvilIrving/nsgo-airsend/security/advisories/new). Please do not open a public issue with exploit details, proofs of concept, or private data.

Include the AirSend version, affected platform, reproduction steps, and the impact you observed. We will acknowledge the report and coordinate a fix before public disclosure.

## Security model

AirSend is designed for direct transfers between devices on the same local Wi-Fi network or personal hotspot:

- Transport encryption uses TCP with mutual TLS 1.3 (`tls.VersionTLS13`, `RequireAnyClientCert`) on port `53319`. Each node derives its `NodeID` from the peer certificate's Ed25519 public key.
- Peer discovery uses local UDP beacons, Bonjour/NSD (`_airpipe._tcp`), cached endpoints, and `/24` subnet scanning on non-virtual interfaces. Visibility to other devices on the same local network is expected behavior.
- Received files write to a `.part` temporary file, pass SHA-256 verification, and then move into Downloads.
- Desktop control IPC (`ctl.sock`) binds a local Unix domain socket with mode `0600` inside the application data directory.
- On Android, the optional host accessibility service (`AirSendA11yService`) fills editor fields on supported apps and stops before the publish button.
- The app and static website contain no accounts, cloud relay, or analytics.
