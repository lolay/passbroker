# passbroker

An open-source CLI that lends an agent session, usually on a cloud runner it has
never seen, a person's own login at Google Cloud, GitHub, AWS and other providers,
for a short grant the person approves from their phone and can revoke at any time.

Status: design. Nothing is built yet; the specs come first.

- [specs/cli.md](specs/cli.md): the `passbroker` CLI, its commands, output and files
- [specs/session-v1.md](specs/session-v1.md): `session/v1`, the public contract between the CLI and a broker
- [specs/fake-broker.md](specs/fake-broker.md): a fake broker for building and testing without the hosted service
- [specs/roadmap.md](specs/roadmap.md): what gets built, in order

Apache-2.0.
