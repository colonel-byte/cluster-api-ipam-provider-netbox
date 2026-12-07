# Copyright 2026 colonel-byte
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# syntax=docker/dockerfile:1

# The controller image goreleaser's dockers_v2 block builds, mirroring
# cluster-api-addon-provider-zarf's containers/manager/Dockerfile: the context holds prebuilt
# binaries at ${TARGETPLATFORM}/, so this file copies rather than compiles. `make docker-build`
# stages the same context shape for a local single-arch build.
#
# The digest is pinned, and Renovate owns moving it. A floating tag in a controller image is how
# a management cluster ends up running something nobody chose.
#
# Chainguard static, matching the sister providers' base image: no shell, no package manager,
# nothing to exec into. This controller reads NetBox API tokens from Secrets, so the image has
# nothing in it that could read process memory or open a socket.
FROM cgr.dev/chainguard/static:latest@sha256:9616212efb30553fb3426d2ce6dc82ff0c0199b209052683a76401331b654b80

ARG TARGETPLATFORM

# Renamed to /manager so the deployment's command does not carry the project name.
COPY ${TARGETPLATFORM}/cluster-api-ipam-provider-netbox /manager

USER 65532:65532

ENTRYPOINT ["/manager"]
