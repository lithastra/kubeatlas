---
sidebar_position: 10
title: Multi-cluster & RBAC visibility
---

# Multi-cluster federation

KubeAtlas can attach to several clusters at once and serve a **federated
graph** across them. Every resource is tagged with its `ClusterID`, so
the UI can group and colour by cluster and the API can return a merged
or per-cluster view.

## Enable federation

Federation reads a Secret whose **keys are cluster names** and whose
**values are kubeconfigs**:

```bash
kubectl -n kubeatlas create secret generic member-kubeconfigs \
  --from-file=prod=./prod.kubeconfig \
  --from-file=staging=./staging.kubeconfig
```

```yaml
# values.yaml
multicluster:
  enabled: true
  kubeconfigSecret: member-kubeconfigs
```

Each key becomes a `ClusterID`; it must not contain `:` or `/` (those
are reserved in the resource-ID prefix). Attachment is best-effort — a
single bad kubeconfig is logged and skipped, the rest still attach.

The federated surface is served under `/api/v1/federation/*`:

| Endpoint | Returns |
| --- | --- |
| `GET /api/v1/federation/clusters` | The attached member clusters. |
| `GET /api/v1/federation/graph?cluster=a,b` | A merged (or per-cluster, `level=cluster`) view across the named clusters. |
| `GET /api/v1/federation/graph?cluster=a,b&namespace=demo` | Resources in `demo` and edges with both endpoints in that namespace (resource level only). |
| `GET /api/v1/federation/resources/demo/ConfigMap/settings?cluster=a` | Resource metadata and incoming and outgoing edges within one authorized member. Use `_` for a cluster-scoped resource's namespace. |

In **Topology** and **Resources**, select a member to scope the namespace
picker, or **ALL** to see the visible members together. In **Resources**,
the Cluster column distinguishes same-named objects. Opening a row keeps
`?cluster=` in the URL so reloading the detail page and running impact
analysis target the same member.

The clusters response advertises `resourceDetails: true` when the member
resource endpoint is available. With older servers the UI uses the selected
member's federation graph for identity and edges. That graph does not
provide labels, annotations or a UID for pinning impact analysis.

## Impact API inventory (v1.7) {/* #impact-api-inventory-v17-development */}

In v1.7, each member informer periodically reads that member's
API discovery metadata using its own kubeconfig. The impact response includes
cached, cluster-scoped inventory evidence; **API observation details** in the
Web result shows its before/after state. These reads run in the background,
not when a user opens or exports an impact result.

Discovery uses the member credentials' existing discovery permissions. A
forbidden or failed discovery round is shown as such; it does not imply an
operator is absent or that a resource can be changed safely. Discovery metadata
is not proof of list/watch permission, successful observation, or effective
RBAC permissions. No Secret objects are requested by this worker, and no
additional collection permissions are needed for inventory. CRD/Gatekeeper
object collection has separate read-permission requirements described below.

Rounds retain the ten-second deadline, five-minute polling interval,
ten-minute expiry, and bounded endpoint inventory. Removing a member or
shutting down cancels and joins its worker; reattaching the name starts a new
inventory generation. See the [release qualification](../release-process.md#v170-release-matrix)
for the deployed test scope and remaining limits.

## Member CRD and Gatekeeper collection (v1.7) {/* #member-crd-and-gatekeeper-collection-v17-development */}

Each member bundle also runs CRD and Gatekeeper discovery using that member's
clients. Custom-resource instances and Constraints, their derived edges, and
source-coverage records retain the member cluster ID. Identical names in two
members do not share a graph identity or a Rego evaluation-cache entry.

Member credentials need read-only list/watch access to
`apiextensions.k8s.io/v1/customresourcedefinitions` and the custom-resource
endpoints being collected. Gatekeeper additionally needs discovery access to
its supported template API and list/watch access to
`templates.gatekeeper.sh/v1/constrainttemplates` and generated
`constraints.gatekeeper.sh/v1beta1` Constraint types. This feature does not
grant permissions or read Secret objects. A denied or unavailable endpoint
retains explicit discovery/list/watch coverage gaps; it is not a safe-change
or operator-absence assertion.

Removing a member or shutting down cancels all of its collectors and waits for
in-flight dynamic callbacks before the name can be reattached. Other members
continue independently.

Active canonical core, selected CRD and generated Constraint endpoints also run
background missed-delete repair after initial handler delivery and every five
minutes. One round at a time per member uses fresh paginated lists, a ten-second
deadline, page size 500, a 10,000-object bound and at most 32 pages. It requires
the same list permission as collection and issues no Secret request. Only a
complete valid list can authorize removal of a missing resource in that member
and exact Kind/API version. Atomic UID/resourceVersion checks preserve graph
rows that changed during the round; deletion cascades incident edges. Failed
rounds retain coverage gaps and later rounds can repair remaining rows without
clearing earlier evidence of a gap.

Different API versions, unregistered/retired endpoints, unversioned rows and
reference-only nodes are retained. Stopping a member or removing a CRD/template
does not itself sweep its instances. CRD version equivalence, complete collector
coverage, member history continuity and real deployment acceptance remain open.
See the release matrix for the bounded deployed validation scope.

## Member retained history metadata (v1.7) {/* #member-retained-history-metadata-v17-development */}

When Tier 2 storage and snapshots/history recording are enabled, each running
member bundle also owns a retained-metadata observer. It reads only that
member's first/last retained non-Secret event timestamps and latest stored
snapshot-marker timestamp within the configured retention window. Unlabelled
legacy rows and other members are excluded. There is no event-payload, resource
count or backup-content query in this feature.

Observers sample at startup and every five minutes. Each read has a five-second
deadline including waiting for a shared limit of two concurrent member reads.
At most 128 distinct member caches are retained, including stopped scopes.
An additional uncached member reports unsupported retention metadata without
stopping graph collection or evicting another member's cache. Removing a member
cancels and joins its observer; same-name reattachment replaces the old cache
with a fresh unqueried lifetime.

Authorized impact requests read the selected member's cache without a database
query or refresh. Evidence expires after ten minutes and retains independent
`stale`/`stopped` flags. `retainedData: observed` means only that its recorded
window was read successfully. Without a registered member recording session,
the parent writer state remains `unsupported` with
`history_cluster_scope_unavailable`. No global writer counters or start time
are attributed to that member.
Event bounds do not prove continuous history; a marker is not a backup or a
verified recovery point. The scoped history reads described below separately
apply member visibility to the existing snapshot list and diff routes.

## Member recording state and loss (v1.7) {/* #member-recording-state-and-loss-v17-development */}

Tier 2 members with history enabled bind their core, CRD instance and Gatekeeper
constraint event sinks to one independent recording session per member. It uses
the existing shared queue, configured workers and retry budget; this feature does not create a queue or worker pool
for each member. Queue loss is attributed to the member whose event was
discarded. Exhausted writes are attributed to the event's member. Another
member's global drop/failure totals do not become this member's loss evidence.

Impact history state can now be `recording`, `degraded` or `stopped` for a
registered member session. Pending-delivery qualification includes that member's
in-flight writes. Known queue/write loss makes coverage partial and remains
sticky through later success and same-name reattachment; otherwise coverage is
unknown. Recording does not assert continuous history or complete source
coverage. CRD and Gatekeeper instance add/update/delete observations and their
committed missed-delete repairs now use the same member token. The separate
collectors do not create additional writer queues or workers.

Overlapping member collectors use the graph's persisted UID/resourceVersion
under their shared resource lock. An unchanged replay, same-version observation
from another collector, served-version switch or same-name reattachment does not
create another event. A served-version switch can still update the graph, and
replays still derive edges. Receipt-read/resource-write failures produce no
history; a later successful delivery can record the change. Deletes compare the
stored incarnation atomically; duplicate deletes and old-UID tombstones leave
replacement objects intact. Stopping a CRD/template registration retains its
instances and emits no synthetic delete. Missing UID/version metadata leaves a
processing gap and cannot qualify an event.

Events contain identity metadata only. They record observation/persistence time,
not the original Kubernetes creation/deletion time. Resource versions are opaque:
independent watches can deliver different versions out of order, and the graph
receipt does not provide a historical deduplication ledger or an ordered audit
stream. Graph persistence and queued history delivery are separate operations;
recording state and known loss remain qualified as above. Standalone dynamic
collectors are not enabled for history by this member-only change.

Member removal stops its collectors, then waits for its recording session's
queued/in-flight writes before releasing the name. The shared writer stays
available to other member sessions. A new lifetime has its own start/pending
state; old tokens cannot mutate it. Up to 128 distinct recording scopes retain
qualified process state, including stopped entries. Additional scopes continue
using the existing queue budget with unsupported member recording evidence.
Retained-metadata observations remain independent and cannot erase recording
loss, prove a lossless interval or verify a recovery point.

## Scoped history reads (v1.7) {/* #scoped-history-reads-v17-development */}

With Tier 2 history enabled, the existing v1 snapshot list and diff routes now
select exactly one member before reading retained metadata:

```text
GET /api/v1/snapshots?cluster=prod
GET /api/v1/snapshots/diff?cluster=prod&from=1h&namespace=demo
```

In federation mode `cluster` is required, names one attached member, and cannot
be repeated, comma-separated or empty. The bearer-token allow-set is checked
before listing attachments or reading history. Missing credentials return 401,
unrecognized credentials or a forbidden member return 403, and an authorized
but unattached member returns 404. Removing a member does not delete retained
history, but these routes require it to be attached before querying its scope.
Disabled RBAC still requires the explicit member selector in federation mode.

Standalone reads omit `cluster` and select only unlabelled rows. Such rows may
include old federation observations with unknown provenance; they are never
relabelled or assigned to a named member. The v1alpha1 parameter/response schemas
remain frozen. Its unscoped history aliases return 503 in federation or with an
authorized restricted caller; missing/invalid credentials still receive 401/403.
They cannot serve as a global-read bypass for the v1 member selector.

Both stores explicitly implement the scoped history capabilities. Wrappers must
opt in; missing capabilities return 503 rather than falling back to global
`ListEvents`/`ListSnapshotMeta`. Authorization and exact member filtering precede
returned counts and limits. The list is limited to 1000 retained markers; diff
reads at most 1000 retained non-Secret events. Aggregate metadata and the final
response are capped at 2 MiB under a five-second request deadline. Any overflow
or truncated event page returns 413 with no partial list/diff. A narrower diff
window can fit the event budget; marker-list paging is not implemented.

These requests share the existing two-request impact-analysis admission budget;
a busy budget returns 429. Timed-out workers retain admission until they finish,
and cannot write late success. Provider errors are closed messages; responses
use `Cache-Control: no-store` and `Vary: Authorization`.

These read-side checks do not establish a complete audit stream or verified
recovery. Existing unlabelled aggregate markers are excluded from named-member
results. The internal marker-creation follow-up below adds a member selector;
it does not add write authorization to the visibility rules. The Web and
read-only snapshot CLI clients supply explicit member scope independently of
that operator-only write path.

## Internal member markers (v1.7) {/* #internal-member-markers-v17-development */}

With snapshots enabled, an operator can send one
`POST /api/_internal/snapshot/trigger?cluster=prod&trigger=manual` to record a
marker for one attached member. Federation requires exactly one member; there
is no all-member fan-out. Member visibility is checked before attachment or
storage access. Standalone requests omit `cluster` and count only unlabelled
rows, without assigning legacy observations to a member.

Both resource and edge counts and the marker append share one stored-graph
observation: a critical section in memory, a single SQL statement in PostgreSQL.
An edge counts only when both resource endpoints exist in the selected member.
Reference-only graph nodes count as resource rows; Secret values are never read.
The success response echoes the persisted counts, trigger and duration, plus
`clusterId` for a named member. The optional store capability must be explicitly
implemented; there is no fallback to global counters or legacy append.

This route must remain behind the deployment's internal operator access boundary.
Cluster visibility rules constrain member selection; they **do not grant write or
administrator permission**. The shared two-request analysis admission returns
429 when busy. Store work has a cooperative five-second deadline; PostgreSQL also
sets a five-second statement timeout. Disabled snapshots or an unsupported store
return 503. Invalid selection returns 400; visibility failures return 401/403 and
an authorized detached member returns 404. Provider failures return closed 500
errors; expiry during recording returns 504. Errors or timeouts can leave an
unknown write outcome, especially around commit. The handler never retries; an
operator repeat is another write and may create a second marker.

A marker is graph-observation metadata, not a Kubernetes full sync, drained
history-writer barrier, backup, or recovery point. It does not clear known
history gaps. In v1.7, `kubeatlas snapshot trigger --cluster prod`
now makes one scoped POST with an optional bearer credential from
`KUBEATLAS_TOKEN`. No member is inferred from kubeconfig or an all-members view.
The CLI rejects repeated flags and prints only a validated receipt. Non-200
responses return exit 2; usage, transport, receipt or stdout errors return exit 1.
A failed acknowledgement/output may follow a committed write: do not treat it
as evidence that another POST is safe or idempotent.

```bash
# Existing internal operator endpoint; KUBEATLAS_TOKEN is supplied separately.
kubeatlas snapshot trigger --server http://127.0.0.1:8080 --cluster prod
```

The trigger keeps its thirty-second client ceiling (`--timeout` accepts 1s..30s),
rejects redirects and environment proxies, and caps the receipt body at 4 KiB
with 64 KiB response headers. Required count/duration fields must be nonnegative
integers; unknown/duplicate fields, foreign member echoes, wrong trigger kinds,
trailing data and malformed responses are rejected without raw provider output.
TLS uses normal trust verification. Plain HTTP is limited to literal loopback
addresses or exact `service.namespace.svc` / `service.namespace.svc.cluster.local`
hostnames. The latter exception supports the existing internal CronJob route;
it proves neither pod location nor DNS authenticity. An operator must trust that
plaintext internal network path before attaching a credential. Other remote
servers require HTTPS. The default local URL is now `http://127.0.0.1:8080`;
replace explicit `http://localhost:...` URLs with a literal loopback address.

For an existing Tier 2 federation, the chart can pass one member and inject a
credential from an existing Secret in the release namespace:

```yaml
# Pin the v1.7.0 chart and application before using these fields.
# The chart still defaults to v1.6.0; this change publishes no new image.
snapshots:
  enabled: true
  trigger:
    cluster: prod
    tokenSecretRef:
      name: kubeatlas-operator-token
      key: token
```

The chart creates no token Secret and grants no Secret API permission. Both
reference fields are required together; missing Secret data prevents Pod startup.
A selected member requires federation; if visibility rules are configured, its
trigger configuration must include the credential reference. The server still
checks the token/member pairing. The chart preserves legacy standalone arguments
when no new member/credential fields are supplied; an unscoped v1.7 federation
trigger fails closed at runtime. This does not infer permission to write from
read visibility: the internal operator boundary remains required.

There is still one CronJob per release, no fan-out, the existing schedule,
`concurrencyPolicy: Forbid`, 120-second Job deadline, resources, source labels and
no service-account token. `backoffLimit` is now zero and `restartPolicy` stays
`Never`. Each later schedule tick is a distinct observation, not a recovery retry.
These settings do not guarantee exactly-once Kubernetes Job execution; duplicate
execution or operator repeats may create extra markers. Real PostgreSQL/cluster
qualification remains pending. V1 OpenAPI advertises the internal selector and
optional member echo; the frozen v1alpha1 specification is unchanged.

## History clients (v1.7) {/* #history-clients-v17-development */}

The snapshot page, topology diff canvas and diff change log use the existing
cluster strip. In federation mode, select one attached member before reading
history. The all-members view, a detached selection, unknown server mode or a
failed cluster-list request pauses history reads and displays an explanation.
An empty configured federation reports `mode: federated`, so it cannot be
mistaken for a standalone installation. A confirmed standalone mode reads only
unlabelled records and omits `cluster`, even when its visual “local” chip is
selected.

List/diff query keys include member scope. Switching members hides previous rows
and clears highlights during the new read; late responses remain bound to their
own query. Cache replay cannot substitute another member's data. Read failures
are shown without automatic retries or fallback to unscoped APIs. A successful
marker list may poll every minute; polling stops after an error. A 503 explains
disabled history or unsupported scoped reads; 401/403/413/429/504 retain their
server error meaning. Existing same-origin authentication is used; no bearer
credential setting or browser persistence is added.

Topology decorations use complete member-prefixed resource IDs, including the
empty namespace of cluster-scoped resources. Aggregated nodes and same-named
resources in other members are excluded. Member history rows render identity
text until resource-detail routes support member scope; they do not navigate
into a standalone detail page.

The main `kubeatlas` CLI now provides two read-only commands:

```bash
kubeatlas snapshot list --server https://atlas.example --cluster prod
kubeatlas snapshot diff --server https://atlas.example --cluster prod --from 1h --namespace demo
```

Use `KUBEATLAS_TOKEN` for optional bearer authentication; it is never a flag or
URL parameter. Each command makes exactly one GET, validates the metadata schema
and scope, and writes JSON to stdout; diagnostics go to stderr. There is no
redirect, retry, kubeconfig inference, port-forward startup, API fallback, marker
write or browser launch. Omit `--cluster` only for standalone scope; explicit
empty, repeated or multiple-member values are rejected. `--from` is required for
diff, `--to` defaults to `now`, and `--namespace` is an optional member-local
filter. The API URL is `--server`, then `KUBEATLAS_URL`, then
`http://127.0.0.1:8080`. HTTP requires literal loopback; remote servers require
HTTPS. `--timeout` defaults to ten seconds (accepted range 1s–1m), and each read
also has a ten-second client cap. Response input/output is capped at 2 MiB.

List responses echo their member identity; the existing diff schema does not.
Diff scope is bound to the request and the trusted server's authorization, not
an invented response field. These are retained metadata summaries and do not
qualify continuous collection or recovery. The internal trigger CLI follow-up is
described above; kubectl-plugin history commands and M4 acceptance remain outside
this read-only client change.

## RBAC visibility (F-206)

By default every caller can see every attached cluster. When you run one
KubeAtlas in front of clusters owned by different teams, you can restrict
**which clusters each caller sees** with a set of token rules.

:::info Read-side visibility only
This is a deliberately small, simplified multi-tenancy control. It
filters *which clusters a request may see* on the federation surface —
nothing more. It does **not** fetch or rotate cluster credentials, add
OIDC/SSO, or introduce any CRD. Deeper tenancy and credential lifecycle
are future decisions, not part of v1.5.
:::

Each rule maps a **bearer token** to a list of clusters:

```yaml
# values.yaml
multicluster:
  enabled: true
  kubeconfigSecret: member-kubeconfigs
  rbac:
    rules:
      - token: "REPLACE-team-a-token"
        clusters: [prod, prod-dr]
      - token: "REPLACE-team-b-token"
        clusters: [staging]
```

A caller then presents its token as a standard bearer header:

```bash
curl -H "Authorization: Bearer REPLACE-team-a-token" \
  http://kubeatlas:8080/api/v1/federation/clusters
# -> { "mode": "federated", "clusters": ["prod", "prod-dr"] }   (staging is hidden)
```

Behaviour:

- **No rules configured** → the federation surface is open to everyone,
  exactly as v1.4. Fully backward compatible.
- **Matched token** → the caller sees only that rule's clusters.
  `/federation/clusters` lists just those; `/federation/graph` serves
  them and **rejects** any other requested cluster with `403`.
- **No token, rules configured** → `401 Unauthorized`.
- **Unknown token** → `403 Forbidden`.

An unauthorised caller is always *rejected*, never handed a silently
empty list — so it can tell "denied" from "no clusters attached".

:::warning Handle tokens as secrets
Tokens are secret material. Supply them from a secret values source
(sealed-secrets, SOPS, `helm upgrade -f secret-values.yaml`) — never
commit plaintext tokens to a values file checked into git. The chart
renders them into a `<release>-rbac-rules` Secret mounted read-only into
the pod, and the process keeps only their SHA-256 hashes in memory.
:::
