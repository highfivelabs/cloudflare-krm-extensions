# Changelog

What changes for someone who installs cloudflare-krm-extensions. Each release
moves its entries out of "Unreleased".

## Unreleased

Built from Cloudflare's API description at `e4aa4bb2`.

### BREAKING: three kinds are removed

Cloudflare removed their paths: `EmailDomain` (`email.cloudflare.hfl.dev`),
`PayPerUseOperator` (`pay.cloudflare.hfl.dev`) and `ZonePayPerUse`
(`zone.cloudflare.hfl.dev`).

Before upgrading, while the old manager still runs, annotate each object of
these kinds with `krm.hfl.dev/deletion-policy: abandon` and delete it. The new
manager does not reconcile them, so an object left behind keeps its finalizer.
Then delete the CRDs:

```sh
kubectl delete crd emaildomains.email.cloudflare.hfl.dev \
  payperuseoperators.pay.cloudflare.hfl.dev \
  zonepayperuses.zone.cloudflare.hfl.dev
```

`PayPerUseBuyer` takes the buyer's display name, which `PayPerUseOperator`
held. Nothing replaces the other two.

### BREAKING: fields

- `spec.url` is required on `AccountCustomPages` and `CustomPages`, and has no
  default. Set it before upgrading.
- `spec.search_for_agents.zone_id` is required when `search_for_agents` is set,
  on `AiSearchInstance` and `AiSearchNamespaceInstance`.
- `observability.agents` is gone from `Worker`, `WorkerPreview`,
  `WorkersForPlatformsScript`, `WorkersScript` and `WorkersScriptSettings`.
  Remove it from manifests.
- `action_parameters.headers` on `Ruleset` and `AccountRuleset` takes any
  value, so the cluster no longer checks its entries. Cloudflare does.
- `always_exclude`, `always_include` and `speed_test_settings` on the two Zero
  Trust device profile kinds, and `geo_key_policy` on `MtlsCertificate`, are
  write-only: changes made outside the object are not seen.

### Added

- **14 kinds:** `AiGatewayModelAlias`, `AiGatewayPolicy`, `D1InsightsSettings`,
  `ImageTransformationWorker`, `ImagesConfiguration`, `NetworkQualitySettings`,
  `ObservabilityDatasetConfig`, `PayPerUseBuyer`, `PayPerUseSuggestedPricing`,
  `RegistrarRegistrationContacts`, `ZeroTrustGatewayProfile`,
  `ZeroTrustTunnelHostname`, `ZeroTrustTunnelWarpConnectorHostname` and
  `ZoneSessionIdentifier`. They have run on the fake API only.
- New fields and accepted values on existing kinds.
