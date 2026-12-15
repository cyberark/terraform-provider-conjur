# Changelog
All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](http://keepachangelog.com/en/1.0.0/)
and this project adheres to [Semantic Versioning](http://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.9.17] - 2026-12-15
### Changed
- Updated conjur-api-go to v0.23.1

## [0.9.16] - 2026-12-7
### Added
- Support for managing V2 safes via the `conjur_safe` resource (SaaS only).
- Support for managing secrets in managed safes via the `conjur_managed_secret` resource (SaaS only).
- Support for managing dynamic secrets via the `conjur_dynamic_secret` resource (SaaS only), with the AWS `federation-token` and `assume-role` methods.
- `conjur_policy_branch`, `conjur_membership` and the `conjur_swa_*` resources now warn when a refresh removes a resource from the state because it no longer exists in Secrets Manager.
- The `conjur_swa_*` resources now warn when a destroy finds the resource already deleted.

### Deprecated
- `conjur_host`'s `restricted_to` and `owner` are deprecated: the API no longer accepts them, so they are ignored. Terraform now warns when either is set.

### Changed
- `conjur_host`'s `authn_descriptors` is now optional: the API allows a workload without authn descriptors, so an empty or omitted list is no longer rejected.
- `conjur_host`'s `annotations` can now be added, changed and removed in place instead of replacing the host, so it keeps its memberships and permissions. Removed keys are deleted one by one and a single request carries the added or changed ones.
- `conjur_host`'s `authn_descriptors` are now added, deleted and replaced through the workload descriptor routes instead of being sent in the workload body, which the API no longer accepts. Adding or removing a descriptor, or changing its `data`, is still applied in place. If one call fails part-way, the host stays in the state with the descriptors applied so far.
- `conjur_host`'s `restricted_to` and `owner` are no longer sent to the API, which no longer accepts them. Changing them no longer replaces the host.
- `conjur_host` now warns instead of failing when an authn descriptor it has to delete was already removed outside Terraform.
- `conjur_managed_secret` docs now explain that an apply after an import overwrites the secret's value when `value_wo` and `value_wo_version` are set, and what import does and doesn't do.
- `conjur_issuer`: when a create succeeds but its response can't be parsed, the error now gives the exact `terraform import` command for the created issuer.
- `conjur_group` (SaaS): destroying a group that no longer exists now reports the same "Group Not Found" warning as other resources instead of "Group Already Absent".
- `conjur_group` delete on SaaS of an already absent group now warns with the summary `Group Not Found` (was `Group Already Absent`) and the shared already-deleted wording.
- `conjur_policy_branch`, `conjur_membership` and the `conjur_swa_*` resources now warn when a read removes the resource from state because it no longer exists, and the `conjur_swa_*` resources also warn when a delete finds the resource already gone (404).

### Fixed
- `conjur_secret`, `conjur_authenticator`, `conjur_policy_branch`, `conjur_group` (SaaS) and `conjur_membership` now report a create whose response couldn't be parsed as having succeeded, with the `terraform import` command to bring the created object under management, instead of a generic failure that left it untracked.
- `conjur_membership` import error and `id` description now show the expected ID format as `group_id:member_kind:member_id` (was `group_id|member_kind|member_id`).
- `conjur_membership` read no longer silently removes the membership from state on non-404 API errors (e.g. transient 5xx or 403); it now reports an error and keeps the state.
- Removed leftover mentions of `static` safes from the `conjur_safe` docs, example and import ID error, which now use `managed`.

### Security
- Updated conjur-api-go to v0.17.1.
- Updated Go to 1.27.3.

## [0.9.15] - 2026-10-20
### Fixed
- `conjur_swa_node_group` no longer shows a permanent in-place change for `workload_configuration`
  when the block is not configured, and no longer fails after apply with "Provider produced
  inconsistent result" when the block omits `spiffe_id_template` (for example only
  `workload_registration_policies`, or an empty block). `spiffe_id_template` is now computed: the
  server's default for the node group's `workload_type` is reported in state.

## [0.9.14] - 2026-10-16
### Added
- Added support for CA configuration in SWA Trust Domain.

### Changed
- Updated conjur-api-go to v0.16.1.
- Updated Go to 1.27.2.

## [0.9.13] - 2026-10-07
### Added
- Support for managing dynamic secret issuers via the `conjur_issuer` resource
  (AWS issuer type).
- Support for V2 batch secret retrieval via the `conjur_secrets` data source and ephemeral resource (SaaS only).
- Support for Gemini Enterprise attestation in SWA Server Groups via the `conjur_swa_server_group` resource.
### Changed
- Updated conjur-api-go to v0.15.10.
- `conjur_group` now updates `annotations` in place on Secrets Manager, SaaS instead of
  replacing the group, so its role memberships and permission grants are preserved. Added and
  changed keys are applied via a merging update and removed keys are deleted individually; a key
  already absent on the server produces a warning instead of an error. On Self-Hosted and OSS any
  `annotations` change still replaces the group.
- `conjur_group` now rejects empty `annotations` keys at validation time.
### Fixed
- `conjur_group` no longer fails `terraform validate`/`plan` with "Value Conversion Error:
  Received unknown value, however the target type cannot handle unknown values" when
  `annotations` (or one of its values) can't be resolved until apply.

## [0.9.12] - 2026-09-10
### Fixed
- `conjur_swa_server_group` and `conjur_swa_server` no longer fail `terraform validate`/`plan`
  with "Value Conversion Error: Received unknown value, however the target type cannot handle
  unknown values" when an optional nested attestation/auth block (`attestation.gcp_service_account`,
  `attestation.k8s_jwt`, `auth.identity`) is set to a value that can't be resolved until apply,
  e.g. a conditional expression over a variable or another resource's attribute.

## [0.9.11] - 2026-09-09
### Added
- `conjur_swa_server_group`'s `attestation` now supports `k8s_jwt`, for attesting
  Kubernetes workloads by validating projected service account token JWTs against
  a per-cluster issuer, audience, and service account allowlist, with signing keys
  from either `jwks_uri` or an inline `public_keys` document.
### Changed
- `conjur_host`'s `authn_descriptors` can now be added, removed, or have their
  `data` changed in place via `terraform apply`, applied as a `PATCH` request
  instead of replacing the host.

## [0.9.10] - 2026-09-04
### Fixed
- `conjur_host`'s `authn_descriptors[].data` is now a flat map
  of keys to expected values (e.g. JWT claim names to expected claim
  values, or other authenticator-specific data).
  Multiple values for a single key (e.g. a JWT `aud` claim) are expressed as
  a JSON array string, e.g. `aud = jsonencode(["app1", "app2"])`.
- `conjur_host`, `conjur_group`, and `conjur_permission` no longer misidentify
  the Secrets Manager account when a branch or name contains a colon (e.g. a
  host named after a `spiffe://...` ID).

## [0.9.9] - 2026-08-31
### Changed
- `attestation.aws_iid.assume_role` on `conjur_swa_server_group` now takes a bare
  IAM role name (optionally path-prefixed) instead of a full ARN.

## [0.9.8] - 2026-08-25
### Fixed
- `service_account_allow_list` format in docs and examples.

## [0.9.7] - 2026-08-25
### Fixed
- `conjur_swa_node_group` no longer fails with "Provider produced inconsistent
  result after apply" when the configuration omits a non-calculated field
  and the API returns an empty (non-null) list for it.

## [0.9.6] - 2026-08-24
### Fixed
- Cached credentials lookup failure by normalizing appliance_url to include /api for Secrets Manager Cloud.

## [0.9.5] - 2026-08-24
### Added
- Support for certificate authentication (`authn_type = "cert"`) using X.509 client certificates (mTLS). 
- Support for AWS Instance Identity Document (IID) attestation in SWA Server Groups.
### Fixed
- Documentation links for resources now point to the correct URLs in the Terraform Registry.

## [0.9.4] - 2026-08-12
### Added
- Documentation update.

## [0.9.3] - 2026-08-12
### Fixed
- `conjur_swa_server_group` no longer fails with "Provider produced inconsistent
  result after apply" when a `gcp_service_account` attestation block omits
  `audiences`; the server-side default (`urn:panw:swa`) is now reflected correctly.


## [0.9.2] - 2026-08-06

### Added
- Informative `node_attestation` deprecation message.


## [0.9.1] - 2026-08-05

### Added
- Support for GCP attestation in SWA Server Groups via the `conjur_swa_server_group` resource.

## [0.9.0] - 2026-07-27

### Added
- Support for managing SWA Trust Domains via the `conjur_swa_trust_domain` resource. 
- Support for managing SWA Server Groups via the `conjur_swa_server_group` resource. 
- Support for managing SWA Node Groups via the `conjur_swa_node_group` resource.
- Support for managing SWA Servers via the `conjur_swa_server` resource.

## [0.8.4] - 2026-03-25

### Security
- Updated Go to 1.26
- Updated dependencies to resolve CVE-2026-29181, CVE-2026-34986, CVE-2026-24051. CNJR-13646

### Fixed
- API key and JWT credentials are marked as sensitive on the provider schema.
- Add terraform-registry-manifest.json to repo root.

## [0.8.3] - 2026-02-23

### Fixed
- Fix issues with HCP workload identity dynamic credentials during the plan phase.

## [0.8.2] - 2025-12-31

### Fixed
- Use the correct API call for retrieving versioned secrets.
- Remove owner from secret resource as it is not supported by the API.
- Owner attributes are now optional for branches so they can be user-provided.

### Added
- Support for write-only secret values. (CNJR-12282)
- Ephemeral resource for retrieving secrets from Secrets Manager. (CNJR-12281)
- Better input validation in ValidateConfig stage.

## [0.8.1] - 2025-12-02

### Changed
- Updated conjur-api-go to v0.13.11.
- Updated documentation for resource management and security best practices. (CNJR-11683)

## [0.8.0] - 2025-11-14

### Changed
- Updated documentation to align with Conjur Enterprise name change to Secrets Manager. (CNJR-10995)
- Update Go to 1.25 (CONJSE-2067)

### Added
- Support for Conjur Branches via the conjur_policy_branch resource
- Support for Conjur Memberships via the conjur_membership resource
- Support for Conjur Certificate signing/issuance as a datasource
- Support for Conjur Permissions via the conjur_permission resource
- Support for Conjur V2 Workloads API via the conjur_host resource
- Support for Conjur V2 Authenticators API via the conjur_authenticator resource
- Support for Conjur Groups via the conjur_group resource

## [0.7.1] - 2025-07-01

### Fixed
- Configuration via environment variables

## [0.7.0] - 2025-06-09

### Added
- Support AWS, Azure, GCP and JWT Token Authentication
- Telemetry changes

## [0.6.11] - 2025-04-04

### Added
- Add the test cases and integrate Codacy

## [0.6.10] - 2025-03-21

### Changed
- Upgrade Go to 1.24.x

## [0.6.9] - 2024-10-22

### Changed
- Update conjur-api-go to v0.12.4
  [cyberark/terraform-provider-conjur#137](https://github.com/cyberark/terraform-provider-conjur/pull/137)

## [0.6.8] - 2024-08-01

### Changed
- Update to support new automated release process and correct terraform registry
  publication.

## [0.6.7] - 2024-04-08

### Changed
- Upgrade Go to 1.22 (CONJSE-1842)

## [0.6.6] - 2023-06-21

### Security
- Updated golang.org/x/sys to v0.8.0 and golang.org/x/text to v0.9.0
  [cyberark/terraform-provider-conjur#123](https://github.com/cyberark/terraform-provider-conjur/pull/123)
- Updated golang.org/x/net to v0.7.0 for CVE-2022-41721 and CVE-2022-41723, and
  golang.org/x/text to v0.3.8 for CVE_2022-32149
  [cyberark/terraform-provider-conjur#117](https://github.com/cyberark/terraform-provider-conjur/pull/117)

## [0.6.5] - 2022-11-30

### Changed
- Added support for Conjur Cloud by appending `appliance_url` with `/api` [cyberark/terraform-provider-conjur#115](https://github.com/cyberark/terraform-provider-conjur/pull/115)

## [0.6.4] - 2022-11-14

### Security
- Added replaces for 2 versions of golang.org/x/crypto brought in by the terraform sdk to resolve CVE-2021-43565
  [cyberark/terraform-provider-conjur#111](https://github.com/cyberark/terraform-provider-conjur/pull/111)
- Upgraded to Go 1.19 [cyberark/terraform-provider-conjur#110](https://github.com/cyberark/terraform-provider-conjur/pull/110)
- Forced golang.org/x/net to use v0.0.0-20220923203811-8be639271d50 to resolve CVE-2022-27664
  [cyberark/terraform-provider-conjur#109](https://github.com/cyberark/terraform-provider-conjur/pull/109)

## [0.6.3] - 2022-08-17

### Changed
- Updated Terraform Plugin SDK to v2. This removes support for Terraform 0.11.
  [cyberark/terraform-provider-conjur#106](https://github.com/cyberark/terraform-provider-conjur/pull/106)
- Updated direct dependencies (conjur-api-go -> 0.10.1 and github.com/hashicorp/terraform-plugin-sdk -> 1.17.2)
  [cyberark/terraform-provider-conjur#102](https://github.com/cyberark/terraform-provider-conjur/pull/102)

### Security
- Add replace statements to go.mod to remove 3rd party dependencies with known vulnerabilities from our 
  dependency tree. [cyberark/terraform-provider-conjur#103](https://github.com/cyberark/terraform-provider-conjur/pull/103)
  [cyberark/terraform-provider-conjur#104](https://github.com/cyberark/terraform-provider-conjur/pull/104)
  [cyberark/terraform-provider-conjur#105](https://github.com/cyberark/terraform-provider-conjur/pull/105)
  [cyberark/terraform-provider-conjur#107](https://github.com/cyberark/terraform-provider-conjur/pull/107)

## [0.6.2] - 2021-09-02

### Added
- Documentation layout for the [Terraform Registry](https://registry.terraform.io)

## [0.6.1] - 2021-09-02

### Changed
- Archive format changed to support publishing to registry.terraform.io

## [0.6.0] - 2021-08-12

### Added
- Build for Apple M1 silicon.
  [cyberark/terraform-provider-conjur#84](https://github.com/cyberark/terraform-provider-conjur/issues/84)

## [0.5.0] - 2021-05-06

### Added
- Validated support with Terraform v0.15. Please note that in v0.15, behavior
  around [sensitive output values](https://www.terraform.io/upgrade-guides/0-15.html#sensitive-output-values)
  changed; with Terraform v0.15, you **must** mark output values with
  "sensitive: true" if its definition includes any Conjur-provided secret values.
  [cyberark/terraform-provider-conjur#76](https://github.com/cyberark/terraform-provider-conjur/issues/76)

### Changed
- Plugin now uses the [Terraform Plugin SDK](https://github.com/hashicorp/terraform-plugin-sdk)
  instead of Terraform core as its plugin library. With this change, the Go
  version was also incremented to 1.15.
  [cyberark/terraform-provider-conjur#76](https://github.com/cyberark/terraform-provider-conjur/issues/76)

## [0.4.0] - 2020-04-29

### Added
- You can now specify `account`, `appliance_url`, `ssl_cert`, and `ssl_cert_path` values
  directly in the `.tf` provider config [#29](https://github.com/cyberark/terraform-provider-conjur/issues/29)

## [0.3.1] - 2020-04-20

### Fixed
- Each brew recipe binary now includes the provider version [#47](https://github.com/cyberark/terraform-provider-conjur/issues/47)
- Updated output binary file names to include version suffix so that the
  version command returns the correct version [#30](https://github.com/cyberark/terraform-provider-conjur/issues/30)

## [0.3.0] - 2020-04-13

### Changed
- Converted to Go modules
- Updated build to use official Goreleaser image
- Code now builds against Terraform v0.12

## [0.2.0] - 2018-08-31

### Added
- Homebrew installer, see https://github.com/cyberark/terraform-provider-conjur#homebrew-macos for instructions.

## 0.1.0 - 2018-08-28

### Added
- Initial release
- Use https://github.com/cyberark/conjur-api-go to read configuration.

[Unreleased]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.8.0...HEAD
[0.8.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.7.1...v0.8.0
[0.7.1]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.11...v0.7.0
[0.6.11]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.10...v0.6.11
[0.6.10]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.9...v0.6.10
[0.6.9]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.8...v0.6.9
[0.6.8]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.7...v0.6.8
[0.6.7]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.6...v0.6.7
[0.6.6]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.5...v0.6.6
[0.6.5]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.4...v0.6.5
[0.6.4]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.3...v0.6.4
[0.6.3]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.2...v0.6.3
[0.6.2]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/cyberark/terraform-provider-conjur/compare/v0.1.0...v0.2.0
