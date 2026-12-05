# Changelog

## [0.0.2](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/compare/v0.0.1...v0.0.2) (2026-12-05)


### Features

* **api:** add kubebuilder scaffold, pool CRD types, and vendored deps ([#3](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/3)) ([ec9881d](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/ec9881d30d87a1178834addc35bc6ccf069c3337))
* **config:** render CRDs, RBAC, and kustomize deployment manifests ([#4](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/4)) ([feb49a3](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/feb49a33c2ae656137cded4c0fe58fb089e4f79c))
* **controller:** add pool reconcilers and ipamutil claim adapter with envtest suite ([#5](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/5)) ([013258c](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/013258c9b3395ff7e0b4e2471ed6f6070d5d0f39))
* **mage:** add test:integration targets for the NetBox version matrix ([#24](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/24)) ([5daf873](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/5daf873cc44563bc0f59ea8a25372047b82d84a3))
* **netbox:** add typed NetBox IPAM client with httptest unit tests ([#2](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/2)) ([6db5293](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/6db5293b0202bce896e74fcb7b618c109c83e9ef))
* **release:** align goreleaser and renovate with the sister cluster-api providers ([#12](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/12)) ([c108679](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/c108679c1678bbd157d4cd3d3845802b25cb9537))
* **zarf:** add air-gapped Zarf package definition ([#6](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/6)) ([03e17fc](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/03e17fc8a359a6ad60dedc9f14770b23c0925f24))


### Bug Fixes

* **deps:** update go modules ([#10](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/10)) ([6dfface](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/6dfface4ccc71460630d3aca47c2b02b62164226))
* **renovate:** fence NetBox matrix images to their minor lines via inline regex manager ([#43](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/43)) ([a6c86c5](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/a6c86c552a2dcbb77e14702e4b0dafd083fcb680))


### Miscellaneous

* **deps:** update cgr.dev/chainguard/static:latest docker digest to 218b3cb ([#13](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/13)) ([9aaddeb](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/9aaddeb6b85b2e1f06758ae844fde845240f719d))
* **deps:** update docker.io/library/postgres docker tag to v19 ([#41](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/41)) ([2176e7e](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/2176e7eaad49b102147d6d793e6d300fa5ac966a))
* **deps:** update docker.io/valkey/valkey docker tag to v9 ([#42](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/42)) ([b2e90ff](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/b2e90ff8e4d06fbcb2c99a8648d10404123f25cc))
* **deps:** update docker.io/valkey/valkey:8-alpine docker digest to c3b7a10 ([#39](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/39)) ([dc6ebdd](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/dc6ebddbf3790712ae0a6d16b31ee0f69ac578e2))
* **deps:** update golang ([#14](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/14)) ([630f4c7](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/630f4c717b180c80c7bf1a3be8d90bb61d0fd338))
* **deps:** update golang ([#38](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/38)) ([d52c5ae](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/d52c5ae7708e60c95b851372d8815529f4643a02))
* **deps:** update google ([#27](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/27)) ([fb0863c](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/fb0863c24d2e83cab0d4297aba4d8a3978f770e5))
* **deps:** update module cel.dev/expr to v0.26.0 ([#28](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/28)) ([0655645](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/06556456eeedb3205e619f66601ffc389a0279a4))
* **deps:** update module github.com/emicklei/go-restful/v3 to v3.14.0 ([#29](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/29)) ([6cfa8db](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/6cfa8dbb298efcffb4658ec65021e76257087964))
* **deps:** update module github.com/felixge/httpsnoop to v1.1.0 ([#30](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/30)) ([0ec3eeb](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/0ec3eeb5dd3b16b97c63cc818e8a8259b8df2922))
* **deps:** update module github.com/fxamacker/cbor/v2 to v2.10.0 ([#31](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/31)) ([52882e7](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/52882e7457f9d445ec3c00be7f6def26ac313307))
* **deps:** update module github.com/grpc-ecosystem/grpc-gateway/v2 to v2.34.0 ([#32](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/32)) ([3778bc6](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/3778bc69edb672959f22712e7ba64e19b1b1b830))
* **deps:** update module github.com/mattn/go-colorable to v0.1.16 ([#16](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/16)) ([7fcb868](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/7fcb86851dad0ddeb5b926cdd3604f1f2f49e399))
* **deps:** update module github.com/mattn/go-isatty to v0.0.24 ([#17](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/17)) ([31a9d4e](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/31a9d4e721c2008bfbc4246980ea0ae5b93a7bbb))
* **deps:** update module github.com/prometheus/client_golang to v1.25.0 ([#33](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/33)) ([6b5696c](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/6b5696cd8ec0abf5eeb25411d80a25271ea10a60))
* **deps:** update module github.com/prometheus/client_model to v0.6.3 ([#18](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/18)) ([ebf17db](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/ebf17db9fdfcf216afc3c2a0e92fd813e5d2111c))
* **deps:** update module github.com/prometheus/common to v0.74.0 ([#34](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/34)) ([63afa27](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/63afa2791f82d8371950cb1060452cbd962c6469))
* **deps:** update module github.com/prometheus/procfs to v0.23.0 ([#35](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/35)) ([980ced2](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/980ced2ed5fd7fbc9413c872dc16df8ca2e1a0cb))
* **deps:** update module github.com/sergi/go-diff to v1.4.5 ([#19](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/19)) ([ec07c8f](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/ec07c8f956128bb45c461c0d056c6c035e6231db))
* **deps:** update module github.com/spf13/pflag to v1.1.0 ([#36](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/36)) ([839b335](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/839b335b7dd3f2f4d35f93d33fec0c6f61f77ef8))
* **deps:** update openapi ([#20](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/20)) ([3d06ba6](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/3d06ba62aa94544512c87a2ec0e8078ee76ca836))
* **deps:** update opentelemetry ([#22](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/22)) ([7c5495b](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/7c5495b2a8502e637ddbd6fc0a51723a99cc8498))
* **renovate:** exclude controller image from updates ([#37](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/37)) ([dfe0a32](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/dfe0a329530e6b5e4cff7d237aff21963a76a92e))
* replace template placeholders with project identity ([#1](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/1)) ([ad076b4](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/ad076b4b49155e9868237bac860211ff1da45cb0))


### CI/CD

* add NetBox integration test workflow ([#25](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/issues/25)) ([23679d4](https://github.com/colonel-byte/cluster-api-ipam-provider-netbox/commit/23679d4ce39c79cb4be6fe068dac6f6bcceae9d9))
