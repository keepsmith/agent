# Keepsmith Agent

![Build](https://github.com/keepsmith/agent/actions/workflows/ci.yml/badge.svg)

Keepsmith's agent and instance bootstrap code, which is deployed to run inside customers' cloud accounts.

https://www.keepsmith.io

## Stack and Cloud Providers

The codebase is designed to support alternative implementations of both stack and cloud providers, and uses Go build
constraints (aka "build tags") to enforce isolation at build time.

Currently, the only supported providers are:

* Stack: OpenBao
* Cloud: AWS

## Binaries

This repository builds three binaries:

Binary|Runtime privilege level|Ephemerality|Use case
---|---|---|---
`bootstrap`|Privileged|One-off|Instance provisioning
`agent`|Unprivileged|Persistent|Monitoring and stack operational management
`openbao-nodectl`|Node-local service account|Persistent|OpenBao node operations

## Contributing

We welcome contributions, but please [open an issue](https://github.com/keepsmith/agent/issues/new) first to discuss
any non-trivial changes.

## Security

If you believe you've discovered a security issue in Keepsmith's products and services, please contact us directly.
See [Security](https://www.keepsmith.io/security).

## License

Keepsmith's source in this repository is licensed under the [Mozilla Public License 2.0](LICENSE) (`MPL-2.0`). This
includes Keepsmith-authored templates, configuration, scripts, test data, and Keepsmith's contributions to the generated
files under `internal/generated/`. Third-party material retains its original license and notices.

## Contact

You can reach us via support at keepsmith.io.
