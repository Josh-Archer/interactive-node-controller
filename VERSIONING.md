# Versioning and releases

Releases use semantic versioning and immutable tags in the form `vMAJOR.MINOR.PATCH`.
The Helm chart version omits the leading `v`; its `appVersion` retains it.

Creating and pushing a release tag runs the Release workflow. It validates the
tag, builds and publishes a linux/amd64 and linux/arm64 image to GitHub Container
Registry, attaches SBOM and provenance attestations, signs the image keylessly,
publishes the Helm chart as an OCI artifact, and compiles version-injected
host reporter binaries and archives for linux/amd64 and linux/arm64 with signed
SHA-256 checksums and build provenance. The workflow also creates the matching
GitHub Release and attaches the reporter artifacts. A manual rerun must name an
existing release tag.

Every merge to `main` whose CI passes is released automatically by
`.github/workflows/auto-release.yml`: it picks the next patch version (the next
minor for a `type!:` / `BREAKING CHANGE` commit while the major version is 0),
tags the merged commit and starts the Release workflow on that tag. Merges that
only touch docs, Markdown, `.github/`, `examples/` or tests are not released.
See `scripts/next-release-version.sh`.

Consumers pin both the chart version and the image digest in reviewed GitOps:

```yaml
image:
  repository: ghcr.io/josh-archer/interactive-node-controller
  digest: sha256:...
```

Install the chart from the public OCI registry:

```bash
helm upgrade --install interactive-node-controller \
  oci://ghcr.io/josh-archer/charts/interactive-node-controller \
  --version <VERSION> \
  --namespace interactive-node-controller \
  --create-namespace \
  --values examples/helm-values.yaml
```

Container images and OCI Helm charts are intended to be publicly accessible
without registry authentication. If a package is private, an owner must change
its visibility in GitHub Packages settings before anonymous pulls will work.
Private forks or custom mirrors can configure standard Kubernetes
`imagePullSecrets`.

Host reporter binaries are published as immutable release assets on GitHub
Releases:
- `node-activity-reporter-linux-amd64`
- `node-activity-reporter-linux-arm64`
- Release archives (`.tar.gz`) containing the binary and documentation
- `checksums.txt` with SHA-256 digests
- `checksums.txt.bundle` containing the Sigstore Cosign verification bundle

## API stability and deprecation

The `NodeActivity` API (`availability.interactive-node.io`) is versioned
separately from releases. The version in `apiVersion` states what consumers can
rely on:

| Level | Guarantee |
| --- | --- |
| Alpha (`v1alpha1`) | May change incompatibly in any release that is marked breaking. No deprecation window is promised. |
| Beta (`v1beta1`) | No incompatible change within the version. A beta version stays served for the deprecation window below after its replacement becomes the storage version. |
| GA (`v1`) | No incompatible change. Removal requires a new major release. |

An incompatible change to a served version is any of:

- removing or renaming a field, or changing its type or meaning;
- making an optional field required, or narrowing what a field accepts
  (a tighter pattern, a removed enum value, a lower maximum);
- removing a condition type or reversing what its `True` and `False` mean;
- no longer serving the version.

Adding an optional field, an enum value in `status`, or a condition type is
compatible. Condition `reason` and `message` text, log lines and metric help
strings are not part of the API.

Deprecation:

- A deprecated version is marked `deprecated: true` in the CRD, so the API
  server returns a warning on every request, and is called out in the release
  notes.
- It stays served for at least 90 days and at least one minor release after the
  release that deprecates it.
- Ending service for a version is a breaking change. It ships as a `type!:`
  commit, which makes `auto-release.yml` cut a minor release while the major
  version is 0.
- Stored objects must be migrated to the new storage version before the old
  version is removed from the CRD.

Controller flags, Helm values and reporter configuration keys follow the same
rule for breaking changes (`type!:`, called out in the release notes) but have
no fixed deprecation window while the major version is 0.

The plan for graduating `NodeActivity` to `v1beta1`, including the conversion
approach, is in [docs/proposals/v1beta1-api.md](docs/proposals/v1beta1-api.md).

## Artifact Verification

Published release images, OCI Helm charts, and host reporter binaries can be verified before deployment:
- **Cosign Signature Verification**: Signatures are keyless and rooted in Sigstore Fulcio and Rekor.
- **Provenance & SBOM Verification**: SLSA provenance and SBOM attestations are attached to each image and binary.
- **Helm OCI Inspection**: Pull and inspect chart templates and default values without installing.
- **Checksum Verification**: Validate host reporter binary SHA-256 checksums before installation.

See the [Artifact Verification Guide](docs/artifact-verification.md) for full commands and verification examples.
