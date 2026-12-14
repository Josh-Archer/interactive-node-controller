# Proposal: NodeActivity v1beta1

Status: **proposed, awaiting owner sign-off**. Tracks
[#74](https://github.com/Josh-Archer/interactive-node-controller/issues/74).
This document plans the change; it does not implement it. Nothing here alters
the CRD, the controller or the reporter.

Three decisions are the owner's to make. Each has a recommendation below:

| Decision | Recommendation |
| --- | --- |
| Conversion approach | `conversion.strategy: None`; v1beta1 keeps the v1alpha1 shape. No conversion webhook. |
| Deprecation window | v1alpha1 stays served for at least 90 days and at least one minor release after the release that makes v1beta1 the storage version. |
| Timing | Graduate after the Phase 4 home canary has run on the current schema without a schema change for 30 days. |

The general policy these decisions feed is in
[VERSIONING.md](../../VERSIONING.md#api-stability-and-deprecation).

## Why now

`availability.interactive-node.io/v1alpha1` is the only version, and it is both
served and stored. The image, chart and reporter binaries are public
([#16](https://github.com/Josh-Archer/interactive-node-controller/issues/16)),
so the API already has consumers outside this repository, yet nothing states
what they can rely on. The schema has also settled: the fields added since the
first release (`spec.windows`, `spec.leadTime`, `status.admission`) were all
optional additions, and no field has been renamed or removed.

## What depends on the version string today

Any migration has to move these together:

- **CRD**: `config/crd/bases/availability.interactive-node.io_nodeactivities.yaml`
  and its copy in `chart/crds/`. One version, `served: true`, `storage: true`.
- **Go types**: `api/v1alpha1/types.go`, imported by the controller, the
  reporter and the engine.
- **Controller readiness**: the `crd-schema` check on `/readyz`
  (`internal/controller/crd_readiness.go`) requires that `v1alpha1` is served
  with the status subresource and every expected property. A controller that
  reads another version needs this check to follow.
- **Host reporter**: builds the status URL from `v1alpha1.Version`
  (`internal/reporter/kubernetes.go`) and sends a JSON merge patch. Reporters
  run on hosts and are upgraded separately from the cluster, so old reporters
  keep calling the old version long after a cluster upgrade.
- **Consumer manifests**: `examples/nodeactivity.yaml`, the README, and every
  consumer's GitOps `NodeActivity` objects carry `apiVersion`.
- **Helm**: `helm upgrade` does not update `chart/crds/`, so consumers apply
  the CRD by hand or through GitOps before the controller.

## Field review

Every field is kept with its current name, type and meaning.

### spec

| Field | Decision | Notes |
| --- | --- | --- |
| `nodeName` | Keep | Required, immutable (CEL rule), DNS-1123 subdomain. |
| `leadTime` | Keep | Go duration string. |
| `windows[].schedule` | Keep | Cron expression, validated by the controller and surfaced through the `InvalidSchedule` condition. |
| `windows[].duration` | Keep | Go duration string. |
| `windows[].timeZone` | Keep | IANA name; optional. |
| `windows[].state` | Keep | Enum `interactive`, `game`, `idle-allowed`. |

### status, host-owned

| Field | Decision | Notes |
| --- | --- | --- |
| `state` | Keep | Enum `active`, `idle`, `unknown`, `stale`. |
| `activity` | Keep | Enum `game`, `interactive`, `idle`, `unknown`. |
| `reason` | Keep | Free text, 1024 characters at most. |
| `observedAt` | Keep | |
| `heartbeatAt` | Keep | |
| `generation` | Keep, document | This is the reporter's change counter, not `metadata.generation`. `reporterGeneration` would be clearer, but a rename needs a conversion webhook (see below). Revisit for v1. |
| `failClosed` | Keep | |

### status, controller-owned

| Field | Decision | Notes |
| --- | --- | --- |
| `conditions` | Keep | Types `TaintApplied`, `InvalidSchedule`, `InvalidHeartbeat`, `Eviction`. In beta, condition types and their `True`/`False` meaning are part of the contract; `reason` and `message` strings are not. |
| `managedTaint.{key,value,effect}` | Keep | |
| `admission.admitted`, `.reason`, `.message` | Keep | |
| `admission.heartbeatValid`, `.heartbeatAgeSeconds` | Keep | |
| `admission.burstTaint.{configured,desired,applied}` | Keep | |
| `admission.nextTransition`, `.nextTransitionReason` | Keep | Enum `heartbeat`, `hold`, `window`. |

### Considered and not proposed

- **Renaming `status.generation`.** The only field whose name misleads. Not
  worth a webhook on its own.
- **Splitting host-owned and controller-owned status into sub-objects**
  (`status.reported`, `status.controller`). Cleaner ownership, but it moves
  every status field and breaks the reporter's merge patch for old binaries.
- **Tightening validation in v1beta1 only** (for example making
  `status.state` required). With `conversion: None` an object written through
  one version is read through the other without conversion, so the two schemas
  must stay identical.

## Conversion approach

**Recommendation: `conversion.strategy: None`, with v1beta1 structurally
identical to v1alpha1.**

With strategy `None` the API server changes only `apiVersion` when it serves an
object at a version other than the one it was stored at. That is correct
exactly when both versions have the same schema, which the field review above
preserves.

A conversion webhook is the alternative, and the only way to rename or move a
field. It is not recommended here:

- The webhook would sit on the path of every `NodeActivity` read and write,
  including the reporter's heartbeat. A webhook outage would stop heartbeats,
  which the controller answers by failing closed and tainting the node. The
  conversion layer would become a new way to lose a desktop's capacity.
- It needs a serving certificate, a Service and CA-bundle injection into the
  CRD. The chart has none of these today, and the CRD lives in `chart/crds/`,
  which Helm does not template.
- Nothing in the field review needs it.

Consequences of choosing `None`:

- v1beta1 is a stability promise, not a redesign. Shape changes wait for v1,
  where a webhook can be weighed against a larger set of changes.
- A contract check must fail CI if the two versions' `openAPIV3Schema` or
  subresources differ, for as long as both are served.

## Migration sequence

Each step is its own release. CRD-before-controller ordering, already enforced
by the `/readyz` gate, applies at every step.

1. **Serve both.** Add `v1beta1` to the CRD with `served: true`,
   `storage: false` and the same schema. v1alpha1 remains the storage version.
   Add `api/v1beta1`. Teach the `crd-schema` readiness check to require the
   version the controller reads rather than the literal `v1alpha1`. The
   controller and reporter still use v1alpha1. This step is additive and
   reversible by re-applying the previous CRD.
2. **Switch clients and storage.** The controller, the reporter, the examples
   and the docs move to v1beta1. Storage flips to v1beta1. v1alpha1 stays
   served and gains `deprecated: true` with a `deprecationWarning` that names
   v1beta1. Old reporters keep working because the version they call is still
   served. The deprecation window starts with this release.

   Rollback changes here: once any object has been written at v1beta1,
   `status.storedVersions` on the CRD lists it and the API server rejects a CRD
   that omits v1beta1. Rolling back the controller is still safe; rolling back
   the CRD to the step-0 manifest is not.
3. **Migrate storage.** After the window, rewrite every `NodeActivity` so etcd
   holds only v1beta1 objects (an empty update per object is enough), then
   remove `v1alpha1` from `status.storedVersions`. Document the commands in
   `docs/controller.md`; the controller does not do this on its own, because it
   has no permission to patch the CRD and should not gain it.
4. **Stop serving v1alpha1.** Set `served: false`. This is a breaking change
   and ships as a `type!:` commit, so it cuts a minor release while the major
   version is 0. Release notes name the minimum reporter version.
5. **Remove v1alpha1** from the CRD and delete `api/v1alpha1` one release
   later, once step 3 has been confirmed.

Reporter ordering: a reporter built for v1beta1 gets a 404 from a cluster whose
CRD predates step 1. Reporter release notes from step 2 onward must state the
minimum CRD release.

## Deprecation window

**Recommendation: at least 90 days and at least one minor release**, counted
from the release in step 2.

The window is time-based because `auto-release.yml` cuts a patch release on
every qualifying merge, so "N releases" can pass in a day. Ninety days covers a
consumer who upgrades quarterly and a host whose reporter binary is only
replaced when its Ansible role is next run.

## Testing the implementation

For the implementation PRs, not this one:

- A contract script that compares the two served schemas and fails on any
  difference.
- envtest: create at v1alpha1 and read at v1beta1, and the reverse; a status
  merge patch sent to either version is visible through the other.
- `crd_readiness_test.go`: cases for a CRD serving only v1alpha1, only v1beta1
  and both.
- The Kind upgrade test (`upgrade_kind_test.go`): step 0 to step 1 to step 2
  with a live `NodeActivity` and an old reporter still patching v1alpha1.

## Open questions for the owner

1. Is "no shape changes in v1beta1" acceptable, or is one of the rejected
   changes (most likely the `status.generation` rename) worth a webhook?
2. Is 90 days plus one minor release the right window?
3. Graduate on the timing above, or defer until after a specific milestone?
