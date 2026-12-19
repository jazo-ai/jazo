# JAZO

*English · [Français](README.fr.md)*

**Sovereign AI platform on Kubernetes.** One binary turns your own servers and GPUs into a governed, ChatGPT-like service and an OpenAI-compatible API, with SSO, per-team quotas, audit logs and cost dashboards. Your prompts and data never leave your infrastructure.

[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)](LICENSE)

![Installing JAZO on a laptop](docs/demo/install.gif)

## Why JAZO

Teams want ChatGPT. Security, legal and procurement want the data to stay in-house, to know who used what, and to keep GPU costs under control. Wiring vLLM, a gateway, SSO, quotas, monitoring and audit together by hand takes weeks and is hard to maintain. JAZO ships that stack as one tested, versioned distribution.

## Features

- **OpenAI-compatible API**: any OpenAI client works by changing `base_url`. The gateway is [LiteLLM](https://github.com/BerriAI/litellm).
- **Chat for everyone**: [Open WebUI](https://github.com/open-webui/open-webui) with single sign-on.
- **Models on CPU or GPU**: [llama.cpp](https://github.com/ggml-org/llama.cpp) on CPU, [vLLM](https://github.com/vllm-project/vllm) on NVIDIA GPUs, from a curated catalogue that records each model's licence.
- **Multi-team by design**: tenants, API keys and models are Kubernetes resources (`Tenant`, `ApiKey`, `ModelDeployment`), reconciled by the JAZO operator.
- **GPU sharing**: fractional GPUs between teams with [KAI Scheduler](https://github.com/NVIDIA/KAI-Scheduler), and request-based autoscaling of model replicas with [KEDA](https://keda.sh).
- **Governance**:
  - [Keycloak](https://www.keycloak.org) SSO;
  - monthly token quotas per team;
  - an audit log of every call, stored in Loki without prompts or answers;
  - six Grafana dashboards: GPU capacity, costs, models, usage, compliance, health.
- **Admin console and REST API** (`jazo-api`).
- **GitOps all the way**: the desired state is an OCI artifact reconciled by [Flux](https://fluxcd.io). Every version is pinned exactly, and every image is checked for amd64 and arm64.
- **Signed releases**: each release is a tarball signed with SSH ed25519 and comes with a built-in acceptance test, `jazo verify`.

## Install from a release

Signed binaries for macOS and Linux (arm64 and amd64) are on the [releases page](../../releases). Download the archive for your platform, `SHA256SUMS` and `SHA256SUMS.sig`, then verify them before running anything:

```bash
tar -xzf jazo-*.tar.gz && cd jazo-*/
awk '{print $3, $4}' jazo-release.pub | ssh-keygen -lf -   # must print SHA256:SIWrmz6iJ+sJXTuMBVGh25RxvRQ3kY52l1eWVGBySfA
ssh-keygen -Y verify -f jazo-release.pub -I release@jazo.ai -n jazo-release -s ../SHA256SUMS.sig < ../SHA256SUMS
(cd .. && shasum -a 256 --ignore-missing -c SHA256SUMS)   # sha256sum on Linux
./jazo preflight && ./jazo install --profile local
```

The release signing key fingerprint is `SHA256:SIWrmz6iJ+sJXTuMBVGh25RxvRQ3kY52l1eWVGBySfA` (ED25519). The archive's `LISEZMOI.md` is the full installation guide (in French).

## Quick start from source (laptop, no GPU)

Requirements:
- macOS or Linux (arm64 or amd64);
- Docker with **at least 10 GB of memory**;
- [k3d](https://k3d.io) ≥ 5.6 and Go ≥ 1.27;
- 20 GB of free disk space;
- free ports 8080, 8443 and 5111.

```bash
make build                              # builds ./bin/jazo
./bin/jazo preflight                    # checks the machine, explains every fix
./bin/jazo install --profile local      # ~13 minutes on first run
```

Then call the model:

```bash
KEY=$(cat ~/.jazo/clusters/jazo/admin.key)
curl --cacert ~/.jazo/clusters/jazo/ca.crt https://api.127.0.0.1.sslip.io:8443/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"chat-default","messages":[{"role":"user","content":"Say hello"}],"max_tokens":16}'
```

The chat is at `https://chat.127.0.0.1.sslip.io:8443`, the console at `https://console.127.0.0.1.sslip.io:8443` and Grafana at `https://grafana.127.0.0.1.sslip.io:8443`.

On a real cluster with GPUs, use the `cloud` profile. See the installation guide in [docs/client/guide-installation.md](docs/client/guide-installation.md).

## Status

JAZO is **pre-1.0**. The `local` profile (k3d on a laptop) and the `cloud` profile (managed Kubernetes on Scaleway, NVIDIA L4 and H100 tested) work end to end: the `local` profile is covered by an automated end-to-end test, the `cloud` profile by acceptance runs on a lab (`jazo verify --full`). Still on the roadmap: on-premise bare metal, offline (air-gapped) installs and other cloud providers. Most documentation is in French for now, and English translations are welcome.

## Documentation

- [README.fr.md](README.fr.md): the full guide (tenants, keys, models, audit, costs, upgrades).
- [docs/architecture.md](docs/architecture.md): the as-built architecture.
- [docs/adr/](docs/adr/): architecture decision records.

## Contributing

Contributions are welcome: bug reports, docs, translations, new models in the catalogue and code. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Issues labelled `good first issue` are a good place to start. Please follow the [code of conduct](CODE_OF_CONDUCT.md), and report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License and commercial offer

JAZO is free software under the [GNU AGPL-3.0](LICENSE). Third-party components keep their own licences (see [NOTICE](NOTICE)). "JAZO" is a trademark of JAZO (see [TRADEMARKS.md](TRADEMARKS.md)).

The JAZO company offers support subscriptions, certified releases, installation on your hardware, training, and commercial licences for organisations that cannot use the AGPL. Write to contact@jazo-groupe.fr or ask in [GitHub Discussions](../../discussions) (category "Commercial support").
