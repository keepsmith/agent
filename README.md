# Stackforger Agent

![Build](https://github.com/stackforger/agent/actions/workflows/ci.yml/badge.svg)

Stackforger's agent and instance bootstrap code, which is deployed to run inside customers' cloud accounts.

https://www.stackforger.com

## Stack and Cloud Providers

The codebase is designed to support alternative implementations of both stack and cloud providers, and uses Go build
constraints (aka "build tags") to enforce isolation at build time.

Currently, the only supported providers are:

* Stack: OpenBao
* Cloud: AWS

## Binaries

Currently, two separate binaries are built from this repository. Both binaries share the same codebase, but are assumed
to be run under different privilege levels.

Binary|Runtime privilege level|Ephemerality|Use case
---|---|---|---
`bootstrap`|Privileged|One-off|Instance provisioning
`agent`|Unprivileged|Persistent|Monitoring and stack operational management

## Contributing

We welcome contributions, but please [open an issue](https://github.com/stackforger/agent/issues/new) first to discuss
any non-trivial changes.

## Security

If you believe you've discovered a security issue in Stackforger's products and services, please contact us directly.
See [Security](https://www.stackforger.com/security).

## License

TODO

## Contact

You can reach us via support at stackforger.com.
