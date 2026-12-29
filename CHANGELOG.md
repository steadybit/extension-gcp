# Changelog

## Unreleased

- fix: release binaries are no longer built with coverage instrumentation; it was meant for e2e test builds only
- feat(chart): optional NetworkPolicy that only admits the Steadybit agent to the extension port (`networkPolicy.create` or `global.networkPolicy.create`, off by default)

## v1.1.1

### Dependency updates

- cloud.google.com/go/container v1.56.1 → v1.57.0
- cloud.google.com/go/pubsub/v2 v2.9.0 → v2.10.0
- cloud.google.com/go/redis v1.29.0 → v1.30.0
- cloud.google.com/go/run v1.25.0 → v1.26.0
- github.com/cenkalti/backoff/v5 v5.0.3 (removed)
- github.com/klauspost/compress v1.20.5 → v1.21.0
- github.com/steadybit/action-kit/go/action_kit_test v1.4.18 → v1.4.19
- github.com/steadybit/extension-kit v1.13.4 → v1.13.6
- go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 → v0.73.0
- go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc v1.47.0 → v1.48.0
- go.opentelemetry.io/proto/otlp v1.11.1 → v1.12.0
- google.golang.org/genproto/googleapis/api v0.0.0-20261202194610-22e8acf14972 → v0.0.0-20261208174415-ec42e8b014cb

## v1.1.0

- feat: the "Change virtual machine state", "Recreate MIG instances", "Recreate GKE node pool instances", "Trigger Cloud SQL failover" and "Trigger Memorystore for Redis failover" attacks name the GCP operation that runs the change, and report an error if the operation has already failed when GCP answers. They still don't wait for the operation
- feat: the Cloud NAT attack reports the fault as active only once GCP has removed the NAT, and reports an error if the removal failed. On stop it waits up to 20 seconds for the restore; if the restore is still running in GCP by then, it reports an error so the agent retries the stop.
- feat: to follow the change, a custom role for the Cloud NAT attack needs `compute.regionOperations.get`; see [Fine-grained permissions](https://github.com/steadybit/extension-gcp#fine-grained-permissions)

### Dependency updates

- cloud.google.com/go/auth v0.24.1-0.20261001053825-dbc26066f70a → v0.24.7
- github.com/googleapis/enterprise-certificate-proxy v0.3.25 → v0.3.26
- github.com/steadybit/action-kit/go/action_kit_test v1.4.17 → v1.4.18
- github.com/steadybit/discovery-kit/go/discovery_kit_api v1.8.0 → v1.9.0
- go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc v0.71.0 → v0.72.0
- golang.org/x/crypto v0.59.0 → v0.61.0
- golang.org/x/net v0.63.0 → v0.65.0
- golang.org/x/sys v0.50.0 → v0.51.0
- golang.org/x/term v0.48.0 → v0.49.0
- golang.org/x/text v0.44.0 → v0.45.0
- google.golang.org/api v0.317.0 → v0.319.0
- google.golang.org/genproto/googleapis/rpc v0.0.0-20261202194610-22e8acf14972 → v0.0.0-20261208174415-ec42e8b014cb
- google.golang.org/grpc v1.85.0 → v1.86.0
- k8s.io/api v0.37.2 → v0.37.3
- k8s.io/apimachinery v0.37.2 → v0.37.3
- k8s.io/client-go v0.37.2 → v0.37.3
- k8s.io/streaming v0.37.2 → v0.37.3

## v1.0.52

- fix: texts quote values and labels with double quotes instead of single quotes
- fix: prefill query labels name what the query is filled with, without a leading "By" (e.g. "Prefill query with: Cloud SQL instance name")
- fix: the VM state action is in the "Compute Engine" category, like the managed instance group action
- fix: sentence case for all user-visible labels, following the [wording guide](https://github.com/steadybit/extension-kit/blob/main/docs/wording.md)

### Dependency updates

- alpine 3.24 → 3.25
- cloud.google.com/go/compute v1.75.0 → v1.76.0
- cloud.google.com/go/iam v1.14.0 → v1.15.1
- github.com/cenkalti/backoff/v7 v7.0.3 (added)
- github.com/ebitengine/purego v0.11.2 (added)
- github.com/elastic/go-sysinfo v1.15.5 → v1.16.0
- github.com/getkin/kin-openapi v0.153.0 → v0.154.0
- github.com/googleapis/gax-go/v2 v2.27.0 → v2.27.1
- github.com/grpc-ecosystem/grpc-gateway/v2 v2.31.0 → v2.34.0
- github.com/steadybit/action-kit/go/action_kit_sdk v1.4.3 → v1.4.4
- github.com/steadybit/discovery-kit/go/discovery_kit_sdk v1.6.0 → v1.6.1
- github.com/steadybit/extension-kit v1.13.2 → v1.13.4
- go.opentelemetry.io/auto/sdk v1.2.1 → v1.2.2
- go.opentelemetry.io/otel/* v1.47.0 → v1.48.0 (7 modules)
- go.yaml.in/yaml/v3 v3.0.5 → v3.0.6
- golang.org/x/exp v0.0.0-20260908205506-85c1c2202aba → v0.0.0-20261113113407-e3970619a1a4
- google.golang.org/genproto v0.0.0-20261012220534-4341edf3f941 → v0.0.0-20261123191846-1e707ab9fbc2
- google.golang.org/genproto/googleapis/api v0.0.0-20261012220534-4341edf3f941 → v0.0.0-20261202194610-22e8acf14972
- google.golang.org/genproto/googleapis/rpc v0.0.0-20261118221215-c8830f628b3f → v0.0.0-20261202194610-22e8acf14972

## v1.0.51

- chore(deps): bump extension-kit to v1.13.1 and discovery-kit SDK to v1.5.1
- chore(deps): bump google.golang.org/api from 0.316.0 to 0.317.0
- chore(deps): update action_kit_sdk to v1.4.3 and discovery_kit_sdk to v1.5.2
- chore(deps): update discovery_kit_sdk to v1.5.3
- chore(deps): update discovery_kit_sdk to v1.6.0
- chore: report a discovery error when every GCP project fails
- chore: stop passing the unused token to ghcr-cleanup (#464)
- chore: wait for the Cloud NAT restore to complete in Stop
- fix: discovery reports an error when every project fails; stopping the Cloud NAT attack waits until the original configuration is restored
- fix: targets no longer disappear while the extension runs its first discovery after a restart. Until that discovery has finished, the extension tells the agent that it is not ready yet instead of reporting no targets, and the agent keeps the targets it already had. Needs [agent 2.5.1](https://changelog.steadybit.com/#agent-2.5.1) or later.

## v1.0.50

- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.8.1 to 2.9.0
- chore(deps): bump cloud.google.com/go/run from 1.24.1 to 1.25.0
- chore(deps): bump cloud.google.com/go/spanner from 1.96.1 to 1.96.2
- chore(deps): bump github.com/KimMachineGun/automemlimit
- chore(deps): bump google.golang.org/api from 0.311.0 to 0.315.0
- chore(deps): bump google.golang.org/api from 0.315.0 to 0.316.0
- chore(deps): bump the steadybit group with 2 updates
- chore: remove invalid artifacthub.io/images annotation
- ci: CLA check with a GitHub App token (#452)
- ci: restart test environments without the deployer token (#455)
- ci: stop passing unused secrets to the shared workflow (#454)

## v1.0.49

- chore(deps): bump cloud.google.com/go/compute from 1.74.1 to 1.75.0
- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.8.0 to 2.8.1
- chore(deps): bump golang.org/x/net to v0.62.0
- chore(deps): bump google.golang.org/api from 0.310.0 to 0.311.0
- chore(deps): bump the steadybit group with 2 updates
- fix(chart): raise default memory to 48Mi request / 128Mi limit (#447)
- fix(chart): raise default memory to 48Mi request / 128Mi limit (was 24Mi / 48Mi), which got the extension OOM-killed during discovery

## v1.0.48

- chore(deps): bump cloud.google.com/go/compute from 1.73.0 to 1.74.1
- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.7.0 to 2.8.0
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_api/v2

## v1.0.47

- chore(deps): bump cloud.google.com/go/container from 1.55.0 to 1.56.1
- chore(deps): bump cloud.google.com/go/redis from 1.28.0 to 1.29.0
- chore(deps): bump cloud.google.com/go/run from 1.23.0 to 1.24.1
- chore(deps): bump github.com/KimMachineGun/automemlimit
- chore(deps): bump google.golang.org/api from 0.308.0 to 0.310.0

## v1.0.46

- build(docker): build with golang:1.27-alpine to pick up Go patch releases (#431)
- chore(deps): bump cloud.google.com/go/redis from 1.27.0 to 1.28.0
- chore(deps): bump github.com/googleapis/gax-go/v2 from 2.26.2 to 2.27.0
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_test
- chore(deps): bump github.com/steadybit/extension-kit
- chore(deps): bump google.golang.org/api from 0.304.0 to 0.308.0
- feat: log a failed VM state change with its duration (#430)
- fix: close the GCP client after a VM state change (#432)

## v1.0.45

- chore(deps): bump cloud.google.com/go/compute from 1.72.0 to 1.73.0
- chore(deps): bump cloud.google.com/go/redis from 1.26.0 to 1.27.0
- chore(deps): bump google.golang.org/api from 0.301.0 to 0.304.0

## v1.0.44

- chore(deps): bump golang.org/x/net to v0.61.0
- chore(deps): update go toolchain to 1.27.2

## v1.0.43

- chore(deps): bump cloud.google.com/go/compute from 1.71.0 to 1.72.0
- chore(deps): bump cloud.google.com/go/spanner from 1.95.1 to 1.96.1
- chore(deps): bump google.golang.org/api from 0.300.0 to 0.301.0
- chore(deps): bump goreleaser/goreleaser from v2.18.2 to v2.18.3

## v1.0.42

- chore(deps): bump cloud.google.com/go/compute from 1.70.0 to 1.71.0
- chore(deps): bump cloud.google.com/go/container from 1.54.0 to 1.55.0
- chore(deps): bump github.com/googleapis/gax-go/v2 from 2.24.1 to 2.26.2
- chore(deps): bump google.golang.org/api from 0.299.0 to 0.300.0

## v1.0.41

- chore(deps): bump cloud.google.com/go/compute from 1.69.0 to 1.70.0
- chore(deps): bump cloud.google.com/go/redis from 1.25.0 to 1.26.0
- chore(deps): bump cloud.google.com/go/run from 1.22.0 to 1.23.0
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_test
- chore(deps): bump google.golang.org/api from 0.298.0 to 0.299.0

## v1.0.40

- Add OpenTelemetry tracing support
- Update dependencies

## v1.0.39

- chore(deps): bump cloud.google.com/go/compute from 1.67.0 to 1.68.0
- chore(deps): bump cloud.google.com/go/spanner from 1.95.0 to 1.95.1
- chore(deps): bump github.com/KimMachineGun/automemlimit from 0.7.5 to 1.0.0
- chore(deps): bump google.golang.org/api from 0.294.0 to 0.297.0

## v1.0.38

- chore(deps): bump cloud.google.com/go/compute from 1.66.0 to 1.67.0
- chore(deps): bump cloud.google.com/go/container from 1.53.1 to 1.54.0
- chore(deps): bump github.com/googleapis/gax-go/v2 from 2.24.0 to 2.24.1
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_test
- chore(deps): bump goreleaser/goreleaser from v2.18.0 to v2.18.1

## v1.0.37

- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.6.2 to 2.7.0
- chore(deps): bump cloud.google.com/go/spanner from 1.94.0 to 1.95.0
- chore(deps): bump github.com/googleapis/gax-go/v2 from 2.23.0 to 2.24.0
- chore(deps): bump google.golang.org/api from 0.293.0 to 0.294.0
- chore(deps): bump goreleaser/goreleaser from v2.17.1 to v2.18.0

## v1.0.36

- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.6.1 to 2.6.2
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_test
- chore(deps): bump github.com/stretchr/testify from 1.11.1 to 1.12.1
- chore(deps): bump google.golang.org/grpc from 1.83.0 to 1.83.1

## v1.0.35

- feat(extvm): add gcp.region attribute to VM targets
- fix(extvm): copy VM labels and instance id to enriched targets

## v1.0.34

- chore(deps): bump steadybit kits and drop Go patch pin (#390)
- chore(deps): pin goreleaser build toolchain to go1.26.6
- chore(deps): use go-version-file, drop patch pin (go 1.26) (#389)

## v1.0.33

- chore(deps): bump cloud.google.com/go/compute from 1.65.0 to 1.66.0
- chore(deps): bump google.golang.org/api from 0.292.0 to 0.293.0
- chore(deps): bump google.golang.org/protobuf from 1.36.11 to 1.36.12

## v1.0.32

- chore(deps): bump google.golang.org/api from 0.291.0 to 0.292.0

## v1.0.31

- chore(deps): bump cloud.google.com/go/container from 1.51.0 to 1.53.0
- chore(deps): bump cloud.google.com/go/container from 1.53.0 to 1.53.1
- chore(deps): bump cloud.google.com/go/pubsub/v2 from 2.6.0 to 2.6.1
- chore(deps): bump cloud.google.com/go/redis from 1.23.0 to 1.24.0
- chore(deps): bump cloud.google.com/go/run from 1.21.0 to 1.22.0
- chore(deps): bump cloud.google.com/go/spanner from 1.91.0 to 1.93.0
- chore(deps): bump cloud.google.com/go/spanner from 1.93.0 to 1.94.0
- chore(deps): bump google.golang.org/api from 0.290.0 to 0.291.0
- chore(deps): bump google.golang.org/grpc from 1.82.0 to 1.82.1
- chore(deps): bump goreleaser/goreleaser from v2.17.0 to v2.17.1
- chore(deps): fix go mod tidy
- chore(deps): update dependencies
- cleanup: dedupe shared attribute descriptors, single-owner per attribute (#380)
- cleanup: extract duplicated attribute-name literals per Sonar go:S1192 (#361)
- cleanup: extract extvm + extnat Sonar leftovers (#364)
- feat: add discovery + attacks for 11 GCP services (GKE, MIG, Cloud NAT, Cloud SQL, Spanner, Pub/Sub, Memorystore, Cloud Run, Persistent Disk) (#334)
- feat: support filtering targets out of discovery
- feat: swap generic placeholder icons for official GCP product icons (#384)
- fix(attacks): tighten descriptions to one line and align Technology='GCP' (#366)
- fix(cloud-nat, mig, gke): three attack-implementation fixes (#381)
- fix(cloudsql): send required FailoverContext with settingsVersion (#383)
- fix: address correctness findings from PR #334 code review (#363)
- fix: shorten Pub/Sub topic persistence regions attribute name (#378)

## v1.0.30

- chore(deps): bump github.com/googleapis/gax-go/v2 from 2.22.0 to 2.23.0
- chore(deps): bump github.com/steadybit/action-kit/go/action_kit_sdk
- chore(deps): bump github.com/steadybit/discovery-kit/go/discovery_kit_sdk
- chore(deps): bump github.com/steadybit/extension-kit
- chore(deps): bump go to 1.26.5 (#357)
- chore(deps): bump google.golang.org/api from 0.285.0 to 0.286.0
- chore(deps): bump google.golang.org/api from 0.286.0 to 0.287.0
- chore(deps): bump google.golang.org/api from 0.287.1 to 0.288.0
- chore(deps): bump goreleaser/goreleaser from v2.16.0 to v2.17.0
- chore: add Claude Code workflows (#350)
- chore: silence SonarQube finding on secrets: inherit in Claude workflows
- refactor: register extension index via exthttp.RegisterRevisionedHandler (#358)

## v1.0.29

- chore(deps): bump github.com/steadybit/extension-kit
- chore(deps): bump google.golang.org/api from 0.284.0 to 0.285.0

## v1.0.28

- chore(deps): bump alpine from 3.23 to 3.24
- chore(deps): bump google.golang.org/api from 0.283.0 to 0.284.0

## v1.0.27

- chore(deps): bump cloud.google.com/go/compute from 1.63.0 to 1.64.0
- chore(deps): bump google.golang.org/api from 0.279.0 to 0.280.0
- chore(deps): bump google.golang.org/api from 0.280.0 to 0.282.0
- chore(deps): bump google.golang.org/api from 0.282.0 to 0.283.0
- chore(deps): bump goreleaser/goreleaser from v2.15.4 to v2.16.0
- chore: update to go 1.26.4
- feat: add weekly auto patch-release workflow

## v1.0.26

- Support discovery group attribute via `STEADYBIT_EXTENSION_DISCOVERY_GROUP` env var (or `discovery.group` Helm value) — when set, the extension adds `steadybit.group=<value>` to every discovered target
- Update dependencies

## v1.0.25

- Allow starting vm instances with the existing VM attack action.
- Bump Go to 1.26.3

## v1.0.24

- Support discovery across multiple GCP projects via `STEADYBIT_EXTENSION_PROJECT_IDS` (shared credentials) or `STEADYBIT_EXTENSION_PROJECTS_ADVANCED` (per-project service-account impersonation). The legacy `STEADYBIT_EXTENSION_PROJECT_ID` continues to work.

## v1.0.23

- Bump Go to 1.26.2
- Update dependencies

## v1.0.22

- Bump Go to 1.25.9
- Update dependencies

## v1.0.21

- Support if-none-match for the extension list endpoint
- Update dependencies

## v1.0.20

- feat(chart): split image.name into image.registry + image.name
- Support global.priorityClassName
- Support enrichment for argo rollouts
- Update alpine packages in Docker image to address CVEs
- Update dependencies

## v1.0.19

- Update dependencies

## v1.0.18

- Update dependencies

## v1.0.17

- Update dependencies

## v1.0.16

- Updated dependencies

## v1.0.15

- update dependencies

## v1.0.14

- update dependencies

## v1.0.13

- extend enrichment to more kubernetes types
- update dependencies
- Use uid instead of name for user statement in Dockerfile

## v1.0.12

- Set new `Technology` property in extension description
- Update dependencies (go 1.23)

## v1.0.11

- fix: don't declare two enrichment rules from vm to container

## v1.0.10

- Update dependencies

## v1.0.9

- Update dependencies (go 1.22)
- Refactored config object
- Refactored helm chart. Breaking changes. Please refer to the [README](README.md) for more information on how to authenticate.

## v1.0.8

- Update dependencies

## v1.0.7

- Update dependencies

## v1.0.6

- Update dependencies

## v1.0.5

- Update dependencies
- fixed enrichment for jvm instances

## v1.0.4

- Update dependencies
- add enrichment rules for kubernetes entities
- align attribute naming

## v1.0.3

- Update dependencies
- Added linux package
- refactored to use discovery-kit-sdk

## v1.0.2

- Added `pprof` endpoints for debugging purposes
- Update dependencies

## v1.0.1

- Possibility to exclude attributes from discovery

## v1.0.0

 - Initial release
