# QuicBaaS Makefile
# High-performance distributed key-value database

# Use bash for shell commands (required for PIPESTATUS and other bash features)
SHELL := /bin/bash

.PHONY: help
.DEFAULT_GOAL := help

# Variables
APP_NAME := quicbaas
VERSION := $(shell cat VERSION 2>/dev/null | tr -d '\n' || git describe --tags --always --dirty 2>/dev/null || echo "0.1.0-dev")
# The stamps are the commit's, never the clock's (SPEC row reproducible-builds):
# the full commit hash, and as BUILD_TIME the commit time in UTC, the values
# scripts/release-build.sh stamps on the release binaries.
GIT_COMMIT := $(shell git rev-parse HEAD 2>/dev/null || echo "unknown")
BUILD_TIME := $(shell TZ=UTC0 git log -1 --date=format-local:'%Y-%m-%dT%H:%M:%SZ' --format=%cd 2>/dev/null || echo "unknown")
# The toolchain pins (GO_VERSION, GOLANGCI_VERSION, GOSEC_VERSION,
# GOVULNCHECK_VERSION, SERENA_VERSION, GOPLS_VERSION) live in ONE file that both
# this Makefile and the Go binaries read — see pkg/version/toolchain.mk for why.
include pkg/version/toolchain.mk

# Directories
BIN_DIR := bin
BUILD_DIR := build
DIST_DIR := dist
COVERAGE_DIR := coverage
CMD_DIR := cmd/$(APP_NAME)
DAEMON_CMD_DIR := cmd/$(APP_NAME)d
PKG_DIR := pkg
INTERNAL_DIR := internal
TEST_DIR := test
PROTO_DIR := api/proto

# Build flags with version injection
LDFLAGS := -X github.com/jeremyhahn/go-quicbaas/pkg/version.Version=$(VERSION) \
           -X github.com/jeremyhahn/go-quicbaas/pkg/version.BuildTime=$(BUILD_TIME) \
           -X github.com/jeremyhahn/go-quicbaas/pkg/version.GitCommit=$(GIT_COMMIT)

# Static build flags
STATIC_LDFLAGS := $(LDFLAGS) -s -w -extldflags '-static'

# Go commands (prefer PATH; allow override)
GOCMD ?= go
GOBUILD := $(GOCMD) build
GOTEST := $(GOCMD) test

# Test CPU budget. go test -p runs that many test binaries at once, and each
# one otherwise takes the job's full GOMAXPROCS (and -parallel defaults to it),
# so a job used about -p times its CPU quota. The budget is the cgroup v2
# quota (ceil(quota/period) from $(TEST_CPU_MAX_FILE), the cgroup v2 cpu.max),
# else $GOMAXPROCS, else nproc, else 1. go test runs min(TEST_P, budget)
# binaries at once (TEST_JOBS), and each gets budget/TEST_JOBS CPUs, never
# fewer than 1, so the job never runs more test binaries than it has CPUs.
# Override with TEST_CPU_BUDGET=<n> and TEST_P=<n>; TEST_CPU_MAX_FILE names
# another cpu.max (tests).
TEST_CPU_MAX_FILE ?= /sys/fs/cgroup/cpu.max
TEST_P ?= 2
ifeq ($(origin TEST_CPU_BUDGET),undefined)
TEST_CPU_BUDGET := $(shell q=max; p=100000; \
	if [ -r $(TEST_CPU_MAX_FILE) ]; then read q p < $(TEST_CPU_MAX_FILE); fi; \
	if [ "$$q" != max ] && [ "$$p" -gt 0 ] 2>/dev/null; then echo $$(( (q + p - 1) / p )); \
	elif [ -n "$$GOMAXPROCS" ]; then echo "$$GOMAXPROCS"; \
	else nproc 2>/dev/null || echo 1; fi)
endif
TEST_JOBS := $(shell b=$(TEST_CPU_BUDGET); p=$(TEST_P); [ $$p -le $$b ] 2>/dev/null || p=$$b; [ $$p -ge 1 ] 2>/dev/null || p=1; echo $$p)
TEST_BIN_CPUS := $(shell n=$$(( $(TEST_CPU_BUDGET) / $(TEST_JOBS) )); [ $$n -ge 1 ] || n=1; echo $$n)
TEST_CPU_ENV := GOMAXPROCS=$(TEST_BIN_CPUS)
TEST_CPU_FLAGS := -p $(TEST_JOBS) -parallel $(TEST_BIN_CPUS)
GOGET := $(GOCMD) get
GOMOD := $(GOCMD) mod
GOFMT ?= gofmt
# Recursive (=), so `go env` runs only when a lint recipe expands it, not on
# every make invocation: CI hosts that run make without Go on PATH (the
# integration image job) printed "go: command not found" at parse time.
GOLINT = $(shell go env GOPATH)/bin/golangci-lint
# GOLANGCI_VERSION, GOSEC_VERSION, GOVULNCHECK_VERSION, ACTIONLINT_VERSION,
# SHELLCHECK_VERSION (with its tarball digests), SERENA_VERSION, GOPLS_VERSION,
# GO_TOOL_DEPENDENCY_FLOORS (what gopls, gosec and gitleaks are built with),
# SERENA_DEPENDENCY_FLOORS (what serena's own uv tool environment is built
# with), OPENCODE_VERSION (with its tarball digests) and PROTOC_VERSION /
# PROTOC_GEN_GO_VERSION / PROTOC_GEN_GO_GRPC_VERSION (with protoc's tarball
# digests) are included above from pkg/version/toolchain.mk, the repository's
# only copy of them. `make install-tools` installs them, CI reads
# them through `make print-<VAR>` (.github/workflows/ci.yml), and the Software
# Factory worker image is built with them — by `make build-worker-image` and by
# the daemon's worker image refresh, which embeds the same file.

# Benchmark configuration
BENCHTIME ?= 100ms

# ==============================================================================
# QuicBaaS Feature Build Configuration
# ==============================================================================
# Core features are always included:
#   KV Storage, Seal/Unseal, KMS, Secrets, RBAC, Backup, Metrics, gRPC
#
# Optional features default to enabled. Set to 0 to exclude from build.
#
# Example: make build WITH_VECTOR=0 WITH_RAG=0 WITH_MCP=0
# Example: make build-embedded (single-node, no cluster features)

# ------------------------------------------------------------------------------
# Distributed Features (default: enabled)
# ------------------------------------------------------------------------------
# Raft cluster mode (includes Discovery + Cluster DEK)
WITH_RAFT        ?= 1

# ------------------------------------------------------------------------------
# Data Models (default: enabled)
# ------------------------------------------------------------------------------
# Time series metrics (aggregations, retention, downsampling)
WITH_TIMESERIES  ?= 1
# Vector database (HNSW index)
WITH_VECTOR      ?= 1
# Retrieval Augmented Generation (requires VECTOR)
WITH_RAG         ?= 1

# ------------------------------------------------------------------------------
# API Servers (default: enabled, gRPC is core)
# ------------------------------------------------------------------------------
# REST/HTTP API
WITH_REST        ?= 1
# QUIC protocol
WITH_QUIC        ?= 1
# Model Context Protocol (LLM tools)
WITH_MCP         ?= 1

# ------------------------------------------------------------------------------
# WebSocket Messaging Protocols (default: enabled)
# ------------------------------------------------------------------------------
# These protocols run as subprotocols over the WebSocket transport layer.
# WebSocket and Echo subprotocol are always included (core transport + testing).
#
# MQTT 3.1.1/5.0 over WebSocket
WITH_MQTT        ?= 1
# AMQP 0-9-1 over WebSocket
WITH_AMQP        ?= 1
# STOMP 1.2 over WebSocket
WITH_STOMP       ?= 1

# ------------------------------------------------------------------------------
# Agent Orchestration (requires MCP)
# ------------------------------------------------------------------------------
# External Dependencies (default: disabled)
# ------------------------------------------------------------------------------
# L2 Redis cache (requires external Redis)
WITH_L2_REDIS    ?= 0

# ------------------------------------------------------------------------------
# KMS Backends (default: disabled, software backend always available)
# See docs/security/kms.md for details on each backend.
# ------------------------------------------------------------------------------
# Cloud provider umbrellas: unset by default; 1 = every service on, 0 = every
# service off, overriding the toggles. Left unset, the service toggles below
# (WITH_AWS_KMS, WITH_GCP_STORAGE, ...) decide.
# AWS: KMS, S3 and Glacier
WITH_AWS         ?=
# GCP: Cloud KMS and Cloud Storage
WITH_GCP         ?=
# Azure: Key Vault, Blob Storage and Archive
WITH_AZURE       ?=
# Per-service KMS toggles
WITH_AWS_KMS     ?= 0
WITH_GCP_KMS     ?= 0
WITH_AZURE_KV    ?= 0
# HashiCorp Vault
WITH_VAULT       ?= 0
# PKCS#11 (HSM/smart cards) - requires CGO
WITH_PKCS11      ?= 0
# Quantum-safe cryptography (ML-DSA, ML-KEM)
WITH_QUANTUM     ?= 0

# ------------------------------------------------------------------------------
# Object Storage Backends (default: disabled for local builds, enabled for integration tests)
# Used by backup/restore system. See docs/backup.md for details.
# ------------------------------------------------------------------------------
# The older names WITH_AWSS3, WITH_GCS and WITH_AZUREBLOB are accepted aliases.
# AWS S3
WITH_AWS_S3        ?= $(if $(WITH_AWSS3),$(WITH_AWSS3),0)
# AWS Glacier
WITH_GLACIER       ?= 0
# GCP Cloud Storage
WITH_GCP_STORAGE   ?= $(if $(WITH_GCS),$(WITH_GCS),0)
# Azure Blob Storage
WITH_AZURE_BLOB    ?= $(if $(WITH_AZUREBLOB),$(WITH_AZUREBLOB),0)
# Azure Archive Storage
WITH_AZURE_ARCHIVE ?= 0
# MinIO (S3-compatible, commonly used for local testing)
WITH_MINIO         ?= 0

# Cloud umbrellas (ruling 683 (1) form): 1 turns on, 0 forces off, every
# service of the provider, over the individual toggles.
ifeq ($(WITH_AWS),1)
  override WITH_AWS_KMS := 1
  override WITH_AWS_S3 := 1
  override WITH_GLACIER := 1
else ifeq ($(WITH_AWS),0)
  override WITH_AWS_KMS := 0
  override WITH_AWS_S3 := 0
  override WITH_GLACIER := 0
endif
ifeq ($(WITH_GCP),1)
  override WITH_GCP_KMS := 1
  override WITH_GCP_STORAGE := 1
else ifeq ($(WITH_GCP),0)
  override WITH_GCP_KMS := 0
  override WITH_GCP_STORAGE := 0
endif
ifeq ($(WITH_AZURE),1)
  override WITH_AZURE_KV := 1
  override WITH_AZURE_BLOB := 1
  override WITH_AZURE_ARCHIVE := 1
else ifeq ($(WITH_AZURE),0)
  override WITH_AZURE_KV := 0
  override WITH_AZURE_BLOB := 0
  override WITH_AZURE_ARCHIVE := 0
endif

# ==============================================================================
# Dependency Validation
# ==============================================================================

# RAG requires VECTOR
ifeq ($(WITH_RAG),1)
  ifneq ($(WITH_VECTOR),1)
    $(error WITH_RAG=1 requires WITH_VECTOR=1)
  endif
endif

# ==============================================================================
# Build Tags - accumulate based on optional features
# ==============================================================================
# hashicorpmetrics: Use hashicorp/go-metrics instead of deprecated armon/go-metrics
#                   Required to avoid module path conflicts with memberlist
# local:            Local filesystem storage backend (always available, no external deps)
BUILD_TAGS := hashicorpmetrics local

# Distributed features
ifeq ($(WITH_RAFT),1)
  BUILD_TAGS += raft
endif

# Data model features
# quicbaas data-model features ride on qrdb engines; each feature tag is
# paired with qrdb's own engine tag (qrdb_ts / qrdb_vector) so the real
# engine is compiled in rather than qrdb's feature-disabled stub.
ifeq ($(WITH_TIMESERIES),1)
  BUILD_TAGS += timeseries qrdb_ts
endif
ifeq ($(WITH_VECTOR),1)
  BUILD_TAGS += vector qrdb_vector
endif
ifeq ($(WITH_RAG),1)
  BUILD_TAGS += rag qrdb_vector
endif

# API server features
ifeq ($(WITH_REST),1)
  BUILD_TAGS += rest
endif
ifeq ($(WITH_QUIC),1)
  BUILD_TAGS += quic
endif
ifeq ($(WITH_MCP),1)
  BUILD_TAGS += mcp
endif

# WebSocket Messaging Protocols (subprotocols over WebSocket transport)
ifeq ($(WITH_MQTT),1)
  BUILD_TAGS += quicbaas_mqtt
endif
ifeq ($(WITH_AMQP),1)
  BUILD_TAGS += quicbaas_amqp
endif
ifeq ($(WITH_STOMP),1)
  BUILD_TAGS += quicbaas_stomp
endif


# External dependencies
ifeq ($(WITH_L2_REDIS),1)
  BUILD_TAGS += l2_redis
endif

# KMS/XKMS backend tags (passed to go-xkms)
ifeq ($(WITH_AWS_KMS),1)
  BUILD_TAGS += awskms
endif
ifeq ($(WITH_GCP_KMS),1)
  BUILD_TAGS += gcpkms
endif
ifeq ($(WITH_AZURE_KV),1)
  BUILD_TAGS += azurekv
endif
ifeq ($(WITH_VAULT),1)
  BUILD_TAGS += vault
endif
ifeq ($(WITH_PKCS11),1)
  BUILD_TAGS += pkcs11
endif
ifeq ($(WITH_QUANTUM),1)
  BUILD_TAGS += quantum
endif

# Object storage backend tags. glacier and azurearchive build archive-only backends: object-storage archive targets, not backup stores.
ifeq ($(WITH_AWS_S3),1)
  BUILD_TAGS += awss3
endif
ifeq ($(WITH_GLACIER),1)
  BUILD_TAGS += glacier
endif
ifeq ($(WITH_GCP_STORAGE),1)
  BUILD_TAGS += gcpstorage
endif
ifeq ($(WITH_AZURE_BLOB),1)
  BUILD_TAGS += azureblob
endif
ifeq ($(WITH_AZURE_ARCHIVE),1)
  BUILD_TAGS += azurearchive
endif
ifeq ($(WITH_MINIO),1)
  BUILD_TAGS += minio
endif

# ------------------------------------------------------------------------------
# Desktop GUI (default: disabled, requires Wails v2 + CGO)
# ------------------------------------------------------------------------------
# Wails v2 desktop application (Svelte 5 + Tailwind + daisyUI)
# Requires: wails CLI, node/npm, webkit2gtk-4.1 (Linux)
WITH_GUI         ?= 0

# GUI requires CGO and adds desktop + webkit2_41 build tags
ifeq ($(WITH_GUI),1)
  GUI_CGO_ENABLED := 1
endif

# ==============================================================================
# Codec Build Configuration (github.com/jeremyhahn/go-codec v1.3.0)
# ==============================================================================
# All codecs enabled by default. Set to 0 to exclude from build.
WITH_CODEC_JSON     ?= 1
WITH_CODEC_YAML     ?= 1
WITH_CODEC_TOML     ?= 1
WITH_CODEC_MSGPACK  ?= 1
WITH_CODEC_BSON     ?= 1
WITH_CODEC_CBOR     ?= 1
WITH_CODEC_PROTOBUF ?= 1

# Accumulate codec build tags
ifeq ($(WITH_CODEC_JSON),1)
  BUILD_TAGS += codec_json
endif
ifeq ($(WITH_CODEC_YAML),1)
  BUILD_TAGS += codec_yaml
endif
ifeq ($(WITH_CODEC_TOML),1)
  BUILD_TAGS += codec_toml
endif
ifeq ($(WITH_CODEC_MSGPACK),1)
  BUILD_TAGS += codec_msgpack
endif
ifeq ($(WITH_CODEC_BSON),1)
  BUILD_TAGS += codec_bson
endif
ifeq ($(WITH_CODEC_CBOR),1)
  BUILD_TAGS += codec_cbor
endif
ifeq ($(WITH_CODEC_PROTOBUF),1)
  BUILD_TAGS += codec_protobuf
endif

# Desktop GUI build tags
ifeq ($(WITH_GUI),1)
  BUILD_TAGS += desktop webkit2_41
endif

# dolthub/go-mysql-server's internal/regex ships exactly two files, gated
# `cgo && !gms_pure_go` and `gms_pure_go`. The daemon links 42 packages from
# that module and is always built CGO_ENABLED=0 (static binary), which selects
# neither file and fails the whole build:
#
#   internal/regex: build constraints exclude all Go files in .../internal/regex
#
# So gms_pure_go is not a preference here, it is the only configuration in
# which the daemon compiles at all. It is applied to every target rather than
# just the CGO-free ones so the daemon and the client agree on RLIKE/REGEXP
# semantics instead of quietly using different engines.
BUILD_TAGS += gms_pure_go

# ci-template GO_BUILD_TAGS: the workflow passes its space-separated tag list
# to lint, build, coverage, security and integration-test (#1580). It is added
# to the repository set here, before any tag list derives from BUILD_TAGS, so
# every target honours it; an empty GO_BUILD_TAGS adds nothing.
BUILD_TAGS += $(GO_BUILD_TAGS)

# Strip leading/trailing spaces for go build
BUILD_TAGS_ARG := $(if $(strip $(BUILD_TAGS)),-tags '$(strip $(BUILD_TAGS))',)
# FIPS builds need to combine fips tag with optional features
FIPS_BUILD_TAGS := $(strip $(BUILD_TAGS))
FIPS_BUILD_TAGS_ARG := -tags '$(strip $(FIPS_BUILD_TAGS))'
# Integration tests need Raft (cluster mode), vector, and cloud object storage backends
INTEGRATION_BUILD_TAGS := $(strip $(BUILD_TAGS)) raft vector qrdb_vector rag awss3 gcpstorage azureblob minio
# The integration stack's test runner reads the default build tags from
# QUICBAAS_BUILD_TAGS (test/integration/kubernetes_build_tag). Exporting it
# hands it to every recipe, so each compose run, the generic integration-test
# shard run included, passes it to the container.
export QUICBAAS_BUILD_TAGS = $(strip $(BUILD_TAGS))

# Docker - detect V2 vs V1
DOCKER := docker
DOCKER_COMPOSE := $(shell docker compose version >/dev/null 2>&1 && echo "docker compose" || echo "docker-compose")
DOCKER_IMAGE := $(APP_NAME)
DOCKER_TAG := $(VERSION)
DOCKER_REGISTRY := ghcr.io/jeremyhahn

# Per-run Docker identities. CI may supply RUN_ID; otherwise the first make
# invocation creates a repo-local id that lifecycle commands reuse. In CI the
# id is the run, the attempt and the job, plus QUICBAAS_TEST_SHARD when set:
# the integration shards share a job id and may share a host, and the id names
# host-side files (/tmp/quicbaas-<id>-*, the module credential file and the
# go.mod backups among them) that one shard must not clear under another.
RUN_ID_FILE ?= .quicbaas-run-id
RUN_ID := $(or $(RUN_ID),$(shell if [ -s "$(RUN_ID_FILE)" ]; then tr -d '\n' < "$(RUN_ID_FILE)"; else id=$$(if [ -n "$${GITHUB_RUN_ID:-}" ]; then printf '%s-%s-%s%s' "$${GITHUB_RUN_ID}" "$${GITHUB_RUN_ATTEMPT:-1}" "$${GITHUB_JOB:-job}" '$(if $(QUICBAAS_TEST_SHARD),-$(QUICBAAS_TEST_SHARD))'; else printf '%s-%s-%s' "$$(basename "$$(pwd)")" "$$(date +%s%N)" "$$$$"; fi); printf '%s\n' "$$id" > "$(RUN_ID_FILE)"; printf '%s' "$$id"; fi))
RUN_ID_SLUG := $(shell printf '%s' '$(RUN_ID)' | tr '[:upper:]_/' '[:lower:]--' | tr -cs 'a-z0-9_-' '-' | sed -e 's/^-*//' -e 's/-*$$//' -e 's/^$$/run/')
DOCKER_TAG_RUN := $(DOCKER_TAG)-$(RUN_ID_SLUG)
DOCKER_LATEST_TAG := latest-$(RUN_ID_SLUG)
DOCKER_DEV_TAG := dev-$(RUN_ID_SLUG)
DOCKER_FIPS_TAG := fips-$(RUN_ID_SLUG)
DOCKER_TEST_TAG := test-$(RUN_ID_SLUG)
DOCKER_RUN_LABEL := quicbaas.run=$(RUN_ID_SLUG)
COMPOSE_PROJECT := quicbaas-$(RUN_ID_SLUG)
# CI names the integration stack per run (ci-template IT_PROJECT).
COMPOSE_PROJECT_INTEGRATION := $(or $(IT_PROJECT),$(COMPOSE_PROJECT)-integration)
# The integration stack's test-runner image (#3002): integration-test builds it
# under this tag and certs-init runs it. CI's integration-image job builds it
# once (make integration-images) and each shard loads it (IT_PREBUILT=1).
IT_TEST_IMAGE ?= $(COMPOSE_PROJECT_INTEGRATION)-test:local
# The teardown of integration-test removes the test-runner image, except an
# image of the CI run: on a self-hosted host the run's shards share one, under
# the tag <image>-r<run id>-<attempt> of scripts/ci-image-once.sh, and the
# first shard to finish must not remove it under the others. The reaper
# removes such an image once no job of the run uses it.
IT_TEST_IMAGE_RM = case "$(IT_TEST_IMAGE)" in *-r$${GITHUB_RUN_ID:-}-$${GITHUB_RUN_ATTEMPT:-}) ;; *) $(DOCKER) image rm "$(IT_TEST_IMAGE)" >/dev/null 2>&1 || true ;; esac
# The stack's fixture images (#3463). The compose file pins each by digest
# behind an IT_<SERVICE>_IMAGE variable. integration-images pulls each pinned
# ref once and tags it quicbaas-it-fixture-<service>:handover; CI saves those
# tags with the test-runner image, and an IT_PREBUILT=1 shard points the
# variables at them and starts the stack with --pull never. The tag is fixed
# because its content is the pinned digest.
IT_FIXTURE_SERVICES := floci minio azurite fake-gcs-server
it_fixture_tag = quicbaas-it-fixture-$(1):handover
IT_FIXTURE_TAGS := $(foreach svc,$(IT_FIXTURE_SERVICES),$(call it_fixture_tag,$(svc)))
# The compose variable each fixture service reads its image from.
IT_FIXTURE_ENV := IT_FLOCI_IMAGE=$(call it_fixture_tag,floci) IT_MINIO_IMAGE=$(call it_fixture_tag,minio) IT_AZURITE_IMAGE=$(call it_fixture_tag,azurite) IT_FAKE_GCS_IMAGE=$(call it_fixture_tag,fake-gcs-server)
COMPOSE_PROJECT_TEST := $(COMPOSE_PROJECT)-test
COMPOSE_PROJECT_CACHE := $(COMPOSE_PROJECT)-cache
COMPOSE_PROJECT_CLUSTER := $(COMPOSE_PROJECT)-cluster
COMPOSE_PROJECT_SEAL := $(COMPOSE_PROJECT)-seal
COMPOSE_PROJECT_TENANTBARRIER := $(COMPOSE_PROJECT)-tenantbarrier
COMPOSE_PROJECT_SEAL_HW := $(COMPOSE_PROJECT)-seal-hw
COMPOSE_PROJECT_SIGNALBRIDGE := $(COMPOSE_PROJECT)-signalbridge
COMPOSE_PROJECT_E2E := $(COMPOSE_PROJECT)-e2e
COMPOSE_PROJECT_AGENT := $(COMPOSE_PROJECT)-agent
COMPOSE_PROJECT_FLEET := $(COMPOSE_PROJECT)-fleet
COMPOSE_PROJECT_CONTAINERRUNTIME := $(COMPOSE_PROJECT)-containerruntime
COMPOSE_PROJECT_KUBERNETES_CRI := $(COMPOSE_PROJECT)-kubernetes-cri
export RUN_ID RUN_ID_SLUG
export QUICBAAS_IMAGE ?= $(DOCKER_IMAGE):$(DOCKER_LATEST_TAG)
export QUICBAAS_DEV_IMAGE ?= $(DOCKER_IMAGE):$(DOCKER_DEV_TAG)
export QUICBAAS_TEST_IMAGE ?= $(DOCKER_IMAGE):$(DOCKER_TEST_TAG)
export QUICBAAS_SWTPM_IMAGE ?= $(DOCKER_IMAGE)/swtpm:$(DOCKER_LATEST_TAG)
export SIGNALBRIDGE_IMAGE ?= signalbridge:$(DOCKER_LATEST_TAG)
export QUICBAAS_E2E_SANDBOX_IMAGE ?= $(DOCKER_IMAGE)-e2e-sandbox-agent:$(DOCKER_LATEST_TAG)

# Proto tools. protoc and its two Go plugins are pinned in
# pkg/version/toolchain.mk (PROTOC_VERSION, PROTOC_GEN_GO_VERSION,
# PROTOC_GEN_GO_GRPC_VERSION); `make install-proto-tools` installs exactly those
# and `make proto-gen` refuses any other (go-quicbaas#481). protoc goes under
# PROTOC_PREFIX (bin/protoc plus the well-known types in include/, which protoc
# finds relative to its own binary); put $(PROTOC_PREFIX)/bin on PATH.
PROTOC := protoc
PROTOC_PREFIX ?= $(HOME)/.local
BUF := buf
# BUF_DIR is where `make proto-breaking` keeps the buf it installs when none is
# on PATH; .gitignore covers it.
BUF_DIR := $(CURDIR)/.tmp/tools

# PROTO_QRDB_DIR points at a go-qrdb source tree so the quicbaas protos can
# import pkg/api/grpc/proto/qrdbv1/authz.proto (the qrdb.v1.permission method
# option the unified server's reflection interceptor enforces). It defaults to
# the go-qrdb release go.mod pins, read from the module cache, so generated code
# always matches the qrdb QuicBaaS builds and deploys with -- never a sibling
# checkout's unreleased main. Override it only to test against a qrdb change
# before that change is tagged.
PROTO_QRDB_DIR ?= $(shell GOWORK=off $(GOCMD) list -m -f '{{.Dir}}' github.com/jeremyhahn/go-qrdb 2>/dev/null)

# Colors for output (using tput for portability)
RED := $(shell tput setaf 1 2>/dev/null || echo "")
GREEN := $(shell tput setaf 2 2>/dev/null || echo "")
YELLOW := $(shell tput setaf 3 2>/dev/null || echo "")
BLUE := $(shell tput setaf 4 2>/dev/null || echo "")
NC := $(shell tput sgr0 2>/dev/null || echo "")

# go_packages is a recipe fragment for $(call go_packages,LIST ARGS,PATTERN):
# it runs `go list LIST ARGS` in the recipe's directory, drops the packages
# matching the grep pattern PATTERN, and leaves the rest in the shell variable
# pkgs for `go test ... $$pkgs`. It exits 1, naming the target, when go list
# fails or nothing is left: `go test` with no package arguments tests only the
# current directory's package and can pass, so a broken go.mod or an
# over-wide filter would otherwise report green on red.
go_packages = pkgs=$$(go list $(1)) || { echo "$(RED)$@: go list failed, so there is nothing to test$(NC)"; exit 1; }; \
	pkgs=$$(printf '%s\n' "$$pkgs" | grep -v -e '$(2)'); \
	if [ -z "$$pkgs" ]; then echo "$(RED)$@: go list found no packages outside '$(2)'$(NC)"; exit 1; fi

# SHARD and SHARDS pick one slice of a package list: `make coverage-shard
# SHARD=1 SHARDS=4` runs the second of four. The defaults are the whole list.
SHARD ?= 0
SHARDS ?= 1

# check_shard is a recipe fragment for $(call check_shard,SHARD,SHARDS): it
# exits 1, naming the target, unless both are numbers and SHARD < SHARDS.
check_shard = case "$(1):$(2)" in *[!0-9:]* | :* | *:) echo "$(RED)$@: SHARD and SHARDS must be numbers, got SHARD=$(1) SHARDS=$(2)$(NC)"; exit 1 ;; esac; \
	if [ "$(1)" -ge "$(2)" ]; then echo "$(RED)$@: SHARD=$(1) must be below SHARDS=$(2)$(NC)"; exit 1; fi

# RACE_SHARD_TIMES lists the measured -race test time of each COVER_PKGS
# package, one `<seconds> <import path>` line each (`#` lines are comments).
# shard_packages deals the race shards by it (#3483).
RACE_SHARD_TIMES ?= test/race-shard-times.txt

# shard_packages is a recipe fragment for $(call shard_packages,LIST ARGS), run
# after go_packages with the same go list flags (build tags): it narrows the
# shell variable pkgs to shard SHARD of SHARDS. A package weighs its measured
# -race test time from RACE_SHARD_TIMES; a package the file does not list
# weighs the bytes of its _test.go files times the listed packages' seconds
# per test byte, so a new package still lands somewhere sensible until the
# file is measured again. An unreadable file or a malformed line fails the
# target. Heaviest first (ties by import path), each package goes to the
# lightest shard so far (ties to the lowest index). The deal depends only on
# the tree, so every shard computes the same split: the shards are disjoint
# and together hold every package, untested ones included.
# A non-empty second argument (a package selection) lets a shard hold no package.
shard_none_fails = if [ -z "$$pkgs" ]; then echo "$(RED)$@: shard $(SHARD) of $(SHARDS) holds no package$(NC)"; exit 1; fi
shard_packages = $(call check_shard,$(SHARD),$(SHARDS)); \
	dirs=$$(go list $(1) -f '{{.ImportPath}} {{.Dir}}' $$pkgs) || { echo "$(RED)$@: go list failed, so there is nothing to shard$(NC)"; exit 1; }; \
	weights=$$(printf '%s\n' "$$dirs" | \
		while read -r p d; do printf '%s %s\n' "$$(cat "$$d"/*_test.go 2>/dev/null | wc -c)" "$$p"; done | \
		awk -v f='$(RACE_SHARD_TIMES)' ' \
			BEGIN { while ((r = (getline l < f)) > 0) { n++; if (l ~ /^[ \t]*(\#|$$)/) continue; k = split(l, a, " "); \
				if (k != 2 || a[1] !~ /^[0-9]+(\.[0-9]+)?$$/) { printf "%s:%d: want <seconds> <import path>\n", f, n > "/dev/stderr"; bad = 1; exit 1 }; t[a[2]] = a[1] }; \
				if (r < 0) { printf "%s: cannot read it\n", f > "/dev/stderr"; bad = 1; exit 1 } } \
			{ b[NR] = $$1; p[NR] = $$2; if ($$2 in t) { kt += t[$$2]; kb += $$1 } } \
			END { if (bad) exit 1; r = kb > 0 ? kt / kb : 0.001; \
				for (i = 1; i <= NR; i++) printf "%d %s\n", ((p[i] in t) ? t[p[i]] : b[i] * r) * 1000 + 0.5, p[i] }') || \
		{ echo "$(RED)$@: cannot weigh the packages by $(RACE_SHARD_TIMES)$(NC)"; exit 1; }; \
	pkgs=$$(printf '%s\n' "$$weights" | \
		LC_ALL=C sort -k1,1nr -k2,2 | \
		awk -v s=$(SHARD) -v n=$(SHARDS) 'BEGIN { for (i = 0; i < n; i++) w[i] = 0 } { b = 0; for (i = 1; i < n; i++) if (w[i] < w[b]) b = i; w[b] += $$1; if (b == s) print $$2 }'); \
	$(if $(strip $(2)),:,$(shard_none_fails))

# GO_TEST_PKGS selects the packages of test, test-unit, race, coverage and
# coverage-shard; GO_LINT_PKGS selects those of lint, lint-go, lint-core and
# vet. Each is a space-separated list of `./dir` paths, `.` for the module
# root, or import paths. Each target runs the selection's intersection with its
# own package list under its own build tags; unset or empty, a target runs
# today's list, and an empty intersection is a pass that runs nothing.
# go-test-pkgs, go-lint-pkgs and coverage-shard-pkgs print the result.
GO_TEST_PKGS ?=
GO_LINT_PKGS ?=
UNIT_TEST_PKGS := ./pkg/... ./cmd/... ./internal/... ./scripts/... ./test/buildgates/...
RACE_PKGS := ./pkg/... ./cmd/... ./internal/...
LINT_PKGS := ./...

# select_pkgs is a recipe fragment for $(call select_pkgs,SELECTION,TAGS VAR,LIST):
# it leaves in the shell variable pkgs the `./dir` paths of the packages of
# LIST (under the tags of the variable named TAGS VAR) that SELECTION names, or
# LIST itself when SELECTION is empty. The tag variable is expanded only for a
# set selection.
select_pkgs = $(if $(strip $(1)),$(call select_pkgs_set,$(1),$($(2)),$(3)),pkgs='$(strip $(3))')
select_pkgs_set = want=$$($(GOCMD) list -e -tags '$(2)' -f '{{.ImportPath}}' $(1)) || { echo "$(RED)$@: go list failed on the package selection$(NC)"; exit 1; }; \
	want=" $$(echo $$want) "; \
	have=$$($(GOCMD) list -tags '$(2)' -f '{{.ImportPath}} {{.Dir}}' $(3)) || { echo "$(RED)$@: go list failed so there is nothing to select from$(NC)"; exit 1; }; \
	pkgs=$$(printf '%s\n' "$$have" | while read -r p d; do case "$$want" in *" $$p "*) if [ "$$d" = "$$PWD" ]; then echo .; else echo "./$${d\#$$PWD/}"; fi ;; esac; done)

# narrow_pkgs is a recipe fragment for $(call narrow_pkgs,SELECTION,TAGS VAR):
# it keeps in the shell variable pkgs (import paths) only the packages
# SELECTION names, and does nothing when SELECTION is empty.
narrow_pkgs = $(if $(strip $(1)),$(call narrow_pkgs_set,$(1),$($(2))),:)
narrow_pkgs_set = want=$$($(GOCMD) list -e -tags '$(2)' -f '{{.ImportPath}}' $(1)) || { echo "$(RED)$@: go list failed on the package selection$(NC)"; exit 1; }; \
	want=" $$(echo $$want) "; \
	pkgs=$$(printf '%s\n' "$$pkgs" | while read -r p; do case "$$want" in *" $$p "*) echo "$$p" ;; esac; done)

test_pkgs = $(call select_pkgs,$(GO_TEST_PKGS),TEST_TAGS,$(UNIT_TEST_PKGS))
race_pkgs = $(call select_pkgs,$(GO_TEST_PKGS),BUILD_TAGS,$(RACE_PKGS))
lint_pkgs = $(call select_pkgs,$(GO_LINT_PKGS),$(1),$(LINT_PKGS))

# LINT_BASE / VET_BASE scope lint-go and vet to what a change touched (#3627):
# scripts/lint-scope.sh names the packages BASE..TIP changed and their direct
# importers under every tag set the gate runs, and the target re-runs itself
# with GO_LINT_PKGS set to them. lane-verify fills BASE with the merge base and
# TIP with the tip it checked out. Unset, each target runs as before; CI never
# sets them.
LINT_BASE ?=
LINT_TIP ?= HEAD
VET_BASE ?=
VET_TIP ?= HEAD

# scoped_make is a recipe fragment for
# $(call scoped_make,BASE VAR,TIP VAR,TAG SETS,TARGET,RECIPE IF NONE): it runs
# TARGET with BASE VAR cleared, over every package when the scope is ALL, over
# the scoped packages otherwise, and RECIPE IF NONE when no Go package changed.
scoped_make = scope=$$(sh scripts/lint-scope.sh '$($(1))' '$($(2))' $(3)) || { echo "$(RED)$@: scripts/lint-scope.sh $($(1)) $($(2)) failed$(NC)"; exit 1; }; \
	case $$scope in \
	ALL) echo "$(BLUE)$@: $(1)=$($(1)) changes a file every package depends on: running every package$(NC)"; \
		exec $(MAKE) --no-print-directory $(4) $(1)= ;; \
	'') echo "$(YELLOW)$@: $(1)=$($(1)) touches no Go package$(NC)"; $(5) ;; \
	*) scope=$$(echo $$scope); echo "$(BLUE)$@: $(1)=$($(1)) scopes the run to: $$scope$(NC)"; \
		exec $(MAKE) --no-print-directory $(4) $(1)= GO_LINT_PKGS="$$scope" ;; \
	esac
# The note names no target: `make lint` must run the very commands lint-core runs.
no_selected_pkgs = echo "$(YELLOW)No package of $(1) is in this target's list$(NC)"

##@ General

.PHONY: help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\n$(BLUE)Usage:$(NC)\n  make $(GREEN)<target>$(NC)\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  $(GREEN)%-20s$(NC) %s\n", $$1, $$2 } /^##@/ { printf "\n$(BLUE)%s$(NC)\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

.PHONY: version
version: ## Show version information
	@echo "$(APP_NAME) version $(VERSION)"
	@echo "Build time: $(BUILD_TIME)"
	@echo "Git commit: $(GIT_COMMIT)"
	@echo "Go version: $(GO_VERSION)"

##@ Development

.PHONY: deps
deps: ## Download dependencies
	@echo "$(BLUE)Downloading dependencies...$(NC)"
	$(GOMOD) download
	$(GOMOD) tidy

.PHONY: update-deps
update-deps: ## Update dependencies
	@echo "$(BLUE)Updating dependencies...$(NC)"
	$(GOGET) -u ./...
	$(GOMOD) tidy

.PHONY: generate
generate: ## Run go generate
	@echo "$(BLUE)Running go generate...$(NC)"
	$(GOCMD) generate ./...

##@ Protocol Buffers

.PHONY: check-proto-tools
# Generated code names the protoc and plugin versions that wrote it, so a
# regeneration with any other version rewrites every header (and possibly the
# code) in a diff nobody asked for. This compares each tool's own --version
# output with its pin and names every mismatch before failing.
check-proto-tools: ## Fail unless protoc, protoc-gen-go and protoc-gen-go-grpc are the pinned versions
	@fail=0; \
	check() { \
		if [ -z "$$3" ]; then \
			echo "$(RED)$$1 not found on PATH; the pin is $$2$(NC)" >&2; fail=1; \
		elif [ "$$3" != "$$1 $$2" ]; then \
			echo "$(RED)$$1 is '$$3'; the pin is '$$1 $$2'$(NC)" >&2; fail=1; \
		fi; \
	}; \
	check libprotoc "$(PROTOC_VERSION)" "$$($(PROTOC) --version 2>/dev/null)"; \
	check protoc-gen-go "$(PROTOC_GEN_GO_VERSION)" "$$(protoc-gen-go --version 2>/dev/null)"; \
	check protoc-gen-go-grpc "$(PROTOC_GEN_GO_GRPC_VERSION:v%=%)" "$$(protoc-gen-go-grpc --version 2>/dev/null)"; \
	if [ "$$fail" -ne 0 ]; then \
		echo "$(RED)Run 'make install-proto-tools' and put $(PROTOC_PREFIX)/bin and $$($(GOCMD) env GOPATH)/bin first on PATH.$(NC)" >&2; \
		exit 1; \
	fi

.PHONY: proto-gen
proto-gen: check-proto-tools ## Generate protobuf code from .proto files
	@echo "$(BLUE)Generating protobuf code...$(NC)"
	@if [ ! -f "$(PROTO_QRDB_DIR)/pkg/api/grpc/proto/qrdbv1/authz.proto" ]; then \
		echo "$(RED)qrdb authz.proto not found under PROTO_QRDB_DIR=$(PROTO_QRDB_DIR)$(NC)"; \
		echo "$(RED)Fetch the pinned release: go mod download github.com/jeremyhahn/go-qrdb$(NC)"; \
		exit 1; \
	fi
	@$(PROTOC) -I. -I$(PROTO_QRDB_DIR) \
		--go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=require_unimplemented_servers=false \
		$(PROTO_DIR)/*.proto $(PROTO_DIR)/iam/*.proto $(PROTO_DIR)/idp/*.proto
	@echo "$(GREEN)Protobuf code generated successfully$(NC)"

.PHONY: proto-lint
proto-lint: ## Lint proto files
	@echo "$(BLUE)Linting proto files...$(NC)"
	@if ! command -v buf > /dev/null; then \
		echo "$(YELLOW)buf not installed, using protoc lint...$(NC)"; \
		$(PROTOC) --descriptor_set_out=/dev/null $(PROTO_DIR)/*.proto $(PROTO_DIR)/iam/*.proto $(PROTO_DIR)/idp/*.proto; \
	else \
		$(BUF) lint; \
	fi
	@echo "$(GREEN)Proto files linted successfully$(NC)"

.PHONY: proto-breaking
# The gRPC protos guard of the public-surface table (#3527): fails without a
# baseline or the go-qrdb protos, never skips. PROTO_BREAKING_BASE names the
# baseline; empty takes the merge base of HEAD and main, or HEAD's first parent
# on main itself and for a merge HEAD with no main (scripts/verifyprotobreaking).
# Given to verify-public-surface or lint-core, it reaches this target too.
#
# It runs the buf on PATH. Without one it installs buf at BUF_VERSION into
# BUF_DIR, keeps it for the next run and replaces one of another version; a
# failed install fails the target. The install goes to a directory of its own
# and is renamed into place, so targets that run at the same time never see half
# a binary.
PROTO_BREAKING_BASE ?=
proto-breaking: ## Check api/proto for breaking changes against main with buf (installs the pinned buf when none is on PATH)
	@echo "$(BLUE)Checking for breaking changes...$(NC)"
	@set -eu; \
	buf='$(BUF)'; want='$(BUF_VERSION:v%=%)'; \
	if ! command -v "$$buf" > /dev/null; then \
		buf='$(BUF_DIR)/buf'; \
		if [ "$$("$$buf" --version 2> /dev/null || true)" != "$$want" ]; then \
			echo "$(YELLOW)buf is not on PATH; installing buf $(BUF_VERSION) into $(BUF_DIR)...$(NC)"; \
			mkdir -p '$(BUF_DIR)'; \
			tmp="$$(mktemp -d '$(BUF_DIR)/install.XXXXXX')"; \
			trap 'rm -rf "$${tmp:?}"' EXIT; \
			CGO_ENABLED=0 GOBIN="$$tmp" $(GOCMD) install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION); \
			got="$$("$$tmp/buf" --version)"; \
			if [ "$$got" != "$$want" ]; then \
				echo "$(RED)the installed buf is version $$got, not $$want$(NC)" >&2; \
				exit 1; \
			fi; \
			mv -f "$$tmp/buf" "$$buf"; \
		fi; \
	fi; \
	$(GOCMD) run ./scripts/verifyprotobreaking -buf "$$buf" -qrdb-dir '$(PROTO_QRDB_DIR)' $(if $(PROTO_BREAKING_BASE),-base '$(PROTO_BREAKING_BASE)',)

.PHONY: proto-format
proto-format: ## Format proto files
	@echo "$(BLUE)Formatting proto files...$(NC)"
	@if ! command -v buf > /dev/null; then \
		echo "$(YELLOW)buf not installed, skipping proto formatting$(NC)"; \
	else \
		$(BUF) format -w; \
	fi

.PHONY: proto-publish
# The API proto artifact a release publishes (plugin-kit, #3571): api/proto and
# the go-qrdb protos they import, at their import paths, with a descriptor set
# and VERSION, as one tarball with its .sha256. A plugin in any language
# compiles against it with `protoc -I <unpacked>` and needs no SDK of ours.
# scripts/release/protopack refuses an artifact missing an imported file.
PROTO_PUBLISH_VERSION ?= $(VERSION)
PROTO_PUBLISH_OUT ?= go-quicbaas-protos-$(PROTO_PUBLISH_VERSION).tgz
proto-publish: check-proto-tools ## Pack the API protos and their imports as the release proto artifact
	@if [ ! -f "$(PROTO_QRDB_DIR)/pkg/api/grpc/proto/qrdbv1/authz.proto" ]; then \
		echo "$(RED)qrdb authz.proto not found under PROTO_QRDB_DIR=$(PROTO_QRDB_DIR)$(NC)"; \
		echo "$(RED)Fetch the pinned release: go mod download github.com/jeremyhahn/go-qrdb$(NC)"; \
		exit 1; \
	fi
	@$(GOCMD) run ./scripts/release/protopack -root . -qrdb "$(PROTO_QRDB_DIR)" -protoc $(PROTOC) \
		-version "$(PROTO_PUBLISH_VERSION)" -out "$(PROTO_PUBLISH_OUT)"

.PHONY: proto-clean
proto-clean: ## Remove generated protobuf files
	@echo "$(BLUE)Cleaning generated proto files...$(NC)"
	@find $(PROTO_DIR) -name '*.pb.go' -delete
	@find $(PROTO_DIR) -name '*_grpc.pb.go' -delete
	@echo "$(GREEN)Generated proto files removed$(NC)"

.PHONY: install-proto-tools
# protoc comes from its release zip, checked against the SHA-256 pinned beside
# the version -- the same install the worker image does. A distribution package
# (apt's protobuf-compiler, brew's protobuf) is whatever version that
# distribution ships, which is the drift this target exists to prevent.
install-proto-tools: ## Install protoc and its Go plugins at the pinned versions
	@echo "$(BLUE)Installing protoc $(PROTOC_VERSION) into $(PROTOC_PREFIX)...$(NC)"
	@set -eu; \
	case "$$(uname -s)-$$(uname -m)" in \
		Linux-x86_64) zipname=protoc-$(PROTOC_VERSION)-linux-x86_64.zip; sum=$(PROTOC_SHA256_X86_64) ;; \
		Linux-aarch64) zipname=protoc-$(PROTOC_VERSION)-linux-aarch_64.zip; sum=$(PROTOC_SHA256_AARCH64) ;; \
		*) echo "$(RED)No pinned protoc release for $$(uname -s)-$$(uname -m); install protoc $(PROTOC_VERSION) by hand.$(NC)" >&2; exit 1 ;; \
	esac; \
	tmp=$$(mktemp -d); \
	trap 'rm -rf "$$tmp"' EXIT; \
	curl -fsSL -o "$$tmp/$$zipname" "https://github.com/protocolbuffers/protobuf/releases/download/v$(PROTOC_VERSION)/$$zipname"; \
	echo "$$sum  $$tmp/$$zipname" | sha256sum -c -; \
	unzip -q "$$tmp/$$zipname" -d "$$tmp/protoc"; \
	mkdir -p "$(PROTOC_PREFIX)/bin" "$(PROTOC_PREFIX)/include"; \
	install -m 0755 "$$tmp/protoc/bin/protoc" "$(PROTOC_PREFIX)/bin/protoc"; \
	cp -r "$$tmp/protoc/include/." "$(PROTOC_PREFIX)/include/"
	@echo "$(BLUE)Installing protoc-gen-go $(PROTOC_GEN_GO_VERSION) and protoc-gen-go-grpc $(PROTOC_GEN_GO_GRPC_VERSION)...$(NC)"
	@$(GOCMD) install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	@$(GOCMD) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)
	@echo "$(GREEN)Protobuf tools installed; make sure $(PROTOC_PREFIX)/bin is on PATH$(NC)"

.PHONY: install-buf
install-buf: ## Install buf at BUF_VERSION, the version the toolchain image carries
	@echo "$(BLUE)Installing buf $(BUF_VERSION)...$(NC)"
	@CGO_ENABLED=0 $(GOCMD) install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	@gobin="$$(go env GOBIN)"; gobin="$${gobin:-$$(go env GOPATH)/bin}"; \
	"$$gobin/buf" --version; \
	echo "$(GREEN)buf installed; make sure $$gobin is on PATH$(NC)"

# Backward compatibility alias
.PHONY: proto
proto: proto-gen ## Alias for proto-gen

.PHONY: fmt
fmt: ## Format code (excludes vendor)
	@echo "$(BLUE)Formatting code...$(NC)"
	@$(REPO_GO_FILES) | xargs -0r $(GOFMT) -s -w

# The Go files of this repository's own tree: tracked files plus new ones not
# yet added, minus what .gitignore excludes (.deps/, tmp/, .tmp/). git names
# no path outside the root and never descends into a nested repository or
# worktree, so fmt, fmt-check and check-nolint see this checkout and nothing
# beside or inside it (#302). A `find .` or `grep -r .` here would also scan
# another lane's checkout nested under the tree.
REPO_GO_FILES = git ls-files -z --cached --others --exclude-standard -- '*.go'

.PHONY: fmt-check
fmt-check: ## Check code formatting (fails if not formatted, excludes vendor)
	@echo "$(BLUE)Checking code formatting...$(NC)"
	@UNFORMATTED=$$($(REPO_GO_FILES) | xargs -0r $(GOFMT) -l); \
	if [ -n "$$UNFORMATTED" ]; then \
		echo "$(RED)Code not formatted. Run 'make fmt' to fix:$(NC)"; \
		echo "$$UNFORMATTED"; \
		exit 1; \
	fi
	@echo "$(GREEN)All code is properly formatted$(NC)"

.PHONY: check-insecure-tls
check-insecure-tls: ## Enforce InsecureSkipVerify allowlist - empty allowlist means any assignment fails
	@echo "$(BLUE)Checking InsecureSkipVerify allowlist...$(NC)"
	@# The allowlist is the `//nolint:gosec` annotation itself: a bare
	@# InsecureSkipVerify:true still fails, but a justified, reviewed one
	@# (e.g. sdk/go/transport/quic/transport_test.go's self-signed loopback
	@# cert) is allowed via the same trailing marker gosec itself recognizes.
	@# Runner-log-proven (task 2935): the exclude pattern previously only
	@# matched a fully commented-out line (`^...: *//`), not a trailing
	@# comment on real code, so this check failed on every run regardless of
	@# the existing nolint annotation's intent.
	@# The files come from REPO_GO_FILES, not a walk of `.`: a walk reads a
	@# nested checkout or lane clone that is not this repository (#302).
	@# The gate fails closed: a failed or empty file listing (a source archive
	@# or a build context with no .git) or a grep error (status 2 or more,
	@# against 1 for no match) is an error, never a pass with nothing scanned.
	@list=$$(mktemp) || exit 1; \
	trap 'rm -f "$$list"' EXIT; \
	if ! $(REPO_GO_FILES) > "$$list"; then \
		echo "$(RED)check-insecure-tls: git cannot list this repository's Go files$(NC)"; \
		exit 1; \
	fi; \
	if [ ! -s "$$list" ]; then \
		echo "$(RED)check-insecure-tls: git listed no Go files, so nothing was scanned$(NC)"; \
		exit 1; \
	fi; \
	if ! matches=$$(xargs -0 sh -c 'grep -HEn "InsecureSkipVerify[[:space:]]*:[[:space:]]*true" "$$@"; rc=$$?; [ $$rc -le 1 ] || exit $$rc' sh < "$$list"); then \
		echo "$(RED)check-insecure-tls: grep failed while scanning the Go files$(NC)"; \
		exit 1; \
	fi; \
	violations=$$(printf '%s\n' "$$matches" | grep -Ev '^[^:]+:[0-9]+:[[:space:]]*//|//nolint:gosec'); \
	if [ $$? -gt 1 ]; then \
		echo "$(RED)check-insecure-tls: grep failed while filtering the matches$(NC)"; \
		exit 1; \
	fi; \
	if [ -n "$$violations" ]; then \
		echo "$(RED)FORBIDDEN InsecureSkipVerify in go-quicbaas (no allowlist entries):$(NC)"; \
		printf '%s\n' "$$violations" | cut -d: -f1,2; \
		exit 1; \
	fi
	@echo "$(GREEN)InsecureSkipVerify allowlist check passed$(NC)"

.PHONY: secure-analyzer-build
secure-analyzer-build: ## Build go-qrdb's secure analyzer from the pinned module version
	@echo "$(BLUE)Building go-qrdb secure analyzer...$(NC)"
	@mkdir -p $(BIN_DIR)
	@$(GOCMD) list github.com/jeremyhahn/go-qrdb/pkg/secure/analyzer/cmd/secure-analyzer >/dev/null
	$(GOCMD) build -o $(BIN_DIR)/secure-analyzer github.com/jeremyhahn/go-qrdb/pkg/secure/analyzer/cmd/secure-analyzer

# The analyzer runs one pass per declared unit tag set, then the integration,
# hardware and Go SDK integration passes. The whole gate took 616 s wall on a
# lane node on 2026-10-16 (load average 80-191, warm build cache), past one
# 600 s call, so it is split (#1416) into one target per unit tag set plus
# secure-analyzer-integration. Measured per pass in that run: maximal 124 s,
# standard 128 s, lean 138 s, minimal 104 s, desktop 46 s, integration 75 s.
# `secure-analyzer` is their composition, in the same order with the same exit
# codes, so `make lint-pre` and `make lint` run exactly the checks they ran.
SECURE_ANALYZER_TAGS_maximal = $(TEST_TAGS)
SECURE_ANALYZER_TAGS_standard = $(STANDARD_TEST_TAGS)
SECURE_ANALYZER_TAGS_lean = $(LEAN_TEST_TAGS)
SECURE_ANALYZER_TAGS_minimal = $(MINIMAL_TEST_TAGS)
SECURE_ANALYZER_TAGS_desktop = $(DESKTOP_TEST_TAGS)
SECURE_ANALYZER_UNIT_TARGETS := $(addprefix secure-analyzer-,maximal standard lean minimal desktop)

.PHONY: secure-analyzer $(SECURE_ANALYZER_UNIT_TARGETS) secure-analyzer-integration
secure-analyzer: $(SECURE_ANALYZER_UNIT_TARGETS) secure-analyzer-integration ## Run go-qrdb's secure analyzer across every module and declared tag set

# secure-analyzer-maximal, -standard, -lean, -minimal, -desktop: one unit tag
# set each, across every module.
$(SECURE_ANALYZER_UNIT_TARGETS): secure-analyzer-%: secure-analyzer-build
	@GOCMD="$(GOCMD)" scripts/secure-analyzer.sh $* '$(SECURE_ANALYZER_TAGS_$*)' $(BIN_DIR)/secure-analyzer

secure-analyzer-integration: secure-analyzer-build ## Run the secure analyzer's integration, hardware and Go SDK integration passes
	@GOCMD="$(GOCMD)" SECURE_ANALYZER_MODULES=go.mod SECURE_ANALYZER_PACKAGES=./test/... scripts/secure-analyzer.sh integration-test '$(INTEGRATION_VET_TAGS)' $(BIN_DIR)/secure-analyzer
	@pkgs=$$($(INTEGRATION_VET_SCAN) | xargs -n1 dirname | sort -u | grep -v '^test/' | grep -v '^sdk/'); \
	test -n "$$pkgs" || { echo "$(RED)secure-analyzer: the integration build-tag scan matched no package -- it has rotted$(NC)"; exit 1; }; \
	scope=$$(printf '%s\n' "$$pkgs" | sed 's|^|./|; s|$$|/...|' | tr '\n' ' '); \
	echo "secure-analyzer[integration-tagged]: $$scope"; \
	GOCMD="$(GOCMD)" SECURE_ANALYZER_MODULES=go.mod SECURE_ANALYZER_PACKAGES="$$scope" scripts/secure-analyzer.sh integration-tagged '$(INTEGRATION_VET_TAGS)' $(BIN_DIR)/secure-analyzer || exit 1
	@pkgs=$$($(HARDWARE_VET_SCAN) | xargs -n1 dirname | sort -u); \
	unit=$$(printf '%s\n' "$$pkgs" | grep -v '^test/' | sed 's|^|./|' | tr '\n' ' '); \
	integ=$$(printf '%s\n' "$$pkgs" | grep '^test/' | sed 's|^|./|' | tr '\n' ' '); \
	test -n "$$unit" -a -n "$$integ" || { echo "$(RED)secure-analyzer: the hardware build-tag scan lost a tier (unit: '$$unit', integration: '$$integ') -- it has rotted$(NC)"; exit 1; }; \
	echo "secure-analyzer[hardware-unit]: $$unit"; \
	GOCMD="$(GOCMD)" SECURE_ANALYZER_MODULES=go.mod SECURE_ANALYZER_PACKAGES="$$unit" scripts/secure-analyzer.sh hardware-unit '$(TEST_TAGS) $(HARDWARE_VET_TAGS)' $(BIN_DIR)/secure-analyzer || exit 1; \
	echo "secure-analyzer[hardware-integration]: $$integ"; \
	GOCMD="$(GOCMD)" SECURE_ANALYZER_MODULES=go.mod SECURE_ANALYZER_PACKAGES="$$integ" scripts/secure-analyzer.sh hardware-integration '$(INTEGRATION_VET_TAGS) $(HARDWARE_VET_TAGS)' $(BIN_DIR)/secure-analyzer || exit 1
	@GOCMD="$(GOCMD)" SECURE_ANALYZER_MODULES=sdk/go SECURE_ANALYZER_PACKAGES=./test/... scripts/secure-analyzer.sh sdk-integration integration $(BIN_DIR)/secure-analyzer

SECURE_ANALYZER_SELFTEST_STAGES := $(addprefix secure-analyzer-self-test-,planted hardware clean)

.PHONY: secure-analyzer-self-test $(SECURE_ANALYZER_SELFTEST_STAGES)
secure-analyzer-self-test: $(SECURE_ANALYZER_SELFTEST_STAGES) ## Prove the secure analyzer gate fails on planted violations

# secure-analyzer-self-test-planted, -hardware, -clean: one self-test stage
# each, so CI runs each as its own leg.
$(SECURE_ANALYZER_SELFTEST_STAGES): secure-analyzer-self-test-%: secure-analyzer-build
	@GOCMD="$(GOCMD)" SECURE_ANALYZER_SELFTEST_TAGS='$(TEST_TAGS)' SECURE_ANALYZER_SELFTEST_STAGE=$* scripts/secure-analyzer_test.sh $(BIN_DIR)/secure-analyzer


.PHONY: vet
# VET_BASE=<sha> [VET_TIP=<sha>] scopes the three tag passes to what the
# change touched (see LINT_BASE above); vet-integration still runs whole.
vet: ## Run go vet across every tag pass (untagged vet skips tag-gated packages); VET_BASE=<sha> VET_TIP=<sha> scopes the three tag passes to the touched packages and their importers, vet-integration stays whole
ifneq ($(strip $(VET_BASE)),)
	@$(call scoped_make,VET_BASE,VET_TIP,'$(TEST_TAGS)' '$(MINIMAL_TEST_TAGS)' '$(DESKTOP_TEST_TAGS)',vet,exec $(MAKE) --no-print-directory vet-integration VET_BASE=)
else
	@echo "$(BLUE)Running go vet (maximal tags)...$(NC)"
	@$(call lint_pkgs,TEST_TAGS); [ -z "$$pkgs" ] || $(GOCMD) vet -tags '$(TEST_TAGS)' $$pkgs
	@echo "$(BLUE)Running go vet (minimal tags)...$(NC)"
	@$(call lint_pkgs,MINIMAL_TEST_TAGS); [ -z "$$pkgs" ] || $(GOCMD) vet -tags '$(MINIMAL_TEST_TAGS)' $$pkgs
	@echo "$(BLUE)Running go vet (desktop GUI tags)...$(NC)"
	@$(call lint_pkgs,DESKTOP_TEST_TAGS); [ -z "$$pkgs" ] || $(GOCMD) vet -tags '$(DESKTOP_TEST_TAGS)' $$pkgs
	@$(MAKE) --no-print-directory vet-integration
endif

##@ Build

.PHONY: build
build: build-daemon build-cli build-git-sign ## Build the daemon (quicbaasd), the client (quicbaas with embedded desktop GUI) and the worker git signing helper

.PHONY: build-daemon
build-daemon: ## Build the daemon (quicbaasd)
	@echo "$(BLUE)Building $(APP_NAME)d daemon...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GOBUILD) $(BUILD_TAGS_ARG) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d ./$(DAEMON_CMD_DIR)
	@echo "$(GREEN)Build successful: $(BIN_DIR)/$(APP_NAME)d$(NC)"

.PHONY: build-git-sign
build-git-sign: ## Build the worker git signing helper (quicbaas-git-sign, git's gpg.ssh.program)
	@echo "$(BLUE)Building $(APP_NAME)-git-sign...$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GOBUILD) $(BUILD_TAGS_ARG) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-git-sign ./cmd/$(APP_NAME)-git-sign
	@echo "$(GREEN)Build successful: $(BIN_DIR)/$(APP_NAME)-git-sign$(NC)"

.PHONY: _build-sdk-typescript

# npm ci, not npm install — see build-sdk-typescript below.
_build-sdk-typescript:
	@echo "$(BLUE)Building TypeScript SDK...$(NC)"
	@cd sdk/typescript && npm ci --silent && node ./node_modules/typescript/bin/tsc
	@echo "$(GREEN)TypeScript SDK built$(NC)"

# npm ci, NOT npm install: install FROM sdk/typescript/package-lock.json
# without rewriting it. npm install re-resolves the tree and drops the optional
# platform-native entries that do not apply to the builder's host, so every
# build left a dirty tree, and committing that narrowed the lock to whichever
# platform built last. A lock npm ci refuses is stale: regenerate it on purpose,
# in its own commit.
.PHONY: build-sdk-typescript
build-sdk-typescript: ## Build TypeScript SDK (direct compilation)
	@echo "$(BLUE)Building TypeScript SDK...$(NC)"
	@cd sdk/typescript && npm ci --silent && node ./node_modules/typescript/bin/tsc
	@echo "$(GREEN)TypeScript SDK built$(NC)"

# The client binary (quicbaas) is ALWAYS built with the desktop GUI
# embedded — matches go-qrdb and go-xkms conventions. Launch dispatch:
#   ./bin/quicbaas              → GUI when display is present, else CLI
#   ./bin/quicbaas <subcommand> → CLI
#   ./bin/quicbaas --help       → CLI (never opens a window)
# CGO=1 + desktop build tag link Wails+GTK/WebKit. Requires:
#   sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev
# on Ubuntu 24.04 / Debian 13. The desktop tags (desktop, production,
# webkit2_41) are the same Wails v2 set go-xkms's xkey target uses.
CLI_DESKTOP_TAGS := desktop production webkit2_41

.PHONY: build-cli
build-cli: ## Build the client (quicbaas) — single binary with embedded desktop GUI and CLI dispatch
	@echo "$(BLUE)Building $(APP_NAME) client (CLI + embedded desktop GUI)...$(NC)"
	@if ! pkg-config --exists webkit2gtk-4.1; then \
		echo "$(RED)Error: libwebkit2gtk-4.1-dev not found$(NC)"; \
		echo "$(YELLOW)Install with: sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev$(NC)"; \
		exit 1; \
	fi
	@echo "$(YELLOW)Build tags: $(BUILD_TAGS) $(CLI_DESKTOP_TAGS)$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=1 $(GOBUILD) -tags '$(BUILD_TAGS) $(CLI_DESKTOP_TAGS)' -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME) ./$(CMD_DIR)
	@echo "$(GREEN)Build successful: $(BIN_DIR)/$(APP_NAME)$(NC)"
	@echo "$(BLUE)Version info:$(NC)"
	@$(BIN_DIR)/$(APP_NAME) version --short

##@ Deploy

# Local dev-daemon redeploy configuration. Defaults match the self-hosting
# daemon; override on the command line, e.g.:
#   make redeploy DEPLOY_CONFIG=/etc/quicbaas.yaml DEPLOY_REST_PORT=8443
DEPLOY_CONFIG    ?= /tmp/qb-self.yaml
DEPLOY_DATA_DIR  ?= /tmp/qb-self-data
DEPLOY_LOG       ?= /tmp/qb-self.log
DEPLOY_REST_PORT ?= 18444

.PHONY: redeploy
redeploy: ## Rebuild client + daemon (embedded web UI) and restart the local dev daemon
	@# Neither build regenerates the web console. It is built in
	@# automate-the-things/quicbaas-console; copy its dist/ by hand into
	@# pkg/api/rest/ui/dist and cmd/quicbaas/frontend/dist before this target,
	@# and both go:embed directives pick it up.
	@$(MAKE) build-cli
	@$(MAKE) build-daemon
	@echo "$(BLUE)Stopping $(APP_NAME)d (config: $(DEPLOY_CONFIG))...$(NC)"
	@# Bracketed first character keeps the pattern from matching this recipe's
	@# own shell (whose argv contains the pattern), which pkill would otherwise
	@# terminate along with the daemon.
	@pkill -f "[q]uicbaasd start --config $(DEPLOY_CONFIG)" || true
	@for i in $$(seq 1 50); do \
		pgrep -f "[q]uicbaasd start --config $(DEPLOY_CONFIG)" >/dev/null || break; \
		sleep 0.2; \
	done
	@if pgrep -f "[q]uicbaasd start --config $(DEPLOY_CONFIG)" >/dev/null; then \
		echo "$(RED)Daemon did not stop within 10s$(NC)"; exit 1; \
	fi
	@echo "$(BLUE)Starting $(BIN_DIR)/$(APP_NAME)d...$(NC)"
	@nohup $(BIN_DIR)/$(APP_NAME)d start --config $(DEPLOY_CONFIG) --data-dir $(DEPLOY_DATA_DIR) >> $(DEPLOY_LOG) 2>&1 &
	@for i in $$(seq 1 100); do \
		curl -skf https://127.0.0.1:$(DEPLOY_REST_PORT)/api/v1/health >/dev/null 2>&1 && break; \
		sleep 0.3; \
	done
	@curl -skf https://127.0.0.1:$(DEPLOY_REST_PORT)/api/v1/health >/dev/null 2>&1 \
		|| (echo "$(RED)Daemon failed readiness after restart — check $(DEPLOY_LOG)$(NC)" && exit 1)
	@echo "$(GREEN)Redeployed: daemon restarted, web UI live at https://127.0.0.1:$(DEPLOY_REST_PORT)$(NC)"
	@echo "$(YELLOW)Desktop GUI ($(BIN_DIR)/$(APP_NAME)) was rebuilt — relaunch it to pick up the new UI$(NC)"

.PHONY: build-static
build-static: build-static-daemon build-static-cli ## Build static binaries for containers

.PHONY: build-static-daemon
build-static-daemon: ## Build static daemon binary
	@echo "$(BLUE)Building static $(APP_NAME)d daemon...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GOBUILD) $(BUILD_TAGS_ARG) -ldflags "$(STATIC_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-static ./$(DAEMON_CMD_DIR)
	@echo "$(GREEN)Static build successful: $(BIN_DIR)/$(APP_NAME)d-static$(NC)"

.PHONY: build-static-cli
build-static-cli: ## Build static CLI binary
	@echo "$(BLUE)Building static $(APP_NAME) CLI...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GOBUILD) $(BUILD_TAGS_ARG) -ldflags "$(STATIC_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-static ./$(CMD_DIR)
	@echo "$(GREEN)Static build successful: $(BIN_DIR)/$(APP_NAME)-static$(NC)"

.PHONY: build-fips
build-fips: build-fips-daemon build-fips-cli ## Build with FIPS 140-3 mode using GOFIPS140

.PHONY: build-fips-daemon
build-fips-daemon: ## Build FIPS daemon
	@echo "$(BLUE)Building $(APP_NAME)d with FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_MODULE)$(NC)"
	@echo "$(YELLOW)Build tags: $(FIPS_BUILD_TAGS)$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOFIPS140=$(FIPS_MODULE) $(GOBUILD) $(FIPS_BUILD_TAGS_ARG) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-fips ./$(DAEMON_CMD_DIR)
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)d-fips
	@echo "$(GREEN)FIPS build successful: $(BIN_DIR)/$(APP_NAME)d-fips$(NC)"

.PHONY: build-fips-cli
build-fips-cli: ## Build FIPS CLI
	@echo "$(BLUE)Building $(APP_NAME) CLI with FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_MODULE)$(NC)"
	@echo "$(YELLOW)Build tags: $(FIPS_BUILD_TAGS)$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOFIPS140=$(FIPS_MODULE) $(GOBUILD) $(FIPS_BUILD_TAGS_ARG) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-fips ./$(CMD_DIR)
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-fips
	@echo "$(GREEN)FIPS build successful: $(BIN_DIR)/$(APP_NAME)-fips$(NC)"

.PHONY: build-static-fips
build-static-fips: build-static-fips-daemon build-static-fips-cli ## Build static FIPS binaries for containers

.PHONY: build-static-fips-daemon
build-static-fips-daemon: ## Build static FIPS daemon
	@echo "$(BLUE)Building static $(APP_NAME)d with FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_MODULE)$(NC)"
	@echo "$(YELLOW)Build tags: $(FIPS_BUILD_TAGS)$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOFIPS140=$(FIPS_MODULE) $(GOBUILD) $(FIPS_BUILD_TAGS_ARG) -ldflags "$(STATIC_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-fips-static ./$(DAEMON_CMD_DIR)
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)d-fips-static
	@echo "$(GREEN)Static FIPS build successful: $(BIN_DIR)/$(APP_NAME)d-fips-static$(NC)"

.PHONY: build-static-fips-cli
build-static-fips-cli: ## Build static FIPS CLI
	@echo "$(BLUE)Building static $(APP_NAME) CLI with FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_MODULE)$(NC)"
	@echo "$(YELLOW)Build tags: $(FIPS_BUILD_TAGS)$(NC)"
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOFIPS140=$(FIPS_MODULE) $(GOBUILD) $(FIPS_BUILD_TAGS_ARG) -ldflags "$(STATIC_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-fips-static ./$(CMD_DIR)
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-fips-static
	@echo "$(GREEN)Static FIPS build successful: $(BIN_DIR)/$(APP_NAME)-fips-static$(NC)"

# The fleet node agent (quicbaas fleet serve) is the only cgo build: runc
# libcontainer runs in-process and its nsenter init is C. quicbaasd is never
# cgo. The agent links statically through the external linker so it runs on a
# host without matching shared libraries; netgo and osusergo keep name
# resolution and user lookup in pure Go, so the static glibc never needs NSS.
AGENT_LDFLAGS := $(LDFLAGS) -s -w -linkmode external -extldflags '-static'

# CONTAINER_LIB_TAGS select the pure-Go paths of the agent's in-process
# container runtime libraries: OpenPGP signature checks in go.podman.io/image
# instead of gpgme, and no btrfs graph driver in go.podman.io/storage. The
# agent's cgo build then needs no C library beyond libc. Without them
# internal/containerruntime compiles its ErrRuntimeRequiresLinuxCgo stub, which is
# what quicbaasd (CGO_ENABLED=0) always links.
CONTAINER_LIB_TAGS := containers_image_openpgp exclude_graphdriver_btrfs

.PHONY: build-agent
build-agent: ## Build the linux fleet node agent (quicbaas, cgo, static)
	@echo "$(BLUE)Building $(APP_NAME)-agent (CGO_ENABLED=1, static)...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=linux CGO_ENABLED=1 $(GOBUILD) -tags '$(BUILD_TAGS) $(CONTAINER_LIB_TAGS) netgo osusergo' -ldflags "$(AGENT_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-agent ./$(CMD_DIR)
	@echo "$(GREEN)Agent build successful: $(BIN_DIR)/$(APP_NAME)-agent$(NC)"

.PHONY: build-agent-fips
build-agent-fips: ## Build the linux fleet node agent with FIPS 140-3 mode (cgo, static)
	@echo "$(BLUE)Building $(APP_NAME)-agent-fips (CGO_ENABLED=1, static, GOFIPS140=$(FIPS_MODULE))...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=linux CGO_ENABLED=1 GOFIPS140=$(FIPS_MODULE) $(GOBUILD) -tags '$(FIPS_BUILD_TAGS) $(CONTAINER_LIB_TAGS) netgo osusergo' -ldflags "$(AGENT_LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-agent-fips ./$(CMD_DIR)
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-agent-fips
	@echo "$(GREEN)FIPS agent build successful: $(BIN_DIR)/$(APP_NAME)-agent-fips$(NC)"

.PHONY: check-agent-build
check-agent-build: build-agent build-agent-fips build-daemon ## Fail unless the agent builds are cgo, the FIPS twin holds the pinned module, and quicbaasd is not cgo
	@$(GOCMD) version -m $(BIN_DIR)/$(APP_NAME)-agent | grep -qE '^[[:space:]]+build[[:space:]]+CGO_ENABLED=1$$' \
		|| { echo "$(RED)$(BIN_DIR)/$(APP_NAME)-agent is not CGO_ENABLED=1$(NC)"; exit 1; }
	@echo "$(GREEN)$(BIN_DIR)/$(APP_NAME)-agent: CGO_ENABLED=1$(NC)"
	@$(GOCMD) version -m $(BIN_DIR)/$(APP_NAME)-agent-fips | grep -qE '^[[:space:]]+build[[:space:]]+CGO_ENABLED=1$$' \
		|| { echo "$(RED)$(BIN_DIR)/$(APP_NAME)-agent-fips is not CGO_ENABLED=1$(NC)"; exit 1; }
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-agent-fips
	@$(GOCMD) version -m $(BIN_DIR)/$(APP_NAME)-agent-fips | grep -qE '^[[:space:]]+build[[:space:]]+DefaultGODEBUG=(.*,)?fips140=on(,|$$)' \
		|| { echo "$(RED)$(BIN_DIR)/$(APP_NAME)-agent-fips does not default to fips140=on$(NC)"; exit 1; }
	@echo "$(GREEN)$(BIN_DIR)/$(APP_NAME)-agent-fips: CGO_ENABLED=1, GOFIPS140=$(FIPS_MODULE_RECORD), fips140=on by default$(NC)"
	@$(GOCMD) version -m $(BIN_DIR)/$(APP_NAME)d | grep -qE '^[[:space:]]+build[[:space:]]+CGO_ENABLED=0$$' \
		|| { echo "$(RED)$(BIN_DIR)/$(APP_NAME)d is not CGO_ENABLED=0$(NC)"; exit 1; }
	@echo "$(GREEN)$(BIN_DIR)/$(APP_NAME)d: CGO_ENABLED=0$(NC)"
	@sh scripts/check-fips-module.sh standard $(BIN_DIR)/$(APP_NAME)-agent $(BIN_DIR)/$(APP_NAME)d

.PHONY: build-all
build-all: build build-static build-fips build-static-fips ## Build all variants (standard, static, FIPS, static-FIPS)

# ==============================================================================
# Feature-Based Build Variants
# ==============================================================================
# These targets provide pre-configured builds with specific feature sets.
# Use these for common deployment scenarios.

.PHONY: build-embedded
build-embedded: ## Build single-node embedded binary (no Raft, no extra APIs)
	@echo "$(BLUE)Building embedded binary (single-node, gRPC only)...$(NC)"
	$(MAKE) build \
		WITH_RAFT=0 \
		WITH_TIMESERIES=0 WITH_VECTOR=0 WITH_RAG=0 \
		WITH_REST=0 WITH_QUIC=0 WITH_MCP=0

.PHONY: build-minimal
build-minimal: ## Build minimal binary (core + gRPC only, no optional features)
	@echo "$(BLUE)Building minimal binary...$(NC)"
	$(MAKE) build \
		WITH_RAFT=0 \
		WITH_TIMESERIES=0 WITH_VECTOR=0 WITH_RAG=0 \
		WITH_REST=0 WITH_QUIC=0 WITH_MCP=0

.PHONY: build-standard
build-standard: ## Build standard binary (cluster, no AI features)
	@echo "$(BLUE)Building standard binary...$(NC)"
	$(MAKE) build \
		WITH_VECTOR=0 WITH_RAG=0 WITH_MCP=0

.PHONY: build-cluster
build-cluster: ## Build cluster-ready binary (all features, no cloud KMS)
	@echo "$(BLUE)Building cluster binary...$(NC)"
	$(MAKE) build

.PHONY: build-enterprise
build-enterprise: ## Build enterprise binary (all features + cloud KMS)
	@echo "$(BLUE)Building enterprise binary...$(NC)"
	$(MAKE) build \
		WITH_AWS=1 WITH_GCP=1 WITH_AZURE=1 WITH_VAULT=1

.PHONY: build-full
build-full: ## Build full-featured binary (everything including HSM, quantum)
	@echo "$(BLUE)Building full binary...$(NC)"
	$(MAKE) build \
		WITH_AWS=1 WITH_GCP=1 WITH_AZURE=1 WITH_VAULT=1 \
		WITH_PKCS11=1 WITH_QUANTUM=1 \
		WITH_L2_REDIS=1

.PHONY: build-linux-amd64
build-linux-amd64: ## Build for Linux AMD64
	@echo "$(BLUE)Building for Linux AMD64...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-linux-amd64 ./$(DAEMON_CMD_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-linux-amd64 ./$(CMD_DIR)
	@echo "$(GREEN)Linux AMD64 build successful$(NC)"

.PHONY: build-linux-arm64
build-linux-arm64: ## Build for Linux ARM64
	@echo "$(BLUE)Building for Linux ARM64...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-linux-arm64 ./$(DAEMON_CMD_DIR)
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-linux-arm64 ./$(CMD_DIR)
	@echo "$(GREEN)Linux ARM64 build successful$(NC)"

.PHONY: build-darwin-amd64
build-darwin-amd64: ## Build for macOS AMD64
	@echo "$(BLUE)Building for macOS AMD64...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-darwin-amd64 ./$(DAEMON_CMD_DIR)
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-amd64 ./$(CMD_DIR)
	@echo "$(GREEN)macOS AMD64 build successful$(NC)"

.PHONY: build-darwin-arm64
build-darwin-arm64: ## Build for macOS ARM64 (Apple Silicon)
	@echo "$(BLUE)Building for macOS ARM64...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-darwin-arm64 ./$(DAEMON_CMD_DIR)
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-arm64 ./$(CMD_DIR)
	@echo "$(GREEN)macOS ARM64 build successful$(NC)"

.PHONY: build-linux
build-linux: ## Build for Linux
	@echo "$(BLUE)Building for Linux...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-linux-amd64 ./$(DAEMON_CMD_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-linux-amd64 ./$(CMD_DIR)

.PHONY: build-darwin
build-darwin: ## Build for macOS
	@echo "$(BLUE)Building for macOS...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-darwin-amd64 ./$(DAEMON_CMD_DIR)
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-amd64 ./$(CMD_DIR)
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-darwin-arm64 ./$(DAEMON_CMD_DIR)
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-arm64 ./$(CMD_DIR)

.PHONY: build-windows
build-windows: ## Build for Windows
	@echo "$(BLUE)Building for Windows...$(NC)"
	@mkdir -p $(BIN_DIR)
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)d-windows-amd64.exe ./$(DAEMON_CMD_DIR)
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GOBUILD) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-windows-amd64.exe ./$(CMD_DIR)

.PHONY: cross-compile
cross-compile: build-linux build-darwin build-windows ## Cross-compile for all platforms

.PHONY: install
install: build ## Install the binary
	@echo "$(BLUE)Installing $(APP_NAME)...$(NC)"
	$(GOCMD) install -ldflags "$(LDFLAGS)" ./$(CMD_DIR)

##@ Testing

# ==============================================================================
# Test tag matrix
# ==============================================================================
# Go compiles a file only when its //go:build constraint is satisfied, so a
# file behind a constraint no test pass satisfies is skipped in silence:
# `go test` prints "no test files" and the target still goes green. Every
# CONSTRAINT under pkg/ or cmd/ must therefore evaluate TRUE under one of the
# passes below, or rest on a tag listed in TAG_GATE_EXEMPT with the reason it
# cannot run. `make check-build-tags` enforces that and is a prerequisite of
# `make test`.
#
# THE UNIT OF THE CHECK IS THE CONSTRAINT, NOT THE TAG, and the difference is
# the whole point (go#305). The gate used to ask whether every tag NAME
# appeared in some pass, which a `tr`-and-grep pipeline can answer and which is
# the wrong question: satisfiability is a property of the EXPRESSION.
# `rag_stub.go` is `rest && !rag`; both names appear in the maximal pass, so
# the old check passed, while the maximal pass sets both tags and the minimal
# pass sets neither, so nothing compiled the file. That is how the REST route
# goldens froze a surface the shipped build does not serve (go#299), and how
# `rest && !timeseries` survived after it. The inverse — turning a tag OFF in a
# pass with no `!tag` file behind it — cost pkg/sdlc every test in the minimal
# pass (go#304).
#
# scripts/buildtagcover parses each constraint with go/build/constraint, the
# same package the toolchain uses, and evaluates it against every pass, so
# `||`, `&&`, `!` and parentheses mean here exactly what they mean to the
# compiler. Platform tags and TAG_GATE_EXEMPT entries are treated as free
# variables: a constraint mentioning one is covered when SOME assignment of
# them satisfies it, which is honest, because such a tag is genuinely free to
# be either value depending on where the build runs.
#
#   TEST_TAGS          maximal pass: every default-on feature compiled in.
#   MINIMAL_TEST_TAGS  minimal pass: every tag WITH A DISABLED SIDE off -- not
#                      every optional tag, which is a different and wrong set
#                      (it took the codecs with it, go#304). So the
#                      !rest / !quic / !mcp / !rag / !timeseries / !vector /
#                      !raft / !otel / !l2_redis / !desktop stub and no-op
#                      files -- and the tests asserting their behaviour --
#                      actually compile. The maximal pass can never reach
#                      these, because a tag and its negation are mutually
#                      exclusive within a single `go test` invocation.
#   DESKTOP_TEST_TAGS  Wails GUI bindings pass. Needs the webkit2gtk
#                      development libraries, so it gets its own target;
#                      `make test` must stay runnable with no GUI toolchain.
#
# TEST_EXTRA_TAGS gate tests only and must never change a shipped binary, so
# they live here and deliberately NOT in BUILD_TAGS:
#   canary    memory-scrubbing canary assertions in pkg/api/rest/secureio
#   otel      OpenTelemetry tracing helpers in pkg/api/grpc
#   l2_redis  Redis L2 cache; its unit tests drive an in-process mock client
#   tpm_simulator
#             TPM 2.0 tests against go-tpm-tools' in-process simulator: the
#             only end-to-end proof that the go-xkms quote producer and the
#             attestation Verifier agree, and the TPM2 seal round trip. The
#             simulator is C compiled through cgo, so this pass needs a C
#             compiler; built without cgo, every simulator test fails with
#             "using the simulator requires building with CGO", never skips.
#
# rest/quic/mcp/rag gate whole transport packages. Without them `go test`
# reports "no test files" for pkg/api/{rest,quic,mcp} and PASSES, so every
# authz-mapping, sealed-window and opcode-parity guard in those packages was
# silently absent from this gate — a control that appears present but never
# executes. They are listed here, not in BUILD_TAGS, because they must gate
# tests without altering a shipped binary.
#
# quicbaas_signal compiles the go-signal bridge (pkg/signal and the
# `quicbaas signalbridge` command group) into the unit gate. While it sat in
# TAG_GATE_EXEMPT the package stopped compiling against go-signal unnoticed
# (#2430); a test-only tag keeps it built and tested without putting the
# bridge in a shipped binary.
#
# kubernetes compiles the CRI endpoint and the Kubernetes adapters
# (pkg/kubernetes/, SPEC row kubernetes-build-tag) into the maximal pass; the
# minimal pass, built from BUILD_TAGS, compiles their !kubernetes stubs. It is
# off in every shipped binary by default: GO_BUILD_TAGS=kubernetes builds it in.
#
# quicbaas_plugin_host compiles the plugin host (pkg/pluginhost) into the
# maximal pass; the minimal pass, built from BUILD_TAGS, compiles its
# !quicbaas_plugin_host side. It is off in every shipped binary.
TEST_EXTRA_TAGS := canary otel l2_redis rest quic mcp rag tpm_simulator quicbaas_signal kubernetes quicbaas_plugin_host $(CONTAINER_LIB_TAGS)

# Note: Go 1.25+ requires space-separated tags, not comma-separated.
# The leading !integration is documentation: `integration` is simply absent
# from the list, which is what actually excludes the integration-tagged files.
TEST_TAGS := !integration $(strip $(BUILD_TAGS)) $(TEST_EXTRA_TAGS)

# MINIMAL_TEST_TAGS: the pass that compiles the DISABLED-FEATURE side of the
# tree -- the !rest / !quic / !mcp / !rag / !vector / !timeseries / !raft /
# !otel / !l2_redis / !desktop / !quicbaas_{mqtt,amqp,stomp} stub and no-op
# files, and the tests written to assert their behaviour. Nothing else
# compiles them: a tag and its negation are mutually exclusive within one
# `go test` invocation, so the maximal pass can never reach them.
#
# THE CRITERION, stated so the next person extending this knows it rather than
# guessing: A TAG BELONGS IN THE OFF-SET IF AND ONLY IF SOME FILE IN THE TREE
# IS GATED ON ITS NEGATION. Not "is it optional", not "does a WITH_* flag
# exist" — does something carry `!tag`. And it is MEASURED, not asserted:
# scripts/buildtagcover -list-negated computes the set from the constraints
# themselves, so it stays true as files are added.
#
# Two worked cases from getting it wrong, because the criterion is easier to
# apply than to derive:
#
#   codec_json  NO file is gated !codec_json, so it does not belong. Turning
#               it off bought no stub coverage and broke pkg/sdlc's DAO with
#               `codec "json" is not supported in this build` — go#304.
#   quicbaas_*  TWO files each are gated on their negations, so they DO
#               belong. An earlier attempt at this fix derived the set from
#               `make build-minimal` instead, which leaves the messaging
#               subprotocols ON, and would have deleted the only compilation
#               those three stub pairs get. Caught in review; the measurement
#               settled it.
#
# Both directions of getting it wrong are SILENT, which is why it is not a
# literal list. Omit a tag and its stubs are compiled by nothing while the
# pass still goes green -- go#299, and precisely what a hand list does the day
# someone adds a new `!tag` file. Include a tag with no off side and the pass
# turns off working code for no coverage: that was go#304, where the codec
# tags were disabled, nothing was gained, and pkg/sdlc's DAO failed every test
# with `codec "json" is not supported in this build`.
#
# The first version of this fix WAS a literal list, and review found it
# already false under valid overrides: `make test-minimal WITH_L2_REDIS=1`
# keeps l2_redis in BUILD_TAGS (see WITH_L2_REDIS above) and WITH_GUI=1 keeps
# desktop, so their stubs went uncompiled while this target claimed otherwise.
# Deriving the set is what makes the claim true for every override rather than
# for the default one someone happened to test.
#
# Note what the derivation does NOT remove: qrdb_ts survives, because no file
# is gated `!qrdb_ts`. It has no disabled side, so turning it off would be the
# go#304 mistake again.
#
# It adds NO TEST_EXTRA_TAGS: `otel` and `l2_redis` swap implementations, and
# compiling their !tag stubs is the point of this pass.
#
# $(shell) at parse time costs one `go run` (~0.2s warm). The $(if) guard is
# not decoration: a silent failure here would yield an EMPTY off-set, which
# subtracts nothing and quietly turns the minimal pass into the maximal one.
#
# BOTH ARE DEFERRED (`=`, not `:=`) SO ONLY THE TARGETS THAT NEED THEM PAY.
# An immediate assignment runs the helper during Makefile PARSING, which makes
# every target -- `make help` included -- depend on a working Go toolchain and
# a writable build cache. Review caught that as a real failure, not a
# hypothetical: in a sandbox with a read-only /tmp, plain `make -n help` died
# on `go: creating work dir ... read-only file system` before any recipe ran.
# A build-tag helper has no business breaking `make help`.
#
# The guard rides inside the expansion via $(or), which short-circuits: when
# the helper prints tags, $(error) is never expanded. It catches an EMPTY
# result, which is the failure mode this helper actually has -- it prints its
# one line at the end or not at all. $(shell) captures stdout and not exit
# status, so a command that printed a partial list AND THEN failed would slip
# through; that is not a shape this tool can produce, and the alternative
# (.SHELLSTATUS through a deferred expansion) buys less than it costs here.
MINIMAL_OFF_TAGS = $(or $(shell $(GOCMD) run ./scripts/buildtagcover -list-negated -dir pkg -dir cmd -dir internal),$(error buildtagcover -list-negated produced no tags; refusing to build a minimal pass that turns nothing off))
MINIMAL_TEST_TAGS = !integration $(filter-out $(MINIMAL_OFF_TAGS),$(strip $(BUILD_TAGS)))

# STANDARD_TEST_TAGS: the `make build-standard` FEATURE SET -- REST on, the AI
# features off (WITH_VECTOR=0 WITH_RAG=0 WITH_MCP=0) -- carrying the same
# test-only gates every other pass carries.
#
# It is composed by exactly TEST_TAGS's rule with the AI features subtracted:
#
#   TEST_TAGS          = !integration + BUILD_TAGS + TEST_EXTRA_TAGS
#   STANDARD_TEST_TAGS = !integration + (the same, minus STANDARD_OFF_TAGS)
#
# so it cannot drift from TEST_TAGS in composition, only in feature set. It is
# NOT byte-identical to what `make build-standard` links: like TEST_TAGS, it
# adds the test-only gates (canary/otel/l2_redis), which swap in assertion and
# tracing variants that no shipped binary carries. That is the same liberty
# every pass here takes, and it is stated rather than implied.
#
# THE MAXIMAL AND MINIMAL PASSES CANNOT REACH THIS FEATURE SET, and go#299 is
# what that cost. A file gated on a CONJUNCTION of an enabled and a disabled
# tag compiles in neither: rag_stub.go is `rest && !rag`, so the maximal pass
# (rest AND rag) skips it and the minimal pass (neither) skips it too. The
# route goldens therefore froze the rag-enabled surface and were wrong by six
# routes for a binary this Makefile actually ships -- invisibly, because
# nothing compiled that combination.
#
# check-build-tags cannot catch this class on its own: it verifies every tag
# NAME appears in some pass, and both `rest` and `rag` do. Combinations need a
# pass, so this is one.
#
# KNOWN REMAINING HOLE: `rest && !timeseries` is still compiled by no pass
# (timeseries_handlers_noop.go and its test). This pass keeps timeseries
# because build-standard does; widening it would make this set correspond to
# no shipped configuration, which is the mistake go#299 was about. Tracked as
# go-quicbaas#305, together with the general point that check-build-tags
# checks tag NAMES and cannot see COMBINATIONS at all.
STANDARD_OFF_TAGS := vector qrdb_vector rag mcp
STANDARD_TEST_TAGS := !integration \
	$(filter-out $(STANDARD_OFF_TAGS),$(strip $(BUILD_TAGS)) $(TEST_EXTRA_TAGS))
DESKTOP_TEST_TAGS := !integration $(strip $(BUILD_TAGS)) $(TEST_EXTRA_TAGS) desktop webkit2_41

# LEAN_TEST_TAGS: the transports ON with the optional data-model features and
# the test-only gates OFF.
#
# NAMED FOR WHAT IT IS RATHER THAN FOR A BUILD TARGET, deliberately: unlike
# test-standard and test-minimal there is no `make build-lean`, and claiming
# otherwise is the go#299 mistake. The WITH_* combination is legal and
# supported (WITH_TIMESERIES=0 WITH_VECTOR=0 WITH_RAG=0 with REST/QUIC/MCP on),
# it simply has no named recipe.
#
# It exists because three constraints in the tree are satisfied by no other
# pass, and `make check-build-tags` can now prove it:
#
#	mcp && !rag		pkg/api/mcp/rag_mcp_stub.go, rag_index_tools_stub.go
#	rest && !otel		pkg/api/rest/tracing_noop.go
#	rest && !timeseries	pkg/api/rest/timeseries_handlers_noop.go + its test
#
# Each needs one feature ON and another OFF, which the maximal pass (all on)
# and the minimal pass (all off) both miss by construction. `rest && !otel` is
# the sharpest of the three: `otel` is a TEST-ONLY tag, so the no-op tracing
# path it guards is what EVERY shipped binary runs and no test compiled it.
#
# It arrived red, which is the argument for it: TestSDKToolNameContract failed
# immediately, because with mcp on and rag off the RAG tools are correctly
# unregistered while the SDK still advertises the verbs (go#305).
LEAN_OFF_TAGS := vector qrdb_vector rag timeseries qrdb_ts
LEAN_TEST_TAGS := !integration $(filter-out $(LEAN_OFF_TAGS),$(strip $(BUILD_TAGS)))

# Tag lists for tools that reject the decorative !integration entry.
LINT_BUILD_TAGS := $(filter-out !integration,$(TEST_TAGS))

# Tags deliberately outside every test pass, each with the reason. Anything
# not covered above and not listed here fails `make check-build-tags`.
#   linux darwin windows unix   set by the toolchain from GOOS, never by us
#   ignore                      Go convention for a permanently excluded file
#   integration                 has its own gate: `make integration-test`
#   coverage                    coverage-mode toggle, driven by coverage targets
#   production                  shipped-build-only tag, and mutually exclusive
#                               with the !production test mocks in pkg/secrets
#   pkcs11 swtpm                need a crypto device or an external TPM
#                               emulator daemon; tpm_simulator is NOT here, it
#                               runs in-process in every unit pass that carries
#                               TEST_EXTRA_TAGS
#   awskms gcpkms azurekv vault
#   awss3 gcpstorage azureblob minio
#                               need live cloud credentials / endpoints;
#                               the awskms seal tests in pkg/server that run
#                               on httptest have their own pass, test-awskms
#   glacier azurearchive        cloud SDK archive backends; run by hand with
#                               -tags glacier / -tags azurearchive
#   gpu                         needs an NVIDIA GPU
# openvino_live drives a REAL OpenVINO Model Server on a REAL NPU
# (pkg/orchestration/openvino_backend_live_test.go). It is exempt for the
# reason gpu and swtpm are: no CI runner in this fleet has the accelerator, and
# a pass that compiled it could not run it. Drive it by hand against a served
# model:
#
#   OPENVINO_BASE_URL=http://gpu-01:9000 OPENVINO_MODEL=qwen3-8b \
#     go test -tags openvino_live -run TestOpenVINOBackend_Live ./pkg/orchestration/
TAG_GATE_EXEMPT := linux darwin windows unix ignore integration coverage production \
	pkcs11 swtpm \
	awskms gcpkms azurekv vault awss3 gcpstorage azureblob minio glacier azurearchive \
	gpu \
	openvino_live

# IAM_TEST_TAGS: retained alias for TEST_TAGS. IAM is now always compiled
# (the 'iam' build tag was removed in phase C1-G), so no extra tag is needed
# for packages under pkg/iam/... or pkg/server/. Kept as an alias so existing
# test/coverage/bench targets continue to reference a stable variable name.
IAM_TEST_TAGS := $(TEST_TAGS)

# The -timeout below is CONTENTION HEADROOM, not an expectation that any
# package needs ten minutes alone. The cap is a per-BINARY wall clock, so it has
# to survive `-p 2` plus whatever else shares the host, and this repo's runs land
# beside other agents' suites routinely. Measured 2026-08-20: pkg/server takes
# 58s alone under the full tag set and still hit the old 5m cap twice inside
# `make test` on a shared box -- a timeout with zero assertion failures, which
# reads exactly like a real red and costs an investigation to disprove. A false
# red is worse than a slow one. Ten minutes is the failure bound; a package that
# genuinely takes minutes alone is a defect to fix, not a budget to raise again.
#
# Keep prose OUT of the recipe: these lines sit inside a `\`-continued shell
# command, where a `@#` line is handed to bash as a COMMAND and fails with
# exit 127. That is exactly how this comment broke `make test` in CI run 4119.
# TEST_CHECKS are the repository validations every unit-test pass runs first.
# Both `test` and `coverage` (the CI test stage) list this one variable, so
# CI cannot drop a check that `make test` runs.
TEST_CHECKS := check-insecure-tls check-build-tags check-coded-sentinels check-local-keygen check-case-collisions check-library-pins check-workspace-script check-package-targets check-ci-image-cache check-feature-map check-release-build check-repro-compare check-repro-putback

.PHONY: test
test: $(TEST_CHECKS) ## Run unit tests (excludes integration tests)
	@echo "$(BLUE)Running unit tests (excludes integration tests)...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(TEST_TAGS)$(NC)"
endif
	@$(test_pkgs); \
	if [ -z "$$pkgs" ]; then $(call no_selected_pkgs,GO_TEST_PKGS); exit 0; fi; \
	START_TIME=$$(date +%s); \
	$(TEST_CPU_ENV) $(GOTEST) -v $(TEST_CPU_FLAGS) -tags '$(TEST_TAGS)' -timeout=10m $$pkgs; \
	TEST_RESULT=$$?; \
	END_TIME=$$(date +%s); \
	ELAPSED=$$((END_TIME - START_TIME)); \
	MINUTES=$$((ELAPSED / 60)); \
	SECONDS=$$((ELAPSED % 60)); \
	echo ""; \
	if [ $$MINUTES -gt 0 ]; then \
		printf "$(GREEN)Total time: %dm %ds$(NC)\n" $$MINUTES $$SECONDS; \
	else \
		printf "$(GREEN)Total time: %ds$(NC)\n" $$SECONDS; \
	fi; \
	exit $$TEST_RESULT

.PHONY: check-case-collisions
# check-case-collisions fails when two tracked paths differ only by letter
# case. The Go module proxy refuses to zip such a tree ("case-insensitive file
# name collision"), so one release was unusable by every consumer (v0.13.0-alpha).
check-case-collisions: ## Fail if two tracked paths differ only by letter case
	@dups=$$(git ls-files | LC_ALL=C sort -f | uniq -di); \
	if [ -n "$$dups" ]; then echo "check-case-collisions: paths that differ only by case:"; echo "$$dups"; exit 1; fi

.PHONY: check-workspace-script
# The seal integration images build in a go.work that test/integration/
# mkworkspace.sh writes, with a go line taken from the image's own toolchain.
# Before go-quicbaas#399 each Dockerfile carried its own echo-built copy with a
# literal go line, and the copies drifted from each other and from the base
# image. This fails if a Dockerfile writes a go.work inline again, and runs the
# script's own test against a temporary directory. It also runs
# run_packages_test.sh, which drives the per-package integration runner against
# stub go, timeout and probe binaries, so the runner is proven without Docker
# (#1591), and health_check_test.sh, which drives the integration health check
# against stub curl, nc and sleep binaries, so every gate is proven without
# Docker, and wait_stack_test.sh, which drives the integration-test and
# integration-test-cluster wait loops (wait_stack.sh) the same way.
# shard_packages_test.sh proves the CI integration shard selector (shard_packages.sh).
WORKSPACE_INLINE_PATTERN := echo '(go [0-9]|use \(|replace \()|> *go\.work|<<.*go\.work
check-workspace-script: ## Fail if a Dockerfile writes go.work inline instead of running mkworkspace.sh
	@echo "$(BLUE)Checking Dockerfiles build go.work through mkworkspace.sh...$(NC)"
	@bad=$$(git grep -nE "$(WORKSPACE_INLINE_PATTERN)" -- 'Dockerfile*' '**/Dockerfile*'); \
	if [ -n "$$bad" ]; then \
		echo "$(RED)Inline go.work in a Dockerfile; run test/integration/mkworkspace.sh instead:$(NC)"; \
		printf '%s\n' "$$bad" | cut -d: -f1,2; \
		exit 1; \
	fi
	@sh test/integration/mkworkspace_test.sh
	@sh test/integration/run_packages_test.sh
	@sh test/integration/shard_packages_test.sh
	@sh test/integration/health_check_test.sh
	@sh test/integration/wait_stack_test.sh

.PHONY: check-package-targets
# Lanes 124b and 124c could not reach pkg/api/grpc through `make test-api/grpc`
# (GNU make never matches a target with a slash against test-%) and fell back to
# a hand-rolled `go test` with copied tags. This proves, with `make -n` only,
# that test-%, bench-%, coverage-% and test-sdk-go-% resolve dash-named nested
# and hyphenated packages to the right path and tag set, and that an unknown
# name fails. scripts/package-targets-exit_test.sh then runs each of them with
# a stand-in go whose tests fail, and fails if any target still exits 0.
# scripts/go-pkgs-selection_test.sh proves GO_TEST_PKGS and GO_LINT_PKGS leave
# every target's list as it is when unset and narrow it to the named packages
# when set.
check-package-targets: ## Fail if a per-package make target does not reach its nested package or hides a test failure
	@echo "$(BLUE)Checking per-package make targets resolve nested packages...$(NC)"
	@TEST_TAGS='$(TEST_TAGS)' IAM_TEST_TAGS='$(IAM_TEST_TAGS)' MAKE='$(MAKE)' sh scripts/resolve-package_test.sh
	@MAKE='$(MAKE)' sh scripts/package-targets-exit_test.sh
	@MAKE='$(MAKE)' sh scripts/go-pkgs-selection_test.sh

.PHONY: check-feature-map
# testing-guidelines section 4: every integration test belongs to a feature
# of the mapping table, every feature has an integration target, and the
# scripts that name what a diff touched read that table.
check-feature-map: ## Fail if an integration test belongs to no feature or a feature has no integration target
	@echo "$(BLUE)Checking the feature mapping table...$(NC)"
	@MAKE='$(MAKE)' sh scripts/check-feature-map.sh
	@MAKE='$(MAKE)' sh scripts/touched-features_test.sh
	@MAKE='$(MAKE)' sh scripts/touched-packages_test.sh
	@sh scripts/lint-scope_test.sh

.PHONY: openapi check-openapi
# SPEC row openapi-generated: api/openapi/quicbaas-v1.yaml is generated from
# the REST route table (pkg/api/rest Routes(), the base build's routes) and is
# never edited by hand. TestOpenAPIDocument_MatchesRouteTable, which the unit
# test stage runs under the rest tag, fails CI when the file and the table
# differ; check-openapi runs that test alone, and openapi rewrites the file.
OPENAPI_TEST := -tags 'rest' -run '^TestOpenAPIDocument_MatchesRouteTable$$' ./pkg/api/rest/
openapi: ## Regenerate api/openapi/quicbaas-v1.yaml from the REST route table
	@$(GOTEST) $(OPENAPI_TEST) -count=1 -update-openapi
	@echo "$(GREEN)Wrote api/openapi/quicbaas-v1.yaml$(NC)"
check-openapi: ## Fail if api/openapi/quicbaas-v1.yaml differs from the REST route table
	@$(GOTEST) $(OPENAPI_TEST) -count=1

.PHONY: check-ci-image-cache
# scripts/ci-image-cache_test.sh drives scripts/ci-image-cache.sh v6 against
# stub make, docker and curl binaries, without a daemon, a registry or the
# network: on github.com, pull resolves ghcr.io/<owner>/<repo>/toolchain by
# digest with GHCR_TOKEN and publish runs only on a push to main; on a forge,
# pull reads <host>/<CI_IMAGE_NAMESPACE>/<tag>-main; with no forge both are a
# no-op; `push` is a usage error, and ci.yml has the three v1.77 pull steps
# and no push step (#2503, #3004); scripts/devcontainer-build_test.sh
# runs DEVCONTAINER_BUILD's compose and plain docker build paths the same way.
# scripts/reap-stale-ci-stacks_test.sh proves the reaper removes a cancelled
# run's orphaned stack volumes and that the Integration job tears its stack
# down through the integration compose file. scripts/ci-buildx-builder_test.sh
# proves the self-hosted image builder pins BuildKit by digest, is named per
# job, and is removed at the end of every job that creates it, even on failure.
check-ci-image-cache: ## Prove ci-image-cache.sh v9's ghcr.io pull/publish and forge paths (a failed pull prints docker's error) against stub make, docker and curl, and that no image history or build file carries a runner variable as a build arg or ENV
	@bash scripts/ci-image-cache_test.sh
	@bash scripts/devcontainer-build_test.sh
	@bash scripts/push-worker-image_test.sh
	@bash scripts/reap-stale-ci-stacks_test.sh
	@python3 -I .github/workflows/testdata/ci-image-once-tests.py
	@bash scripts/ci-buildx-builder_test.sh
	@bash scripts/ci-image-history_test.sh
	@bash scripts/ci-image-history.sh --tree .

.PHONY: check-release-build
# scripts/release-build_test.sh proves scripts/release-build.sh, the one build
# of the release binaries (SPEC row reproducible-builds): bad legs and stamps
# are refused, two builds of one leg from this commit in another directory,
# time zone, umask and locale are byte-identical, the binaries carry
# -trimpath, -buildvcs=false and CGO_ENABLED=0 and no checkout path, and
# `version` reports the commit's full hash and time.
check-release-build: ## Prove scripts/release-build.sh builds a release leg as a function of the commit alone
	@echo "$(BLUE)Checking two release builds of one commit are identical...$(NC)"
	@bash scripts/release-build_test.sh

.PHONY: check-repro-compare
# scripts/repro-compare_test.sh proves scripts/repro-compare.sh, the comparison
# of two builds of one commit (SPEC row reproducible-builds): identical builds
# pass; a changed byte, a missing file and an extra file each fail naming the
# file, all of them in one run; a file holding a builder's checkout path, user
# or host name fails naming the file; an input it cannot stand on is refused.
check-repro-compare: ## Prove scripts/repro-compare.sh names every file two builds disagree on or leak a builder into
	@echo "$(BLUE)Checking the build comparison names every differing file...$(NC)"
	@bash scripts/repro-compare_test.sh

.PHONY: check-repro-putback
# scripts/repro-check_test.sh proves scripts/repro-leg.sh (one leg of the
# double build and its builder identity) and scripts/repro-check.sh (two
# legs from two exports of HEAD, compared) on one linux leg, and that the
# comparison fails naming quicbaasd-<version>-linux-<arch> when BuildTime is
# put back to the clock (SPEC row reproducible-builds).
check-repro-putback: ## Prove a double build of HEAD compares identical and fails naming the binary when a clock stamp is put back
	@echo "$(BLUE)Checking a double build compares identical and a clock stamp fails it...$(NC)"
	@bash scripts/repro-check_test.sh

.PHONY: repro-check
# Every release binary target of COMMIT (default HEAD) built twice on this
# machine from two exports, the second in another path, umask, time zone and
# locale, then compared by scripts/repro-compare.sh: exit 1 names each file
# that differs or holds a builder's path or host. Cross-compiles twelve
# binaries per leg; REPRO_TARGETS and RELEASE_BUILD_CMDS narrow it. Leg B
# compiles from an empty build cache (with -trimpath a shared cache would let
# it only link again), so a full run needs the time and the disk space, under
# TMPDIR, of a cold build of every target.
repro-check: ## Build every release target of COMMIT (default HEAD) twice and fail naming each file that differs
	@sh scripts/repro-check.sh $(COMMIT)

.PHONY: check-local-keygen
# go-xkms owns keys and certificates for the whole stack; go-quicbaas composes
# it (repo-root CLAUDE.md, Layer Ownership). A key pair created in this process
# cannot be protected by the TPM or the HSM that is the entire point of go-xkms,
# and a certificate signed here bypasses the CA's profiles, serial policy,
# SPIFFE synthesis and certificate store.
#
# go-quicbaas#910 found six local ecdsa/rsa/ed25519.GenerateKey calls across
# three packages -- one of them in an adapter whose own sibling file documents
# go-xkms as the canonical issuer -- and nothing in the build objected. The
# refactor is worth no more than this gate: without it the next one lands the
# same way and waits for an owner to notice.
#
# Scope is pkg, cmd, sdk AND test. test/ used to be excluded outright on the
# grounds that it is test fixtures all the way down; go-quicbaas#943 found what
# grew in that blind spot -- a 444-line parallel certificate authority the whole
# integration suite depended on, which meant the suite proved the system worked
# against certificates no part of the product issues. The fixtures now come from
# the product's CA (test/integration/certfixture) and the tree is in scope, so
# the next one cannot grow the same way.
#
# _test.go files are still excluded, uniformly across every tree: a unit test
# minting a throwaway self-signed certificate that chains to nothing is not a
# key-custody decision. `-include-tests` reports them anyway for an audit. A
# site that genuinely has no alternative waives itself in place with
# `// local-keygen-ok: <reason>`, so the justification lives next to the code;
# pkg/signal carries the only two.
check-local-keygen: ## Fail if any non-test site creates a key pair or signs a certificate itself
	@echo "$(BLUE)Checking for local key/certificate generation outside go-xkms...$(NC)"
	@$(GOCMD) run ./scripts/localkeygen -dir pkg -dir cmd -dir internal -dir sdk -dir test

.PHONY: check-library-pins
# QuicBaaS deploys on the exact go-qrdb, go-xkms and go-quicraft releases its
# go.mod files pin, and never on a library's unreleased main (owner direction
# 2026-10-11: QuicBaaS must never face a data migration because qrdb changed
# under it). A pseudo-version (vX.Y.Z-0.<timestamp>-<commit>) is an untagged
# commit and a replace directive swaps the release for something else, so
# either one for these modules fails the build. Move a pin by bumping to a
# published tag.
LIBRARY_PIN_FILES := go.mod sdk/go/go.mod
LIBRARY_PIN_MODULES := github\.com/jeremyhahn/go-(qrdb|xkms|quicraft)
check-library-pins: ## Fail if go-qrdb, go-xkms or go-quicraft is taken from anything but a release tag
	@echo "$(BLUE)Checking go-qrdb, go-xkms and go-quicraft are pinned to release tags...$(NC)"
	@bad=$$(grep -HnE '$(LIBRARY_PIN_MODULES)(/[^ ]*)? +v[^ ]*[0-9]{14}-[0-9a-f]{12}|$(LIBRARY_PIN_MODULES)(/[^ ]*)?( +v[^ ]*)? *=>' $(LIBRARY_PIN_FILES)); \
	if [ -n "$$bad" ]; then \
		echo "$(RED)Library pinned to an untagged commit or replaced:$(NC)"; \
		printf '%s\n' "$$bad" | cut -d: -f1,2; \
		exit 1; \
	fi
	@echo "$(GREEN)Library pins are release tags$(NC)"

.PHONY: check-coded-sentinels
# A qrdb-coded sentinel is a *pkg/errors.QBError, which is a type alias for
# go-qrdb's *QRDBError, and QRDBError.Is compares the error CODE alone. So
# `errors.Is(err, iam.ErrInviteExpired)` is true for every Forbidden error that
# reaches it -- a spent invite, a rejected PIV certificate, a suspended tenant.
# The call site reads like sentinel matching and is not; it over-matches, and it
# does so silently. go-quicbaas#434 found a 422 branch that could never run, an
# authentication route that described why a proof failed, and a token-liveness
# rule that admitted a token because the store answered not-found.
#
# A site that really does mean the whole code class waives itself in place with
# a `// coded-sentinel-ok: <reason>` comment, so the justification lives next to
# the code rather than in a list somewhere else. An empty reason is not a
# waiver.
check-coded-sentinels: ## Fail if errors.Is targets a qrdb-coded sentinel without a stated reason
	@echo "$(BLUE)Checking errors.Is targets against qrdb-coded sentinels...$(NC)"
	@$(GOCMD) run ./scripts/codedsentinel -dir pkg -dir cmd -dir internal -dir sdk

.PHONY: check-nolint
# nolintlint (.golangci.yml) makes every //nolint name its linter, give a
# reason and still suppress something. This gate keeps the count from growing:
# each directive in a non-generated .go file must match a `path:linter` line in
# NOLINT_ALLOWLIST, which holds exactly the directives that exist (go-quicbaas#559).
# A new one fails, and so does an entry whose directive is gone. Fix the cause
# instead of adding one; an exception goes on the list with the reviewer's
# agreement in the PR. A bare //nolint yields `path:`, which never matches.
NOLINT_ALLOWLIST := scripts/nolint-allowlist.txt
check-nolint: ## Fail if a //nolint directive is not on scripts/nolint-allowlist.txt, or an entry is stale
	@echo "$(BLUE)Checking //nolint directives against $(NOLINT_ALLOWLIST)...$(NC)"
	@LC_ALL=C sort -c $(NOLINT_ALLOWLIST) || { echo "$(RED)$(NOLINT_ALLOWLIST) must be sorted (LC_ALL=C sort)$(NC)"; exit 1; }
	@found=$$($(REPO_GO_FILES) | xargs -0r grep -lE '//[[:space:]]*nolint' \
		| xargs -r grep -LE '^// Code generated .* DO NOT EDIT\.$$' \
		| xargs -r grep -HoE '//[[:space:]]*nolint(:[^[:space:]]*)?' \
		| awk '{ sub(/^\.\//, ""); sub(/:\/\/[[:space:]]*nolint:?/, ":"); print }' | LC_ALL=C sort); \
	new=$$(printf '%s\n' "$$found" | LC_ALL=C comm -23 - $(NOLINT_ALLOWLIST) | grep -v '^$$'); \
	stale=$$(printf '%s\n' "$$found" | LC_ALL=C comm -13 - $(NOLINT_ALLOWLIST)); \
	if [ -n "$$new" ]; then \
		echo "$(RED)//nolint not on $(NOLINT_ALLOWLIST) -- fix the cause instead:$(NC)"; \
		echo "$$new"; \
	fi; \
	if [ -n "$$stale" ]; then \
		echo "$(RED)$(NOLINT_ALLOWLIST) entries with no directive -- delete them:$(NC)"; \
		echo "$$stale"; \
	fi; \
	[ -z "$$new$$stale" ]
	@echo "$(GREEN)Every //nolint is on the allowlist$(NC)"

.PHONY: check-cloud-free
# Four go list -deps passes: every cloud umbrella at 0 (no cloud SDK may be
# listed), then each umbrella alone at 1 (only its own provider may be listed,
# and at least one of its packages must be). Run by lint-core (main's Lint job, .github/workflows/ci.yml `make lint-core` step) and lint-pre. MinIO is pinned
# off in every pass: it is not a cloud umbrella, and its AWS SDK dependency
# would otherwise fail the non-AWS passes. The AWS and Azure passes must also
# list the Glacier and Azure Archive packages, so an umbrella that sets KMS
# alone does not pass. The AWS and Azure passes then run the archive backend
# tests with that umbrella's tags, so a switch whose archiver does not register
# fails the gate.
# CLOUD_FREE_MAKE keeps $(MAKE) out of the recipe text, so `make -n` prints the
# recipe instead of running it (a direct $(MAKE) line runs even under -n, and
# its go test timings would differ between dry runs).
CLOUD_FREE_MAKE = $(MAKE)
check-cloud-free: ## Fail if a build with no cloud tag lists an AWS, GCP or Azure package, or an umbrella pulls another provider
	@echo "$(BLUE)Checking that cloud SDKs are linked only behind their tags...$(NC)"
	@none="$$($(CLOUD_FREE_MAKE) -s --no-print-directory print-BUILD_TAGS WITH_AWS=0 WITH_GCP=0 WITH_AZURE=0 WITH_MINIO=0 GO_BUILD_TAGS=)" && \
	aws="$$($(CLOUD_FREE_MAKE) -s --no-print-directory print-BUILD_TAGS WITH_AWS=1 WITH_GCP=0 WITH_AZURE=0 WITH_MINIO=0 GO_BUILD_TAGS=)" && \
	gcp="$$($(CLOUD_FREE_MAKE) -s --no-print-directory print-BUILD_TAGS WITH_AWS=0 WITH_GCP=1 WITH_AZURE=0 WITH_MINIO=0 GO_BUILD_TAGS=)" && \
	azure="$$($(CLOUD_FREE_MAKE) -s --no-print-directory print-BUILD_TAGS WITH_AWS=0 WITH_GCP=0 WITH_AZURE=1 WITH_MINIO=0 GO_BUILD_TAGS=)" && \
	$(GOCMD) run ./scripts/cloudfreedeps -pass "none::$$none" -pass "aws:aws:$$aws" -pass "gcp:gcp:$$gcp" -pass "azure:azure:$$azure" \
		-require "aws:github.com/jeremyhahn/go-objstore/pkg/glacier" -require "azure:github.com/jeremyhahn/go-objstore/pkg/azurearchive" && \
	$(GOCMD) test -count=1 -tags "$$aws" -run '^TestArchiveBackend_' ./pkg/config/ && \
	$(GOCMD) test -count=1 -tags "$$azure" -run '^TestArchiveBackend_' ./pkg/config/

.PHONY: check-build-tags
# The -pass / -localpass split is not cosmetic: -pass means CI RUNS IT, and a
# constraint reachable only from a -localpass is reported as a note rather than
# counted, because "a make target covers it" and "the pipeline compiles it" are
# different claims. Conflating them would rebuild this gate's own blind spot
# one level up.
#
#   minimal  a -pass as of this change, which is the commit that wires
#            `make test-minimal` into the workflow. It was a -localpass while
#            that step did not exist; leaving it one afterwards would have the
#            gate report eight constraints as reaching no CI job when the job
#            had just been added — a false claim in the direction that hides
#            work already done.
#   desktop  needs webkit2gtk, which the runners do not have. `make test` must
#            stay runnable with no GUI toolchain, so this one stays a note
#            until that is a decision someone makes deliberately.
check-build-tags: ## Fail if any //go:build CONSTRAINT is satisfied by no test pass
	@echo "$(BLUE)Checking build-constraint coverage of the test gate...$(NC)"
	@$(GOCMD) run ./scripts/buildtagcover \
		-dir pkg -dir cmd -dir internal \
		-free '$(TAG_GATE_EXEMPT)' \
		-pass 'maximal:$(TEST_TAGS)' \
		-pass 'standard:$(STANDARD_TEST_TAGS)' \
		-pass 'lean:$(LEAN_TEST_TAGS)' \
		-pass 'minimal:$(MINIMAL_TEST_TAGS)' \
		-localpass 'desktop:$(DESKTOP_TEST_TAGS)'

.PHONY: test-minimal
test-minimal: check-insecure-tls check-build-tags check-local-keygen ## Run unit tests with every tag that has a !tag side off (compiles the stub/no-op paths)
	@echo "$(BLUE)Running unit tests with every disabled-side tag off...$(NC)"
	@echo "$(YELLOW)Build tags: $(MINIMAL_TEST_TAGS)$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(MINIMAL_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT) ./pkg/... ./cmd/... ./internal/...

.PHONY: test-standard
test-standard: check-insecure-tls check-build-tags check-local-keygen ## Run unit tests in the build-standard configuration (REST on, AI features off)
	@echo "$(BLUE)Running unit tests in the build-standard configuration...$(NC)"
	@echo "$(YELLOW)Build tags: $(STANDARD_TEST_TAGS)$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(STANDARD_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT) ./pkg/... ./cmd/... ./internal/...

.PHONY: test-lean
test-lean: check-insecure-tls check-build-tags check-local-keygen ## Run unit tests with the transports on and the optional data-model features off
	@echo "$(BLUE)Running unit tests with the transports on, data-model extras off...$(NC)"
	@echo "$(YELLOW)Build tags: $(LEAN_TEST_TAGS)$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(LEAN_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT) ./pkg/... ./cmd/... ./internal/...

# AWSKMS_TEST_TAGS is the unit tag set with the AWS KMS seal compiled in.
# AWSKMS_TEST_RUN selects the pkg/server AWS KMS seal tests: they drive the
# real aws-sdk-go-v2 KMS client against an httptest server with static fake
# credentials, so they need no AWS account and gate every SDK upgrade's retry
# and error behaviour (#2588).
AWSKMS_TEST_TAGS := $(TEST_TAGS) awskms
AWSKMS_TEST_RUN := AWSKMS

.PHONY: test-awskms
test-awskms: check-build-tags ## Run the AWS KMS seal unit tests (awskms tag, httptest-backed, no AWS access)
	@echo "$(BLUE)Running AWS KMS seal unit tests...$(NC)"
	@echo "$(YELLOW)Build tags: $(AWSKMS_TEST_TAGS)$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(AWSKMS_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT) -run '$(AWSKMS_TEST_RUN)' ./pkg/server/

INTEROP_LEGS := oidc http3 grpc mcp

.PHONY: interop-test
interop-test: $(addprefix interop-test-,$(INTEROP_LEGS)) ## Run every external-implementation interop leg (go-quicbaas#203)

.PHONY: $(addprefix interop-test-,$(INTEROP_LEGS))
$(addprefix interop-test-,$(INTEROP_LEGS)): interop-test-%: ## Run one interop leg: its baseline first, then its tests
	@echo "$(BLUE)Running the $* interop leg...$(NC)"
	INTEROP_TAGS='$(TEST_TAGS)' ./scripts/interop-legs.sh run $*

# INTEGRATION_TAGGED_PKGS: packages outside test/integration whose
# integration-tagged tests need no cluster, container runtime or cloud service
# (#3438). No other target builds them with the integration tag: the
# integration shards run test/integration/... and cmd/quicbaasd only.
# unit-pass-integration-tagged runs them, as a CI unit-pass leg (make
# test-integration-tagged, the older target, builds every package with the
# integration tag alone and no CI job runs it). The integration
# tag drops each package's !integration unit files, which the race shards run.
# test/buildgates/ci_integration_tagged_test.go fails on a package with such
# tests that is neither here nor in its list of the packages other jobs run.
# docs/testing/ci-coverage.md names the job of every other suite, or why it
# stays out of CI.
INTEGRATION_TAGGED_PKGS := ./cmd/quicbaas/ ./pkg/api/grpc/ ./pkg/backup/ ./pkg/cache/ \
	./pkg/sdlc/ ./pkg/server/ ./pkg/storage/file/ ./pkg/storage/memory/ ./pkg/watch/
# INTEGRATION_TAGGED_SKIP: pkg/sdlc's live forge tests, which fail without a
# forge and its credentials. make integration-test-forge-gitea and
# integration-test-forge-github run them.
INTEGRATION_TAGGED_SKIP := ^TestLive(GitHub)?_
INTEGRATION_TAGGED_TEST_TAGS := integration $(filter-out !integration,$(TEST_TAGS))

.PHONY: unit-pass-integration-tagged
unit-pass-integration-tagged: check-build-tags ## CI unit-passes leg: the integration-tagged tests beside their packages that need no cluster (#3438)
	@echo "$(BLUE)Running the integration-tagged package tests...$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(INTEGRATION_TAGGED_TEST_TAGS)' -timeout=$(TAG_PASS_TIMEOUT) -skip '$(INTEGRATION_TAGGED_SKIP)' $(INTEGRATION_TAGGED_PKGS)

.PHONY: test-tooling
test-tooling: ## Run the unit tests of the repository tooling (scripts, build gates)
	@echo "$(BLUE)Running the repository tooling unit tests...$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(TEST_TAGS)' -timeout=10m ./scripts/... ./test/buildgates/...

.PHONY: test-desktop
test-desktop: check-insecure-tls check-build-tags check-local-keygen ## Run the Wails desktop binding tests (needs webkit2gtk dev libraries)
	@echo "$(BLUE)Running desktop GUI binding tests...$(NC)"
	@echo "$(YELLOW)Build tags: $(DESKTOP_TEST_TAGS)$(NC)"
	$(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -tags '$(DESKTOP_TEST_TAGS)' -timeout=10m ./cmd/...

.PHONY: test-all-tags
test-all-tags: test test-minimal test-standard test-lean test-desktop ## Run every test pass in the tag matrix
	@echo "$(GREEN)All tag passes completed successfully$(NC)"

# FIPS_TEST_MODULE is the Go Cryptographic Module the FIPS tests are built with:
# the pin of the FIPS artifacts. FIPS_TEST_MODULE=latest selects the toolchain's
# own copy, the second run of nightly.yml.
FIPS_TEST_MODULE ?= $(FIPS_MODULE)

.PHONY: test-fips
test-fips: ## Run tests in FIPS mode
	@echo "$(BLUE)Running tests in FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_TEST_MODULE)$(NC)"
	GOFIPS140=$(FIPS_TEST_MODULE) $(GOTEST) -v ./pkg/fips/...

# FIPS_ONLY_ENV activates the Go Cryptographic Module and puts it in the mode
# that REFUSES every unapproved algorithm instead of merely preferring approved
# ones. A package listed under test-fips-conformance passes here only if none
# of the Go Cryptographic Module's operations it reaches is refused. An
# algorithm outside that module (BLAKE2b in pkg/util/hash) is not checked, so a
# pass is no proof that every primitive the tests exercise is approved.
FIPS_ONLY_ENV = GOFIPS140=$(FIPS_TEST_MODULE) GODEBUG=fips140=only

# FIPS_LOGIN_TESTS are the client-secret login paths (PBKDF2-HMAC-SHA256
# derivation and verification). The rest of ./pkg/iam is deliberately not in
# this pass: the TOTP surface carries protocol-mandated HMAC-SHA1, which has
# its own FIPS treatment and its own refusal.
FIPS_LOGIN_TESTS = ClientSecret|HashClientSecret|ValidateClient

# FIPS_DEK_TESTS are the data-encryption-key algorithm gate. ./pkg/service is
# far larger than this change and is filtered for the same reason.
FIPS_DEK_TESTS = DEK

.PHONY: test-fips-conformance
test-fips-conformance: ## Run the FIPS conformance pass (GODEBUG=fips140=only)
	@echo "$(BLUE)Running FIPS 140-3 conformance tests (fips140=only)...$(NC)"
	@echo "$(YELLOW)Unapproved algorithms are refused by the module, not merely deprioritized$(NC)"
	$(FIPS_ONLY_ENV) $(GOTEST) ./pkg/fips/... ./pkg/util/hash/... ./pkg/storage/encryption/... ./pkg/config/...
	@echo "$(YELLOW)Login (client secret KDF): $(FIPS_LOGIN_TESTS)$(NC)"
	$(FIPS_ONLY_ENV) $(GOTEST) -run '$(FIPS_LOGIN_TESTS)' ./pkg/iam/
	@echo "$(YELLOW)Envelope DEK algorithm gate: $(FIPS_DEK_TESTS)$(NC)"
	$(FIPS_ONLY_ENV) $(GOTEST) -run '$(FIPS_DEK_TESTS)' ./pkg/service/
	@echo "$(GREEN)FIPS conformance pass complete$(NC)"
	@echo "$(YELLOW)This is the curated subset. make test-fips-gate runs every package, pkg/security included (#3037),$(NC)"
	@echo "$(YELLOW)  under fips140=only; it is not a required check and no push runs it yet (a ci.yml fips-gate job waits on #2846): nightly test-fips-shard is the full run.$(NC)"

# FIPS_PKGS is the scope of the full fips140=only unit runs (test-fips-shard in
# nightly.yml, test-fips-gate, for ci.yml's planned fips-gate job, #2846): the whole root
# module, api/proto included. test-fips-gate runs it untagged and
# test-fips-shard under FIPS_TEST_TAGS. It is not test-fips-conformance's
# curated subset: a test that reaches an operation the Go Cryptographic Module
# refuses under fips140=only fails here.
FIPS_PKGS ?= ./...

# FIPS_TEST_TAGS are test-fips-shard's build tags: the unit-test tag set, so
# the rest, mcp and rag gated tests run under fips140=only too (#3438). It
# leaves out the two tags whose tests reach an unapproved operation:
# tpm_simulator (the TPM reference protocol encrypts parameters with AES-CFB)
# and quicbaas_signal (pkg/signal calls HKDF with a key under 112 bits).
FIPS_UNAPPROVED_TAGS := tpm_simulator quicbaas_signal
FIPS_TEST_TAGS := $(filter-out $(FIPS_UNAPPROVED_TAGS),$(TEST_TAGS))

# fips_packages is a recipe fragment, called with go list's tag argument or
# with none: it sets pkgs to every package of FIPS_PKGS, with no implicit filter (go_packages drops /proto$$, and
# api/proto has handwritten tests), and exits 1, naming the target, when go
# list fails or finds nothing.
fips_packages = pkgs=$$(go list $(1) $(FIPS_PKGS)) || { echo "$(RED)$@: go list failed, so there is nothing to test$(NC)"; exit 1; }; \
	if [ -z "$$pkgs" ]; then echo "$(RED)$@: go list found no package in $(FIPS_PKGS)$(NC)"; exit 1; fi
FIPS_TIMEOUT := 15m

.PHONY: test-fips-shard
test-fips-shard: ## Run shard SHARD of SHARDS of the full unit suite under GODEBUG=fips140=only
	@$(call fips_packages,-tags '$(FIPS_TEST_TAGS)'); \
	$(call shard_packages,-tags '$(FIPS_TEST_TAGS)'); \
	printf "$(BLUE)FIPS shard $(SHARD) of $(SHARDS): %s packages$(NC)\n" "$$(printf '%s\n' "$$pkgs" | wc -l)"; \
	$(FIPS_ONLY_ENV) $(GOTEST) -tags '$(FIPS_TEST_TAGS)' -count=1 -timeout=$(FIPS_TIMEOUT) $$pkgs

# FIPS_EXCLUDE is what test-fips-gate leaves out of FIPS_PKGS: the packages
# that refuse under fips140=only. It is empty: the 11 packages #3229 listed
# had been remediated on main before it landed (#2710, #2939, #2940, #3036,
# #3037, #3063, #3239; docs/security-hardening/engineering.md maps each), and
# the gate passes over the whole module (#1660). One
# `FIPS_EXCLUDE +=` line per package, with its remediation issue in the
# comment. The list may only shrink: an entry is removed when its fix lands,
# and adding one means a change made a compliant package refuse, so fix the
# change instead. test-fips-gate fails on an entry that names no package, and
# test/buildgates checks that Make evaluates the list empty and that every
# assignment to it, in any spelling (`FIPS_EXCLUDE+=` too), cites an issue.
FIPS_EXCLUDE :=

.PHONY: test-fips-gate
test-fips-gate: ## Run the scoped FIPS gate: FIPS_PKGS minus FIPS_EXCLUDE under GODEBUG=fips140=only
	@excl=""; \
	if [ -n "$(strip $(FIPS_EXCLUDE))" ]; then \
		excl=$$(go list $(FIPS_EXCLUDE)) || { echo "$(RED)$@: a FIPS_EXCLUDE entry names no package; remove or fix it$(NC)"; exit 1; }; \
	fi; \
	$(fips_packages); \
	if [ -n "$$excl" ]; then pkgs=$$(printf '%s\n' "$$pkgs" | grep -vxF -e "$$excl"); fi; \
	if [ -z "$$pkgs" ]; then echo "$(RED)$@: FIPS_EXCLUDE leaves no package to test$(NC)"; exit 1; fi; \
	$(call shard_packages,); \
	printf "$(BLUE)FIPS gate shard $(SHARD) of $(SHARDS): %s packages, %s excluded$(NC)\n" "$$(printf '%s\n' "$$pkgs" | wc -l)" "$$(printf '%s' "$$excl" | grep -c .)"; \
	$(FIPS_ONLY_ENV) $(GOTEST) -count=1 -timeout=$(FIPS_TIMEOUT) $$pkgs

.PHONY: test-unit
test-unit: test ## Alias for test (unit tests only)
	@# This is now an alias for the test target which already excludes integration tests

.PHONY: test-verbose
test-verbose: ## Run tests with verbose output
	@echo "$(BLUE)Running tests (verbose)...$(NC)"
	$(GOTEST) -v -race -timeout=30m ./...

# One package resolver for test-%, bench-%, coverage-% and their Go SDK forms
# test-sdk-go-%, bench-sdk-go-% and coverage-sdk-go-%.
# GNU make never matches `test-api/grpc` against test-% (it strips the
# directory part first), so nested packages are named with dashes:
# api-grpc reaches pkg/api/grpc, while a real hyphenated directory such as
# quicbaas-git-sign still reaches cmd/quicbaas-git-sign. scripts/resolve-package.sh
# documents the search. Resolving at expansion time puts the real path and tag
# set in `make -n`, which scripts/resolve-package_test.sh relies on.
PKG_ROOTS := pkg cmd

# pkg_dir is the package directory the target stem names under roots $(1),
# empty when none does.
pkg_dir = $(shell scripts/resolve-package.sh '$*' $(1))

# pkg_resolve opens a recipe: it sets PKG_DIR and PKG_PATH for the package
# the target stem names under roots $(1), or fails with the error.
pkg_resolve = PKG_DIR='$(call pkg_dir,$(1))'; \
	if [ -z "$${PKG_DIR}" ]; then \
		echo "$(RED)Error: Package '$*' not found in $(subst / ,/ or ,$(addsuffix /,$(1)))$(NC)"; \
		exit 1; \
	fi; \
	PKG_PATH="./$${PKG_DIR}/..."

# sdk_go_resolve opens a Go SDK recipe: pkg_resolve under sdk/go, plus
# SDK_PKG_PATH, the package pattern inside the sdk/go module.
sdk_go_resolve = $(call pkg_resolve,sdk/go); \
	SDK_PKG_PATH="./$${PKG_DIR\#sdk/go/}/..."

# pkg_cover_report writes the HTML report for the coverage profile
# $${PROFILE}.out and prints its total for PKG_DIR. It runs in the module that
# holds the package, since `go tool cover` reads the package sources. A report
# that cannot be written fails the target rather than naming a missing file.
pkg_cover_report = $(GOCMD) tool cover -html=$${PROFILE}.out -o $${PROFILE}.html || exit $$?; \
	echo "$(GREEN)Coverage report: $${PROFILE}.html$(NC)"; \
	TOTAL=$$($(GOCMD) tool cover -func=$${PROFILE}.out | grep total | awk '{print $$3}'); \
	echo "$(GREEN)Total coverage for $${PKG_DIR}: $$TOTAL$(NC)"

# pkg_tags is the tag set for the package the target stem names in pkg/ or cmd/.
pkg_tags = $(if $(filter pkg/iam pkg/iam/%,$(call pkg_dir,$(PKG_ROOTS))),$(IAM_TEST_TAGS),$(TEST_TAGS))

# Dynamic package test targets - use: make test-<package>
# Examples: make test-xkms, make test-kms, make test-iam
# Nested packages use dashes: make test-api-grpc (pkg/api/grpc),
# make test-iam-dpop (pkg/iam/dpop), make test-quicbaas-git-sign
test-%: ## Run unit tests for a specific package (e.g., make test-xkms, make test-api-grpc)
	@$(call pkg_resolve,$(PKG_ROOTS)); \
	TAGS='$(pkg_tags)'; \
	echo "$(BLUE)Running tests for $${PKG_PATH}...$(NC)"; \
	$(GOTEST) -v -tags "$${TAGS}" -timeout=5m $${PKG_PATH}

# Go SDK package test targets - use: make test-sdk-go-<package>
# sdk/go is its own module, so the tests run inside it with test-sdk-go's
# flags. Example: make test-sdk-go-transport-grpc (sdk/go/transport/grpc)
test-sdk-go-%: ## Run Go SDK unit tests for one package (e.g., make test-sdk-go-transport-grpc)
	@$(sdk_go_resolve); \
	echo "$(BLUE)Running Go SDK tests for $${PKG_PATH}...$(NC)"; \
	cd sdk/go && go test -v -race -count=1 "$${SDK_PKG_PATH}"

# Go SDK package benchmarks with bench-sdk-go's flags.
# Example: make bench-sdk-go-transport-grpc (sdk/go/transport/grpc)
bench-sdk-go-%: ## Run Go SDK benchmarks for one package (e.g., make bench-sdk-go-transport-grpc)
	@$(sdk_go_resolve); \
	echo "$(BLUE)Running Go SDK benchmarks for $${PKG_PATH}...$(NC)"; \
	cd sdk/go && go test -bench=. -benchmem "$${SDK_PKG_PATH}"

# Go SDK package coverage, written where coverage-% writes:
# $(COVERAGE_DIR)/coverage-sdk-go-<package>.{out,html}.
# Example: make coverage-sdk-go-transport-grpc (sdk/go/transport/grpc)
coverage-sdk-go-%: ## Generate coverage report for one Go SDK package (e.g., make coverage-sdk-go-transport-grpc)
	@$(sdk_go_resolve); \
	PROFILE='$(abspath $(COVERAGE_DIR))/coverage-sdk-go-$(subst /,-,$*)'; \
	echo "$(BLUE)Generating Go SDK coverage for $${PKG_PATH}...$(NC)"; \
	mkdir -p $(COVERAGE_DIR); \
	cd sdk/go && go test -coverprofile="$${PROFILE}.out" "$${SDK_PKG_PATH}" || exit $$?; \
	$(pkg_cover_report)

# Redis L2 Cache integration tests
.PHONY: integration-test-cache-redis
integration-test-cache-redis: ## Run Redis L2 cache integration tests in Docker
	@set -e; \
	trap '$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_CACHE) down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(BLUE)Starting Redis container...$(NC)"; \
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_CACHE) up -d redis; \
	echo "$(YELLOW)Waiting for Redis to be ready...$(NC)"; \
	for i in 1 2 3 4 5 6 7 8 9 10; do \
		$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_CACHE) exec -T redis redis-cli ping >/dev/null 2>&1 && break || sleep 1; \
	done; \
	REDIS_ADDR=$$($(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_CACHE) port redis 6379); \
	REDIS_PORT=$${REDIS_ADDR##*:}; \
	echo "$(GREEN)Redis is ready on localhost:$$REDIS_PORT$(NC)"; \
	echo "$(BLUE)Running Redis L2 cache integration tests...$(NC)"; \
	QUICBAAS_REDIS_ADDR=localhost:$$REDIS_PORT $(GOTEST) -v -tags 'integration,l2_redis' -timeout=5m ./test/integration/cache/...

# GPU Orchestration integration tests
.PHONY: integration-test-orchestration-gpu
integration-test-orchestration-gpu: ## Run GPU-accelerated orchestration integration tests (requires NVIDIA GPU + Ollama)
	@echo "$(BLUE)Running GPU orchestration integration tests...$(NC)"
	@if ! command -v nvidia-smi > /dev/null 2>&1 || ! nvidia-smi > /dev/null 2>&1; then \
		echo "$(RED)Error: No NVIDIA GPU detected. GPU orchestration tests require an NVIDIA GPU.$(NC)"; \
		exit 1; \
	fi
	@GPU_NAME=$$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1); \
	echo "$(GREEN)GPU detected: $$GPU_NAME$(NC)"
	@if ! command -v ollama > /dev/null 2>&1; then \
		echo "$(RED)Error: ollama not found. Install from https://ollama.com$(NC)"; \
		exit 1; \
	fi
	@MODEL="qwen3:1.7b"; \
	if ! ollama list 2>/dev/null | grep -q "$$MODEL"; then \
		echo "$(YELLOW)Pulling model $$MODEL...$(NC)"; \
		ollama pull "$$MODEL"; \
	fi; \
	echo "$(GREEN)Model $$MODEL available$(NC)"
	@GOFLAGS=-mod=mod $(GOTEST) -v -tags 'integration,rag,gpu' -timeout 10m ./test/integration/orchestration_gpu/...

# ==============================================================================
# Feature mapping table
# ==============================================================================
# The one list of features (testing-guidelines section 4). Each feature in
# INTEGRATION_FEATURES has an integration target, integration-test-<feature>
# (a recipe below, or the integration-test-% pattern rule for a directory
# test/integration/<feature>/), and FEATURE_PATHS_<feature> lists the paths
# it owns. A separately run suite outside test/integration/ is a feature too
# (sdk-go and sdk-js, the SDK suites under sdk/*/test/integration/). So is an
# integration-tagged test inside a package that has its own target
# (quicbaasd, forge-gitea, merge-result, storage-file). A path is a shell
# pattern matched against a repository-relative file name; a path ending in /
# owns everything under it; a path with no / names a file at the repository
# root only (so *.md is the root's markdown, not an embedded prompt under
# pkg/).
#
# scripts/touched-features.sh and scripts/touched-packages.sh read this table
# through `make print-feature-map`; scripts/check-feature-map.sh (make
# check-feature-map, in TEST_CHECKS) fails when an integration test (a test
# file under any test/integration/ directory, or a *_test.go anywhere whose
# //go:build line requires the integration tag) belongs to no feature and is
# not in INTEGRATION_UNTARGETED_PATHS, a feature has no integration target,
# or a path matches no tracked file. A change to a path no row owns runs
# every feature.
INTEGRATION_FEATURES := account agent agents api attestation auth backup barrier batch \
	cache-redis cli cluster containerruntime dataplane durability embedded \
	fleet-enrollment fleet-runtime forge-gitea forge-github iac-contract iam init kms lifecycle login mcp merge-result messaging \
	multiprotocol observability openapi-generated orchestration orchestration-gpu orchestrator parameter_store \
	placement project quicbaasd raft rag registry routing scheduler sdk-go sdk-js seal \
	seal-hardware secrets secrets-resolver server services session-attach signalbridge \
	standalone state-backend storage storage-file tenantbarrier timeseries transactions transport vector \
	workerimage kubernetes-build-tag kubernetes-cri plugin-namespace plugin-ingress node-package
FEATURE_PATHS_account           := test/integration/cli/account_test.go
FEATURE_PATHS_agent             := test/integration/agent/
FEATURE_PATHS_agents            := test/integration/agents/
FEATURE_PATHS_api               := test/integration/api/
FEATURE_PATHS_attestation       := test/integration/cli/attestation_verifier_test.go
FEATURE_PATHS_auth              := test/integration/auth/
FEATURE_PATHS_backup            := test/integration/backup/
FEATURE_PATHS_barrier           := test/integration/cli/barrier_*
FEATURE_PATHS_batch             := test/integration/batch/
FEATURE_PATHS_cache-redis       := test/integration/cache/
FEATURE_PATHS_cli               := test/integration/cli/
FEATURE_PATHS_cluster           := test/integration/cluster/
FEATURE_PATHS_containerruntime  := test/integration/containerruntime/ internal/containerruntime/
FEATURE_PATHS_dataplane         := test/integration/dataplane/
FEATURE_PATHS_durability        := test/integration/durability/
FEATURE_PATHS_embedded          := test/integration/embedded/
FEATURE_PATHS_fleet-enrollment  := test/integration/fleet_enrollment/
FEATURE_PATHS_fleet-runtime     := test/integration/fleet_runtime/
FEATURE_PATHS_forge-gitea       := pkg/sdlc/forge_gitea_live_test.go
FEATURE_PATHS_forge-github      := pkg/sdlc/forge_github_live_test.go
FEATURE_PATHS_iac-contract      := test/integration/iac-contract/
FEATURE_PATHS_iam               := test/integration/iam/
FEATURE_PATHS_init              := test/integration/init/
FEATURE_PATHS_node-package      := test/integration/node-package/
FEATURE_PATHS_kms               := test/integration/kms/
FEATURE_PATHS_lifecycle         := test/integration/lifecycle/
FEATURE_PATHS_login             := test/integration/login/
FEATURE_PATHS_mcp               := test/integration/mcp/
FEATURE_PATHS_merge-result      := pkg/sdlc/merge_result_snapshot_integration_test.go pkg/sdlc/diff_guard_git_integration_test.go pkg/sdlc/epic_branch_integration_test.go
FEATURE_PATHS_messaging         := test/integration/messaging/
FEATURE_PATHS_multiprotocol     := test/integration/multiprotocol/
FEATURE_PATHS_observability     := test/integration/observability/
FEATURE_PATHS_openapi-generated := test/integration/openapi-generated/ api/openapi/ pkg/api/rest/openapi.go pkg/api/rest/openapi_test.go
FEATURE_PATHS_orchestration     := test/integration/orchestration/
FEATURE_PATHS_orchestration-gpu := test/integration/orchestration_gpu/
FEATURE_PATHS_orchestrator      := test/integration/orchestrator/ test/integration/cli/orchestrator_inference*
FEATURE_PATHS_parameter_store   := test/integration/parameter_store/
FEATURE_PATHS_placement         := test/integration/placement/ pkg/scheduler/placement/
FEATURE_PATHS_project           := test/integration/project/
FEATURE_PATHS_quicbaasd         := cmd/quicbaasd/sdlc_loop_e2e_test.go cmd/quicbaasd/sdlc_webhook_e2e_test.go cmd/quicbaasd/sdlc_git_http_e2e_test.go cmd/quicbaasd/sdlc_triage_e2e_test.go cmd/quicbaasd/sdlc_loop_e2e_armmerge_test.go
FEATURE_PATHS_raft              := test/integration/raft/
FEATURE_PATHS_rag               := test/integration/rag/
FEATURE_PATHS_registry          := test/integration/cli/registry_test.go pkg/registry/ sdk/go/client/registry/
FEATURE_PATHS_routing           := test/integration/routing/
FEATURE_PATHS_scheduler         := test/integration/scheduler/
FEATURE_PATHS_sdk-go            := sdk/go/test/integration/
FEATURE_PATHS_sdk-js            := sdk/javascript/test/integration/
FEATURE_PATHS_seal              := test/integration/seal/
FEATURE_PATHS_seal-hardware     := test/integration/seal/
FEATURE_PATHS_secrets           := test/integration/secrets/
FEATURE_PATHS_secrets-resolver  := test/integration/secrets-resolver/
FEATURE_PATHS_server            := test/integration/server/
FEATURE_PATHS_services          := test/integration/services/
FEATURE_PATHS_session-attach    := test/integration/session_attach/
FEATURE_PATHS_signalbridge      := test/integration/signalbridge/ pkg/signalbridge/
FEATURE_PATHS_standalone        := test/integration/standalone/
FEATURE_PATHS_state-backend     := test/integration/state-backend/
FEATURE_PATHS_storage           := test/integration/storage/
FEATURE_PATHS_storage-file      := pkg/storage/file/integration_test.go
FEATURE_PATHS_tenantbarrier     := test/integration/tenantbarrier/
FEATURE_PATHS_timeseries        := test/integration/timeseries/
FEATURE_PATHS_transactions      := test/integration/transactions/
FEATURE_PATHS_transport         := test/integration/transport/
FEATURE_PATHS_vector            := test/integration/vector/
FEATURE_PATHS_workerimage       := test/integration/workerimage/
FEATURE_PATHS_kubernetes-build-tag := test/integration/kubernetes_build_tag/ pkg/kubernetes/
FEATURE_PATHS_kubernetes-cri    := test/integration/kubernetes-cri/ pkg/kubernetes/cri/ internal/containerruntime/
FEATURE_PATHS_plugin-namespace  := test/integration/plugin_namespace/ pkg/pluginns/ pkg/apimodule/plugin_namespace*_test.go \
	pkg/permission/plugin_namespace_test.go pkg/server/module_host_plugin_namespace_test.go test/buildgates/plugin_namespace_test.go
FEATURE_PATHS_plugin-ingress    := test/integration/plugin_ingress/ pkg/pluginingress/ pkg/policy/workloadnetwork/
# Support code every feature uses: a change here runs every feature, and its
# own tests belong to every feature (they run in `make integration-test`).
INTEGRATION_SHARED_PATHS := test/integration/helpers/ test/integration/certfixture/ test/integration/authzfake/
# Integration-tagged tests that no integration-test-<feature> target runs:
# the pkg/ and cmd/ ones run only in `make test-integration-tagged`, which
# also runs the live forge suite and so is no feature's target, and
# test/benchmark/ holds benchmarks only. They belong to no feature, so a
# change to one runs every feature; check-feature-map.sh accepts them.
INTEGRATION_UNTARGETED_PATHS := cmd/quicbaas/main_integration_test.go \
	pkg/api/grpc/client_integration_test.go \
	pkg/backup/compression_integration_test.go \
	pkg/backup/encryption_integration_test.go \
	pkg/backup/manager_integration_test.go \
	pkg/backup/storage_integration_test.go \
	pkg/cache/manager_integration_test.go \
	pkg/server/embedded_integration_test.go \
	pkg/server/server_integration_test.go \
	pkg/storage/memory/memory_integration_test.go \
	pkg/watch/manager_integration_test.go \
	test/benchmark/grpc_bench_test.go
# Documentation: a change confined to these paths runs no feature.
INTEGRATION_DOC_PATHS := docs/ changelog.d/ *.md

.PHONY: print-feature-map
print-feature-map: ## Print the feature mapping table: one "<feature> <path>..." line per feature
	@$(foreach f,$(INTEGRATION_FEATURES),echo '$(f) $(strip $(FEATURE_PATHS_$(f)))';)

# ==============================================================================
# Dynamic Integration Test Targets
# ==============================================================================
# Usage: make integration-test-<package>
#
# Core tests:     make integration-test-scheduler, integration-test-kms, etc.
# Go SDK tests:   make integration-test-sdk-go-scheduler, integration-test-sdk-go-kv
# JS SDK tests:   make integration-test-sdk-js-scheduler
#
# This pattern auto-discovers tests in:
#   - test/integration/<pkg>/
#   - sdk/go/test/integration/<pkg>_test.go
#   - sdk/javascript/test/integration/<pkg>.integration.test.js
# ==============================================================================

# Core integration tests: test/integration/<pkg>/
integration-test-%: ## Run integration tests for a specific package in Docker (e.g., make integration-test-scheduler)
	@PKG="$*"; \
	PKG_UPPER=$$(echo "$${PKG}" | tr '[:lower:]' '[:upper:]'); \
	if [ -d "test/integration/$${PKG}" ]; then \
		echo "$(BLUE)Running Docker integration tests for package: $${PKG}$(NC)"; \
		QUICBAAS_TEST_FILTER="./test/integration/$${PKG}/..." $(MAKE) integration-test; \
	elif ls test/integration/$${PKG}*_test.go 1>/dev/null 2>&1; then \
		echo "$(BLUE)Running Docker integration tests for '$${PKG}' (pattern: Test$${PKG_UPPER})$(NC)"; \
		QUICBAAS_TEST_FILTER="-run Test$${PKG_UPPER} ./test/integration/..." $(MAKE) integration-test; \
	else \
		echo "$(RED)Error: No integration tests found for '$${PKG}'$(NC)"; \
		echo "$(YELLOW)Searched:$(NC)"; \
		echo "  - test/integration/$${PKG}/"; \
		echo "  - test/integration/$${PKG}*_test.go"; \
		echo ""; \
		echo "$(YELLOW)Available integration test packages:$(NC)"; \
		for dir in test/integration/*/; do echo "  - $$(basename $$dir)"; done | head -20; \
		exit 1; \
	fi

# Go SDK integration tests: sdk/go/test/integration/<pkg>_test.go
integration-test-sdk-go-%: ## Run Go SDK integration tests for a specific feature (e.g., make integration-test-sdk-go-scheduler)
	@PKG="$*"; \
	if [ -f "sdk/go/test/integration/$${PKG}_test.go" ]; then \
		echo "$(BLUE)Running Go SDK integration tests for: $${PKG}$(NC)"; \
		cd sdk/go && go test -v -tags integration -timeout 5m -run ".*" ./test/integration/... -test.run "Test.*$$(echo $${PKG} | sed 's/.*/\u&/').*"; \
	elif ls sdk/go/test/integration/*$${PKG}*_test.go 1>/dev/null 2>&1; then \
		echo "$(BLUE)Running Go SDK integration tests matching: $${PKG}$(NC)"; \
		cd sdk/go && go test -v -tags integration -timeout 5m ./test/integration/...; \
	else \
		echo "$(RED)Error: No Go SDK integration tests found for '$${PKG}'$(NC)"; \
		echo "$(YELLOW)Searched: sdk/go/test/integration/$${PKG}_test.go$(NC)"; \
		echo ""; \
		echo "$(YELLOW)Available Go SDK integration tests:$(NC)"; \
		ls sdk/go/test/integration/*_test.go 2>/dev/null | xargs -I{} basename {} _test.go | sed 's/_test.go//' | sort -u | head -10; \
		exit 1; \
	fi

# JavaScript SDK integration tests: sdk/javascript/test/integration/<pkg>.integration.test.js
integration-test-sdk-js-%: ## Run JavaScript SDK integration tests for a specific feature (e.g., make integration-test-sdk-js-scheduler)
	@PKG="$*"; \
	if [ -f "sdk/javascript/test/integration/$${PKG}.integration.test.js" ]; then \
		echo "$(BLUE)Running JavaScript SDK integration tests for: $${PKG}$(NC)"; \
		$(SDK_JS_INTEGRATION_RUN); \
	else \
		echo "$(RED)Error: No JavaScript SDK integration tests found for '$${PKG}'$(NC)"; \
		echo "$(YELLOW)Searched: sdk/javascript/test/integration/$${PKG}.integration.test.js$(NC)"; \
		echo ""; \
		echo "$(YELLOW)Available JavaScript SDK integration tests:$(NC)"; \
		ls sdk/javascript/test/integration/*.integration.test.js 2>/dev/null | xargs -I{} basename {} .integration.test.js | head -10; \
		exit 1; \
	fi

# All Go SDK integration tests
.PHONY: integration-test-sdk-go
integration-test-sdk-go: ## Run ALL Go SDK integration tests
	@echo "$(BLUE)Running all Go SDK integration tests...$(NC)"
	@$(MAKE) --no-print-directory stage-gomodauth
	@trap '$(GOMODAUTH_CLEAR)' EXIT; \
	cd sdk/go && go test -v -tags integration -timeout 10m ./test/integration/...
	@echo "$(GREEN)✓ Go SDK integration tests passed$(NC)"

# All JavaScript SDK integration tests. The suites run in a Node container
# against a standalone QuicBaaS server in Docker (never on the host);
# JS_TEST_PATTERN narrows the jest path pattern. SDK_JS_INTEGRATION_RUN is
# shared by both targets so a recursive make never sees QUICBAAS_IMAGE as
# supplied by the environment and skips the image build.
JS_TEST_PATTERN ?= integration
COMPOSE_PROJECT_SDK_JS := $(COMPOSE_PROJECT)-sdkjs
define SDK_JS_INTEGRATION_RUN
COMPOSE_FILE="sdk/javascript/test/integration/docker-compose.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_SDK_JS)"; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans >/dev/null 2>&1 || true' EXIT; \
	if [ "$(origin QUICBAAS_IMAGE)" = "command line" ] || [ "$(origin QUICBAAS_IMAGE)" = "environment" ] || [ "$(origin QUICBAAS_IMAGE)" = "environment override" ]; then \
		echo "$(YELLOW)Using supplied QUICBAAS_IMAGE=$$QUICBAAS_IMAGE$(NC)"; \
	else \
		$(MAKE) --no-print-directory image-build || exit 1; \
	fi; \
	JS_TEST_PATTERN="$(JS_TEST_PATTERN)" $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE \
		run --rm -T js-integration-test
endef

integration-test-sdk-js-%: JS_TEST_PATTERN = integration/$*

.PHONY: integration-test-sdk-js
integration-test-sdk-js: ## Run ALL JavaScript SDK integration tests in Docker
	@echo "$(BLUE)Running JavaScript SDK integration tests ($(JS_TEST_PATTERN)) in Docker...$(NC)"
	@$(SDK_JS_INTEGRATION_RUN)
	@echo "$(GREEN)✓ JavaScript SDK integration tests passed$(NC)"

# All SDK integration tests
.PHONY: integration-test-sdk
integration-test-sdk: integration-test-sdk-go integration-test-sdk-js ## Run ALL SDK integration tests (Go + JavaScript)

# ==============================================================================
# Phase 9: Session Events, GUI, and Signal Bridge Integration Tests
# ==============================================================================

.PHONY: integration-test-session-attach
# The live forge suite. Named per the integration-test-$PACKAGE convention so it
# is discoverable rather than reachable only by remembering a `go test -tags`
# incantation.
#
# It is NOT part of the blanket `integration-test` aggregate, deliberately: it
# needs credentials for a live Gitea, and a gate that silently requires secrets
# fails for everyone who does not have them, which teaches people to ignore it.
# Wiring it into a gate is an infrastructure decision about where those
# credentials live, not a Makefile one.
#
# The convention's "mock external API calls to 3rd party endpoints" does not
# apply here: Gitea is our own internal service, and the entire purpose of this
# suite is the server semantics a mock cannot know. Three real bugs were found
# exactly this way -- snake_case merge fields, drafts having no API field, and
# webhook event expansion -- each of which a mock reproduced happily.
.PHONY: integration-test-forge-gitea
integration-test-forge-gitea: ## Run the live Gitea forge suite (needs FORGE_ITEST_* env)
	@echo "$(BLUE)Running live Gitea forge integration tests...$(NC)"
	@echo "$(YELLOW)Requires FORGE_ITEST_BASE_URL, _TOKEN, _OWNER, _REPO against a SCRATCH repo$(NC)"
	$(GOTEST) -tags integration -count=1 -v -timeout=10m -run 'TestLive_' ./pkg/sdlc/
	@echo "$(GREEN)✓ Live Gitea forge tests passed$(NC)"

.PHONY: integration-test-forge-github
integration-test-forge-github: ## Run the live GitHub forge suite (needs GITHUB_ITEST_* env)
	@echo "$(BLUE)Running live GitHub forge integration tests...$(NC)"
	@echo "$(YELLOW)Requires GITHUB_ITEST_TOKEN, _OWNER, _REPO, _REVIEWER_TOKEN against a SCRATCH repo$(NC)"
	$(GOTEST) -tags integration -count=1 -v -timeout=15m -run 'TestLiveGitHub_' ./pkg/sdlc/
	@echo "$(GREEN)✓ Live GitHub forge tests passed$(NC)"

# The merge-result snapshot suite. It measures what the tree a verification
# judges actually HOLDS, which needs real git against a real working tree:
# `git add --all` into an index that starts empty silently drops every file
# the repository tracks despite an ignore rule, and a double that records the
# argument vector sees an identical command either way (go-quicbaas#982). The
# command plumbing stays in the unit tier, where the fakes hold it.
#
# It is tagged `integration` because of what it TOUCHES, not what it costs: it
# spawns git and writes a working tree, which the unit tier forbids, and it
# finishes in under a second. That is also why it runs IN A CONTAINER and
# never on the invoking host: "never run on the host OS" is about what a suite
# touches, not about how long it takes (AGENTS.md, Integration & Functional
# Testing; ../handbook/software/conventions/integration-testing.md section 4),
# and a suite spawning git against a working tree is outside the host either
# way.
#
# THE CONTAINER IS DISPOSABLE AND HAS NOTHING TO REACH. Like the live forge
# suite this is not part of the blanket `integration-test` aggregate, which
# brings up a Docker stack this suite has no use for: there is no server, no
# credential and no network (`--network none`), everything the tests write is
# under the container's own temp dir, and `--rm` takes that whole tree away
# afterwards.
#
# CI runs the same tests on every pull request in the
# `unit-pass-integration-tagged` leg of ci.yml's unit-pass job, inside the
# toolchain image; no workflow calls this target. `make test` does not compile
# the `integration` tag and `make vet-integration` only typechecks it, so that
# leg is the only gating run of what a snapshot CONTAINS.
#
# THE SOURCE IS BAKED INTO THE IMAGE AND NOTHING IS BIND-MOUNTED, which is
# what lets CI run this exact target rather than a second copy of it in a
# workflow file (devops.md §4). A bind mount cannot work on a Gitea runner:
# act_runner talks to the HOST's docker daemon over its socket, so
# `docker run -v $PWD:/workspace` asks that daemon to resolve a path that
# exists only inside the job container, and it dies with `error while creating
# mount source path` -- runner-log-proven, and why release.yml's build step
# uses `docker cp` and test/integration/Dockerfile bakes the CLI in rather
# than mounting it. A build context is streamed to the daemon over the API
# instead, so it resolves wherever the two filesystems actually live. That
# also settles the module cache: it is warmed at image build, where the
# BuildKit gomodauth secret can reach the private first-party modules, so the
# run itself needs neither a credential nor a network.
#
# This is a `docker build` rather than a `docker exec` into the devcontainer
# for the same reason: the devcontainer's own `go mod download` is
# best-effort and credential-free, so the first-party modules are not in it,
# and reaching the checkout from it means the bind mount above. The suite
# needs git and nothing else at run time, so the image builds the test binary
# in a golang-alpine stage and ships it on a bare alpine with git -- the
# toolchain, the module cache and the source stay behind in the build stage.
# See test/integration/Dockerfile.merge-result.
.PHONY: integration-test-merge-result
integration-test-merge-result: ## Run the merge-result snapshot suite in a container (real git, no services)
	@echo "$(BLUE)Running merge-result snapshot integration tests in a container...$(NC)"
	@if ! command -v $(DOCKER) > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker is not installed$(NC)"; \
		echo "$(YELLOW)Install Docker: https://docs.docker.com/get-docker/$(NC)"; \
		exit 1; \
	fi
	@$(MAKE) --no-print-directory stage-gomodauth
	@# THE IMAGE IS NEVER TAGGED. It is identified only by the id the build
	@# writes to --iidfile. A fixed tag is forbidden outright
	@# (integration-testing.md section 7, "no fixed image tags shared between
	@# runs"), for a reason this target hits head-on: two runs on one host are
	@# routine, and under a `:latest` the second run's build moves the tag
	@# between the first run's build and its `docker run` -- so that run tests
	@# another commit's binary and reports the result under this commit. A
	@# per-run tag would fix that, but it would also be an image identity this
	@# repository creates and cannot write literally, which
	@# scripts/internal/dockerinv rejects and `make verify-clean-docker` fails
	@# on -- rightly, since an image nobody can name cannot be cleaned up by
	@# name. An id names exactly one image forever, so the scan, the run and
	@# the removal below are provably the same image, and the EXIT trap takes
	@# it away on every path out of this recipe.
	@#
	@# The id is normalised through the daemon before it is used, so the rest
	@# of the recipe carries the canonical `sha256:...` form whatever shape the
	@# BuildKit release wrote, and a build that somehow produced no usable
	@# image fails here rather than inside Trivy.
	@#
	@# NOTHING IS RUN FROM THE IMAGE BEFORE IT IS SCANNED: devops.md section 8
	@# gates `trivy image` on every image this repository builds, CI images
	@# included, and `trivy-image-merge-result` is that gate for this one.
	@#
	@# `docker build` under BuildKit rather than `docker buildx build`: the
	@# secret mount needs BuildKit either way, and this form needs no buildx
	@# plugin and no builder instance. It also cannot hit the trap where a
	@# container-driver builder leaves the image in its own cache instead of
	@# the daemon, which would make the `docker run` below fail on an image
	@# that had just built successfully.
	@#
	@# One logical line, because the EXIT trap has to outlive the build: make
	@# runs every recipe line in a shell of its own.
	@#
	@# `--pull --no-cache`: the image's
	@# `apk upgrade` RUN line never changes, so a cached layer freezes the
	@# packages of the day it was built and the Trivy gate below fails on
	@# advisories Alpine has already fixed (#1501, CVE-2026-77214 in libexpat).
	@set -eu; \
	IIDFILE=$$(mktemp "$${TMPDIR:-/tmp}/quicbaas-merge-result-iid.XXXXXX"); \
	IMAGE=""; \
	cleanup() { \
		ref="$$IMAGE"; \
		[ -n "$$ref" ] || ref=$$(cat "$$IIDFILE" 2>/dev/null || true); \
		[ -z "$$ref" ] || $(DOCKER) image rm -f "$$ref" >/dev/null 2>&1 || true; \
		rm -f "$$IIDFILE"; \
	}; \
	trap cleanup EXIT; \
	DOCKER_BUILDKIT=1 $(DOCKER) build --pull --no-cache \
		--secret id=gomodauth,src=$(GOMODAUTH_ENV) \
		-f test/integration/Dockerfile.merge-result \
		--iidfile "$$IIDFILE" .; \
	IID=$$(cat "$$IIDFILE"); \
	if [ -z "$$IID" ]; then \
		echo "$(RED)The build wrote no image id to $$IIDFILE$(NC)"; \
		exit 1; \
	fi; \
	IMAGE=$$($(DOCKER) image inspect --format '{{.Id}}' "$$IID"); \
	echo "$(BLUE)Built the merge-result test image $$IMAGE$(NC)"; \
	$(MAKE) --no-print-directory trivy-image-merge-result MERGE_RESULT_IMAGE_ID="$$IMAGE"; \
	$(DOCKER) run --rm --network none "$$IMAGE"
	@echo "$(GREEN)✓ Merge-result snapshot tests passed$(NC)"

integration-test-session-attach: build-daemon ## Run session attach integration tests (wire-level SSE smoke against live daemon)
	@echo "$(BLUE)Running session attach integration tests...$(NC)"
	@$(MAKE) stop-local >/dev/null 2>&1 || true
	@rm -rf /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data && mkdir -p /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data
	@rm -f /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest.sock
	@nohup ./bin/quicbaasd start --http-port 18080 --grpc-port 0 \
		--unix-socket /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest.sock \
		--data-dir /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data --log-level warn \
		>/tmp/quicbaas-$(RUN_ID_SLUG)-quicbaasd-itest.log 2>&1 & \
	echo $$! > /tmp/quicbaas-$(RUN_ID_SLUG)-quicbaasd-itest.pid
	@echo "$(YELLOW)Waiting for daemon readiness (up to 75s cold boot)...$(NC)"
	@for i in $$(seq 1 75); do \
		if curl -sk -o /dev/null -w "%{http_code}" https://localhost:18080/api/v1/health/ready 2>/dev/null | grep -q 200; then \
			echo "$(GREEN)daemon ready$(NC)"; break; \
		fi; sleep 1; \
	done
	@QUICBAAS_URL=https://localhost:18080 $(GOTEST) -v -tags integration -timeout=2m ./test/integration/session_attach/...; \
		TEST_RESULT=$$?; \
		kill -9 $$(cat /tmp/quicbaas-$(RUN_ID_SLUG)-quicbaasd-itest.pid 2>/dev/null) 2>/dev/null || true; \
		$(MAKE) stop-local >/dev/null 2>&1 || true; \
		exit $$TEST_RESULT

.PHONY: integration-test-multiprotocol
integration-test-multiprotocol: build-daemon build-cli ## Run multiprotocol integration tests (the package starts its own daemon: REST, gRPC, QUIC, MCP, Unix)
	@echo "$(BLUE)Running multiprotocol integration tests...$(NC)"
	$(GOTEST) -v -tags integration -timeout=15m ./test/integration/multiprotocol/...

.PHONY: integration-test-ociregistry
integration-test-ociregistry: build-daemon build-cli ## Run the OCI registry E2E (CLI image push/pull/referrers over REST, gRPC, QUIC and Unix; 401/403 gates)
	@echo "$(BLUE)Running OCI registry integration tests...$(NC)"
	$(GOTEST) -v -tags integration -timeout=15m -run 'TestOCIRegistry' ./test/integration/multiprotocol/...

.PHONY: integration-test-signalbridge
integration-test-signalbridge: ## Run Signal Bridge integration tests (docker-compose: go-signal + quicbaasd + signalbridge)
	@echo "$(BLUE)Running Signal Bridge integration tests...$(NC)"
	@if [ -d "test/integration/signalbridge" ]; then \
		if ! command -v docker-compose > /dev/null 2>&1 && ! docker compose version > /dev/null 2>&1; then \
			echo "$(RED)Error: docker-compose not found. Install Docker Compose.$(NC)"; \
			exit 1; \
		fi; \
		SIGNALBRIDGE_DIR="$$(pwd)/test/integration/signalbridge"; \
		trap 'cd "$$SIGNALBRIDGE_DIR" && $(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_SIGNALBRIDGE) down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
		echo "$(YELLOW)Starting Signal Bridge stack...$(NC)"; \
		cd "$$SIGNALBRIDGE_DIR" && \
		$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_SIGNALBRIDGE) up -d; \
		echo "$(YELLOW)Waiting for services to be healthy (max 30s)...$(NC)"; \
		WAIT_COUNT=0; \
		while [ $$WAIT_COUNT -lt 30 ]; do \
			if $(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_SIGNALBRIDGE) ps 2>/dev/null | grep -q "healthy"; then \
				break; \
			fi; \
			echo "  Waiting..."; \
			sleep 1; \
			WAIT_COUNT=$$((WAIT_COUNT + 1)); \
		done; \
		echo "$(YELLOW)Running smoke test...$(NC)"; \
		go test -v -tags integration -timeout=5m ./...; \
		TEST_RESULT=$$?; \
		echo "$(YELLOW)Cleaning up Signal Bridge stack...$(NC)"; \
		$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_SIGNALBRIDGE) down --volumes --remove-orphans --rmi local; \
		exit $$TEST_RESULT; \
	else \
		echo "$(YELLOW)test/integration/signalbridge/ not found - skipping$(NC)"; \
	fi

# ==============================================================================
# Phase F: Standalone + Cluster + Seal/Hardware integration test targets
# ==============================================================================

.PHONY: integration-test-cluster
integration-test-cluster: ## Phase F: Run 3+1-node Raft cluster integration tests in Docker (requires docker-compose.cluster.yml)
	@echo "$(BLUE)Running Phase F cluster integration tests (3+1-node qrdb Raft cluster with at-rest encryption)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@COMPOSE_FILE="test/integration/docker-compose.cluster.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_CLUSTER)"; \
	export QUICBAAS_CLUSTER_IMAGE="quicbaas-cluster-node:$(VERSION)-$(RUN_ID_SLUG)"; export QUICBAAS_VERSION="$(VERSION)"; export GIT_COMMIT="$(GIT_COMMIT)"; \
	CLUSTER_DIR="test/integration"; \
	echo "$(YELLOW)Cleaning up any previous cluster-test containers and bind-mount data dirs...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi all 2>/dev/null || true; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi all >/dev/null 2>&1 || true' EXIT; \
	ABS_CLUSTER_DIR="$$PWD/$$CLUSTER_DIR"; \
	if [ -d "$$ABS_CLUSTER_DIR/cluster-data" ]; then \
		docker run --rm -v "$$ABS_CLUSTER_DIR/cluster-data:/cleanup" alpine sh -c "rm -rf /cleanup/*" 2>/dev/null || true; \
	fi; \
	rm -rf $$CLUSTER_DIR/cluster-data $$CLUSTER_DIR/cluster-logs 2>/dev/null || true; \
	echo "$(YELLOW)Pre-creating host bind-mount data and log dirs (wide perms so container can write and host can read)...$(NC)"; \
	for N in node1 node2 node3 node4; do \
		mkdir -p $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
		chmod 0777 $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
	done; \
	echo "$(YELLOW)Building cluster-test image...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	echo "$(YELLOW)Generating the cluster's fixture certificates...$(NC)"; \
	$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs || exit 1; \
	export QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_PIV_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt"; \
	export QUICBAAS_TEST_PIV_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key"; \
	export QUICBAAS_TEST_PIV_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_CERTS_DIR="$$ABS_CLUSTER_DIR/cluster-certs"; \
	echo "$(YELLOW)Starting 3-node quicbaas cluster (nodes 1-3, bootstrap group)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d quicbaas-node1 quicbaas-node2 quicbaas-node3; \
	NODE1_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node1 8080); \
	NODE2_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node2 8080); \
	NODE3_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node3 8080); \
	NODE1_HTTP_PORT=$${NODE1_HTTP##*:}; \
	NODE2_HTTP_PORT=$${NODE2_HTTP##*:}; \
	NODE3_HTTP_PORT=$${NODE3_HTTP##*:}; \
	NODE1_GRPC=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node1 50051); \
	NODE2_GRPC=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node2 50051); \
	NODE3_GRPC=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node3 50051); \
	NODE1_GRPC_PORT=$${NODE1_GRPC##*:}; \
	NODE2_GRPC_PORT=$${NODE2_GRPC##*:}; \
	NODE3_GRPC_PORT=$${NODE3_GRPC##*:}; \
	if [ -z "$$NODE1_GRPC_PORT" ] || [ -z "$$NODE2_GRPC_PORT" ] || [ -z "$$NODE3_GRPC_PORT" ]; then \
		echo "$(RED)Error: a cluster node published no gRPC port$(NC)"; exit 1; \
	fi; \
	echo "$(YELLOW)Waiting for all 3 cluster nodes to become ready (up to 120s)...$(NC)"; \
	NODE_URLS="https://localhost:$$NODE1_HTTP_PORT https://localhost:$$NODE2_HTTP_PORT https://localhost:$$NODE3_HTTP_PORT"; \
	WAIT_STACK_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; export WAIT_STACK_CA; \
	WAIT_STACK_SEAL_PASSPHRASE=cluster-integration-test-passphrase; export WAIT_STACK_SEAL_PASSPHRASE; \
	export COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3"; \
	bash test/integration/wait_stack.sh unseal "cluster nodes 1-3" 120 $$NODE_URLS || exit 1; \
	bash test/integration/wait_stack.sh ready "cluster nodes 1-3" 120 $$NODE_URLS || exit 1; \
	echo "$(YELLOW)Granting host read access to node data dirs (test runner needs to walk SST files)...$(NC)"; \
	docker run --rm -v "$$PWD/$$CLUSTER_DIR/cluster-data:/data" alpine sh -c \
		"chmod -R a+rX /data 2>/dev/null; true" || true; \
	echo "$(YELLOW)Starting node4 (dynamic-membership joiner — will join via AddNode API)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d quicbaas-node4; \
	NODE4_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node4 8080); \
	NODE4_HTTP_PORT=$${NODE4_HTTP##*:}; \
	NODE4_GRPC=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node4 50051); \
	NODE4_GRPC_PORT=$${NODE4_GRPC##*:}; \
	if [ -z "$$NODE4_GRPC_PORT" ]; then \
		echo "$(RED)Error: node4 published no gRPC port$(NC)"; exit 1; \
	fi; \
	export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3 quicbaas-node4"; \
	bash test/integration/wait_stack.sh unseal node4 90 https://localhost:$$NODE4_HTTP_PORT || exit 1; \
	echo "$(YELLOW)Adding node4 to the Raft cluster via REST AddNode API (trying all nodes to find the leader)...$(NC)"; \
	NODE4_IDENTITY=spki:$$(openssl x509 -in $$CLUSTER_DIR/cluster-certs/node4.crt -noout -pubkey | openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1); \
	WAIT_STACK_ADMIN_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt"; \
	WAIT_STACK_ADMIN_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key"; \
	export NODE4_IDENTITY WAIT_STACK_ADMIN_CERT WAIT_STACK_ADMIN_KEY; \
	bash test/integration/wait_stack.sh add-node 45 $$NODE_URLS || exit 1; \
	echo "$(YELLOW)Waiting for node4 to become ready (up to 90s)...$(NC)"; \
	if ! bash test/integration/wait_stack.sh ready node4 90 https://localhost:$$NODE4_HTTP_PORT; then \
		exit 1; \
	fi; \
	echo "$(YELLOW)Granting host read access to all node data dirs (including node4, for at-rest test)...$(NC)"; \
	docker run --rm -v "$$ABS_CLUSTER_DIR/cluster-data:/data" alpine sh -c \
		"chmod -R a+rX /data 2>/dev/null; true" || true; \
	echo "$(YELLOW)Running cluster integration tests (including AtRest + DynamicMembership)...$(NC)"; \
	QUICBAAS_NODE1_URL="https://localhost:$$NODE1_HTTP_PORT" \
	QUICBAAS_NODE2_URL="https://localhost:$$NODE2_HTTP_PORT" \
	QUICBAAS_NODE3_URL="https://localhost:$$NODE3_HTTP_PORT" \
	QUICBAAS_NODE4_URL="https://localhost:$$NODE4_HTTP_PORT" \
	QUICBAAS_NODE1_GRPC="localhost:$$NODE1_GRPC_PORT" \
	QUICBAAS_NODE2_GRPC="localhost:$$NODE2_GRPC_PORT" \
	QUICBAAS_NODE3_GRPC="localhost:$$NODE3_GRPC_PORT" \
	QUICBAAS_NODE4_GRPC="localhost:$$NODE4_GRPC_PORT" \
	QUICBAAS_NODE1_DATADIR="$$PWD/$$CLUSTER_DIR/cluster-data/node1" \
	QUICBAAS_NODE2_DATADIR="$$PWD/$$CLUSTER_DIR/cluster-data/node2" \
	QUICBAAS_NODE3_DATADIR="$$PWD/$$CLUSTER_DIR/cluster-data/node3" \
	QUICBAAS_NODE4_DATADIR="$$PWD/$$CLUSTER_DIR/cluster-data/node4" \
	QUICBAAS_CLUSTER_CONTAINERS="$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE ps -q quicbaas-node1 quicbaas-node2 quicbaas-node3 quicbaas-node4 | tr '\n' ' ')" \
	QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt" \
	QUICBAAS_TEST_PIV_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt" \
	QUICBAAS_TEST_PIV_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key" \
	QUICBAAS_TEST_PIV_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt" \
	QUICBAAS_TEST_SEAL_PASSPHRASE="$$WAIT_STACK_SEAL_PASSPHRASE" \
	$(GOTEST) -v -tags integration -timeout 900s ./test/integration/cluster/...; \
	RESULT=$$?; \
	echo "$(BLUE)Stopping cluster stack...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi all; \
	if [ -d "$$ABS_CLUSTER_DIR/cluster-data" ]; then \
		docker run --rm -v "$$ABS_CLUSTER_DIR/cluster-data:/cleanup" alpine sh -c "rm -rf /cleanup/*" 2>/dev/null || true; \
	fi; \
	rm -rf $$CLUSTER_DIR/cluster-data $$CLUSTER_DIR/cluster-logs 2>/dev/null || true; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Phase F cluster integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Phase F cluster integration tests FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

# The deployment row's 3-node proof: every node runs one go-quicbaas build
# (one image, built once, VERSION and the commit compiled in), the nodes form
# a cluster and serve a replicated write, and the survivors take over after
# the leader is stopped. The formation test records the leader; this target
# (not the test runner, which never gets the Docker socket) stops that node's
# container. The tests carry the deployment_proof build tag, so only this
# target compiles them.
.PHONY: integration-test-cluster-failover
integration-test-cluster-failover: ## Prove one build, formation, smoke and leader failover on the 3-node cluster (Docker)
	@echo "$(BLUE)Running deployment proof (one build, 3-node formation, smoke, leader failover)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@COMPOSE_FILE="test/integration/docker-compose.cluster.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_CLUSTER)"; \
	export QUICBAAS_CLUSTER_IMAGE="quicbaas-cluster-node:$(VERSION)-$(RUN_ID_SLUG)"; export QUICBAAS_VERSION="$(VERSION)"; export GIT_COMMIT="$(GIT_COMMIT)"; \
	CLUSTER_DIR="test/integration"; \
	ABS_CLUSTER_DIR="$$PWD/$$CLUSTER_DIR"; \
	STATE_FILE="$$ABS_CLUSTER_DIR/cluster-logs/deployment-proof.env"; \
	cleanup() { \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi all >/dev/null 2>&1 || true; \
		if [ -d "$$ABS_CLUSTER_DIR/cluster-data" ]; then \
			docker run --rm -v "$$ABS_CLUSTER_DIR/cluster-data:/cleanup" alpine sh -c "rm -rf /cleanup/*" 2>/dev/null || true; \
		fi; \
		rm -rf $$CLUSTER_DIR/cluster-data $$CLUSTER_DIR/cluster-logs 2>/dev/null || true; \
	}; \
	echo "$(YELLOW)Cleaning up any previous cluster-test containers and bind-mount data dirs...$(NC)"; \
	cleanup; \
	trap cleanup EXIT; \
	node_logs() { \
		echo "$(RED)The containers and the last 200 log lines of each node, before the cleanup removes them:$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE ps -a 2>&1 || true; \
		for N in quicbaas-node1 quicbaas-node2 quicbaas-node3; do \
			echo "$(YELLOW)--- $$N$(NC)"; \
			$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE logs --no-color --tail=200 $$N 2>&1 || true; \
		done; \
	}; \
	for N in node1 node2 node3; do \
		mkdir -p $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
		chmod 0777 $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
	done; \
	echo "$(YELLOW)Building cluster node image $$QUICBAAS_CLUSTER_IMAGE once (version $$QUICBAAS_VERSION, commit $$GIT_COMMIT)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	echo "$(YELLOW)Generating the cluster's fixture certificates...$(NC)"; \
	$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs || exit 1; \
	echo "$(YELLOW)Starting 3-node quicbaas cluster on that one image...$(NC)"; \
	trap 'RC=$$?; [ $$RC -eq 0 ] || node_logs; cleanup; exit $$RC' EXIT; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d quicbaas-node1 quicbaas-node2 quicbaas-node3 || exit 1; \
	NODE1_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node1 8080); \
	NODE2_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node2 8080); \
	NODE3_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node3 8080); \
	export QUICBAAS_NODE1_URL="https://localhost:$${NODE1_HTTP##*:}"; \
	export QUICBAAS_NODE2_URL="https://localhost:$${NODE2_HTTP##*:}"; \
	export QUICBAAS_NODE3_URL="https://localhost:$${NODE3_HTTP##*:}"; \
	export QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_PIV_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt"; \
	export QUICBAAS_TEST_PIV_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key"; \
	export QUICBAAS_TEST_PIV_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_CERTS_DIR="$$ABS_CLUSTER_DIR/cluster-certs"; \
	export QUICBAAS_DEPLOYMENT_PROOF_STATE="$$STATE_FILE"; \
	export WAIT_STACK_SEAL_PASSPHRASE=cluster-integration-test-passphrase QUICBAAS_TEST_SEAL_PASSPHRASE=cluster-integration-test-passphrase; \
	export COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3"; \
	bash test/integration/wait_stack.sh unseal "cluster nodes 1-3" 120 $$QUICBAAS_NODE1_URL $$QUICBAAS_NODE2_URL $$QUICBAAS_NODE3_URL || exit 1; \
	export QUICBAAS_EXPECTED_VERSION="$(VERSION)"; \
	export QUICBAAS_EXPECTED_COMMIT="$(GIT_COMMIT)"; \
	echo "$(YELLOW)One build, formation and smoke on all three nodes...$(NC)"; \
	$(GOTEST) -v -tags 'integration deployment_proof' -timeout 300s -run '^TestDeploymentProof_OneBuildFormsAndServes$$' ./test/integration/cluster/ || exit $$?; \
	DEPLOYMENT_PROOF_LEADER_NODE_ID=$$(sed -n 's/^DEPLOYMENT_PROOF_LEADER_NODE_ID=//p' "$$STATE_FILE"); \
	case "$$DEPLOYMENT_PROOF_LEADER_NODE_ID" in 1|2|3) ;; *) echo "$(RED)Error: $$STATE_FILE records leader node '$$DEPLOYMENT_PROOF_LEADER_NODE_ID', not 1, 2 or 3$(NC)"; exit 1;; esac; \
	echo "$(YELLOW)Stopping platform-shard leader quicbaas-node$$DEPLOYMENT_PROOF_LEADER_NODE_ID...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE stop quicbaas-node$$DEPLOYMENT_PROOF_LEADER_NODE_ID || exit 1; \
	echo "$(YELLOW)After leader stop: the survivors elect a leader, keep the data and accept writes...$(NC)"; \
	$(GOTEST) -v -tags 'integration deployment_proof' -timeout 300s -run '^TestDeploymentProof_AfterLeaderStop$$' ./test/integration/cluster/; \
	RESULT=$$?; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Deployment proof PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Deployment proof FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: integration-test-cluster-membership
integration-test-cluster-membership: ## Phase F: Run dynamic-membership integration test only (requires QUICBAAS_NODE4_URL)
	@echo "$(BLUE)Running Phase F dynamic-membership integration test...$(NC)"
	@$(GOTEST) -v -tags integration -timeout 180s -run TestQRDBCluster_DynamicMembership \
		./test/integration/cluster/...

# #105 item 2: a cluster-wide scheduler job fires once per tick on a 3-node
# cluster, and still once per tick after the platform-shard leader is stopped.
# The steady-state test records the leader; this target (not the test runner,
# which never gets the Docker socket) stops that node's container. The tests
# carry the scheduler_proof build tag, so only this target compiles them.
.PHONY: integration-test-cluster-scheduler
integration-test-cluster-scheduler: ## #105: Prove leader-gated scheduler firing on a 3-node cluster, before and after stopping the leader (Docker)
	@echo "$(BLUE)Running scheduler leader-firing proof (3-node Raft cluster, leader stop)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@COMPOSE_FILE="test/integration/docker-compose.cluster.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_CLUSTER)"; \
	export QUICBAAS_CLUSTER_IMAGE="quicbaas-cluster-node:$(VERSION)-$(RUN_ID_SLUG)"; export QUICBAAS_VERSION="$(VERSION)"; export GIT_COMMIT="$(GIT_COMMIT)"; \
	CLUSTER_DIR="test/integration"; \
	ABS_CLUSTER_DIR="$$PWD/$$CLUSTER_DIR"; \
	STATE_FILE="$$ABS_CLUSTER_DIR/cluster-logs/scheduler-proof.env"; \
	cleanup() { \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi all >/dev/null 2>&1 || true; \
		if [ -d "$$ABS_CLUSTER_DIR/cluster-data" ]; then \
			docker run --rm -v "$$ABS_CLUSTER_DIR/cluster-data:/cleanup" alpine sh -c "rm -rf /cleanup/*" 2>/dev/null || true; \
		fi; \
		rm -rf $$CLUSTER_DIR/cluster-data $$CLUSTER_DIR/cluster-logs 2>/dev/null || true; \
	}; \
	echo "$(YELLOW)Cleaning up any previous cluster-test containers and bind-mount data dirs...$(NC)"; \
	cleanup; \
	trap cleanup EXIT; \
	for N in node1 node2 node3; do \
		mkdir -p $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
		chmod 0777 $$CLUSTER_DIR/cluster-data/$$N $$CLUSTER_DIR/cluster-logs/$$N; \
	done; \
	echo "$(YELLOW)Building cluster-test image...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	echo "$(YELLOW)Generating the cluster's fixture certificates...$(NC)"; \
	$(GOCMD) run ./test/integration/certfixture/cmd test/integration/cluster-certs || exit 1; \
	echo "$(YELLOW)Starting 3-node quicbaas cluster...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d quicbaas-node1 quicbaas-node2 quicbaas-node3 || exit 1; \
	NODE1_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node1 8080); \
	NODE2_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node2 8080); \
	NODE3_HTTP=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas-node3 8080); \
	export QUICBAAS_NODE1_URL="https://localhost:$${NODE1_HTTP##*:}"; \
	export QUICBAAS_NODE2_URL="https://localhost:$${NODE2_HTTP##*:}"; \
	export QUICBAAS_NODE3_URL="https://localhost:$${NODE3_HTTP##*:}"; \
	export QUICBAAS_INTEGRATION_CA_FILE="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_PIV_CERT="$$ABS_CLUSTER_DIR/cluster-certs/admin.crt"; \
	export QUICBAAS_TEST_PIV_KEY="$$ABS_CLUSTER_DIR/cluster-certs/admin.key"; \
	export QUICBAAS_TEST_PIV_CA="$$ABS_CLUSTER_DIR/cluster-certs/ca.crt"; \
	export QUICBAAS_TEST_CERTS_DIR="$$ABS_CLUSTER_DIR/cluster-certs"; \
	export QUICBAAS_SCHEDULER_PROOF_STATE="$$STATE_FILE"; \
	export WAIT_STACK_SEAL_PASSPHRASE=cluster-integration-test-passphrase QUICBAAS_TEST_SEAL_PASSPHRASE=cluster-integration-test-passphrase; \
	export COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	export WAIT_STACK_DIAGNOSE="quicbaas-node1 quicbaas-node2 quicbaas-node3"; \
	bash test/integration/wait_stack.sh unseal "cluster nodes 1-3" 120 $$QUICBAAS_NODE1_URL $$QUICBAAS_NODE2_URL $$QUICBAAS_NODE3_URL || exit 1; \
	echo "$(YELLOW)Control: a job pinned to one follower runs only there...$(NC)"; \
	$(GOTEST) -v -tags 'integration scheduler_proof' -timeout 300s -run '^TestSchedulerLeaderFiring_NodeAffinity$$' ./test/integration/cluster/ || exit $$?; \
	echo "$(YELLOW)Steady state: one run per firing, identical history on every node...$(NC)"; \
	$(GOTEST) -v -tags 'integration scheduler_proof' -timeout 300s -run '^TestSchedulerLeaderFiring_SteadyState$$' ./test/integration/cluster/ || exit $$?; \
	. "$$STATE_FILE"; \
	echo "$(YELLOW)Stopping platform-shard leader quicbaas-node$$SCHEDULER_PROOF_LEADER_NODE_ID...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE stop quicbaas-node$$SCHEDULER_PROOF_LEADER_NODE_ID || exit 1; \
	echo "$(YELLOW)After leader stop: the survivors resume, no firing runs twice...$(NC)"; \
	$(GOTEST) -v -tags 'integration scheduler_proof' -timeout 300s -run '^TestSchedulerLeaderFiring_AfterLeaderStop$$' ./test/integration/cluster/; \
	RESULT=$$?; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Scheduler leader-firing proof PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Scheduler leader-firing proof FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: integration-test-seal
integration-test-seal: ## Run cloud-backed barrier seal integration tests (awskms+vault emulators) in Docker
	@echo "$(BLUE)Running cloud-seal integration tests (awskms + vault)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@$(MAKE) --no-print-directory stage-gomodauth
	@COMPOSE_FILE="test/integration/docker-compose.seal.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_SEAL)"; \
	trap '$(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(YELLOW)Cleaning up any previous seal-test containers...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local 2>/dev/null || true; \
	trap '$(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(YELLOW)Building seal-test image (quicbaasd + quicbaas built with -tags 'awskms vault')...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build seal-test 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	$(GOMODAUTH_CLEAR); \
	echo "$(YELLOW)Starting emulators (floci KMS + vault dev server)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d floci vault; \
	echo "$(YELLOW)Running seal integration tests...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T seal-test; \
	RESULT=$$?; \
	echo "$(BLUE)Stopping seal-test stack...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Cloud-seal integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Cloud-seal integration tests FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: integration-test-tenantbarrier
integration-test-tenantbarrier: ## Run per-tenant barrier integration tests against the seal-ENABLED single-node harness in Docker
	@echo "$(BLUE)Running per-tenant barrier integration tests (seal-enabled harness)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@$(MAKE) --no-print-directory stage-gomodauth
	@COMPOSE_FILE="test/integration/docker-compose.seal.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_TENANTBARRIER)"; \
	trap '$(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(YELLOW)Issuing integration mTLS/PIV fixtures through the QuicBaaS CA...$(NC)"; \
	$(GOCMD) run ./test/integration/certfixture/cmd test/integration/certs; \
	echo "$(YELLOW)Cleaning up any previous tenantbarrier containers...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local 2>/dev/null || true; \
	trap '$(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(YELLOW)Building tenantbarrier images (seal-enabled quicbaasd node + test runner)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build tenantbarrier-node tenantbarrier-test 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	$(GOMODAUTH_CLEAR); \
	echo "$(YELLOW)Starting seal-enabled node (starts sealed; the runner unseals it over the API)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d tenantbarrier-node; \
	echo "$(YELLOW)Running per-tenant barrier integration tests...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T tenantbarrier-test; \
	RESULT=$$?; \
	if [ $$RESULT -ne 0 ]; then \
		echo "$(YELLOW)tenantbarrier stack state:$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE ps -a || true; \
		echo "$(YELLOW)Last 60 log lines of tenantbarrier-node:$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE logs --no-color --tail 60 tenantbarrier-node || true; \
	fi; \
	echo "$(BLUE)Stopping tenantbarrier stack...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Per-tenant barrier integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Per-tenant barrier integration tests FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: integration-test-seal-hardware
integration-test-seal-hardware: ## Run hardware-backed barrier seal integration tests (swtpm + SoftHSM2) in Docker
	@echo "$(BLUE)Running hardware-seal integration tests (tpm2/swtpm + pkcs11/SoftHSM2)...$(NC)"
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		exit 1; \
	fi
	@COMPOSE_FILE="test/integration/docker-compose.seal-hardware.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_SEAL_HW)"; \
	CLOUD_COMPOSE="test/integration/docker-compose.seal.yml"; \
	echo "$(YELLOW)Checking for concurrent cloud-seal stack...$(NC)"; \
	while $(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_SEAL) -f $$CLOUD_COMPOSE ps --services --filter status=running 2>/dev/null | grep -q .; do \
		echo "$(YELLOW)  cloud-seal stack is still running; waiting 60s before building hardware stack...$(NC)"; \
		sleep 60; \
	done; \
	echo "$(YELLOW)Cleaning up any previous hardware-seal-test containers...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local 2>/dev/null || true; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(YELLOW)Building hardware-seal-test image (quicbaasd + quicbaas built with -tags 'tpm2 pkcs11', CGO_ENABLED=1)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build seal-hw-test 2>&1 | while IFS= read -r line; do echo "  $$line"; done; \
	echo "$(YELLOW)Starting hardware emulators (swtpm1)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d swtpm1; \
	echo "$(YELLOW)Running hardware-seal integration tests...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T seal-hw-test; \
	RESULT=$$?; \
	echo "$(BLUE)Stopping hardware-seal-test stack...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Hardware-seal integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Hardware-seal integration tests FAILED (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: build-desktop
# The `build-desktop*` targets are compatibility aliases for `build-cli`.
# The client binary ALWAYS has the desktop GUI embedded — this matches
# the go-qrdb (`make build-client`) and go-xkms (`make build-xkey`)
# conventions. No WITH_GUI flag: the client is one artifact with
# runtime dispatch between GUI and CLI modes based on args + display.

.PHONY: build-desktop
build-desktop: build-cli ## Alias for build-cli (client is always built with embedded GUI)

.PHONY: build-desktop-linux
build-desktop-linux: build-cli ## Alias for build-cli. We're already on Linux.

.PHONY: build-desktop-mac
build-desktop-mac: ## Cross-compile client for macOS — NOT YET WIRED
	@echo "$(YELLOW)build-desktop-mac: cross-compilation from Linux is not wired yet.$(NC)"
	@echo "$(YELLOW)Requirements: osxcross toolchain + macOS WebKit SDK.$(NC)"
	@echo "$(YELLOW)For now: check out the repo on a macOS host and run 'make build-cli'.$(NC)"
	@exit 1

.PHONY: build-desktop-windows
build-desktop-windows: ## Cross-compile client for Windows — NOT YET WIRED
	@echo "$(YELLOW)build-desktop-windows: cross-compilation from Linux is not wired yet.$(NC)"
	@echo "$(YELLOW)Requirements: mingw-w64 + Windows WebView2 runtime.$(NC)"
	@echo "$(YELLOW)For now: check out the repo on a Windows host and run 'make build-cli'.$(NC)"
	@exit 1

# Dynamic coverage targets - use: make coverage-<package>
# Examples: make coverage-xkms, make coverage-kms, make coverage-iam
# Nested packages use dashes: make coverage-api-grpc (maps to pkg/api/grpc)
# A failing go test fails the target before any report is written;
# scripts/package-targets-exit_test.sh holds every per-package target to that.
coverage-%: ## Generate coverage report for a specific package (e.g., make coverage-xkms)
	@$(call pkg_resolve,$(PKG_ROOTS)); \
	PROFILE='$(COVERAGE_DIR)/coverage-$(subst /,-,$*)'; \
	TAGS='$(pkg_tags)'; \
	echo "$(BLUE)Generating coverage for $${PKG_PATH}...$(NC)"; \
	mkdir -p $(COVERAGE_DIR); \
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -tags "$${TAGS}" -coverprofile=$${PROFILE}.out $${PKG_PATH} || exit $$?; \
	$(pkg_cover_report)

# Dynamic benchmark targets - use: make bench-<package>
# Examples: make bench-xkms, make bench-kms, make bench-storage
# Nested packages use dashes: make bench-api-grpc (maps to pkg/api/grpc)
bench-%: ## Run benchmarks for a specific package (e.g., make bench-xkms)
	@$(call pkg_resolve,$(PKG_ROOTS)); \
	TAGS='$(pkg_tags)'; \
	echo "$(BLUE)Running benchmarks for $${PKG_PATH}...$(NC)"; \
	$(GOTEST) -tags "$${TAGS}" -bench=. -benchmem -run=^$$ $${PKG_PATH}

.PHONY: list-packages
list-packages: ## List all packages with available test targets
	@echo "$(BLUE)Dynamic Package Test Targets$(NC)"
	@echo ""
	@echo "$(GREEN)Unit Tests (test-<pkg>):$(NC)"
	@echo "  Usage: make test-<package>"
	@echo "  Nested packages use dashes: make test-api-grpc (pkg/api/grpc)"
	@echo "  Go SDK packages: make test-sdk-go-transport-grpc (sdk/go/transport/grpc)"
	@echo "  Available packages in pkg/:"
	@for dir in pkg/*/; do \
		if [ -d "$$dir" ]; then \
			pkg=$$(basename "$$dir"); \
			echo "    make test-$$pkg"; \
		fi; \
	done | head -15
	@echo "    ... ($(shell ls -d pkg/*/ 2>/dev/null | wc -l) total packages)"
	@echo ""
	@echo "$(GREEN)Core Integration Tests (integration-test-<pkg>):$(NC)"
	@echo "  Usage: make integration-test-<package>"
	@echo "  Available packages in test/integration/:"
	@for dir in test/integration/*/; do \
		if [ -d "$$dir" ]; then \
			pkg=$$(basename "$$dir"); \
			echo "    make integration-test-$$pkg"; \
		fi; \
	done | head -15
	@echo "    ... ($(shell ls -d test/integration/*/ 2>/dev/null | wc -l) total packages)"
	@echo ""
	@echo "$(GREEN)Go SDK Integration Tests (integration-test-sdk-go-<pkg>):$(NC)"
	@echo "  Usage: make integration-test-sdk-go-<package>"
	@echo "  Available tests in sdk/go/test/integration/:"
	@for file in sdk/go/test/integration/*_test.go; do \
		if [ -f "$$file" ]; then \
			pkg=$$(basename "$$file" _test.go); \
			echo "    make integration-test-sdk-go-$$pkg"; \
		fi; \
	done 2>/dev/null | head -10
	@echo ""
	@echo "$(GREEN)JavaScript SDK Integration Tests (integration-test-sdk-js-<pkg>):$(NC)"
	@echo "  Usage: make integration-test-sdk-js-<package>"
	@echo "  Available tests in sdk/javascript/test/integration/:"
	@for file in sdk/javascript/test/integration/*.integration.test.js; do \
		if [ -f "$$file" ]; then \
			pkg=$$(basename "$$file" .integration.test.js); \
			echo "    make integration-test-sdk-js-$$pkg"; \
		fi; \
	done 2>/dev/null | head -10
	@echo ""
	@echo "$(GREEN)Run all SDK tests:$(NC)"
	@echo "    make integration-test-sdk        # All SDK tests (Go + JS)"
	@echo "    make integration-test-sdk-go     # All Go SDK tests"
	@echo "    make integration-test-sdk-js     # All JavaScript SDK tests"
	@echo ""
	@echo "$(GREEN)Coverage (coverage-<pkg>):$(NC)"
	@echo "  Usage: make coverage-<package>   (nested: make coverage-api-grpc)"
	@echo "  Go SDK packages: make coverage-sdk-go-transport-grpc (sdk/go/transport/grpc)"
	@echo ""
	@echo "$(GREEN)Benchmarks (bench-<pkg>):$(NC)"
	@echo "  Usage: make bench-<package>      (nested: make bench-api-grpc)"
	@echo "  Go SDK packages: make bench-sdk-go-transport-grpc (sdk/go/transport/grpc)"

# Legacy target - deprecated, use list-packages instead
.PHONY: list-integration-packages
list-integration-packages: ## (Deprecated) Use list-packages instead
	@for dir in test/integration/*/; do \
		if [ -d "$$dir" ] && [ "$$(basename $$dir)" != "helpers" ]; then \
			pkg=$$(basename "$$dir"); \
			echo "    make integration-test-$$pkg"; \
		fi; \
	done
	@echo ""
	@echo "$(GREEN)Coverage (coverage-<pkg>):$(NC)"
	@echo "  Usage: make coverage-<package>"
	@echo "  Example: make coverage-dao, make coverage-kms"
	@echo ""
	@echo "$(GREEN)Benchmarks (bench-<pkg>):$(NC)"
	@echo "  Usage: make bench-<package>"
	@echo "  Example: make bench-dao, make bench-storage"

.PHONY: test-integration-tagged
test-integration-tagged: ## Run integration tests with build tag (in-process)
	@echo "$(BLUE)Running tagged integration tests...$(NC)"
	@START_TIME=$$(date +%s); \
	$(GOTEST) -v -tags integration -timeout=10m ./pkg/... ./cmd/... ./internal/...; \
	TEST_RESULT=$$?; \
	END_TIME=$$(date +%s); \
	ELAPSED=$$((END_TIME - START_TIME)); \
	MINUTES=$$((ELAPSED / 60)); \
	SECONDS=$$((ELAPSED % 60)); \
	echo ""; \
	if [ $$MINUTES -gt 0 ]; then \
		printf "$(GREEN)Total time: %dm %ds$(NC)\n" $$MINUTES $$SECONDS; \
	else \
		printf "$(GREEN)Total time: %ds$(NC)\n" $$SECONDS; \
	fi; \
	exit $$TEST_RESULT

# Path the compose files' `gomodauth` secret reads. Outside the repo on
# purpose: the images end with COPY . ., so a credentials file inside the build
# context would be baked into a layer (.dockerignore lists gomodauth* as a
# second line of defence).
GOMODAUTH_ENV ?= /tmp/quicbaas-$(RUN_ID_SLUG)-gomodauth.env
# CI writes the module credential file itself and removes it after the build
# (ci-template MODULE_ENV_FILE): the image builds read that file as it is, and
# nothing here stages or clears it.
ifneq ($(strip $(MODULE_ENV_FILE)),)
GOMODAUTH_ENV := $(MODULE_ENV_FILE)
endif
export GOMODAUTH_ENV

# Every compose file that builds an image passes GOMODAUTH_ENV as a build
# secret. compose hands builds to buildx bake, and bake refuses to read a file
# outside the build context unless the caller grants it, which compose has no
# flag for, so a non-interactive build fails. A build secret is mounted for one
# RUN step and never lands in a layer, so the filesystem entitlement check is
# turned off for the builds make drives.
export BUILDX_BAKE_ENTITLEMENTS_FS := 0

# Where integration-test backs go.mod up while the stack runs, restored after.
# Overridable so a gate that drives the recipe never touches a real run's copy.
GOMOD_BACKUP ?= /tmp/quicbaas-$(RUN_ID_SLUG)-gomod-backup
SDK_GOMOD_BACKUP ?= /tmp/quicbaas-$(RUN_ID_SLUG)-sdk-gomod-backup

# The image builds resolve every module through the module proxy and the
# checksum database, so no credential is staged. stage-gomodauth only creates
# the gomodauth secret file, empty and 0600, so the compose files and
# Dockerfiles that mount it keep a path to it.

# Empties the staged file. Every target that stages it runs this once its
# images are built, and arms it in an EXIT trap so a failed or cancelled build
# clears it too. The file is emptied rather than removed: a later compose
# invocation against the same project still resolves the secret's path.
# umask applies only to a file this creates; stage-gomodauth chmods an existing
# one to 0600 when it empties it.
GOMODAUTH_CLEAR = { umask 077; : > "$(GOMODAUTH_ENV)"; } 2>/dev/null || true
# A file CI supplied in MODULE_ENV_FILE belongs to the caller: no target stages
# into it or clears it, so every recipe that arms GOMODAUTH_CLEAR or calls
# stage-gomodauth leaves it as it was handed over.
ifneq ($(strip $(MODULE_ENV_FILE)),)
GOMODAUTH_CLEAR = true
endif

.PHONY: stage-gomodauth
stage-gomodauth: ## Stage the empty gomodauth secret file for the image builds
ifneq ($(strip $(MODULE_ENV_FILE)),)
	@true
else
	@umask 077; : > "$(GOMODAUTH_ENV)" && chmod 600 "$(GOMODAUTH_ENV)"
endif

.PHONY: clear-gomodauth
clear-gomodauth: ## Empty the staged Gitea module-fetch credentials file
	@$(GOMODAUTH_CLEAR)

# Teardown is armed by an EXIT trap before the first container exists, because
# the workflow no longer prunes the runner behind this job (#3): what this stack
# leaves behind now stays behind. The recipe can leave early from a build
# failure, an unhealthy cluster, a `set -e` trip or a cancelled job, and every
# one of those paths used to skip the `down` near the end. The trap covers all
# of them; TORN_DOWN keeps it from repeating a teardown an explicit path already
# did. It is best-effort on purpose — a teardown error must not overwrite the
# test result the caller is waiting for, and the explicit `down`s still report
# their own failures loudly.
.PHONY: integration-test
integration-test: ## Run integration tests in Docker (Ollama tests EXCLUDED by default; OLLAMA_CPU=1 or GPU_HOST=<host> to include)
	@echo "$(BLUE)Running Docker integration tests...$(NC)"
	@if ! command -v docker > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker is not installed$(NC)"; \
		echo "$(YELLOW)Install Docker: https://docs.docker.com/get-docker/$(NC)"; \
		exit 1; \
	fi
	@if ! docker compose version > /dev/null 2>&1 && ! command -v docker-compose > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker Compose is not installed$(NC)"; \
		echo "$(YELLOW)Install Docker Compose:$(NC)"; \
		echo "$(YELLOW)  - Docker Compose V2 (recommended): https://docs.docker.com/compose/install/$(NC)"; \
		echo "$(YELLOW)  - Or run: sudo apt-get install docker-compose-plugin$(NC)"; \
		exit 1; \
	fi
	@if [ "$(IT_PREBUILT)" = 1 ]; then \
		:; \
	elif $(DOCKER) image inspect '$(INTEGRATION_IMAGE)' >/dev/null 2>&1; then \
		echo "the daemon holds $(INTEGRATION_IMAGE); no build"; \
	else \
		$(MAKE) --no-print-directory docker-build-integration-image; \
	fi
	@$(MAKE) --no-print-directory stage-gomodauth
	@START_TIME=$$(date +%s); \
	COMPOSE_FILE="test/integration/docker-compose.integration.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_INTEGRATION)"; \
	GPU_HOST="$(strip $(GPU_HOST))"; \
	OLLAMA_CPU="$(strip $(OLLAMA_CPU))"; \
	OLLAMA_ENABLED=0; \
	GPU_AVAILABLE=0; \
	START_LOCAL_OLLAMA=0; \
	export OLLAMA_URL="http://ollama:11434"; \
	export QUICBAAS_OLLAMA_BASE_URL="http://ollama:11434"; \
	export QUICBAAS_SERVER_EMBEDDED_AGENT_OLLAMA_URL="http://ollama:11434"; \
	export QUICBAAS_OLLAMA_ENABLED="false"; \
	if [ -n "$$GPU_HOST" ]; then \
		case "$$GPU_HOST" in *:*) : ;; *) GPU_HOST="$$GPU_HOST:11434" ;; esac; \
		echo "$(GREEN)  ✓ Using remote GPU Ollama host: $$GPU_HOST$(NC)"; \
		OLLAMA_ENABLED=1; \
		GPU_AVAILABLE=1; \
		export OLLAMA_URL="http://$$GPU_HOST"; \
		export QUICBAAS_OLLAMA_BASE_URL="http://$$GPU_HOST"; \
		export QUICBAAS_SERVER_EMBEDDED_AGENT_OLLAMA_URL="http://$$GPU_HOST"; \
		export QUICBAAS_OLLAMA_ENABLED="true"; \
	elif command -v nvidia-smi > /dev/null 2>&1 && nvidia-smi > /dev/null 2>&1; then \
		GPU_NAME=$$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1); \
		GPU_MEM=$$(nvidia-smi --query-gpu=memory.total --format=csv,noheader | head -1); \
		GPU_IDX=$$(nvidia-smi --query-gpu=index --format=csv,noheader | head -1); \
		echo "$(GREEN)  ✓ NVIDIA GPU detected: $$GPU_NAME ($$GPU_MEM) [device $$GPU_IDX]$(NC)"; \
		export NVIDIA_DEVICE_ID=$${NVIDIA_DEVICE_ID:-$$GPU_IDX}; \
		COMPOSE_FILE="$$COMPOSE_FILE -f test/integration/docker-compose.gpu.yml"; \
		OLLAMA_ENABLED=1; \
		GPU_AVAILABLE=1; \
		START_LOCAL_OLLAMA=1; \
		export QUICBAAS_OLLAMA_ENABLED="true"; \
	elif [ "$$OLLAMA_CPU" = "1" ]; then \
		echo "$(YELLOW)  ⚠ OLLAMA_CPU=1 — running Ollama tests against local CPU container (serialized)$(NC)"; \
		OLLAMA_ENABLED=1; \
		GPU_AVAILABLE=0; \
		START_LOCAL_OLLAMA=1; \
		export QUICBAAS_OLLAMA_ENABLED="true"; \
	else \
		echo "$(YELLOW)  ⚠ No GPU_HOST, no local NVIDIA GPU, OLLAMA_CPU unset — EXCLUDING Ollama-dependent tests$(NC)"; \
		echo "$(YELLOW)    (run with OLLAMA_CPU=1 or GPU_HOST=<host> to include them)$(NC)"; \
	fi; \
	TEST_GPU=$$GPU_AVAILABLE; \
	OLLAMA_UP_SERVICES=""; \
	if [ $$START_LOCAL_OLLAMA -eq 1 ]; then OLLAMA_UP_SERVICES="ollama ollama-setup"; fi; \
	echo "$(BLUE)  Ollama mode: enabled=$$OLLAMA_ENABLED gpu=$$TEST_GPU local-container=$$START_LOCAL_OLLAMA url=$$OLLAMA_URL$(NC)"; \
	TORN_DOWN=0; \
	PREBUILD_PID=; \
	trap '[ -z "$$PREBUILD_PID" ] || kill $$PREBUILD_PID 2>/dev/null; $(GOMODAUTH_CLEAR); if [ $$TORN_DOWN -eq 0 ]; then echo "$(YELLOW)Tearing down the integration stack...$(NC)"; $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true; $(IT_TEST_IMAGE_RM); fi' EXIT; \
	cp go.mod "$(GOMOD_BACKUP)"; \
	cp sdk/go/go.mod "$(SDK_GOMOD_BACKUP)"; \
	echo "$(YELLOW)CLI binary and mTLS certificates are produced inside the stack$(NC)"; \
	echo "$(YELLOW)  CLI: baked into the test-runner image from tracked source$(NC)"; \
	echo "$(YELLOW)  certs: generated per run by the certs-init service into the$(NC)"; \
	echo "$(YELLOW)         quicbaas-certs named volume, which the nodes mount$(NC)"; \
	echo ""; \
	echo "$(YELLOW)Cleaning up any previous test containers and volumes...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local 2>/dev/null || true; \
	echo ""; \
	set -o pipefail; \
	UP_PULL="$(if $(filter 1,$(IT_PREBUILT)),--pull never)"; \
	if [ "$(IT_PREBUILT)" = 1 ]; then \
		echo "$(YELLOW)IT_PREBUILT=1: running the loaded images $(INTEGRATION_IMAGE), $(IT_TEST_IMAGE) and the fixtures $(IT_FIXTURE_TAGS), building and pulling none$(NC)"; \
		export $(IT_FIXTURE_ENV); \
		for img in "$(INTEGRATION_IMAGE)" "$(IT_TEST_IMAGE)" $(foreach t,$(IT_FIXTURE_TAGS),"$(t)"); do \
			if ! $(DOCKER) image inspect "$$img" >/dev/null 2>&1; then \
				echo "$(RED)IT_PREBUILT=1 but image $$img is not loaded$(NC)"; \
				exit 1; \
			fi; \
		done; \
	else \
	echo "$(YELLOW)Building Docker images (the layer cache rebuilds every layer whose inputs changed)...$(NC)"; \
	echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"; \
	if ! $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" 2>&1 | while IFS= read -r line; do \
		echo "  $$line"; \
	done; then \
		echo "$(RED)Image build FAILED — refusing to run integration tests against stale images.$(NC)"; \
		exit 1; \
	fi; \
	fi; \
	$(GOMODAUTH_CLEAR); \
	echo ""; \
	echo "$(YELLOW)Starting integration test cluster...$(NC)"; \
	if ! $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d $$UP_PULL test-node1 test-node2 test-node3 test-selfreg floci minio azurite fake-gcs-server $$OLLAMA_UP_SERVICES; then echo "$(RED)docker compose up failed; its error is above$(NC)"; exit 1; fi; \
	echo "$(YELLOW)Pre-building the shard's test binaries while the cluster starts...$(NC)"; \
	PREBUILD_LOG=$$(mktemp); \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T --no-deps -e QUICBAAS_PREBUILD_ONLY=1 -e QUICBAAS_TEST_FILTER="$(QUICBAAS_TEST_FILTER)" -e QUICBAAS_TEST_SHARD="$(QUICBAAS_TEST_SHARD)" -e QUICBAAS_TEST_OLLAMA="$$OLLAMA_ENABLED" -e QUICBAAS_TEST_GPU="$$TEST_GPU" integration-test >"$$PREBUILD_LOG" 2>&1 & PREBUILD_PID=$$!; \
	echo ""; \
	echo "$(YELLOW)Waiting for cluster nodes to be healthy (checking every 5s, max 120s)...$(NC)"; \
	WAIT_COUNT=0; \
	MAX_WAIT=24; \
	while [ $$WAIT_COUNT -lt $$MAX_WAIT ]; do \
		HEALTHY=0; \
		for node in test-node1 test-node2 test-node3; do \
			STATUS=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE ps --format json $$node 2>/dev/null | grep -o '"Health":"[^"]*"' | cut -d'"' -f4 || echo "unknown"); \
			if [ "$$STATUS" = "healthy" ]; then \
				HEALTHY=$$((HEALTHY + 1)); \
			fi; \
		done; \
		ELAPSED=$$((WAIT_COUNT * 5)); \
		if [ $$HEALTHY -eq 3 ]; then \
			echo "$(GREEN)  ✓ All 3 nodes healthy after $${ELAPSED}s$(NC)"; \
			break; \
		else \
			echo "  [$${ELAPSED}s] $$HEALTHY/3 nodes healthy..."; \
		fi; \
		sleep 5; \
		WAIT_COUNT=$$((WAIT_COUNT + 1)); \
	done; \
	if [ $$WAIT_COUNT -ge $$MAX_WAIT ]; then \
		echo "$(RED)  ✗ Timeout waiting for cluster to become healthy$(NC)"; \
		echo "$(YELLOW)Node status:$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE ps; \
		echo "$(YELLOW)Recent logs:$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE logs --tail=20; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
		TORN_DOWN=1; \
		exit 1; \
	fi; \
	echo ""; \
	WAIT_COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	echo "$(YELLOW)Unsealing test-node1..3 over the API...$(NC)"; \
	WAIT_STACK_SEAL_PASSPHRASE=integration-test-passphrase; export WAIT_STACK_SEAL_PASSPHRASE; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh unseal-services /etc/quicbaas/certs/ca.crt 120 test-node1 test-node2 test-node3 || exit 1; \
	echo ""; \
	echo "$(YELLOW)Waiting for a raft leader on test-node1..3...$(NC)"; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh leader || exit 1; \
	echo ""; \
	echo "$(YELLOW)Verifying gRPC ports (50051) are ready...$(NC)"; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh grpc || exit 1; \
	echo ""; \
	echo "$(YELLOW)Verifying MCP ports (8888) are ready...$(NC)"; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh mcp || exit 1; \
	echo ""; \
	echo "$(YELLOW)Waiting for storage backends (Floci, MinIO, Azurite) to be ready...$(NC)"; \
	COMPOSE="$$WAIT_COMPOSE" DOCKER="$(DOCKER)" bash test/integration/wait_stack.sh storage || exit 1; \
	echo ""; \
	if [ $$START_LOCAL_OLLAMA -eq 1 ]; then \
		echo "$(YELLOW)Waiting for local Ollama container to be ready...$(NC)"; \
		COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh ollama || exit 1; \
		MODEL_READY=0; \
		if $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama list 2>/dev/null | grep -q 'all-minilm'; then \
			echo "$(GREEN)  ✓ all-minilm model loaded$(NC)"; \
			MODEL_READY=1; \
		fi; \
		if [ $$MODEL_READY -eq 0 ]; then \
			echo "$(YELLOW)  ⚠ Model not yet loaded, pulling all-minilm...$(NC)"; \
			$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull all-minilm 2>&1 | tail -1; \
		fi; \
		if $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama list 2>/dev/null | grep -q 'tinyllama'; then \
			echo "$(GREEN)  ✓ tinyllama model loaded$(NC)"; \
		else \
			echo "$(YELLOW)  ⚠ tinyllama not loaded, pulling...$(NC)"; \
			$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull tinyllama 2>&1 | tail -1; \
		fi; \
	elif [ $$OLLAMA_ENABLED -eq 1 ]; then \
		echo "$(YELLOW)Probing remote Ollama host $$OLLAMA_URL ...$(NC)"; \
		if curl -sf "$$OLLAMA_URL/api/tags" >/dev/null 2>&1; then \
			echo "$(GREEN)  ✓ Remote Ollama reachable at $$OLLAMA_URL$(NC)"; \
		else \
			echo "$(YELLOW)  ⚠ Remote Ollama at $$OLLAMA_URL not reachable yet — tests will retry$(NC)"; \
		fi; \
	else \
		echo "$(BLUE)Ollama disabled — skipping Ollama readiness wait$(NC)"; \
	fi; \
	echo ""; \
	echo "$(YELLOW)Allowing brief stabilization period (5s)...$(NC)"; \
	sleep 5; \
	echo "$(GREEN)Cluster is ready for $(QUICBAAS_TEST_FILTER:-all) tests$(NC)"; \
	echo ""; \
	wait $$PREBUILD_PID; PREBUILD_RC=$$?; PREBUILD_PID=; cat "$$PREBUILD_LOG"; rm -f "$$PREBUILD_LOG"; if [ $$PREBUILD_RC -ne 0 ]; then echo "$(YELLOW)Background pre-build exited $$PREBUILD_RC; the test run's own pre-build reports the compile errors$(NC)"; fi; \
	echo "$(BLUE)=========================================================================================================$(NC)"; \
	echo "$(BLUE)RUNNING INTEGRATION TESTS$(NC)"; \
	echo "$(BLUE)=========================================================================================================$(NC)"; \
	echo ""; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T \
		-e QUICBAAS_TEST_FILTER="$(QUICBAAS_TEST_FILTER)" \
		-e QUICBAAS_TEST_SHARD="$(QUICBAAS_TEST_SHARD)" \
		-e QUICBAAS_TEST_OLLAMA="$$OLLAMA_ENABLED" \
		-e QUICBAAS_TEST_GPU="$$TEST_GPU" \
		-e OLLAMA_URL="$$OLLAMA_URL" \
		integration-test 2>&1 | while IFS= read -r line; do \
		echo "$$line"; \
	done; \
	DOCKER_RESULT=$${PIPESTATUS[0]}; \
	echo ""; \
	if [ $$DOCKER_RESULT -ne 0 ]; then \
		echo "$(YELLOW)Integration tests failed — capturing service logs before teardown$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE logs --no-color --timestamps > integration-compose.log 2>&1 || true; \
		echo "$(YELLOW)---- service logs (tail 200; full copy in integration-compose.log) ----$(NC)"; \
		tail -n 200 integration-compose.log || true; \
		echo "$(YELLOW)---- end service logs ----$(NC)"; \
	fi; \
	NO_LEADER_LINES=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE logs --no-color test-node1 test-node2 test-node3 2>&1 | grep -ciE 'no leader|not leader' || true); \
	echo "$(BLUE)Stopping integration test cluster...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	$(IT_TEST_IMAGE_RM); \
	TORN_DOWN=1; \
	echo "$(YELLOW)Restoring go.mod files (if modified by container)...$(NC)"; \
	if [ -f "$(GOMOD_BACKUP)" ]; then cp "$(GOMOD_BACKUP)" go.mod; fi; \
	if [ -f "$(SDK_GOMOD_BACKUP)" ]; then cp "$(SDK_GOMOD_BACKUP)" sdk/go/go.mod; fi; \
	rm -f "$(GOMOD_BACKUP)" "$(SDK_GOMOD_BACKUP)"; \
	if [ -d test/integration/certs ] && [ ! -w test/integration/certs ]; then \
		sudo rm -rf test/integration/certs; \
	else \
		rm -rf test/integration/certs; \
	fi; \
	END_TIME=$$(date +%s); \
	DOCKER_ELAPSED=$$((END_TIME - START_TIME)); \
	MINUTES=$$((DOCKER_ELAPSED / 60)); \
	SECONDS=$$((DOCKER_ELAPSED % 60)); \
	echo ""; \
	if [ $$DOCKER_RESULT -eq 0 ]; then \
		echo "$(GREEN)=========================================================================================================$(NC)"; \
		echo "$(GREEN)✓ Integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)=========================================================================================================$(NC)"; \
		echo "$(RED)✗ Integration tests FAILED (exit code: $$DOCKER_RESULT)$(NC)"; \
	fi; \
	echo "$(BLUE)Raft no-leader log lines (test-node1..3): $${NO_LEADER_LINES:-0}$(NC)"; \
	if [ $$MINUTES -gt 0 ]; then \
		echo "$(BLUE)Total time: $${MINUTES}m $${SECONDS}s$(NC)"; \
	else \
		echo "$(BLUE)Total time: $${SECONDS}s$(NC)"; \
	fi; \
	echo "$(BLUE)=========================================================================================================$(NC)"; \
	exit $$DOCKER_RESULT

.PHONY: integration-test-ollama-cpu
integration-test-ollama-cpu: ## Run the full integration suite INCLUDING Ollama tests against a local CPU container (serialized)
	@echo "$(BLUE)Running integration tests with local CPU Ollama (serialized)...$(NC)"
	@$(MAKE) integration-test OLLAMA_CPU=1

.PHONY: integration-test-ollama-gpu
integration-test-ollama-gpu: ## Run the full integration suite INCLUDING Ollama + GPU tests against a remote GPU host (requires GPU_HOST=<host>)
	@if [ -z "$(strip $(GPU_HOST))" ]; then \
		echo "$(RED)Error: integration-test-ollama-gpu requires GPU_HOST=<host> (e.g. make integration-test-ollama-gpu GPU_HOST=core-01.example)$(NC)"; \
		exit 1; \
	fi
	@echo "$(BLUE)Running integration tests with remote GPU Ollama host: $(GPU_HOST)$(NC)"
	@$(MAKE) integration-test GPU_HOST="$(GPU_HOST)"

.PHONY: integration-test-minikube
integration-test-minikube: ## Run Minikube integration tests (auto-starts Minikube if needed)
	@echo "$(BLUE)=========================================================================================================$(NC)"
	@echo "$(BLUE)MINIKUBE INTEGRATION TESTS$(NC)"
	@echo "$(BLUE)=========================================================================================================$(NC)"
	@START_TIME=$$(date +%s); \
	if ! command -v minikube > /dev/null 2>&1; then \
		echo "$(YELLOW)Minikube not installed - skipping Minikube integration tests$(NC)"; \
		echo "$(YELLOW)Install Minikube to run these tests: https://minikube.sigs.k8s.io/docs/start/$(NC)"; \
		exit 0; \
	fi; \
	\
	MINIKUBE_WAS_RUNNING=false; \
	if minikube status >/dev/null 2>&1; then \
		echo "$(GREEN)✓ Minikube cluster already running$(NC)"; \
		MINIKUBE_WAS_RUNNING=true; \
	else \
		echo "$(YELLOW)Starting Minikube cluster (this may take 1-2 minutes)...$(NC)"; \
		minikube start --cpus=2 --memory=2048mb || (echo "$(RED)Failed to start Minikube$(NC)" && exit 1); \
		echo "$(GREEN)✓ Minikube cluster started$(NC)"; \
		MINIKUBE_WAS_RUNNING=false; \
	fi; \
	\
	NAMESPACE_EXISTED=false; \
	if kubectl get namespace quicbaas-test >/dev/null 2>&1; then \
		NAMESPACE_STATUS=$$(kubectl get namespace quicbaas-test -o jsonpath='{.status.phase}' 2>/dev/null); \
		if [ "$$NAMESPACE_STATUS" = "Terminating" ]; then \
			echo "$(YELLOW)Namespace is terminating, waiting for it to be fully deleted...$(NC)"; \
			WAIT_COUNT=0; \
			while kubectl get namespace quicbaas-test >/dev/null 2>&1 && [ $$WAIT_COUNT -lt 60 ]; do \
				sleep 2; \
				WAIT_COUNT=$$((WAIT_COUNT + 1)); \
				if [ $$((WAIT_COUNT % 5)) -eq 0 ]; then \
					echo "$(YELLOW)  Still waiting for namespace deletion ($$((WAIT_COUNT * 2))s)...$(NC)"; \
				fi; \
			done; \
			if kubectl get namespace quicbaas-test >/dev/null 2>&1; then \
				echo "$(RED)Namespace stuck in Terminating state. Attempting force cleanup...$(NC)"; \
				kubectl get namespace quicbaas-test -o json | jq '.spec.finalizers = []' | kubectl replace --raw /api/v1/namespaces/quicbaas-test/finalize -f - 2>/dev/null || true; \
				sleep 5; \
			fi; \
			echo "$(YELLOW)Creating test namespace...$(NC)"; \
			kubectl create namespace quicbaas-test; \
			echo "$(GREEN)✓ Test namespace created$(NC)"; \
			NAMESPACE_EXISTED=false; \
		else \
			echo "$(GREEN)✓ Test namespace already exists$(NC)"; \
			NAMESPACE_EXISTED=true; \
		fi; \
	else \
		echo "$(YELLOW)Creating test namespace...$(NC)"; \
		kubectl create namespace quicbaas-test; \
		echo "$(GREEN)✓ Test namespace created$(NC)"; \
	fi; \
	\
	STATEFULSET_EXISTED=false; \
	if kubectl get statefulset quicbaas -n quicbaas-test >/dev/null 2>&1; then \
		echo "$(GREEN)✓ StatefulSet already deployed$(NC)"; \
		STATEFULSET_EXISTED=true; \
	else \
		echo "$(YELLOW)Deploying test StatefulSet...$(NC)"; \
		kubectl apply -f pkg/discovery/testdata/quicbaas-statefulset.yaml; \
		echo "$(YELLOW)Waiting for pods to be created...$(NC)"; \
		for i in 1 2 3 4 5; do \
			if kubectl get pods -n quicbaas-test -l app=quicbaas 2>/dev/null | grep -q quicbaas; then \
				break; \
			fi; \
			echo "$(YELLOW)  Waiting for pods to appear (attempt $$i/5)...$(NC)"; \
			sleep 5; \
		done; \
		echo "$(YELLOW)Waiting for pods to be ready (timeout: 120s)...$(NC)"; \
		kubectl wait --for=condition=ready pod -l app=quicbaas -n quicbaas-test --timeout=120s || \
			(echo "$(RED)Pods failed to become ready. Status:$(NC)" && kubectl get pods -n quicbaas-test && exit 1); \
		echo "$(GREEN)✓ StatefulSet deployed and pods ready$(NC)"; \
	fi; \
	\
	echo ""; \
	echo "$(GREEN)Checking for test container image in Minikube...$(NC)"; \
	if minikube image ls | grep -q '$(DOCKER_IMAGE)-test:$(DOCKER_LATEST_TAG)'; then \
		echo "$(GREEN)✓ Test image already loaded$(NC)"; \
	else \
		echo "$(YELLOW)Building and loading test container image...$(NC)"; \
		docker build --label $(DOCKER_RUN_LABEL) -t $(DOCKER_IMAGE)-test:$(DOCKER_LATEST_TAG) -f pkg/discovery/testdata/Dockerfile.test . > /tmp/quicbaas-$(RUN_ID_SLUG)-minikube-build.log 2>&1; \
		BUILD_RESULT=$$?; \
		if [ $$BUILD_RESULT -ne 0 ]; then \
			echo "$(RED)Failed to build test image. See /tmp/quicbaas-$(RUN_ID_SLUG)-minikube-build.log$(NC)"; \
			echo "$(YELLOW)Attempting to skip go mod download and build with local modules...$(NC)"; \
		fi; \
		echo "$(YELLOW)Loading image into Minikube...$(NC)"; \
		minikube image load $(DOCKER_IMAGE)-test:$(DOCKER_LATEST_TAG) > /tmp/quicbaas-$(RUN_ID_SLUG)-minikube-load.log 2>&1 || \
			(echo "$(RED)Failed to load image into Minikube. See /tmp/quicbaas-$(RUN_ID_SLUG)-minikube-load.log$(NC)" && exit 1); \
		echo "$(GREEN)✓ Test image loaded into Minikube$(NC)"; \
	fi; \
	\
	echo "$(GREEN)Deploying test Job...$(NC)"; \
	kubectl delete job quicbaas-integration-test -n quicbaas-test --ignore-not-found=true; \
	kubectl apply -f pkg/discovery/testdata/test-job.yaml; \
	echo "$(YELLOW)Waiting for test Job to start (timeout: 60s)...$(NC)"; \
	kubectl wait --for=condition=ready pod -l app=quicbaas-test -n quicbaas-test --timeout=60s || \
		(echo "$(RED)Test pod failed to start$(NC)" && kubectl get pods -n quicbaas-test -l app=quicbaas-test && exit 1); \
	echo "$(GREEN)✓ Test Job started$(NC)"; \
	\
	echo ""; \
	echo "$(GREEN)Running Minikube integration tests in pod...$(NC)"; \
	echo "$(YELLOW)Streaming test output...$(NC)"; \
	echo ""; \
	TEST_RESULT=0; \
	POD_NAME=$$(kubectl get pods -n quicbaas-test -l app=quicbaas-test -o jsonpath='{.items[0].metadata.name}'); \
	kubectl logs -f $$POD_NAME -n quicbaas-test || true; \
	kubectl wait --for=condition=complete job/quicbaas-integration-test -n quicbaas-test --timeout=5m || TEST_RESULT=$$?; \
	if [ $$TEST_RESULT -ne 0 ]; then \
		echo ""; \
		echo "$(RED)Tests failed or timed out. Checking job status...$(NC)"; \
		kubectl describe job quicbaas-integration-test -n quicbaas-test; \
		kubectl get pods -n quicbaas-test -l app=quicbaas-test; \
	fi; \
	\
	echo ""; \
	echo "$(BLUE)Cleaning up test resources...$(NC)"; \
	if [ "$$NAMESPACE_EXISTED" = "false" ]; then \
		echo "$(YELLOW)Deleting test Job first to speed up termination...$(NC)"; \
		kubectl delete job quicbaas-integration-test -n quicbaas-test --ignore-not-found=true --wait=true --timeout=30s 2>/dev/null || true; \
		echo "$(YELLOW)Deleting test namespace (created by this run)...$(NC)"; \
		kubectl delete namespace quicbaas-test --wait=true --timeout=60s 2>&1 | grep -v "deleting" || true; \
		CLEANUP_WAIT=0; \
		while kubectl get namespace quicbaas-test >/dev/null 2>&1 && [ $$CLEANUP_WAIT -lt 30 ]; do \
			sleep 2; \
			CLEANUP_WAIT=$$((CLEANUP_WAIT + 1)); \
			if [ $$((CLEANUP_WAIT % 5)) -eq 0 ]; then \
				echo "$(YELLOW)  Waiting for namespace deletion ($$((CLEANUP_WAIT * 2))s)...$(NC)"; \
			fi; \
		done; \
		if kubectl get namespace quicbaas-test >/dev/null 2>&1; then \
			echo "$(YELLOW)Namespace deletion taking longer than expected, continuing...$(NC)"; \
			echo "$(YELLOW)Note: Run 'make integration-test-minikube-cleanup' if needed$(NC)"; \
		else \
			echo "$(GREEN)✓ Test namespace deleted$(NC)"; \
		fi; \
	else \
		echo "$(YELLOW)Preserving test namespace (existed before this run)$(NC)"; \
		echo "$(YELLOW)Cleaning up test Job only...$(NC)"; \
		kubectl delete job quicbaas-integration-test -n quicbaas-test --ignore-not-found=true --wait=true --timeout=30s 2>/dev/null || true; \
	fi; \
	\
	if [ "$$MINIKUBE_WAS_RUNNING" = "false" ]; then \
		echo "$(YELLOW)Stopping Minikube cluster (started by this run)...$(NC)"; \
		minikube stop; \
		echo "$(GREEN)✓ Minikube cluster stopped$(NC)"; \
	else \
		echo "$(YELLOW)Preserving Minikube cluster (was running before this run)$(NC)"; \
	fi; \
	\
	END_TIME=$$(date +%s); \
	MINIKUBE_ELAPSED=$$((END_TIME - START_TIME)); \
	echo "$(BLUE)=========================================================================================================$(NC)"; \
	if [ $$TEST_RESULT -eq 0 ]; then \
		echo "$(GREEN)✓ Minikube integration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ Minikube integration tests FAILED$(NC)"; \
	fi; \
	echo "$(BLUE)=========================================================================================================$(NC)"; \
	exit $$TEST_RESULT

.PHONY: integration-test-minikube-cleanup
integration-test-minikube-cleanup: ## Clean up Minikube test resources (namespace only)
	@echo "$(BLUE)Cleaning up Minikube test resources...$(NC)"
	@if command -v kubectl > /dev/null 2>&1; then \
		echo "$(YELLOW)Deleting test Job first...$(NC)"; \
		kubectl delete job quicbaas-integration-test -n quicbaas-test --ignore-not-found=true --wait=true --timeout=30s 2>/dev/null || true; \
		echo "$(YELLOW)Deleting test namespace...$(NC)"; \
		kubectl delete namespace quicbaas-test --ignore-not-found=true --wait=true --timeout=60s; \
		CLEANUP_WAIT=0; \
		while kubectl get namespace quicbaas-test >/dev/null 2>&1 && [ $$CLEANUP_WAIT -lt 30 ]; do \
			sleep 2; \
			CLEANUP_WAIT=$$((CLEANUP_WAIT + 1)); \
		done; \
		if kubectl get namespace quicbaas-test >/dev/null 2>&1; then \
			echo "$(YELLOW)Namespace stuck in Terminating state. Attempting force cleanup...$(NC)"; \
			kubectl get namespace quicbaas-test -o json | jq '.spec.finalizers = []' | kubectl replace --raw /api/v1/namespaces/quicbaas-test/finalize -f - 2>/dev/null || true; \
		fi; \
		echo "$(GREEN)✓ Test namespace deleted (if it existed)$(NC)"; \
	else \
		echo "$(YELLOW)kubectl not found - skipping cleanup$(NC)"; \
	fi

.PHONY: integration-test-minikube-full-cleanup
integration-test-minikube-full-cleanup: integration-test-minikube-cleanup ## Full cleanup (namespace + stop Minikube)
	@echo "$(BLUE)Stopping Minikube cluster...$(NC)"
	@if command -v minikube > /dev/null 2>&1; then \
		minikube stop 2>/dev/null || echo "$(YELLOW)Minikube already stopped$(NC)"; \
		echo "$(GREEN)✓ Minikube cluster stopped$(NC)"; \
	else \
		echo "$(YELLOW)Minikube not found - skipping$(NC)"; \
	fi

.PHONY: perf-test
perf-test: ## Run all performance tests
	@echo "$(BLUE)Running QuicBaaS performance tests...$(NC)"
	$(GOTEST) -bench=. -benchtime=30s -benchmem ./test/performance/quicbaas/
	@echo "$(GREEN)Performance tests completed$(NC)"

.PHONY: perf-test-quick
perf-test-quick: ## Run quick performance tests (10s)
	@echo "$(BLUE)Running quick performance tests...$(NC)"
	$(GOTEST) -bench=. -benchtime=10s ./test/performance/quicbaas/
	@echo "$(GREEN)Quick performance tests completed$(NC)"

.PHONY: perf-test-all
perf-test-all: ## Run all performance tests including comparisons
	@echo "$(BLUE)Running all performance tests...$(NC)"
	$(GOTEST) -bench=. -benchtime=30s -benchmem ./test/performance/...
	@echo "$(GREEN)All performance tests completed$(NC)"

.PHONY: test-integration
test-integration: integration-test ## Alias for integration-test (deprecated, use integration-test)

.PHONY: test-docker
test-docker: ## Run tests in Docker environment
	@echo "$(BLUE)Running tests in Docker environment...$(NC)"
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml build
	@$(DOCKER) run --rm $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) go test -v -race -short ./...

# Removed duplicate/circular integration-test alias to avoid recursion

##@ Local Development Loop

.PHONY: run-local
run-local: build-daemon ## Start local daemon (quicbaasd) for development
	@echo "$(BLUE)Starting QuicBaaS daemon...$(NC)"
	@rm -rf /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data
	@mkdir -p /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data
	@rm -f /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest.sock
	@echo "$(YELLOW)Data dir: /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data$(NC)"
	@echo "$(YELLOW)Unix socket: /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest.sock$(NC)"
	@echo "$(YELLOW)HTTP port: 18080$(NC)"
	@echo "$(YELLOW)Web UI: http://localhost:18080/ui/$(NC)"
	@./bin/quicbaasd start --http-port 18080 --grpc-port 0 --unix-socket /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest.sock --data-dir /tmp/quicbaas-$(RUN_ID_SLUG)-chrometest-data --log-level info

.PHONY: stop-local
stop-local: ## Stop local daemon and clean up zombie processes
	@echo "$(BLUE)Stopping QuicBaaS daemon...$(NC)"
	@pkill -f 'bin/quicbaasd start' || true
	@echo "$(YELLOW)Waiting 2s for graceful shutdown...$(NC)"
	@sleep 2
	@echo "$(YELLOW)Killing any zombie QUIC listener on UDP :10443...$(NC)"
	@lsof -i :10443 2>/dev/null | awk 'NR==2{print $$2}' | xargs -r kill -9 2>/dev/null || true
	@echo "$(GREEN)Daemon stopped$(NC)"

# npm ci installs exactly sdk/typescript/package-lock.json, so a fresh checkout
# (a clean CI runner) has vitest. svelte-security has no dependencies of its own.
.PHONY: install-sdk-ts
install-sdk-ts: ## Install TypeScript SDK dependencies from the tracked lockfile
	@echo "$(BLUE)Installing TypeScript SDK dependencies...$(NC)"
	@cd sdk/typescript && npm ci --silent

.PHONY: test-sdk-ts
test-sdk-ts: install-sdk-ts ## Run TypeScript SDK unit tests
	@echo "$(BLUE)Running TypeScript SDK tests...$(NC)"
	@cd sdk/typescript && npx vitest run --typecheck
	@echo "$(GREEN)TypeScript SDK tests passed$(NC)"

# npm ci installs exactly sdk/javascript/package-lock.json, so a clean CI
# runner gets the same jest and eslint as a developer checkout.
.PHONY: test-sdk-js
test-sdk-js: ## Run JavaScript SDK unit tests and lint
	@echo "$(BLUE)Running JavaScript SDK tests and lint...$(NC)"
	@cd sdk/javascript && npm ci --silent && npm test && npm run lint
	@echo "$(GREEN)JavaScript SDK tests and lint passed$(NC)"

.PHONY: test-all
test-all: test integration-test ## Run all tests (except FIPS - use 'make test-fips' separately)
	@echo "$(GREEN)✓ All tests passed!$(NC)"

.PHONY: benchmark
benchmark: ## Run benchmarks (tunable benchtime via BENCHTIME, default 100ms)
	@echo "$(BLUE)Running benchmarks...$(NC)"
	# Serialize package execution to avoid port conflicts; shorten benchtime to avoid timeouts
	$(GOTEST) -p=1 -count=1 -tags '$(TEST_TAGS)' -benchtime=$(BENCHTIME) -bench=. -benchmem -run=^$$ ./pkg/... ./cmd/... ./internal/...

.PHONY: benchmark-quick
benchmark-quick: ## Run quick benchmarks (1 iteration per bench)
	@echo "$(BLUE)Running quick benchmarks...$(NC)"
	$(GOTEST) -p=1 -count=1 -tags '$(TEST_TAGS)' -benchtime=1x -bench=. -benchmem -run=^$$ ./pkg/... ./cmd/... ./internal/...

.PHONY: benchmark-full
benchmark-full: ## Run full-length benchmarks (default Go benchtime)
	@echo "$(BLUE)Running full-length benchmarks...$(NC)"
	$(GOTEST) -p=1 -count=1 -tags '$(TEST_TAGS)' -bench=. -benchmem -run=^$$ ./pkg/... ./cmd/... ./internal/...

.PHONY: benchmark-fips
benchmark-fips: ## Run benchmarks in FIPS mode
	@echo "$(BLUE)Running benchmarks in FIPS 140-3 mode...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_TEST_MODULE)$(NC)"
	GOFIPS140=$(FIPS_TEST_MODULE) $(GOTEST) -bench=. -benchmem -tags fips ./pkg/fips/...

##@ Code Quality

# fleet_runtime gates only test/integration/fleet_runtime, which runs from its
# own compose stack (integration-test-fleet-runtime) and so is in no other tag
# set; without it here nothing typechecked the suite and it rotted unseen
# (go-quicbaas#733).
INTEGRATION_VET_TAGS := integration fleet_runtime $(strip $(INTEGRATION_BUILD_TAGS)) $(TEST_EXTRA_TAGS)

# The scan that finds every package carrying an integration-tagged file. It is
# a text scan of the tracked files (milliseconds, no build, no network), the
# same instrument verify-naming uses, and it is DERIVED rather than listed
# because a listed scope is exactly what went stale: this target vetted
# `./test/...` alone while the daemon e2e suite in cmd/quicbaasd sat behind the
# same tag, vetted by nothing in Lint or anywhere else (go-quicbaas#686).
#
# `./...` under the integration tags is NOT the answer. It typechecks the
# unit-only packages in a configuration they never ship in -- every
# `//go:build !integration` helper has vanished -- and reports phantom errors
# (undefined buildMemoryStandaloneNode in pkg/server, undefined mockKVStoreForKMS
# in pkg/service), the same failure mode the tag-gated packages have under a
# bare `go vet ./...`.
INTEGRATION_VET_SCAN = git grep -lE '^//go:build integration([ &]|$$)' -- '*.go'

# The hardware tags gate code that needs a device to RUN but nothing to
# compile: pkcs11 (the HSM backend, seal strategy and local PIV session), tpm2
# (the swtpm seal suite) and gpu (the GPU control-loop suite). No other tag set
# names them, so no gate compiled that code and it rotted unseen through a
# go-xkms SecretValue migration and a control-loop API change. They are vetted
# together over the packages that carry a file enabled by one of them --
# derived by the same text scan as above, so a new hardware-gated package is
# covered without editing this list -- in the configuration each package ships
# in: the unit tag set outside ./test, the integration tag set inside it. The
# scan matches a POSITIVE use of a tag only; a `!gpu` stub is the default
# configuration and is already vetted by every other pass.
HARDWARE_VET_TAGS := pkcs11 gpu tpm2
HARDWARE_VET_SCAN = git grep -lE '^//go:build(.*[ (&|])?(pkcs11|gpu|tpm2)([ )&|]|$$)' -- '*.go'

# Every integration-tagged package is vetted; there is no exclusion list. The
# last excluded packages (pkg/backup, pkg/server, pkg/storage/file; pkg/sdlc
# before them, go-quicbaas#982) left it with their fixes (go-quicbaas#690), so a
# change that breaks one of them now fails this gate instead of rotting unseen.

# vet-integration is split (#3000) so CI runs the three passes as parallel
# jobs; `vet-integration` is their composition, in the same order with the
# same exit codes.
.PHONY: vet-integration vet-integration-tree vet-integration-hardware vet-integration-sdk
vet-integration: vet-integration-tree vet-integration-hardware vet-integration-sdk ## Typecheck every integration- and hardware-tagged package (the tags no unit gate compiles)

vet-integration-tree: ## Typecheck the integration tree and the integration-tagged packages outside ./test
	@echo "$(BLUE)Running go vet (integration tree)...$(NC)"
	$(GOCMD) vet -tags '$(INTEGRATION_VET_TAGS)' ./test/...
	@echo "$(BLUE)Running go vet (integration-tagged packages outside ./test)...$(NC)"
	@pkgs=$$($(INTEGRATION_VET_SCAN) | xargs -n1 dirname | sort -u | grep -v '^test/' | grep -v '^sdk/'); \
	test -n "$$pkgs" || { echo "$(RED)vet-integration: the build-tag scan matched no package -- it has rotted$(NC)"; exit 1; }; \
	scope=$$(printf '%s\n' "$$pkgs" | sed 's|^|./|; s|$$|/...|' | tr '\n' ' '); \
	echo "  $$scope"; \
	$(GOCMD) vet -tags '$(INTEGRATION_VET_TAGS)' $$scope

vet-integration-hardware: ## Typecheck the hardware-tagged unit and integration packages
	@echo "$(BLUE)Running go vet (hardware tags: $(HARDWARE_VET_TAGS))...$(NC)"
	@pkgs=$$($(HARDWARE_VET_SCAN) | xargs -n1 dirname | sort -u); \
	unit=$$(printf '%s\n' "$$pkgs" | grep -v '^test/' | sed 's|^|./|' | tr '\n' ' '); \
	integ=$$(printf '%s\n' "$$pkgs" | grep '^test/' | sed 's|^|./|' | tr '\n' ' '); \
	test -n "$$unit" -a -n "$$integ" || { echo "$(RED)vet-integration: the hardware-tag scan lost a tier (unit: '$$unit', integration: '$$integ') -- it has rotted$(NC)"; exit 1; }; \
	echo "  unit: $$unit"; \
	$(GOCMD) vet -tags '$(TEST_TAGS) $(HARDWARE_VET_TAGS)' $$unit || exit 1; \
	echo "  integration: $$integ"; \
	$(GOCMD) vet -tags '$(INTEGRATION_VET_TAGS) $(HARDWARE_VET_TAGS)' $$integ

vet-integration-sdk: ## Typecheck the Go SDK integration tree
	@echo "$(BLUE)Running go vet (Go SDK integration tree)...$(NC)"
	@# sdk/go is its own module, so its integration tree needs its own pass:
	@# the main module's `./...` cannot name it, and `make test-sdk-go` runs
	@# `go list ./... | grep -v /test/`, which drops it too.
	cd sdk/go && $(GOCMD) vet -tags integration ./test/...

.PHONY: lint
# vet-integration first: `make test` never compiles test/integration (it runs
# ./pkg/... ./cmd/... ./scripts/... without the tag), so a call site there that
# an API change broke surfaced only in CI's `make vet` (go-quicbaas#572, the
# stage-4 validator registry). A lane that runs `make lint` now typechecks it.
#
# verify-naming after it: the gate is a text scan of the tracked files
# (milliseconds, no build, no network), so a naming regression reports before
# the 20-minute golangci-lint pass rather than after it. This is why CI's Lint
# job needs no separate step for the gate. check-nolint is the same kind of
# text scan and runs early for the same reason.
#
# The gate is split in two (#1416) so each half fits inside one bounded call
# on a loaded node: `lint-pre` runs the prerequisites, `lint-go` runs
# golangci-lint alone. `lint` is their composition, in that order, with the
# same output and exit codes, so CI keeps calling `make lint`. Both halves
# share GOLANGCI_LINT_RECIPE below, so the timeout and the triage live once.
lint: lint-pre ## Run linters (naming gate + golangci-lint)
	$(GOLANGCI_LINT_RECIPE)

.PHONY: lint-pre
# 718 s wall on a lane node on 2026-10-16 (load average 52-95, warm build
# cache) -- still above one 600 s call there, so poll it rather than wait on
# it. Each prerequisite fits in one call on its own; measured one at a time on
# 2026-10-16 (load average 70-217): vet-integration 153 s, verify-naming and
# check-nolint about 1 s each, secure-analyzer-self-test 89 s (now three stage
# targets; its hardware stage runs only secure-analyzer-integration). secure-analyzer
# took 616 s, so it is split per tag set; see the times above its targets.
lint-pre: fmt-check vet-integration verify-naming check-nolint secure-analyzer secure-analyzer-self-test actionlint check-cloud-free verify-public-surface ## Run the lint prerequisites (fmt-check, vet-integration, naming, nolint, secure-analyzer, actionlint, cloud-free deps, public-surface guards)

.PHONY: actionlint
# actionlint with shellcheck over the workflows (ci-template v1.21 make lint;
# both ship in the devcontainer toolchain image). ACTIONLINT_FILES names the
# workflows held to it: ci.yml, release.yml (#3466) and release-on-push.yml
# (#3846).
ACTIONLINT_FILES ?= .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/release-on-push.yml
actionlint: ## Lint the GitHub Actions workflows with actionlint and shellcheck
	@actionlint $(ACTIONLINT_FILES)

.PHONY: lint-go
# 205 s wall on the same node right after lint-pre (load average 59-65,
# warm lint cache). A cold lint cache is far slower; see the --timeout note.
# LINT_BASE=<sha> [LINT_TIP=<sha>] lints only what the change touched (see
# LINT_BASE above); `make lint` and CI are not scoped.
lint-go: ## Run golangci-lint alone (the second half of `make lint`); LINT_BASE=<sha> LINT_TIP=<sha> lints only the touched packages and their importers
ifneq ($(strip $(LINT_BASE)),)
	@$(call scoped_make,LINT_BASE,LINT_TIP,'$(LINT_BUILD_TAGS)',lint-go,exit 0)
else
	$(GOLANGCI_LINT_RECIPE)
endif

.PHONY: lint-core
# #3000: CI's Lint job runs this; the vet and secure-analyzer passes of
# lint-pre run in their own jobs, so `lint-core` plus those jobs run exactly
# the checks of `make lint`.
lint-core: fmt-check verify-naming check-nolint actionlint check-cloud-free verify-public-surface ## Run the text checks, actionlint, the public-surface guards and golangci-lint (the Lint job's part of make lint)
	$(GOLANGCI_LINT_RECIPE)

# The cgroup v2 file the lint recipe reads its memory cap from; tests point
# it at a fixture.
LINT_MEMORY_MAX ?= /sys/fs/cgroup/memory.max

define GOLANGCI_LINT_RECIPE
	@echo "$(BLUE)Running linters...$(NC)"
	@test -x $(GOLINT) || (echo "$(RED)golangci-lint not installed. Run: make install-tools$(NC)" && exit 1)
	# 20m, not the template's 5m. This module is ~526k lines across ~1300 files
	# and every linter runs over the full tag set; on a contended runner the
	# pass took 16 minutes on 2026-08-14 and was killed by the deadline after
	# it had already printed "0 issues" -- a green analysis reported as a red
	# job. The budget exists to catch a hang, so it needs to sit above the
	# honest worst case rather than near the median.
	#
	# The exit code is triaged the way `vuln` and `gosec` already triage theirs.
	# A shell renders a signal death as 128+N, so an OOM kill leaves 137 -- and
	# without this, that is indistinguishable from golangci-lint reporting real
	# findings. Both are just "make: *** [lint] Error", which is how three kills
	# on 2026-08-26 (#154) read as lint failures on code that lints clean.
	# Memory bound (#2656). Go's heap target is about twice the live heap, and
	# the overflow runners cap the stage's container at 8g with no swap, so
	# the pass was killed there while it passes under a 16g bound. When the
	# container's cgroup v2 memory.max is a number, GOMEMLIMIT is three
	# quarters of it, so the GC collects before the cap; at 8 GiB or less the
	# analysis also runs two packages at a time, which bounds the live type
	# information. An unbounded container runs as before.
	@$(call lint_pkgs,LINT_BUILD_TAGS); \
	if [ -z "$$pkgs" ]; then $(call no_selected_pkgs,GO_LINT_PKGS); exit 0; fi; \
	mem=$$(cat $(LINT_MEMORY_MAX) 2>/dev/null); lim=; conc=; \
	case $$mem in ''|max|*[!0-9]*) ;; *) lim=GOMEMLIMIT=$$((mem / 4 * 3)); [ $$mem -gt 8589934592 ] || conc=--concurrency=2 ;; esac; \
	env $$lim $(GOLINT) run --timeout=20m $$conc --build-tags '$(LINT_BUILD_TAGS)' $$pkgs; rc=$$?; \
	if [ $$rc -eq 0 ]; then \
		exit 0; \
	elif [ $$rc -gt 128 ]; then \
		echo "$(RED)golangci-lint was KILLED by signal $$(($$rc - 128)) (exit $$rc) -- it did NOT report findings.$(NC)"; \
		echo "$(RED)This is the job container's memory cap, not a lint result: the linters hold the$(NC)"; \
		echo "$(RED)whole package graph and its type information live across ~1300 files, and the$(NC)"; \
		echo "$(RED)kill lands before any report is written. Re-run when the host is quieter, or$(NC)"; \
		echo "$(RED)raise the cap -- do not read this as a finding, and do not go looking through$(NC)"; \
		echo "$(RED)the diff for the cause.$(NC)"; \
		exit $$rc; \
	else \
		echo "$(RED)golangci-lint reported findings (exit $$rc)$(NC)"; \
		exit $$rc; \
	fi
endef

# COVER_PKGS is the package set `coverage` measures; narrow it to one package to
# exercise the gate (make coverage COVER_PKGS=./pkg/x COVERAGE_THRESHOLD=100).
COVER_PKGS ?= ./pkg/... ./cmd/... ./internal/...

# RACE_TIMEOUT is the per-package -timeout of every -race pass (`race` and
# `coverage`). pkg/iam alone takes 655s under contention, past Go's 10m
# default; see the note in the `race` recipe for the measurements.
RACE_TIMEOUT := 30m

# TAG_PASS_TIMEOUT is the per-package -timeout of the tag passes
# (test-minimal, test-standard, test-lean). pkg/server takes 254s under
# -race alone but over 600s in a tag pass sharing the runner, past 10m.
TAG_PASS_TIMEOUT ?= 20m

# The test stage is three pieces, so CI can run the slow -race pass as
# parallel shards and a developer runs the same targets in one go:
#   coverage-shard   one shard of the -race unit run, writing its profile
#   coverage-merge   joins the SHARDS profiles and gates the total (COVER_MIN)
#   coverage-passes  the TEST_CHECKS validations and COVERAGE_PASSES
# `make coverage` runs all three with a single shard. It runs the same
# TEST_CHECKS validations as `make test` first, so replacing `make test` with
# it keeps every check.
COVERAGE_PASSES := test-sdk-go test-minimal test-standard test-lean test-awskms test-tooling test-software-factory-worker

# coverage_shard_profile is shard $(1)'s profile in a run of SHARDS shards.
coverage_shard_profile = $(COVERAGE_DIR)/coverage-shard-$(1)-of-$(SHARDS).out

.PHONY: coverage
coverage: $(TEST_CHECKS) ## The CI test stage: unit tests with -race and coverage (fail below COVER_MIN, generated code excluded), then the Go SDK, the minimal/standard/lean tag passes, the AWS KMS seal pass, the tooling tests and the worker image package tests
	@$(MAKE) --no-print-directory coverage-shard SHARD=0 SHARDS=1
	@$(MAKE) --no-print-directory coverage-merge SHARDS=1
	@$(MAKE) --no-print-directory $(COVERAGE_PASSES)

# cover_shard_pkgs is the recipe fragment that leaves shard SHARD of SHARDS of
# the coverage-shard packages (narrowed by GO_TEST_PKGS) in the shell variable
# pkgs; under a set selection a shard may hold none.
cover_shard_pkgs = $(call go_packages,-tags '$(TEST_TAGS)' $(COVER_PKGS),/proto$$); \
	$(call narrow_pkgs,$(GO_TEST_PKGS),TEST_TAGS); \
	if [ -n "$$pkgs" ]; then $(call shard_packages,-tags '$(TEST_TAGS)',$(GO_TEST_PKGS)); fi

.PHONY: coverage-shard
# -count=1: CI restores a warm Go build cache (#3483), which speeds the build
# but must never replay a cached test result in place of a -race run.
coverage-shard: ## Run shard SHARD of SHARDS of the -race unit run, writing coverage/coverage-shard-SHARD-of-SHARDS.out
	@mkdir -p $(COVERAGE_DIR)
	@$(cover_shard_pkgs); \
	if [ -z "$$pkgs" ]; then $(call no_selected_pkgs,GO_TEST_PKGS); printf 'mode: atomic\n' >$(call coverage_shard_profile,$(SHARD)); exit 0; fi; \
	printf "$(BLUE)Coverage shard $(SHARD) of $(SHARDS): %s packages$(NC)\n" "$$(printf '%s\n' "$$pkgs" | wc -l)"; \
	GOTOOLCHAIN=go$(GO_VERSION) CGO_ENABLED=1 $(TEST_CPU_ENV) $(GOTEST) -race -count=1 $(TEST_CPU_FLAGS) -timeout=$(RACE_TIMEOUT) -tags '$(TEST_TAGS)' -coverprofile=$(call coverage_shard_profile,$(SHARD)) $$pkgs

# The shards hold disjoint packages, so their profiles join by concatenation:
# one mode line, then every shard's blocks. Every one of the SHARDS profiles
# must be present and share the mode line, or the total would be wrong.
.PHONY: coverage-merge
coverage-merge: ## Join the SHARDS coverage-shard profiles and fail below COVER_MIN (generated code excluded)
	@$(call check_shard,0,$(SHARDS)); \
	printf "$(BLUE)Merging $(SHARDS) coverage shard profiles...$(NC)\n"; \
	mode=""; i=0; \
	while [ $$i -lt $(SHARDS) ]; do \
		f=$(call coverage_shard_profile,$$i); \
		[ -s "$$f" ] || { echo "$(RED)$@: $$f is missing or empty (make coverage-shard SHARD=$$i SHARDS=$(SHARDS))$(NC)"; exit 1; }; \
		m=$$(head -1 "$$f"); \
		case "$$m" in mode:*) ;; *) echo "$(RED)$@: $$f does not start with a mode line$(NC)"; exit 1 ;; esac; \
		if [ -z "$$mode" ]; then mode=$$m; printf '%s\n' "$$mode" > $(COVERAGE_DIR)/coverage-raw.out; \
		elif [ "$$m" != "$$mode" ]; then echo "$(RED)$@: $$f has '$$m', shard 0 has '$$mode'$(NC)"; exit 1; fi; \
		tail -n +2 "$$f" >> $(COVERAGE_DIR)/coverage-raw.out; \
		i=$$((i + 1)); \
	done
	@printf "$(BLUE)Filtering out non-production code (generated, mocks, stubs, test helpers)...$(NC)\n"
	@head -1 $(COVERAGE_DIR)/coverage-raw.out > $(COVERAGE_DIR)/coverage.out
	@grep -v '\.pb\.go:' $(COVERAGE_DIR)/coverage-raw.out | \
		grep -v '_grpc\.pb\.go:' | \
		grep -v '/proto/' | \
		grep -v '/mocks/' | \
		grep -v '/integration/' | \
		grep -v 'mocks\.go:' | \
		grep -v '_stub\.go:' | \
		grep -v 'stub\.go:' | \
		grep -v 'test_helpers\.go:' | \
		grep -v '_test_helpers\.go:' | \
		grep -v '/testing\.go:' | \
		grep -v 'fixtures\.go:' | \
		tail -n +2 >> $(COVERAGE_DIR)/coverage.out || true
	@$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage.out -o $(COVERAGE_DIR)/coverage.html
	@echo "$(GREEN)Coverage report: $(COVERAGE_DIR)/coverage.html$(NC)"
	@echo ""
	@echo "$(GREEN)========================================$(NC)"
	@TOTAL=$$($(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage.out | grep total | awk '{print $$3}'); \
	echo "$(GREEN)  TOTAL COVERAGE: $$TOTAL$(NC)"
	@echo "$(GREEN)========================================$(NC)"
	@TOTAL=$$($(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage.out | grep total | awk '{print $$3}' | sed 's/%//'); \
	printf "$(BLUE)Coverage gate: %s%% (minimum %s%%)$(NC)\n" "$$TOTAL" "$(COVER_MIN)"; \
	if awk -v t="$$TOTAL" -v m="$(COVER_MIN)" 'BEGIN { exit !(t+0 < m+0) }'; then \
		printf "$(RED)FAIL: total coverage %s%% is below minimum %s%%$(NC)\n" "$$TOTAL" "$(COVER_MIN)"; \
		exit 1; \
	fi; \
	printf "$(GREEN)Coverage gate passed (%s%% >= %s%%)$(NC)\n" "$$TOTAL" "$(COVER_MIN)"

.PHONY: coverage-passes
coverage-passes: $(TEST_CHECKS) ## The test stage beside the coverage shards: the TEST_CHECKS validations, the Go SDK, the minimal/standard/lean tag passes, the AWS KMS seal pass, the tooling tests and the worker image package tests
	@$(MAKE) --no-print-directory $(COVERAGE_PASSES)

# CI's unit-pass matrix runs the work of coverage-passes: a `checks` leg (the
# TEST_CHECKS validations) plus one leg per UNIT_PASSES target, each
# `make <target>`. UNIT_PASSES is COVERAGE_PASSES with the minimal, standard
# and lean tag passes replaced by the filtered unit-pass-<set> targets, in the
# same order, and with unit-pass-integration-tagged added at the end (#3438).
# The race shards (coverage-shard) already test every COVER_PKGS package
# under TEST_TAGS with -race, so a tag pass over a package whose test binary
# compiles from the same files repeats that run exactly. A tag leg tests only
# the packages scripts/tagpasspkgs prints: those whose test binary (the
# package, its tests, or any non-standard dependency) compiles differently
# under the leg's tags than under TEST_TAGS with -race, plus those the race
# run does not test (only under the leg's tags, or /proto). An empty list is a
# pass: every package compiles as in the race run. The filter itself fails on
# any go list error. make coverage and coverage-passes still run the
# unfiltered passes; the coverage profile comes only from the race shards.
UNIT_PASSES := test-sdk-go unit-pass-minimal unit-pass-standard unit-pass-lean test-awskms test-tooling test-software-factory-worker unit-pass-integration-tagged

.PHONY: unit-pass-list
unit-pass-list: ## Print UNIT_PASSES, the CI unit-pass matrix legs besides checks (make <target>)
	@echo $(UNIT_PASSES)

# tag_pass_packages is a recipe fragment for $(call tag_pass_packages,TAGS):
# it leaves in the shell variable pkgs the COVER_PKGS packages to test under
# TAGS (see above), or exits 1, naming the target, when the filter fails.
tag_pass_packages = pkgs=$$(CGO_ENABLED=1 GOTOOLCHAIN=go$(GO_VERSION) $(GOCMD) run ./scripts/tagpasspkgs -ref-tags '$(TEST_TAGS)' -ref-race -ref-exclude '/proto$$' -tags '$(1)' $(COVER_PKGS)) || { echo "$(RED)$@: tagpasspkgs failed$(NC)"; exit 1; }

.PHONY: unit-pass-minimal unit-pass-standard unit-pass-lean
unit-pass-minimal: ## CI unit-passes leg: the minimal tag pass over the packages that compile differently from the -race run
	@$(call tag_pass_packages,$(MINIMAL_TEST_TAGS)); printf "$(BLUE)$@: %s packages compile differently from the -race run$(NC)\n" "$$(printf '%s' "$$pkgs" | wc -w)"; if [ -z "$$pkgs" ]; then echo "$@: every package compiles as in the -race run"; else $(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -timeout=$(TAG_PASS_TIMEOUT) -tags '$(MINIMAL_TEST_TAGS)' $$pkgs; fi

unit-pass-standard: ## CI unit-passes leg: the standard tag pass over the packages that compile differently from the -race run
	@$(call tag_pass_packages,$(STANDARD_TEST_TAGS)); printf "$(BLUE)$@: %s packages compile differently from the -race run$(NC)\n" "$$(printf '%s' "$$pkgs" | wc -w)"; if [ -z "$$pkgs" ]; then echo "$@: every package compiles as in the -race run"; else $(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -timeout=$(TAG_PASS_TIMEOUT) -tags '$(STANDARD_TEST_TAGS)' $$pkgs; fi

unit-pass-lean: ## CI unit-passes leg: the lean tag pass over the packages that compile differently from the -race run
	@$(call tag_pass_packages,$(LEAN_TEST_TAGS)); printf "$(BLUE)$@: %s packages compile differently from the -race run$(NC)\n" "$$(printf '%s' "$$pkgs" | wc -w)"; if [ -z "$$pkgs" ]; then echo "$@: every package compiles as in the -race run"; else $(TEST_CPU_ENV) $(GOTEST) $(TEST_CPU_FLAGS) -timeout=$(TAG_PASS_TIMEOUT) -tags '$(LEAN_TEST_TAGS)' $$pkgs; fi

# shard-packages prints shard SHARD of SHARDS of SHARD_PKGS under the tags
# SHARD_TAGS, one import path per line, for a workflow that runs go test
# itself (batch.yml's race-full). It deals packages as coverage-shard does.
SHARD_PKGS ?= $(COVER_PKGS)
SHARD_TAGS ?= $(TEST_TAGS)

.PHONY: shard-packages
shard-packages: ## Print shard SHARD of SHARDS of SHARD_PKGS (tags SHARD_TAGS), one package per line
	@$(call go_packages,-tags '$(SHARD_TAGS)' $(SHARD_PKGS),/proto$$); \
	$(call shard_packages,-tags '$(SHARD_TAGS)'); \
	printf '%s\n' "$$pkgs"

.PHONY: go-test-pkgs go-lint-pkgs coverage-shard-pkgs
go-test-pkgs: ## Print the packages test and race run (GO_TEST_PKGS narrows them)
	@$(test_pkgs); echo test: $$pkgs
	@$(race_pkgs); echo race: $$pkgs

go-lint-pkgs: ## Print the packages golangci-lint and the vet passes run (GO_LINT_PKGS narrows them)
	@$(call lint_pkgs,LINT_BUILD_TAGS); echo lint: $$pkgs
	@$(call lint_pkgs,TEST_TAGS); echo vet: $$pkgs
	@$(call lint_pkgs,MINIMAL_TEST_TAGS); echo vet-minimal: $$pkgs
	@$(call lint_pkgs,DESKTOP_TEST_TAGS); echo vet-desktop: $$pkgs

coverage-shard-pkgs: ## Print shard SHARD of SHARDS of the coverage-shard packages, one per line
	@$(cover_shard_pkgs); [ -z "$$pkgs" ] || printf '%s\n' "$$pkgs"

# ==============================================================================
# Coverage Gate (hard threshold — mirrors go-qrdb's COVER_MIN / check-coverage)
# ==============================================================================
# COVER_MIN is the hard floor for total unit-test coverage. `coverage` fails
# the build (exit 1) when aggregate coverage across COVER_PKGS drops below it,
# after excluding generated *.pb.go, mocks, stubs, and test helpers from the
# profile. ci-template passes the floor as COVERAGE_THRESHOLD.
#
# Threshold choice: the project goal is 90% (see CLAUDE.md). Measured live
# total on 2026-08-03 was 91.5%, so the floor sits at the goal itself with
# ~1.5pt headroom for normal churn.
COVERAGE_THRESHOLD ?= 90
COVER_MIN ?= $(COVERAGE_THRESHOLD)

# check-coverage is the gate's older name; coverage enforces the floor itself.
.PHONY: check-coverage
check-coverage: coverage ## Fail the build when total coverage is below COVER_MIN

.PHONY: coverage-fips
coverage-fips: ## Generate coverage report for FIPS mode
	@echo "$(BLUE)Generating FIPS coverage report...$(NC)"
	@echo "$(YELLOW)Using GOFIPS140=$(FIPS_TEST_MODULE)$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) GOFIPS140=$(FIPS_TEST_MODULE) $(GOTEST) -coverprofile=$(COVERAGE_DIR)/coverage-fips.out -tags fips ./pkg/fips/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-fips.out -o $(COVERAGE_DIR)/coverage-fips.html
	@echo "$(GREEN)FIPS coverage report: $(COVERAGE_DIR)/coverage-fips.html$(NC)"
	@echo "$(BLUE)Total FIPS coverage:$(NC)"
	@$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-fips.out | grep total | awk '{print "  " $$3}'

.PHONY: coverage-report
coverage-report: coverage ## Show coverage in browser
	@which xdg-open > /dev/null 2>&1 && xdg-open $(COVERAGE_DIR)/coverage.html || \
	which open > /dev/null 2>&1 && open $(COVERAGE_DIR)/coverage.html || \
	echo "$(YELLOW)Coverage report generated at $(COVERAGE_DIR)/coverage.html$(NC)"

# Rules gosec may skip repo-wide. devops.md §8: every entry carries a written
# reason, checked against the code. .github/workflows/ci.yml runs this same
# target, so there is no second copy of this list to keep in sync.
#
# Anything NOT listed here is resolved at the site instead, with a `#nosec Gxxx
# -- reason` annotation naming why that specific line is safe. Per-site beats
# repo-wide: a blanket exclude also hides the next occurrence, which nobody
# reviewed. G402 (TLS config) and G407 (hardcoded IV/nonce) were on this list
# and matched zero sites; they were removed rather than left as standing
# permission for a finding that has never been examined.
#
#   G115 integer overflow on conversion. 472 sites, and the rule cannot see
#        the bounds check: the conversions it flags are guarded on the same
#        value (frame/entry sizes against their Max constants, ports against
#        65535) immediately above the cast.
#   G117 exported struct field matching a secret-ish name. Fires on the
#        credential and token types the IAM and OAuth2 surfaces exist to
#        model -- naming a field `Token` is the point, not a leak.
#   G204 subprocess launched with a variable. Every site is an operator-
#        supplied command in the agent deploy and orchestrator paths, quoted
#        through shellQuote and never interpolated into `sh -c`.
#   G304 file inclusion via variable. Config, certificate and data-directory
#        paths come from the server's own config, not from request input.
#   G404 math/rand. Retry/backoff jitter only (pkg/rag/pipeline/retry.go,
#        examples/timeseries). Jitter must be cheap and merely unpredictable
#        enough to desynchronize retries; it is not a security primitive.
#   G703 path traversal via taint analysis. Two sites, neither on a request
#        path, both re-validated 2026-08-26 against gosec v2.29.0 AND v2.28.0
#        -- identical findings under both, so this does not turn on the
#        scanner version.
#        scripts/protoannotate/main.go globs a HARDCODED constant (protoDir =
#        "api/proto"); it is a build-time source rewriter that takes no
#        external input and ships in no binary.
#        cmd/quicbaas/canonical_auth_login.go stats a client-cert path read
#        from one of four named env vars, expanding a leading "~" and nothing
#        else. The environment belongs to the user already running the CLI --
#        anyone who can set it can already execute as that user -- and os.Stat
#        only probes existence, never opening the file.
#        Deliberately NOT "the same paths as G304": neither site is server
#        config. Do not extend this entry to a site reachable from a request.
#   G704 SSRF via taint analysis. The flagged requests are the federation and
#        ACME clients calling endpoints from stored provider configuration.
GOSEC_EXCLUDE := G115,G117,G204,G304,G404,G703,G704

.PHONY: gosec
gosec: ## Run gosec security scanner
	@echo "$(BLUE)Running security analysis with gosec...$(NC)"
	@mkdir -p $(BUILD_DIR)
	@GOSEC_BIN=$$(command -v gosec 2>/dev/null || echo "$$HOME/go/bin/gosec"); \
	if [ ! -x "$$GOSEC_BIN" ]; then \
		echo "$(RED)gosec not found$(NC)"; \
		echo "$(YELLOW)Install with: make install-gosec$(NC)"; \
		exit 1; \
	fi; \
	$$GOSEC_BIN -concurrency 4 -exclude=$(GOSEC_EXCLUDE) -severity medium -confidence medium \
		-exclude-dir=test -exclude-dir=testdata -exclude-dir=vendor -exclude-dir=sdk -exclude-dir=.tmp -exclude-dir=.deps \
		-exclude-generated \
		-tags "$$(echo '$(LINT_BUILD_TAGS)' | tr ' ' ',')" \
		-fmt=sarif -out=$(BUILD_DIR)/gosec.sarif -stdout -verbose=text ./...; rc=$$?; \
	if [ $$rc -eq 0 ]; then \
		echo "$(GREEN)Security scan complete - no issues found$(NC)"; \
	elif [ $$rc -gt 128 ]; then \
		echo "$(RED)gosec was KILLED by signal $$(($$rc - 128)) (exit $$rc) -- it did NOT report a finding.$(NC)"; \
		echo "$(RED)A shell renders a signal death as 128+N, and the old '|| exit 1' here collapsed$(NC)"; \
		echo "$(RED)that into the same red as real findings -- someone then hunts a vulnerability$(NC)"; \
		echo "$(RED)that was never reported. This is memory pressure in the job container.$(NC)"; \
		echo "$(RED)Re-run when the host is quieter; confirm locally before treating it as a finding.$(NC)"; \
		exit $$rc; \
	else \
		echo "$(RED)Security issues found (SARIF: $(BUILD_DIR)/gosec.sarif)$(NC)"; \
		exit $$rc; \
	fi

VULN_ALLOWLIST := scripts/vuln-allowlist.txt
.PHONY: vuln
vuln: ## Run govulncheck; fail on a reachable advisory not on scripts/vuln-allowlist.txt, or a stale entry
	@echo "$(BLUE)Running vulnerability scan with govulncheck...$(NC)"
	@GOVULNCHECK_BIN=$$(command -v govulncheck 2>/dev/null || echo "$$HOME/go/bin/govulncheck"); \
	if [ -x "$$GOVULNCHECK_BIN" ]; then \
		out=$$(mktemp); trap 'rm -f "$$out"' EXIT; \
		$$GOVULNCHECK_BIN -format json ./... > "$$out"; rc=$$?; \
		if [ $$rc -gt 128 ]; then \
			echo "$(RED)govulncheck was KILLED by signal $$(($$rc - 128)) (exit $$rc) -- it did NOT report a vulnerability.$(NC)"; \
			echo "$(RED)On a 16 GB job container this is the memory cap: govulncheck holds the whole$(NC)"; \
			echo "$(RED)package graph and its SSA live, which GOMEMLIMIT cannot collect. Re-run when$(NC)"; \
			echo "$(RED)the host is quieter, or raise the cap -- do not read this as a finding.$(NC)"; \
			exit $$rc; \
		elif [ $$rc -ne 0 ]; then \
			echo "$(RED)govulncheck failed (exit $$rc)$(NC)"; \
			exit $$rc; \
		fi; \
		$(GOCMD) run ./scripts/vulnallow $(VULN_ALLOWLIST) < "$$out"; rc=$$?; \
		if [ $$rc -eq 0 ]; then \
			echo "$(GREEN)Vulnerability scan complete$(NC)"; \
		else \
			echo "$(RED)govulncheck found reachable vulnerabilities not on $(VULN_ALLOWLIST)$(NC)"; \
			exit $$rc; \
		fi; \
	else \
		echo "$(YELLOW)govulncheck not found$(NC)"; \
		echo "$(YELLOW)Install with: make install-govulncheck$(NC)"; \
		exit 1; \
	fi

.PHONY: trivy
# test/ and examples/ are excluded: neither ships, and their fixtures and
# throwaway dependencies would otherwise dominate the report. bin/, build/ and
# data/ are gitignored local artifacts that are not in a CI checkout at all --
# data/ in particular holds a locally generated server key that the secret
# scanner would flag on every run. The certs skip-file keeps the secret scanner
# off the committed test TLS material.
trivy: ## Run Trivy vulnerability scanner on filesystem
	@echo "$(BLUE)Running Trivy vulnerability scan...$(NC)"
	@if ! command -v trivy >/dev/null 2>&1; then \
		echo "$(RED)trivy not found$(NC)"; \
		echo "$(YELLOW)Install with: make install-trivy$(NC)"; \
		exit 1; \
	fi; \
	trivy fs --scanners vuln,secret --severity CRITICAL,HIGH --exit-code 1 \
		--skip-dirs test --skip-dirs examples --skip-dirs bin --skip-dirs build \
		--skip-dirs data \
		--skip-files 'pkg/server/certs/*.key' . && \
	echo "$(GREEN)Trivy scan complete - no critical/high vulnerabilities found$(NC)"

# The images this Makefile builds that also ship: the daemon and its FIPS
# variant. The CLI image (Dockerfile.cli) has no Makefile build target; it and
# these two are gated in .github/workflows/release.yml before push.
TRIVY_IMAGES := $(DOCKER_IMAGE):$(DOCKER_TAG_RUN) $(DOCKER_IMAGE):$(DOCKER_FIPS_TAG)

.PHONY: trivy-image
# Mirrors the gate in the ci.yml docker job so the same failure reproduces
# locally (devops.md §4). Not a prerequisite of `security`: it builds images,
# which needs a Docker daemon and many minutes.
trivy-image: image-build image-build-fips ## Build the shipped images and scan each with Trivy
	@echo "$(BLUE)Running Trivy vulnerability scan on Docker images...$(NC)"
	@if command -v trivy >/dev/null 2>&1; then \
		rc=0; \
		for img in $(TRIVY_IMAGES); do \
			echo "$(BLUE)  Scanning $$img...$(NC)"; \
			trivy image --severity CRITICAL,HIGH --exit-code 1 --no-progress "$$img" || rc=1; \
		done; \
		if [ $$rc -ne 0 ]; then \
			echo "$(RED)Trivy found CRITICAL/HIGH findings$(NC)"; \
			exit 1; \
		fi; \
		echo "$(GREEN)Trivy image scan complete$(NC)"; \
	else \
		echo "$(YELLOW)trivy not found - skipping image scan$(NC)"; \
		echo "$(YELLOW)Install with: make install-trivy$(NC)"; \
	fi

# THE MERGE-RESULT TEST IMAGE'S SCAN. devops.md section 8 gates `trivy image`
# on EVERY image this repository builds -- "CI, release, builder", not only the
# ones that ship -- so the image `integration-test-merge-result` builds is
# scanned before anything is run from it.
#
# It is not in TRIVY_IMAGES and cannot be. That list names two images that
# persist under a fixed tag, and `trivy-image` builds them itself; this one
# carries no tag at all, exists only for the length of the target that builds
# it, and is removed by that target's EXIT trap. So the image arrives here as
# the id that build wrote, which is also what makes the scan and the run
# provably the same image. Trivy resolves a bare image id through its own
# <image_id> fallback, so the scan needs no name either.
#
# --ignore-unfixed on the OS layer is the 2026-08-14 ratification in section 8:
# an alpine base carries advisories with no fix to take, and a gate that is
# permanently red trains people to ignore it. A CRITICAL or HIGH that HAS a fix
# still fails this target, and with it `integration-test-merge-result` and the
# CI job that runs it.
#
# Trivy runs from its own image over the daemon socket when no CLI is
# installed, for the reason ci.yml's docker job records: trivy-action installs
# itself through a nested checkout that a self-hosted runner resolves against
# its own server. That socket bind is NOT the act_runner mount trap
# `integration-test-merge-result` describes -- /var/run/docker.sock is the same
# path on the host and inside the job container, which is why the docker job's
# own Trivy gate already works this way.
#
# IT FAILS WHEN NO SCANNER CAN BE REACHED. `trivy-image` above warns and
# returns 0, which is survivable for a target a human runs on purpose; this one
# is a mandatory gate in a CI job's path, and a gate that skips itself when its
# tool is missing reports green over an image nothing read.
MERGE_RESULT_IMAGE_ID ?=

.PHONY: trivy-image-merge-result
trivy-image-merge-result: ## Scan the merge-result test image (MERGE_RESULT_IMAGE_ID=<image id>, set by integration-test-merge-result)
	@if [ -z "$(MERGE_RESULT_IMAGE_ID)" ]; then \
		echo "$(RED)MERGE_RESULT_IMAGE_ID is required$(NC)"; \
		echo "$(YELLOW)Run 'make integration-test-merge-result', which builds the image and passes its id here$(NC)"; \
		exit 1; \
	fi
	@echo "$(BLUE)Scanning the merge-result test image with Trivy...$(NC)"
	@if command -v trivy >/dev/null 2>&1; then \
		trivy image --severity CRITICAL,HIGH --ignore-unfixed --exit-code 1 \
			--no-progress --format table "$(MERGE_RESULT_IMAGE_ID)"; \
	elif command -v $(DOCKER) >/dev/null 2>&1; then \
		$(DOCKER) run --rm \
			-v /var/run/docker.sock:/var/run/docker.sock \
			aquasec/trivy:latest image \
				--severity CRITICAL,HIGH \
				--ignore-unfixed \
				--exit-code 1 \
				--no-progress \
				--format table \
				"$(MERGE_RESULT_IMAGE_ID)"; \
	else \
		echo "$(RED)No scanner available: install Trivy with 'make install-trivy', or install Docker$(NC)"; \
		exit 1; \
	fi
	@echo "$(GREEN)✓ Merge-result test image scan clean (no fixable CRITICAL/HIGH)$(NC)"

.PHONY: modverify
modverify: ## Verify module integrity against go.sum
	@echo "$(BLUE)Verifying module integrity...$(NC)"
	@$(GOCMD) mod verify

.PHONY: race
race: ## Run tests with race detector
	@echo "$(BLUE)Running race detector tests...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	# RACE_TIMEOUT is 30m, not 10m. -timeout is PER PACKAGE, and pkg/iam alone measured 570.9s
	# cache-cold on an idle host on 2026-09-08 -- under 30 seconds of headroom
	# in a 10m budget, and 655s on a loaded one, where the deadline panicked
	# the package and took the whole target red. A budget exists to catch a
	# hang, so it belongs well above the honest worst case rather than beside
	# it. Do not buy headroom by trimming the package set: every package races.
	@$(race_pkgs); \
	if [ -z "$$pkgs" ]; then $(call no_selected_pkgs,GO_TEST_PKGS); exit 0; fi; \
	CGO_ENABLED=1 $(TEST_CPU_ENV) $(GOCMD) test -race $(TEST_CPU_FLAGS) $(BUILD_TAGS_ARG) -timeout=$(RACE_TIMEOUT) $$pkgs || \
		(echo "$(RED)Race detector found issues$(NC)" && exit 1)
	@echo "$(GREEN)Race detector tests passed$(NC)"

.PHONY: security
# The full devops.md §8 suite. Container images are scanned separately by
# `make trivy-image`, which builds them.
security: gosec vuln modverify trivy ## Full §8 suite (gosec, govulncheck, go mod verify, trivy fs)
	@echo "$(GREEN)All security scans passed$(NC)"
	@echo "$(YELLOW)Note: container images are scanned separately - run 'make trivy-image'$(NC)"

.PHONY: security-scan
security-scan: security ## Alias for `security` (kept for existing muscle memory)

##@ Docker

.PHONY: image-build
image-build: ## Build the product Docker image
	@echo "$(BLUE)Building Docker image...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	$(DOCKER) buildx build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" --label $(DOCKER_RUN_LABEL) -t $(DOCKER_IMAGE):$(DOCKER_TAG_RUN) -t $(DOCKER_IMAGE):$(DOCKER_LATEST_TAG) .
	@echo "$(GREEN)Docker image built: $(DOCKER_IMAGE):$(DOCKER_TAG_RUN)$(NC)"

.PHONY: image-build-dev
image-build-dev: ## Build development Docker image
	@echo "$(BLUE)Building development Docker image...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	$(DOCKER) buildx build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" --label $(DOCKER_RUN_LABEL) -f test/integration/Dockerfile.dev -t $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) .

.PHONY: image-build-fips
image-build-fips: ## Build FIPS 140-3 Docker image
	@echo "$(BLUE)Building FIPS 140-3 Docker image...$(NC)"
	@echo "$(YELLOW)Go Cryptographic Module $(FIPS_MODULE), read by Dockerfile.fips$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	$(DOCKER) buildx build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" --label $(DOCKER_RUN_LABEL) $(if $(DEVCACHE_APT_PROXY),--secret id=devcache_apt_proxy$(WORKER_COMMA)env=DEVCACHE_APT_PROXY) -f Dockerfile.fips -t $(DOCKER_IMAGE):$(DOCKER_FIPS_TAG) .
	@echo "$(GREEN)FIPS Docker image built: $(DOCKER_IMAGE):$(DOCKER_FIPS_TAG)$(NC)"

.PHONY: docker-build-devcontainer
docker-build-devcontainer: ## Build devcontainer image
	@echo "$(BLUE)Building devcontainer image...$(NC)"
	$(DOCKER) buildx build --label $(DOCKER_RUN_LABEL) -f .devcontainer/Dockerfile -t $(DOCKER_IMAGE)-devcontainer:$(DOCKER_LATEST_TAG) .
	@echo "$(GREEN)Devcontainer image built: $(DOCKER_IMAGE)-devcontainer:$(DOCKER_LATEST_TAG)$(NC)"

.PHONY: docker-build-integration
docker-build-integration: ## Build integration test images
	@echo "$(BLUE)Building integration test images...$(NC)"
ifneq ($(strip $(BUILD_TAGS)),)
	@echo "$(YELLOW)Build tags: $(INTEGRATION_BUILD_TAGS)$(NC)"
endif
	$(DOCKER) buildx build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" --label $(DOCKER_RUN_LABEL) -f test/integration/Dockerfile -t $(DOCKER_IMAGE)-integration-test:$(DOCKER_LATEST_TAG) .
	$(DOCKER) buildx build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" --label $(DOCKER_RUN_LABEL) -f test/integration/Dockerfile.node -t $(DOCKER_IMAGE)-integration-node:$(DOCKER_LATEST_TAG) .
	@echo "$(GREEN)Integration test images built$(NC)"

# ==============================================================================
# The Software Factory worker image
# ==============================================================================
#
# The image a project binding's `worker.image` names: where an sdlc job's one
# worker session runs, and where the runner's checkout, verification and
# publish commands are exec'd. See deployments/agents/software-factory-worker/
# Dockerfile for what is in it and why, and docs/software-factory/
# worker-image.md for how it is kept current.
#
# IT IS BUILT FOR THE UID THAT WILL RUN IT. The ACP spawn runs a sandboxed
# session as the daemon's own uid:gid, and musl resolves users from
# /etc/passwd alone — an image with no entry for that uid cannot sign a commit,
# because ssh-keygen refuses to start. So the build passes the building user's
# ids; an operator building for a daemon that runs as someone else overrides
# WORKER_IMAGE_UID / WORKER_IMAGE_GID.
#
# IT IS BUILT WITH THIS REPOSITORY'S TOOL PINS (pkg/version/toolchain.mk), so
# the worker reaches the same lint and scan verdicts as CI (#772) -- including
# actionlint and shellcheck, where a project's `make lint` lints workflows
# (#1039).
#
# THE AGENT CLIS ARE PINNED TOO, in $(WORKER_IMAGE_DIR)/versions.lock (the
# lock the nightly worker-image workflow builds from), and these pins are the
# ones that MOVE. A manual build installs exactly CLAUDE_CODE_VERSION,
# CODEX_VERSION and GEMINI_CLI_VERSION as the lock gives them; the daemon's
# worker image refresh (pkg/sdlc/workerimage) rebuilds the same Dockerfile with
# whatever newer versions the npm registry publishes, gates the result and
# rebinds projects to it. Override them on the command line to build a newer
# image by hand:
#
#   make build-worker-image CLAUDE_CODE_VERSION=2.1.293 CODEX_VERSION=0.161.0 GEMINI_CLI_VERSION=0.64.0
#
# THE TAG NAMES THE CONTENTS: <version>-cc<claude-code>-cx<codex>, the same
# content tag the refresh uses (softwarefactoryworker.Build.Tag), so a manual
# build and a refresh of the same inputs are the same image name, and a newer
# CLI never overwrites the tag a binding may be rolled back to. The plain
# :$(DOCKER_TAG) tag is kept alongside as "the last image built by hand".
WORKER_IMAGE_DIR := deployments/agents/software-factory-worker
WORKER_IMAGE_REPO := $(DOCKER_IMAGE)-software-factory-worker
WORKER_IMAGE_UID ?= $(shell id -u)
WORKER_IMAGE_GID ?= $(shell id -g)
WORKER_IMAGE_LOCK := $(WORKER_IMAGE_DIR)/versions.lock
worker_image_lock = $(strip $(shell sed -n 's/^$(1)=//p' $(WORKER_IMAGE_LOCK)))
CLAUDE_CODE_VERSION ?= $(call worker_image_lock,CLAUDE_CODE_VERSION)
CODEX_VERSION ?= $(call worker_image_lock,CODEX_VERSION)
GEMINI_CLI_VERSION ?= $(call worker_image_lock,GEMINI_CLI_VERSION)
ifeq ($(and $(CLAUDE_CODE_VERSION),$(CODEX_VERSION),$(GEMINI_CLI_VERSION)),)
$(error $(WORKER_IMAGE_LOCK) must set CLAUDE_CODE_VERSION, CODEX_VERSION and GEMINI_CLI_VERSION)
endif
WORKER_IMAGE_TAG := $(DOCKER_TAG)-cc$(CLAUDE_CODE_VERSION)-cx$(CODEX_VERSION)
# WORKER_IMAGE_REGISTRY is where `make push-worker-image` publishes, as
# host[:port]/owner/name. It has no default: the registry is the operator's.
WORKER_IMAGE_REGISTRY ?=

# DEVCACHE_GOPROXY / DEVCACHE_NPM_REGISTRY / DEVCACHE_APT_PROXY: the fleet's
# dev caches (../handbook/software/conventions/devops.md section 2a). NEVER
# given a value here -- an operator off the fleet leaves them unset and the
# build behaves exactly as it always has. `export` with no value passes
# through whatever the caller's environment or command line already set,
# without writing a host, port or path into this file. Each reaches the build
# as a BuildKit secret, and only when set: a build arg is recorded with its
# value in the published image's history, a secret is in no layer and no
# history entry.
export DEVCACHE_GOPROXY
export DEVCACHE_NPM_REGISTRY
export DEVCACHE_APT_PROXY

WORKER_COMMA := ,

.PHONY: build-worker-image
build-worker-image: ## Build the Software Factory worker image (quicbaas-software-factory-worker:<version>-cc<claude>-cx<codex>)
	@echo "$(BLUE)Building the Software Factory worker image ($(WORKER_IMAGE_LOCAL_REF))...$(NC)"
	DOCKER_BUILDKIT=1 $(DOCKER) build --pull \
		--build-arg GO_VERSION=$(GO_VERSION) \
		--build-arg GOLANGCI_VERSION=$(GOLANGCI_VERSION) \
		--build-arg GOSEC_VERSION=$(GOSEC_VERSION) \
		--build-arg GOVULNCHECK_VERSION=$(GOVULNCHECK_VERSION) \
		--build-arg ACTIONLINT_VERSION=$(ACTIONLINT_VERSION) \
		--build-arg SHELLCHECK_VERSION=$(SHELLCHECK_VERSION) \
		--build-arg SHELLCHECK_SHA256_X86_64=$(SHELLCHECK_SHA256_X86_64) \
		--build-arg SHELLCHECK_SHA256_AARCH64=$(SHELLCHECK_SHA256_AARCH64) \
		--build-arg GOPLS_VERSION=$(GOPLS_VERSION) \
		--build-arg GO_TOOL_DEPENDENCY_FLOORS="$(GO_TOOL_DEPENDENCY_FLOORS)" \
		--build-arg SERENA_VERSION=$(SERENA_VERSION) \
		--build-arg SERENA_DEPENDENCY_FLOORS="$(SERENA_DEPENDENCY_FLOORS)" \
		--build-arg OPENCODE_VERSION=$(OPENCODE_VERSION) \
		--build-arg OPENCODE_SHA256_X86_64=$(OPENCODE_SHA256_X86_64) \
		--build-arg OPENCODE_SHA256_AARCH64=$(OPENCODE_SHA256_AARCH64) \
		--build-arg GH_VERSION=$(GH_VERSION) \
		--build-arg GH_SHA256_X86_64=$(GH_SHA256_X86_64) \
		--build-arg GH_SHA256_AARCH64=$(GH_SHA256_AARCH64) \
		--build-arg GITLEAKS_VERSION=$(GITLEAKS_VERSION) \
		--build-arg PROTOC_VERSION=$(PROTOC_VERSION) \
		--build-arg PROTOC_SHA256_X86_64=$(PROTOC_SHA256_X86_64) \
		--build-arg PROTOC_SHA256_AARCH64=$(PROTOC_SHA256_AARCH64) \
		--build-arg PROTOC_GEN_GO_VERSION=$(PROTOC_GEN_GO_VERSION) \
		--build-arg PROTOC_GEN_GO_GRPC_VERSION=$(PROTOC_GEN_GO_GRPC_VERSION) \
		--build-arg NODE_VERSION=$(NODE_VERSION) \
		--build-arg NODE_SHA256_X86_64=$(NODE_SHA256_X86_64) \
		--build-arg NODE_SHA256_AARCH64=$(NODE_SHA256_AARCH64) \
		--build-arg NPM_VERSION=$(NPM_VERSION) \
		--build-arg UV_VERSION=$(UV_VERSION) \
		--build-arg UV_SHA256_X86_64=$(UV_SHA256_X86_64) \
		--build-arg UV_SHA256_AARCH64=$(UV_SHA256_AARCH64) \
		--build-arg PYRIGHT_VERSION=$(PYRIGHT_VERSION) \
		--build-arg TYPESCRIPT_VERSION=$(TYPESCRIPT_VERSION) \
		--build-arg TYPESCRIPT_LANGUAGE_SERVER_VERSION=$(TYPESCRIPT_LANGUAGE_SERVER_VERSION) \
		--build-arg BASH_LANGUAGE_SERVER_VERSION=$(BASH_LANGUAGE_SERVER_VERSION) \
		--build-arg YAML_LANGUAGE_SERVER_VERSION=$(YAML_LANGUAGE_SERVER_VERSION) \
		--build-arg RUBY_LSP_VERSION=$(RUBY_LSP_VERSION) \
		--build-arg CLANGD_VERSION=$(CLANGD_VERSION) \
		--build-arg CLANGD_SHA256_X86_64=$(CLANGD_SHA256_X86_64) \
		--build-arg RUST_ANALYZER_VERSION=$(RUST_ANALYZER_VERSION) \
		--build-arg RUST_ANALYZER_SHA256_X86_64=$(RUST_ANALYZER_SHA256_X86_64) \
		--build-arg RUST_ANALYZER_SHA256_AARCH64=$(RUST_ANALYZER_SHA256_AARCH64) \
		--build-arg MARKSMAN_VERSION=$(MARKSMAN_VERSION) \
		--build-arg MARKSMAN_SHA256_X86_64=$(MARKSMAN_SHA256_X86_64) \
		--build-arg MARKSMAN_SHA256_AARCH64=$(MARKSMAN_SHA256_AARCH64) \
		--build-arg OPENJDK_MAJOR=$(OPENJDK_MAJOR) \
		--build-arg CLAUDE_CODE_VERSION=$(CLAUDE_CODE_VERSION) \
		--build-arg CODEX_VERSION=$(CODEX_VERSION) \
		--build-arg GEMINI_CLI_VERSION=$(GEMINI_CLI_VERSION) \
		--build-arg QUICBAAS_VERSION=$(VERSION) \
		--build-arg AGENT_UID=$(WORKER_IMAGE_UID) \
		--build-arg AGENT_GID=$(WORKER_IMAGE_GID) \
		$(if $(DEVCACHE_GOPROXY),--secret id=devcache_goproxy$(WORKER_COMMA)env=DEVCACHE_GOPROXY) \
		$(if $(DEVCACHE_NPM_REGISTRY),--secret id=devcache_npm_registry$(WORKER_COMMA)env=DEVCACHE_NPM_REGISTRY) \
		$(if $(DEVCACHE_APT_PROXY),--secret id=devcache_apt_proxy$(WORKER_COMMA)env=DEVCACHE_APT_PROXY) \
		-f $(WORKER_IMAGE_DIR)/Dockerfile \
		--label $(DOCKER_RUN_LABEL) \
		-t $(WORKER_IMAGE_REPO):$(WORKER_IMAGE_TAG) \
		-t $(WORKER_IMAGE_REPO):$(DOCKER_TAG_RUN) \
		$(WORKER_IMAGE_DIR)
	@echo "$(GREEN)✓ $(WORKER_IMAGE_LOCAL_REF)$(NC)"

# THE PROBES ARE GO, AND THEY ARE THE REFRESH GATE'S PROBES. Each one — the
# toolchain on the login PATH and a signed commit, serena's MCP handshake and a
# symbol read in every baked-in language from an empty HOME with no network, a
# real lint, full control of the container,
# and a bind-mounted write owned by the spawning uid — is defined once, with
# the reason it exists, in deployments/agents/software-factory-worker/
# probes.go. This target and the daemon's worker image refresh both run that
# one list, so an image certified here and an image the factory promotes by
# itself pass the same bar.
.PHONY: test-worker-image
test-worker-image: build-worker-image ## Build the worker image and run its probes (the refresh gate's probes)
	@echo "$(BLUE)Probing $(WORKER_IMAGE_LOCAL_REF) as uid $(WORKER_IMAGE_UID):$(WORKER_IMAGE_GID)...$(NC)"
	$(GOCMD) run ./$(WORKER_IMAGE_DIR)/probe \
		-image $(WORKER_IMAGE_LOCAL_REF) \
		-base $(VERSION) \
		-claude-code $(CLAUDE_CODE_VERSION) \
		-codex $(CODEX_VERSION) \
		-gemini $(GEMINI_CLI_VERSION) \
		-uid $(WORKER_IMAGE_UID) \
		-gid $(WORKER_IMAGE_GID)
	@echo "$(GREEN)✓ $(WORKER_IMAGE_LOCAL_REF) passed every probe$(NC)"

# The worker image's Go package -- its Dockerfile, pins, labels, probes and
# fixtures -- unit-tested without an engine. test-% reaches only pkg/ and cmd/.
# CI runs it as its own unit-pass matrix leg; make coverage runs it through
# COVERAGE_PASSES.
.PHONY: test-software-factory-worker
test-software-factory-worker: ## Run the worker image package's unit tests (no container engine)
	$(TEST_CPU_ENV) $(GOTEST) -v $(TEST_CPU_FLAGS) -timeout=5m ./$(WORKER_IMAGE_DIR)/...

# EVERY WORKER-IMAGE PIN IS KEPT AT ITS UPSTREAM'S LATEST RELEASE
# (devops.md: track the latest). This fails when any pin in
# pkg/version/toolchain.mk, or CLAUDE_CODE_VERSION / CODEX_VERSION in
# $(WORKER_IMAGE_DIR)/versions.lock, is
# behind, naming each one and the release it is behind. Nightly CI runs it.
# The script's header lists where each pin's latest release is read from.
.PHONY: check-worker-toolchain-currency
check-worker-toolchain-currency: ## Fail if any worker-image toolchain pin is behind its latest upstream release
	CLAUDE_CODE_VERSION=$(CLAUDE_CODE_VERSION) CODEX_VERSION=$(CODEX_VERSION) \
		$(WORKER_IMAGE_DIR)/check-toolchain-currency.sh pkg/version/toolchain.mk

# Publish a worker image built by hand to the fleet's registry, so every node
# can pull it rather than having it copied to it. Log in first with the
# engine's own client, or point DOCKER at a private configuration:
#
#   make push-worker-image WORKER_IMAGE_REGISTRY=<host>[:port]/<owner>/<name> \
#       DOCKER="docker --config $$cfg"
#
# For a plain-HTTP registry the engine's insecure-registries entry is what
# permits it, and nothing here weakens TLS. WORKER_IMAGE_REGISTRY has no
# default: the registry is the deployment's to name, never this repository's.
#
# THE SCAN GATES THE PUSH. devops.md section 8 requires `trivy image` on every
# image this repository builds, blocking, before it is published; a fixable
# CRITICAL or HIGH fails the target and nothing is tagged or pushed. The
# --ignore-unfixed policy is the section 8 ratification trivy-image-merge-result
# records. TRIVY is resolved from PATH; override it to name another binary.
#
# THE DIGEST COMES FROM THE PUSH ITSELF ("<tag>: digest: sha256:... size: N"),
# not from RepoDigests, which some engines leave empty for an image built
# locally. The last line is the one callers read, and the only one they need:
#
#   WORKER_IMAGE_REF=<registry>:<tag>@sha256:<digest>
#
# The daemon's worker image refresh publishes the images it promotes itself
# (sdlc.worker_image.registry); this target is for the image a person built.
TRIVY ?= trivy
WORKER_IMAGE_LOCAL_REF = $(WORKER_IMAGE_REPO):$(WORKER_IMAGE_TAG)
WORKER_IMAGE_REMOTE_REF = $(WORKER_IMAGE_REGISTRY):$(WORKER_IMAGE_TAG)

.PHONY: push-worker-image
push-worker-image: ## Scan, then push the worker image to WORKER_IMAGE_REGISTRY (host[:port]/owner/name); prints WORKER_IMAGE_REF=<ref>@<digest>
	@if [ -z "$(WORKER_IMAGE_REGISTRY)" ]; then \
		echo "$(RED)WORKER_IMAGE_REGISTRY is required, e.g. make push-worker-image WORKER_IMAGE_REGISTRY=registry.example.com/owner/software-factory-worker$(NC)" >&2; \
		exit 1; \
	fi
	@if ! command -v $(firstword $(TRIVY)) >/dev/null 2>&1; then \
		echo "$(RED)trivy not found ($(TRIVY)): the scan gates the push; install it with 'make install-trivy' or set TRIVY=<path>$(NC)" >&2; \
		exit 1; \
	fi
	@# A dev-cache build never ships: refuse any non-empty DEVCACHE_* in the
	@# environment (as .github/workflows/worker-image.yml does before its build),
	@# and an image whose history records a DEVCACHE_* or GO_BUILD_PROXY build
	@# arg value (built through a cache before the caches became secrets). Only
	@# the variable names are printed, never their values.
	@set -f; \
	bad=$$(env | while IFS== read -r n v; do \
		case "$$n" in DEVCACHE_*) [ -z "$$v" ] || printf ' %s' "$$n" ;; esac; \
	done); \
	if [ -n "$$bad" ]; then \
		echo "$(RED)push-worker-image refuses a dev-cache build:$$bad set. Unset every DEVCACHE_* variable, rebuild with 'make build-worker-image' and push again.$(NC)" >&2; \
		exit 1; \
	fi; \
	hist=$$($(DOCKER) history --no-trunc --format '{{.CreatedBy}}' $(WORKER_IMAGE_LOCAL_REF)) || { \
		echo "$(RED)cannot read the history of $(WORKER_IMAGE_LOCAL_REF); build it with 'make build-worker-image'$(NC)" >&2; \
		exit 1; \
	}; \
	args=; \
	for w in $$hist; do \
		case "$$w" in "|"[0-9]*) args=1; continue ;; esac; \
		[ -n "$$args" ] || continue; \
		case "$$w" in *=*) ;; *) args=; continue ;; esac; \
		n=$${w%%=*}; \
		case "$$n" in DEVCACHE_*|GO_BUILD_PROXY) ;; *) continue ;; esac; \
		[ -n "$${w#*=}" ] || continue; \
		case " $$bad " in *" $$n "*) ;; *) bad="$$bad $$n" ;; esac; \
	done; \
	if [ -n "$$bad" ]; then \
		echo "$(RED)push-worker-image refuses $(WORKER_IMAGE_LOCAL_REF): its history records the build arg$$bad with a value (a dev-cache build). Rebuild it with 'make build-worker-image' and no DEVCACHE_* set.$(NC)" >&2; \
		exit 1; \
	fi
	@echo "$(BLUE)Scanning $(WORKER_IMAGE_LOCAL_REF) before it is published...$(NC)"
	$(TRIVY) image --severity CRITICAL,HIGH --ignore-unfixed --exit-code 1 $(WORKER_IMAGE_LOCAL_REF)
	$(DOCKER) tag $(WORKER_IMAGE_LOCAL_REF) $(WORKER_IMAGE_REMOTE_REF)
	@set -e; \
	out=$$($(DOCKER) push $(WORKER_IMAGE_REMOTE_REF)); \
	printf '%s\n' "$$out"; \
	digest=$$(printf '%s\n' "$$out" | sed -n 's/^.*digest: \(sha256:[0-9a-f]\{64\}\).*$$/\1/p' | tail -n 1); \
	if [ -z "$$digest" ]; then \
		echo "$(RED)the push reported no manifest digest; nothing to pin to$(NC)" >&2; \
		exit 1; \
	fi; \
	echo "WORKER_IMAGE_REF=$(WORKER_IMAGE_REMOTE_REF)@$$digest"

.PHONY: image-run
image-run: ## Run the product Docker image
	@echo "$(BLUE)Running Docker container...$(NC)"
	$(DOCKER) run -p 8080 -p 9090 --name $(APP_NAME)-$(RUN_ID_SLUG) $(DOCKER_IMAGE):$(DOCKER_LATEST_TAG)

.PHONY: image-run-fips
image-run-fips: ## Run FIPS Docker container
	@echo "$(BLUE)Running FIPS Docker container...$(NC)"
	$(DOCKER) run -p 8080 -p 9090 --name $(APP_NAME)-fips-$(RUN_ID_SLUG) $(DOCKER_IMAGE):$(DOCKER_FIPS_TAG)

.PHONY: image-stop
image-stop: ## Stop Docker container
	@echo "$(BLUE)Stopping Docker container...$(NC)"
	$(DOCKER) stop $(APP_NAME)-$(RUN_ID_SLUG) $(APP_NAME)-fips-$(RUN_ID_SLUG) || true
	$(DOCKER) rm $(APP_NAME)-$(RUN_ID_SLUG) $(APP_NAME)-fips-$(RUN_ID_SLUG) || true

.PHONY: image-push
image-push: ## Push Docker image to registry
	@echo "$(BLUE)Pushing Docker image to registry...$(NC)"
	$(DOCKER) tag $(DOCKER_IMAGE):$(DOCKER_TAG_RUN) $(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_TAG_RUN)
	$(DOCKER) tag $(DOCKER_IMAGE):$(DOCKER_LATEST_TAG) $(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_LATEST_TAG)
	$(DOCKER) push $(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_TAG_RUN)
	$(DOCKER) push $(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_LATEST_TAG)

.PHONY: docker-compose-up
docker-compose-up: ## Start docker-compose environment
	@echo "$(BLUE)Starting docker-compose environment...$(NC)"
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) up -d

.PHONY: docker-compose-down
docker-compose-down: ## Stop docker-compose environment
	@echo "$(BLUE)Stopping docker-compose environment...$(NC)"
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) down --volumes --remove-orphans --rmi local

.PHONY: docker-compose-logs
docker-compose-logs: ## Show docker-compose logs
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) logs -f

##@ Cluster Management

.PHONY: cluster-up
cluster-up: ## Start test cluster
	@echo "$(BLUE)Starting QuicBaaS test cluster...$(NC)"
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml up -d
	@echo "$(GREEN)Test cluster started$(NC)"
	@echo "$(YELLOW)Waiting for cluster to be ready...$(NC)"
	@sleep 5
	@$(MAKE) cluster-status

.PHONY: cluster-down
cluster-down: ## Stop test cluster
	@echo "$(BLUE)Stopping QuicBaaS test cluster...$(NC)"
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml down --volumes --remove-orphans --rmi local
	@echo "$(GREEN)Test cluster stopped and cleaned up$(NC)"

.PHONY: cluster-down-integration
cluster-down-integration: ## Stop integration test cluster
	@echo "$(BLUE)Stopping integration test cluster...$(NC)"
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_INTEGRATION) -f test/integration/docker-compose.integration.yml down --volumes --remove-orphans --rmi local
	@echo "$(GREEN)Integration test cluster stopped and cleaned up$(NC)"

.PHONY: cluster-restart
cluster-restart: cluster-down cluster-up ## Restart test cluster

.PHONY: cluster-logs
cluster-logs: ## View cluster logs
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml logs -f

.PHONY: cluster-logs-node1
cluster-logs-node1: ## View node1 logs
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml logs -f node1

.PHONY: cluster-logs-node2
cluster-logs-node2: ## View node2 logs
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml logs -f node2

.PHONY: cluster-logs-node3
cluster-logs-node3: ## View node3 logs
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_TEST) -f test/integration/docker-compose.test.yml logs -f node3

.PHONY: cluster-status
cluster-status: ## Check cluster status
	@echo "$(BLUE)Checking cluster status...$(NC)"
	@COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_TEST)"; \
	COMPOSE_FILE="test/integration/docker-compose.test.yml"; \
	for node in node1 node2 node3; do \
		addr=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port $$node 8080); \
		port=$${addr##*:}; \
		echo ""; \
		echo "$$node:"; \
		curl -sf http://localhost:$$port/v1/health/live && echo "  Status: Healthy" || echo "  Status: Unhealthy"; \
	done

.PHONY: cluster-health
cluster-health: ## Run cluster health check
	@echo "$(BLUE)Running cluster health check...$(NC)"
	@COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_TEST)"; \
	COMPOSE_FILE="test/integration/docker-compose.test.yml"; \
	for node in node1 node2 node3; do \
		addr=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port $$node 8080); \
		port=$${addr##*:}; \
		echo "Checking $$node on port $$port..."; \
		curl -sf http://localhost:$$port/api/v1/health || echo "  $$node is unhealthy"; \
	done

.PHONY: cluster-clean
cluster-clean: cluster-down ## Clean cluster volumes and data
	@echo "$(BLUE)Cleaning cluster volumes...$(NC)"
	@$(DOCKER) volume rm -f $$($(DOCKER) volume ls -q | grep quicbaas) 2>/dev/null || true
	@rm -rf data/ logs/ 2>/dev/null || true
	@echo "$(GREEN)Cluster data cleaned$(NC)"

##@ Tools

# gosec is BUILT, not `go install`ed, and always: its newest release requires a
# vulnerable google.golang.org/grpc, so it is built from a throwaway module that
# raises the GO_TOOL_DEPENDENCY_FLOORS it depends on (toolchain.mk says which
# CVEs they close) -- the same build the worker image ships and CI scans with,
# so all three run one gosec. It is rebuilt even when a gosec is on the PATH,
# because an installed gosec of another version or build is exactly the drift
# the pin exists to stop. main.Version is stamped because a bare build reports
# "Version: dev" (go-luks2#21). The floors go to one `go get`, so a floor list
# that disagrees with itself fails here instead of shipping a lowered floor.
# gosec is then resolved again: a raised module can import a module go.sum lacks.
.PHONY: install-gosec
install-gosec: ## Build and install gosec at GOSEC_VERSION with GO_TOOL_DEPENDENCY_FLOORS
	@echo "$(BLUE)Building gosec $(GOSEC_VERSION) with $(GO_TOOL_DEPENDENCY_FLOORS)...$(NC)"
	@set -e; \
	gobin="$$(go env GOBIN)"; gobin="$${gobin:-$$(go env GOPATH)/bin}"; \
	dir="$$(mktemp -d -t quicbaas-$(RUN_ID_SLUG)-gosec.XXXXXX)"; trap 'rm -rf "$$dir"' EXIT; \
	cd "$$dir"; \
	export GOWORK=off; \
	go mod init build.local/gosec >/dev/null 2>&1; \
	go get github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION); \
	floors=""; \
	for floor in $(GO_TOOL_DEPENDENCY_FLOORS); do \
		if go list -m "$${floor%@*}" >/dev/null 2>&1; then floors="$$floors $$floor"; fi; \
	done; \
	if [ -n "$$floors" ]; then go get $$floors; go get github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION); fi; \
	CGO_ENABLED=0 go build -ldflags "-X main.Version=$(GOSEC_VERSION)" -o "$$gobin/gosec" github.com/securego/gosec/v2/cmd/gosec; \
	"$$gobin/gosec" -version
	@echo "$(GREEN)gosec installed$(NC)"

.PHONY: install-govulncheck
install-govulncheck: ## Install govulncheck vulnerability scanner (pinned -- see GOVULNCHECK_VERSION)
	@echo "$(BLUE)Installing govulncheck $(GOVULNCHECK_VERSION)...$(NC)"
	@if ! command -v govulncheck >/dev/null 2>&1; then \
		go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); \
		echo "$(GREEN)govulncheck installed$(NC)"; \
	else \
		echo "$(GREEN)govulncheck already installed$(NC)"; \
	fi

.PHONY: install-trivy
install-trivy: ## Install trivy at TRIVY_VERSION from its checksum-verified release tarball
	@echo "$(BLUE)Installing trivy $(TRIVY_VERSION)...$(NC)"
	@set -e; \
	case "$$(uname -m)" in \
		x86_64) asset=Linux-64bit; sum=$(TRIVY_SHA256_X86_64) ;; \
		aarch64|arm64) asset=Linux-ARM64; sum=$(TRIVY_SHA256_AARCH64) ;; \
		*) echo "$(RED)no trivy pin for $$(uname -m)$(NC)" >&2; exit 1 ;; \
	esac; \
	gobin="$$(go env GOBIN)"; gobin="$${gobin:-$$(go env GOPATH)/bin}"; \
	dir="$$(mktemp -d -t quicbaas-$(RUN_ID_SLUG)-trivy.XXXXXX)"; trap 'rm -rf "$$dir"' EXIT; \
	tarball="trivy_$(TRIVY_VERSION:v%=%)_$$asset.tar.gz"; \
	curl -fsSL -o "$$dir/$$tarball" "https://github.com/aquasecurity/trivy/releases/download/$(TRIVY_VERSION)/$$tarball"; \
	echo "$$sum  $$dir/$$tarball" | sha256sum -c -; \
	tar -xzf "$$dir/$$tarball" -C "$$dir" trivy; \
	mkdir -p "$$gobin"; install -m 0755 "$$dir/trivy" "$$gobin/trivy"; \
	"$$gobin/trivy" --version
	@echo "$(GREEN)trivy installed$(NC)"

.PHONY: install-golangci-lint
install-golangci-lint: ## Install golangci-lint (pinned -- see GOLANGCI_VERSION)
	@echo "$(BLUE)Installing golangci-lint $(GOLANGCI_VERSION)...$(NC)"
	@# PINNED, devops.md §9: v2.13.x over-reports and panics under Go 1.26,
	@# so @latest turns a green branch red for reasons unrelated to the
	@# branch — and ~/go/bin is SHARED across lanes, so one lane's @latest
	@# install drifts every other lane's local lint. Matches ci.yml's pin;
	@# unpin tracker: go-qrdb#42.
	@go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	@echo "$(GREEN)golangci-lint $(GOLANGCI_VERSION) installed$(NC)"

.PHONY: install-tools
install-tools: install-golangci-lint install-gosec install-govulncheck install-trivy ## Install development tools
	@echo "$(BLUE)Installing development tools...$(NC)"
	@$(MAKE) install-proto-tools
	@echo "$(GREEN)Development tools installed$(NC)"

##@ FIPS Utilities

.PHONY: fips-status
fips-status: ## Check FIPS mode status
	@echo "$(BLUE)Checking FIPS mode status...$(NC)"
	@echo "Go version: $(GO_VERSION)"
	@echo ""
	@echo "Go FIPS 140-3 support (GOFIPS140):"
	@if [ -z "$${GOFIPS140}" ]; then \
		echo "  GOFIPS140 not set (standard build)"; \
	else \
		echo "  GOFIPS140=$$GOFIPS140"; \
	fi
	@echo ""
	@if [ -f "$(BIN_DIR)/$(APP_NAME)-fips" ]; then \
		echo "FIPS binary exists: $(BIN_DIR)/$(APP_NAME)-fips"; \
		sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-fips || echo "  Not built with the pinned module. Rebuild with: make build-fips"; \
	else \
		echo "FIPS binary not found. Build with: make build-fips"; \
	fi
	@echo ""
	@echo "Note: Go 1.24+ uses crypto/fips140.Enabled() instead of BoringCrypto"

.PHONY: fips-verify
fips-verify: ## Fail unless the FIPS CLI binary records the pinned module
	@echo "$(BLUE)Verifying FIPS build...$(NC)"
	@if [ ! -f "$(BIN_DIR)/$(APP_NAME)-fips" ]; then \
		echo "$(RED)FIPS binary not found. Build with: make build-fips$(NC)"; \
		exit 1; \
	fi
	@sh scripts/check-fips-module.sh fips $(BIN_DIR)/$(APP_NAME)-fips
	@echo "File info:"
	@file $(BIN_DIR)/$(APP_NAME)-fips
	@echo "$(GREEN)FIPS binary verified$(NC)"

##@ Cleanup

.PHONY: clean
clean: ## Clean build artifacts and test data
	@echo "$(BLUE)Cleaning build artifacts and test data...$(NC)"
	@# Clean build directories and binaries
	rm -rf $(BIN_DIR) $(DIST_DIR) $(COVERAGE_DIR)
	@# build/docker is the tracked devcontainer; everything else in build/ is output.
	if [ -d $(BUILD_DIR) ]; then find $(BUILD_DIR) -mindepth 1 -maxdepth 1 ! -name docker -exec rm -rf {} +; fi
	rm -f quicbaas quicbaasd coverage.out coverage.html *.log
	@# Clean compiled test binaries (root and all subdirectories)
	find . -name "*.test" -type f -delete 2>/dev/null || true
	@# Clean temp files from /tmp
	rm -f /tmp/quicbaas-*.log /tmp/quicbaas-*.pid /tmp/QuicBaaS_*.log 2>/dev/null || true
	@# Clean test data and logs
	rm -rf data/ logs/ 2>/dev/null || true
	@# Clean testdata directories (except processor testdata which has real test fixtures)
	find . -type d -name "testdata" -not -path "*/pkg/rag/processor/testdata" -exec rm -rf {} + 2>/dev/null || true
	@# Clean benchmark artifacts
	rm -rf test/benchmark/results test/benchmark/profiles/*.prof 2>/dev/null || true
	@# Clean empty directories left by tests
	find pkg -type d -empty -delete 2>/dev/null || true
	find sdk -type d -empty -delete 2>/dev/null || true
	find test -type d -empty -delete 2>/dev/null || true
	@# Clean strange test artifact directories
	rm -rf "cmd/quicbaas/path#fragment" "cmd/quicbaas/path?param=value" "cmd/quicbaas/path:with:colons" 2>/dev/null || true
	@# Clean Go caches
	$(GOCMD) clean -cache -testcache
	@echo "$(GREEN)Cleanup complete$(NC)"

# Docker cleanup is scoped to the images this repo builds, by tag. It must never
# be a host-global `docker system prune -af --volumes`: the CI runners are
# shared, and that deletes every unused image and named volume on the host,
# including the ones other repositories' jobs depend on (incident 2026-08-17,
# #3 — it repeatedly destroyed the codex-review job image and failed 16 review
# runs portfolio-wide).
#
# This is every image identity the repository creates under a name it writes
# literally: the `-t` of its own `docker build`s, the destination of its own
# `docker tag`s, and the explicit `image:` of a Compose service that builds.
# scripts/internal/dockerinv re-derives all of that from those commands and
# files -- `make verify-clean-docker` links it, and `go run ./scripts/dockerinventory`
# prints it -- so `make verify-clean-docker` fails when this list has drifted from
# it in either direction, so a new image-producing target cannot quietly escape
# cleanup and a tag no producer here names cannot be reached.
#
# Ownership comes from producers only. That a target runs `docker rmi X` is not
# evidence that X is ours — it is the claim being checked — so removals are not
# an inventory source.
#
# Compose services with no explicit `image:` are therefore deliberately absent,
# and that is why `integration-integration-test` and `integration-test-node1..5`
# are not listed here. Compose names those `<project>-<service>`, and the
# project name is the directory Compose ran in or a target's `-p` override — for
# the root docker-compose.yml it is the checkout directory's own name, and two
# compose files in one directory share a name. Those names identify whichever
# checkout on the host used them last, not this repository. Each such stack is
# instead torn down by the target that runs it, where the name is unambiguous
# because that target just used it: `integration-test` brings its stack down
# with `--volumes --remove-orphans --rmi local` and removes those six images by
# name before it rebuilds them, and an EXIT trap brings the stack down again on
# every way out of that recipe.
#
# The merge-result snapshot test image is absent for a related reason: it has
# no name at all. `integration-test-merge-result` builds it with --iidfile and
# no `-t`, because integration-testing.md section 7 forbids a fixed tag shared
# between runs and a per-run tag would be an identity this Makefile cannot
# write literally. It is removed by that target's own EXIT trap, by the id it
# just built, on every path out of that recipe.
DOCKER_LOCAL_IMAGES := \
	$(DOCKER_IMAGE):$(DOCKER_TAG_RUN) \
	$(DOCKER_IMAGE):$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE):$(DOCKER_DEV_TAG) \
	$(DOCKER_IMAGE):$(DOCKER_FIPS_TAG) \
	$(DOCKER_IMAGE)-test:$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE)-devcontainer:$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE)-integration-test:$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE)-integration-node:$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE)-e2e-sandbox-agent:$(DOCKER_LATEST_TAG) \
	$(DOCKER_IMAGE)-software-factory-worker:$(WORKER_IMAGE_TAG) \
	$(DOCKER_IMAGE)-software-factory-worker:$(DOCKER_TAG_RUN) \
	$(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_TAG_RUN) \
	$(DOCKER_REGISTRY)/$(DOCKER_IMAGE):$(DOCKER_LATEST_TAG) \
	$(COMPOSE_PROJECT)-quicbaas-node1:latest \
	$(COMPOSE_PROJECT)-quicbaas-node2:latest \
	$(COMPOSE_PROJECT)-quicbaas-node3:latest

.PHONY: clean-docker
clean-docker: ## Remove the Docker images this project builds (never prunes the host)
	@echo "$(BLUE)Removing QuicBaaS Docker images...$(NC)"
	@if ! command -v $(DOCKER) > /dev/null 2>&1; then \
		echo "$(RED)Error: Docker is not installed$(NC)"; \
		exit 1; \
	fi
	@# One daemon call decides what exists, so its failure (daemon down, access
	@# denied) propagates instead of reading as "no such image". Removal failures
	@# are accumulated: a `for` loop otherwise reports only its last command's
	@# status, and an early failure followed by an absent tag would exit 0.
	@#
	@# Removal is never forced. These tags are fixed, so on a shared runner a
	@# concurrent checkout of this repository can be using one; `rmi -f` would
	@# untag it out from under that run. Unforced `rmi` refuses instead, and the
	@# refusal is reported rather than swallowed.
	@present=$$($(DOCKER) images --format '{{.Repository}}:{{.Tag}}') || exit $$?; \
	status=0; \
	for image in $(DOCKER_LOCAL_IMAGES); do \
		if printf '%s\n' "$$present" | grep -qxF "$$image"; then \
			$(DOCKER) rmi "$$image" || status=1; \
		fi; \
	done; \
	if [ $$status -ne 0 ]; then \
		echo "$(RED)Some QuicBaaS images could not be removed (in use?)$(NC)"; \
		exit $$status; \
	fi; \
	echo "$(GREEN)QuicBaaS Docker images removed$(NC)"

.PHONY: clean-all
clean-all: clean clean-docker proto-clean cluster-clean ## Clean everything

##@ Documentation

.PHONY: docs
docs: ## Generate documentation
	@echo "$(BLUE)Generating documentation...$(NC)"
	@which godoc > /dev/null || go install golang.org/x/tools/cmd/godoc@latest
	@echo "$(GREEN)Run 'godoc -http=:6060' to view documentation$(NC)"

.PHONY: docs-serve
docs-serve: ## Serve documentation
	@which godoc > /dev/null || go install golang.org/x/tools/cmd/godoc@latest
	@echo "$(GREEN)Serving documentation at http://localhost:6060$(NC)"
	godoc -http=:6060

##@ Development Workflow

.PHONY: dev
dev: dev-rebuild dev-start ## Rebuild and start development environment

.PHONY: dev-rebuild
dev-rebuild: ## Rebuild development Docker image
	@echo "$(BLUE)Rebuilding development image...$(NC)"
	$(DOCKER) buildx build --load --label $(DOCKER_RUN_LABEL) -f test/integration/Dockerfile.dev -t $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) .
	@$(DOCKER) tag $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) $(COMPOSE_PROJECT)-quicbaas-node1:latest
	@$(DOCKER) tag $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) $(COMPOSE_PROJECT)-quicbaas-node2:latest
	@$(DOCKER) tag $(DOCKER_IMAGE):$(DOCKER_DEV_TAG) $(COMPOSE_PROJECT)-quicbaas-node3:latest
	@echo "$(GREEN)Development image rebuilt$(NC)"

.PHONY: dev-start
dev-start: ## Start development environment
	@echo "$(BLUE)Starting development environment...$(NC)"
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) -f docker-compose.yml up -d --remove-orphans
	@echo "$(GREEN)Development environment started$(NC)"
	@echo "$(YELLOW)Waiting for services to be healthy...$(NC)"
	@sleep 10
	@$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) ps

.PHONY: dev-logs
dev-logs: ## Show development logs
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) logs -f

.PHONY: dev-restart
dev-restart: ## Restart development environment
	@echo "$(BLUE)Restarting development environment...$(NC)"
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) restart

.PHONY: dev-down
dev-down: ## Stop development environment
	@echo "$(BLUE)Stopping development environment...$(NC)"
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT) down --volumes --remove-orphans --rmi local

.PHONY: watch
watch: ## Watch for changes and rebuild
	@echo "$(BLUE)Watching for changes...$(NC)"
	@which air > /dev/null || go install github.com/cosmtrek/air@latest
	air

##@ CI/CD

.PHONY: ci
ci: deps fmt-check vet lint security build test test-minimal test-standard test-lean race check-coverage ## Run CI pipeline locally (matches GitHub CI)
	@echo "$(GREEN)CI pipeline completed successfully$(NC)"

# integration-test-merge-result joins this list rather than `ci` above: `ci`
# is the Docker-free pipeline, and this suite runs in a container by
# construction. In GitHub CI it is its own job (go-quicbaas#982).
.PHONY: ci-full
ci-full: deps fmt-check vet lint security build test test-minimal test-standard test-lean test-desktop race coverage integration-test integration-test-merge-result ## Run full CI pipeline with integration tests
	@echo "$(GREEN)Full CI pipeline completed successfully$(NC)"

.PHONY: pre-commit
pre-commit: fmt vet lint test ## Run pre-commit checks
	@echo "$(GREEN)Pre-commit checks passed$(NC)"

.PHONY: check
check: fmt vet lint gosec vuln ## Run all code quality checks (fmt, vet, lint, gosec, vuln)
	@echo "$(GREEN)All quality checks passed$(NC)"

##@ Release

# Each archive holds the daemon and the client of one platform that
# cross-compile builds. zip adds to an archive that exists, so the old one goes
# first. checksums.txt covers every archive of this version and no other file.
.PHONY: release
release: cross-compile image-build trivy-image-release ## Create a new release (daemon and client for each platform, with checksums) with container security scan
	@echo "$(BLUE)Creating release $(VERSION)...$(NC)"
	@mkdir -p $(DIST_DIR)
	@for platform in linux-amd64 darwin-amd64 darwin-arm64; do \
		tar -C $(BIN_DIR) -czf "$(DIST_DIR)/$(APP_NAME)-$(VERSION)-$$platform.tar.gz" $(APP_NAME)d-$$platform $(APP_NAME)-$$platform || exit 1; \
	done
	@rm -f "$(DIST_DIR)/$(APP_NAME)-$(VERSION)-windows-amd64.zip"
	@zip -j "$(DIST_DIR)/$(APP_NAME)-$(VERSION)-windows-amd64.zip" $(BIN_DIR)/$(APP_NAME)d-windows-amd64.exe $(BIN_DIR)/$(APP_NAME)-windows-amd64.exe
	@cd $(DIST_DIR) && sha256sum $(addprefix $(APP_NAME)-$(VERSION)-,linux-amd64.tar.gz darwin-amd64.tar.gz darwin-arm64.tar.gz windows-amd64.zip) > checksums.txt
	@echo "$(GREEN)Release artifacts created in $(DIST_DIR)$(NC)"

.PHONY: trivy-image-release
trivy-image-release: ## Run Trivy on Docker image for release (fails on CRITICAL/HIGH)
	@echo "$(BLUE)Running Trivy vulnerability scan on release image...$(NC)"
	@TRIVY_BIN=$$(command -v trivy 2>/dev/null); \
	if [ -n "$$TRIVY_BIN" ]; then \
		$$TRIVY_BIN image --severity CRITICAL,HIGH --exit-code 1 $(DOCKER_IMAGE):$(DOCKER_TAG_RUN) && \
		echo "$(GREEN)Trivy image scan passed - no critical/high vulnerabilities$(NC)"; \
	else \
		echo "$(YELLOW)trivy not found$(NC)"; \
		echo "$(YELLOW)Install with: make install-trivy$(NC)"; \
		exit 1; \
	fi

##@ Database Operations

# Note: db-backup and db-restore targets removed - implement as needed using QuicBaaS APIs

##@ Monitoring

.PHONY: metrics
metrics: ## Show metrics endpoint
	@METRICS_ADDR=$$($(DOCKER) port $(APP_NAME)-$(RUN_ID_SLUG) 9090/tcp); \
	METRICS_PORT=$${METRICS_ADDR##*:}; \
	echo "$(BLUE)Metrics available at http://localhost:$$METRICS_PORT/metrics$(NC)"; \
	curl -s http://localhost:$$METRICS_PORT/metrics

.PHONY: health
health: ## Check health status
	@HTTP_ADDR=$$($(DOCKER) port $(APP_NAME)-$(RUN_ID_SLUG) 8080/tcp); \
	HTTP_PORT=$${HTTP_ADDR##*:}; \
	echo "$(BLUE)Checking health status on localhost:$$HTTP_PORT...$(NC)"; \
	curl -s http://localhost:$$HTTP_PORT/health/live && echo "" || echo "$(RED)Service not healthy$(NC)"; \
	curl -s http://localhost:$$HTTP_PORT/health/ready && echo "" || echo "$(RED)Service not ready$(NC)"

.PHONY: all
all: clean deps lint test build ## Run all major targets
	@echo "$(GREEN)All targets completed successfully$(NC)"
.PHONY: integration-bench
integration-bench: ## Run integration benchmarks
	@$(MAKE) --no-print-directory docker-build-integration-image
	@$(MAKE) --no-print-directory stage-gomodauth
	@set -e; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_INTEGRATION)"; \
	COMPOSE_FILE="test/integration/docker-compose.integration.yml"; \
	trap '$(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(BLUE)Running integration benchmarks...$(NC)"; \
	echo "$(YELLOW)Starting integration test cluster...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d; \
	$(GOMODAUTH_CLEAR); \
	echo "$(YELLOW)Waiting for services to be ready...$(NC)"; \
	sleep 10; \
	WAIT_COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	WAIT_STACK_SEAL_PASSPHRASE=integration-test-passphrase; export WAIT_STACK_SEAL_PASSPHRASE; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh unseal-services /etc/quicbaas/certs/ca.crt 120 test-node1 test-node2 test-node3 || exit 1; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh leader || exit 1; \
	echo "$(BLUE)Running benchmarks...$(NC)"; \
	$(GOTEST) -bench=. -benchmem ./test/integration/benchmarks/...; \
	echo "$(GREEN)Integration benchmarks completed$(NC)"

# ==============================================================================
# NOTE: Legacy hardcoded integration test targets removed.
# Use the dynamic pattern instead:
#   make integration-test-<package>     # e.g., make integration-test-scheduler
#   make integration-test-sdk-go-<pkg>  # e.g., make integration-test-sdk-go-scheduler
#   make integration-test-sdk-js-<pkg>  # e.g., make integration-test-sdk-js-scheduler
# Run 'make list-packages' to see all available targets.
# ==============================================================================

# IAM package tests
# IAM is always compiled (no build tag), so these targets use the standard
# test tag set.
.PHONY: test-iam
# pkg/iam's test binary issues and verifies client secrets at a lowered
# PBKDF2 work factor (secret_kdf_workfactor_test.go, #721); only the tests
# about the production factor pay 600,000 iterations. The race pass took
# 48s on 2026-11-13 (570s before), so it runs in go test's ordinary 10m.
IAM_RACE_TIMEOUT := 10m

test-iam: ## Run IAM unit tests
	go test -v -race -count=1 -timeout=$(IAM_RACE_TIMEOUT) -tags '$(IAM_TEST_TAGS)' ./pkg/iam/...

.PHONY: test-iam-coverage
test-iam-coverage:
	@mkdir -p $(COVERAGE_DIR)
	$(GOTEST) -v -race -timeout=$(IAM_RACE_TIMEOUT) -tags '$(IAM_TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-iam.out -covermode=atomic ./pkg/iam/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-iam.out -o $(COVERAGE_DIR)/coverage-iam.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-iam.out | grep total

.PHONY: bench-iam
bench-iam:
	go test -tags '$(IAM_TEST_TAGS)' -bench=. -benchmem -benchtime=5s ./pkg/iam/...

# =============================================================================
# Ollama Package Tests
# =============================================================================

.PHONY: test-ollama
test-ollama: ## Run Ollama unit tests (pkg/ollama + REST handlers)
	@echo "$(BLUE)Running Ollama unit tests...$(NC)"
	go test -v -race -count=1 ./pkg/ollama/...
	go test -v -race -count=1 -run "TestHandleOllama" ./pkg/api/rest/...
	go test -v -race -count=1 -run "TestOllama" ./pkg/api/mcp/...
	@echo "$(GREEN)✓ Ollama unit tests passed$(NC)"

.PHONY: test-ollama-coverage
test-ollama-coverage: ## Run Ollama tests with coverage report
	@echo "$(BLUE)Running Ollama tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	$(GOTEST) -v -race -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-ollama.out -covermode=atomic ./pkg/ollama/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-ollama.out -o $(COVERAGE_DIR)/coverage-ollama.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-ollama.out | grep total

# =============================================================================
# RAG Package Tests
# =============================================================================

.PHONY: test-rag
# pkg/rag/watcher and the REST and MCP RAG handlers build only under the rag,
# rest and mcp tags, so every line passes TEST_TAGS: untagged, go test compiled
# the !rag stub and skipped them all (#2067).
test-rag: ## Run RAG unit tests (pkg/rag + REST, MCP, gRPC and embedded transports)
	@echo "$(BLUE)Running RAG unit tests...$(NC)"
	go test -v -race -count=1 -tags '$(TEST_TAGS)' ./pkg/rag/...
	go test -v -race -count=1 -tags '$(TEST_TAGS)' -run "TestHandleRAG" ./pkg/api/rest/...
	go test -v -race -count=1 -tags '$(TEST_TAGS)' -run "TestRAG|TestHandleRAGQuery_|TestExecuteRAGQuery_|TestExecuteRAGBuildContext_" ./pkg/api/mcp/...
	go test -v -race -count=1 -tags '$(TEST_TAGS)' -run "TestRAG" ./pkg/api/grpc/
	go test -v -race -count=1 -tags '$(TEST_TAGS)' -run "TestRegisterRAGService" ./pkg/server/
	# The embedded RAG routes build only under the rag tag (#1611).
	cd sdk/go && CGO_ENABLED=1 go test -v -race -count=1 -tags rag -run "TestEmbeddedRAG" ./transport/embedded/
	cd sdk/go && CGO_ENABLED=1 go test -v -race -count=1 -tags rag -run "TestRAGHandler_RoundTrip" ./transport/grpc/
	# The SDK MCP RAG adapter against the server's real quicbaas_rag_* tools.
	cd sdk/go && CGO_ENABLED=1 go test -v -race -count=1 -tags 'mcp rag' -run "TestRAGClient_MCP" ./transport/mcp/
	@echo "$(GREEN)✓ RAG unit tests passed$(NC)"

.PHONY: test-rag-coverage
test-rag-coverage: ## Run RAG tests with coverage report
	@echo "$(BLUE)Running RAG tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	$(GOTEST) -v -race -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-rag.out -covermode=atomic ./pkg/rag/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-rag.out -o $(COVERAGE_DIR)/coverage-rag.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-rag.out | grep total

# =============================================================================
# Agent Orchestration Tests
# =============================================================================

.PHONY: test-acp
test-acp: ## Run ACP/agent backend unit tests
	@echo "$(BLUE)Running ACP tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags 'rag $(BUILD_TAGS)' ./pkg/acp/...
	@echo "$(GREEN)ACP unit tests passed$(NC)"

.PHONY: test-fleet
test-fleet: ## Run fleet node daemon unit tests (pkg/fleet/*)
	@echo "$(BLUE)Running fleet node daemon tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -count=1 -tags 'rag mcp $(BUILD_TAGS)' ./pkg/fleet/...
	@echo "$(GREEN)Fleet node daemon tests passed$(NC)"

.PHONY: coverage-acp
coverage-acp: ## Generate coverage report for ACP package
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags 'rag $(BUILD_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-acp.out -covermode=atomic ./pkg/acp/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-acp.out -o $(COVERAGE_DIR)/coverage-acp.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-acp.out | grep total

.PHONY: bench-fleet
bench-fleet: ## Run fleet node daemon benchmarks
	@echo "$(BLUE)Running fleet node daemon benchmarks...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) -run=^$$ -tags 'rag mcp $(BUILD_TAGS)' ./pkg/fleet/...
	@echo "$(GREEN)Fleet node daemon benchmarks completed$(NC)"

.PHONY: coverage-fleet
coverage-fleet: ## Generate coverage report for the fleet node daemon package
	@echo "$(BLUE)Generating fleet node daemon coverage report...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -count=1 -tags 'rag mcp $(BUILD_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-fleet.out -covermode=atomic ./pkg/fleet/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-fleet.out -o $(COVERAGE_DIR)/coverage-fleet.html
	@echo "$(YELLOW)Coverage report: file://$(COVERAGE_DIR)/coverage-fleet.html$(NC)"
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-fleet.out | grep total

# Special integration tests with custom build flags (not covered by dynamic pattern)
.PHONY: integration-test-rag
integration-test-rag: ## Run RAG integration tests (Ollama via local CPU container; pass GPU_HOST=<host> to use a remote GPU)
	@echo "$(BLUE)Running RAG integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/rag/..." OLLAMA_CPU=$${OLLAMA_CPU:-1} WITH_RAFT=1 WITH_REST=1 WITH_RAG=1 WITH_VECTOR=1 $(MAKE) integration-test

.PHONY: integration-test-timeseries
integration-test-timeseries: ## Run Time Series integration tests (requires timeseries build tag)
	@echo "$(BLUE)Running Time Series integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/timeseries/..." WITH_RAFT=1 WITH_REST=1 WITH_TIMESERIES=1 $(MAKE) integration-test

.PHONY: integration-test-state-backend
integration-test-state-backend: ## Run the OpenTofu http state backend E2E (stock tofu over REST with mTLS: apply, lock contention, delete, refusals)
	@echo "$(BLUE)Running state backend integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/state-backend/..." WITH_RAFT=1 WITH_REST=1 $(MAKE) integration-test

.PHONY: integration-test-backup
integration-test-backup: ## Run Backup multi-backend integration tests
	@echo "$(BLUE)Running Backup multi-backend integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/backup/..." WITH_RAFT=1 WITH_REST=1 $(MAKE) integration-test

.PHONY: integration-test-iac-contract
integration-test-iac-contract: ## Run the iac-contract read-back table (every kind through the CLI on every transport, and sdk/go on embedded)
	@echo "$(BLUE)Running iac-contract integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/iac-contract/..." WITH_RAFT=1 WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 $(MAKE) integration-test

.PHONY: integration-test-iam
integration-test-iam: ## Run IAM integration tests
	@echo "$(BLUE)Running IAM integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/iam/..." WITH_RAFT=1 WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 $(MAKE) integration-test

.PHONY: test-fleet-placement
test-fleet-placement: ## Run fleet placement spec + drift unit tests (store, inventory, report, service, server binding, REST, route tables)
	@echo "$(BLUE)Running fleet placement unit tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/orchestration/ -run 'Placement|Drift|FleetInventory|SessionWorkSource'
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/service/ ./pkg/server/ -run 'FleetPlacement'
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/api/rest/ -run 'FleetPlacement|Routes|RouteSurface|FrozenPermission|Authz|RouteLookup'
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/api/grpc/
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/api/mcp/ -run 'FleetPlacement|Authz|Permission'
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./cmd/quicbaas/ -run 'FleetPlacement'
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 ./client/orchestrator/ ./transport/rest/ ./transport/embedded/ ./transport/grpc/ ./transport/mcp/ ./transport/quic/ ./transport/unix/ -run 'FleetPlacement|Orchestrator'

.PHONY: integration-test-placement
integration-test-placement: ## Run scheduler placement, fleet placement spec + job integration tests over REST, gRPC, QUIC, Unix and MCP
	@echo "$(BLUE)Running scheduler placement integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/placement/..." WITH_RAFT=1 WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 $(MAKE) integration-test

# The SDLC loop and webhook end-to-end suites are integration-tagged tests in
# cmd/quicbaasd, outside test/integration, so the integration-test-% pattern
# cannot reach them; the blanket `integration-test` runs them too (#141).
.PHONY: integration-test-quicbaasd
integration-test-quicbaasd: ## Run the integration-tagged quicbaasd end-to-end tests (SDLC loop, webhook) in Docker
	@echo "$(BLUE)Running quicbaasd end-to-end integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./cmd/quicbaasd" $(MAKE) integration-test

.PHONY: test-placement
test-placement: ## Run scheduler placement unit tests (engine, store, service, every transport, SDK, CLI)
	@echo "$(BLUE)Running scheduler placement unit tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/scheduler/placement/... ./pkg/service/ ./pkg/api/grpc/ ./pkg/api/rest/ ./pkg/api/mcp/ ./cmd/quicbaas/ -run 'Placement|Scheduler|RealNode|Evaluate|Validate|Register|Node|Release|Corrupt|Conversions|SDKREST'
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 ./client/scheduler/... ./transport/embedded/ ./transport/grpc/ ./transport/unix/ ./transport/mcp/ -run 'Placement|Scheduler|Dispatch|Conversions'

.PHONY: coverage-placement
coverage-placement: ## Generate the scheduler placement engine coverage report
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -tags '$(BUILD_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-placement.out -covermode=atomic ./pkg/scheduler/placement/
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-placement.out -o $(COVERAGE_DIR)/coverage-placement.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-placement.out | grep total

.PHONY: bench-placement
bench-placement: ## Run scheduler placement engine benchmarks
	@echo "$(BLUE)Running scheduler placement benchmarks...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -bench=. -benchmem -run=^$$ ./pkg/scheduler/placement/

.PHONY: integration-test-durability
integration-test-durability: ## Run restart-durability integration tests (entities must survive a daemon restart)
	@echo "$(BLUE)Running restart-durability integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/durability/..." WITH_RAFT=1 $(MAKE) integration-test

.PHONY: integration-test-login
integration-test-login: ## Run unified login ceremony integration tests (mTLS + PIV across REST/gRPC/QUIC/Unix)
	@echo "$(BLUE)Running unified login ceremony integration tests...$(NC)"
	@QUICBAAS_TEST_FILTER="./test/integration/login/..." WITH_RAFT=1 WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 $(MAKE) integration-test

.PHONY: integration-test-fleet-enrollment
integration-test-fleet-enrollment: ## Run the fleet enrollment E2E (register -> heartbeat with peer cert + bearer -> listed -> dispatch)
	@echo "$(BLUE)Running fleet enrollment E2E...$(NC)"
	@go test -v -count=1 -timeout 5m -tags 'integration $(strip $(INTEGRATION_BUILD_TAGS)) rest' ./test/integration/fleet_enrollment/...
	@echo "$(GREEN)Fleet enrollment E2E passed$(NC)"

.PHONY: integration-test-fleet-node-enrolment
integration-test-fleet-node-enrolment: ## Run the declared fleet node enrolment E2E (declare -> names reserved -> read, list -> delete over the REST router; SPEC row fleet-node-enrolment)
	@echo "$(BLUE)Running declared fleet node enrolment E2E...$(NC)"
	@go test -v -count=1 -timeout 5m -tags 'integration $(strip $(INTEGRATION_BUILD_TAGS)) rest' -run 'TestE2E_FleetNodeEnrolment_' ./test/integration/fleet_enrollment/...
	@echo "$(GREEN)Declared fleet node enrolment E2E passed$(NC)"

.PHONY: integration-test-init
integration-test-init: build-daemon ## Run canonical init/start/transport matrix (13 software-only cells + negative)
	@echo "$(BLUE)Running canonical init matrix integration tests...$(NC)"
	@INTEGRATION_TEST=1 QUICBAASD_BINARY="$(abspath $(BIN_DIR)/$(APP_NAME)d)" \
		go test -v -tags integration -timeout 5m -count 1 ./test/integration/init/...

# integration-test-node-package (#3522): the real quicbaasd starts from one
# configuration file on an empty data directory, with no `quicbaasd init`.
# The virtual-TPM test needs the in-process TPM simulator (tag tpm_simulator,
# cgo); the no-hardware test uses the release build. The CLI is built without
# the desktop GUI, so the target needs no webkit. The image tests build the
# runtime stage of ./Dockerfile around these binaries and run it, so the target
# needs a docker engine with buildx. The module tests start that image from the
# OpenTofu node module, so the target also needs the tofu program, and network
# access for `tofu init` to install the docker provider.
NODE_PACKAGE_BIN_DIR := $(BIN_DIR)/node-package
.PHONY: integration-test-node-package
integration-test-node-package: build-daemon ## Run the node-package first-start tests (virtual TPM, no hardware, released image, OpenTofu node module, mTLS; all five transports; needs docker and tofu)
	@echo "$(BLUE)Running node-package first-start integration tests...$(NC)"
	@mkdir -p $(NODE_PACKAGE_BIN_DIR)
	CGO_ENABLED=1 $(GOBUILD) -tags '$(strip $(BUILD_TAGS)) tpm_simulator' -ldflags "$(LDFLAGS)" -o $(NODE_PACKAGE_BIN_DIR)/$(APP_NAME)d-tpmsim ./$(DAEMON_CMD_DIR)
	CGO_ENABLED=0 $(GOBUILD) $(BUILD_TAGS_ARG) -ldflags "$(LDFLAGS)" -o $(NODE_PACKAGE_BIN_DIR)/$(APP_NAME) ./$(CMD_DIR)
	@INTEGRATION_TEST=1 \
		QUICBAASD_BINARY="$(abspath $(BIN_DIR)/$(APP_NAME)d)" \
		QUICBAASD_TPMSIM_BINARY="$(abspath $(NODE_PACKAGE_BIN_DIR)/$(APP_NAME)d-tpmsim)" \
		QUICBAAS_BINARY="$(abspath $(NODE_PACKAGE_BIN_DIR)/$(APP_NAME))" \
		go test -v -tags integration -timeout 30m -count 1 ./test/integration/node-package/...

.PHONY: integration-test-agent
integration-test-agent: ## Run agent orchestration integration tests (requires Docker + Ollama)
	@set -e; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_AGENT)"; \
	COMPOSE_FILE="test/integration/agent/docker-compose.yml"; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	echo "$(BLUE)Starting Ollama container for agent tests...$(NC)"; \
	if command -v nvidia-smi > /dev/null 2>&1 && nvidia-smi > /dev/null 2>&1; then \
		GPU_NAME=$$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1); \
		GPU_MEM=$$(nvidia-smi --query-gpu=memory.total --format=csv,noheader | head -1); \
		GPU_IDX=$$(nvidia-smi --query-gpu=index --format=csv,noheader | head -1); \
		echo "$(GREEN)  ✓ NVIDIA GPU detected: $$GPU_NAME ($$GPU_MEM) [device $$GPU_IDX]$(NC)"; \
		NVIDIA_DEVICE_ID=$${NVIDIA_DEVICE_ID:-$$GPU_IDX} \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE -f test/integration/agent/docker-compose.gpu.yml up -d --wait; \
	else \
		echo "$(YELLOW)  ⚠ No NVIDIA GPU detected - Ollama will use CPU inference$(NC)"; \
		$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d --wait; \
	fi; \
	echo "$(YELLOW)Pulling tinyllama model (this may take a few minutes on first run)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull tinyllama; \
	OLLAMA_ADDR=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port ollama 11434); \
	OLLAMA_PORT=$${OLLAMA_ADDR##*:}; \
	echo "$(GREEN)Ollama is ready with tinyllama model on localhost:$$OLLAMA_PORT$(NC)"; \
	echo "$(BLUE)Running agent orchestration integration tests...$(NC)"; \
	OLLAMA_URL=http://localhost:$$OLLAMA_PORT OLLAMA_MODEL=tinyllama \
		GOTOOLCHAIN=go$(GO_VERSION) \
		$(GOTEST) -v -race -tags 'integration rag' -timeout 300s ./test/integration/agent/...; \
	echo "$(GREEN)Agent integration tests passed$(NC)"

.PHONY: integration-test-fleet-runtime
integration-test-fleet-runtime: ## Run fleet node daemon integration tests in Docker (central + Ollama qwen3:1.7b)
	@echo "$(BLUE)Running fleet runtime integration tests...$(NC)"
	@COMPOSE_FILE="test/integration/fleet_runtime/docker-compose.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_FLEET)"; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	if [ "$(origin QUICBAAS_IMAGE)" = "command line" ] || [ "$(origin QUICBAAS_IMAGE)" = "environment" ] || [ "$(origin QUICBAAS_IMAGE)" = "environment override" ]; then \
		echo "$(YELLOW)Using supplied QUICBAAS_IMAGE=$$QUICBAAS_IMAGE$(NC)"; \
	else \
		QUICBAAS_IMAGE="$(DOCKER_IMAGE):$(DOCKER_LATEST_TAG)"; \
		export QUICBAAS_IMAGE; \
		echo "$(YELLOW)Building fleet runtime image $$QUICBAAS_IMAGE...$(NC)"; \
		$(MAKE) --no-print-directory image-build; \
	fi; \
	export QUICBAAS_IMAGE; \
	if command -v nvidia-smi > /dev/null 2>&1 && nvidia-smi > /dev/null 2>&1; then \
		GPU_NAME=$$(nvidia-smi --query-gpu=name --format=csv,noheader | head -1); \
		GPU_MEM=$$(nvidia-smi --query-gpu=memory.total --format=csv,noheader | head -1); \
		echo "$(GREEN)  ✓ NVIDIA GPU detected: $$GPU_NAME ($$GPU_MEM)$(NC)"; \
	else \
		echo "$(YELLOW)  ⚠ No NVIDIA GPU detected - Ollama will use CPU inference$(NC)"; \
	fi; \
	echo "$(YELLOW)Starting fleet runtime test environment...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d --wait central ollama 2>&1 | tail -5; \
	echo "$(YELLOW)Pulling qwen3:1.7b model (fastest for CI)...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull qwen3:1.7b 2>&1 | tail -3; \
	echo "$(GREEN)Environment ready$(NC)"; \
	echo "$(BLUE)Running tests...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE run --rm -T \
		-e QUICBAAS_URL=https://central:8080 \
		-e QUICBAAS_CA_FILE=/central-data/certs/ca-chain.crt \
		-e OLLAMA_URL=http://ollama:11434 \
		-e OLLAMA_MODEL=qwen3:1.7b \
		-e QUICBAAS_TEST_FILTER="$(QUICBAAS_TEST_FILTER)" \
		integration-test \
		go test -tags 'integration fleet_runtime' -v -count=1 -timeout 5m \
			$${QUICBAAS_TEST_FILTER:-./test/integration/fleet_runtime/...} 2>&1 | while IFS= read -r line; do echo "$$line"; done; \
	RESULT=$${PIPESTATUS[0]}; \
	echo "$(BLUE)Stopping fleet runtime test environment...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	if [ "$$RESULT" -ne 0 ]; then \
		echo "$(RED)Fleet runtime integration tests FAILED$(NC)"; \
		exit 1; \
	fi; \
	echo "$(GREEN)Fleet runtime integration tests passed$(NC)"

# =============================================================================
# Embedding Provider Tests
#
# pkg/embedding's real Provider interface sits behind `vector && qrdb_vector`.
# Without both tags, stub.go supplies a stub whose RegisterProvider returns
# ErrVectorNotEnabled -- so the NPU provider only exists in vector builds and
# these targets must set the tags explicitly.
# =============================================================================

EMBEDDING_TEST_TAGS := $(strip $(BUILD_TAGS)) vector qrdb_vector

.PHONY: test-embedding
test-embedding: ## Run embedding provider unit tests (pkg/embedding, vector build)
	@echo "$(BLUE)Running embedding unit tests...$(NC)"
	@$(GOTEST) -race -count=1 -tags '$(EMBEDDING_TEST_TAGS)' ./pkg/embedding/...
	@echo "$(GREEN)✓ Embedding unit tests passed$(NC)"

.PHONY: coverage-embedding
coverage-embedding: ## Generate embedding provider coverage report
	@echo "$(BLUE)Running embedding tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -race -count=1 -tags '$(EMBEDDING_TEST_TAGS)' \
		-coverprofile=$(COVERAGE_DIR)/coverage-embedding.out -covermode=atomic ./pkg/embedding/...
	@$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-embedding.out -o $(COVERAGE_DIR)/coverage-embedding.html
	@$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-embedding.out | grep -E "^(github|total)"

.PHONY: bench-embedding
bench-embedding: ## Run embedding provider benchmarks
	@echo "$(BLUE)Running embedding benchmarks...$(NC)"
	@$(GOTEST) -run '^$$' -bench=. -benchmem -benchtime=$(BENCHTIME) \
		-tags '$(EMBEDDING_TEST_TAGS)' ./pkg/embedding/...

# =============================================================================
# NPU Embedding Sidecar (Python)
#
# The sidecar owns tokenisation, shape bucketing, padding, masked mean pooling,
# the compiled-shape cache and CPU fallback. Its pure layers need only numpy and
# fastapi; OpenVINO is confined to engine.py and is exercised by the separate
# device tier below. That tier is a distinct suite, not a skipped part of the
# first, so nothing is ever silently not run.
# =============================================================================

NPU_SIDECAR_DIR := sidecar/npu-embedding
# PYTHON is the interpreter used to BUILD the sidecar's virtualenv, so a caller
# can still select a version (make test-npu-sidecar PYTHON=python3.13). The
# tests themselves always run inside that venv, never against ambient
# interpreter state, so a clean checkout needs nothing installed by hand.
PYTHON ?= python3
NPU_SIDECAR_VENV := $(NPU_SIDECAR_DIR)/.venv
NPU_SIDECAR_PY := $(CURDIR)/$(NPU_SIDECAR_VENV)/bin/python
# One stamp per installed extra set, rebuilt whenever pyproject.toml changes.
NPU_SIDECAR_DEV_STAMP := $(NPU_SIDECAR_VENV)/.stamp-dev
NPU_SIDECAR_DEVICE_STAMP := $(NPU_SIDECAR_VENV)/.stamp-device

$(NPU_SIDECAR_VENV)/bin/python:
	@echo "$(BLUE)Creating NPU sidecar virtualenv with $(PYTHON)...$(NC)"
	@$(PYTHON) -m venv $(NPU_SIDECAR_VENV)
	@$(NPU_SIDECAR_PY) -m pip install -q --upgrade pip

$(NPU_SIDECAR_DEV_STAMP): $(NPU_SIDECAR_DIR)/pyproject.toml | $(NPU_SIDECAR_VENV)/bin/python
	@echo "$(BLUE)Installing NPU sidecar with the dev extra...$(NC)"
	@cd $(NPU_SIDECAR_DIR) && $(NPU_SIDECAR_PY) -m pip install -q -e '.[dev]'
	@touch $@

$(NPU_SIDECAR_DEVICE_STAMP): $(NPU_SIDECAR_DIR)/pyproject.toml | $(NPU_SIDECAR_VENV)/bin/python
	@echo "$(BLUE)Installing NPU sidecar with the device and dev extras...$(NC)"
	@cd $(NPU_SIDECAR_DIR) && $(NPU_SIDECAR_PY) -m pip install -q -e '.[device,dev]'
	@touch $@

.PHONY: test-npu-sidecar
test-npu-sidecar: $(NPU_SIDECAR_DEV_STAMP) ## Run NPU embedding sidecar tests (no device required)
	@echo "$(BLUE)Running NPU embedding sidecar tests...$(NC)"
	@cd $(NPU_SIDECAR_DIR) && $(NPU_SIDECAR_PY) -m pytest tests/ -q -p no:warnings
	@echo "$(GREEN)✓ NPU sidecar tests passed$(NC)"

.PHONY: coverage-npu-sidecar
coverage-npu-sidecar: $(NPU_SIDECAR_DEV_STAMP) ## Generate NPU embedding sidecar coverage report
	@echo "$(BLUE)Running NPU sidecar tests with coverage...$(NC)"
	@cd $(NPU_SIDECAR_DIR) && $(NPU_SIDECAR_PY) -m pytest tests/ -q -p no:warnings \
		--cov=npu_embedding --cov-report=term-missing

.PHONY: test-npu-sidecar-device
test-npu-sidecar-device: $(NPU_SIDECAR_DEVICE_STAMP) ## Run NPU sidecar tests against real OpenVINO (installs the `device` extra into the sidecar venv)
	@echo "$(BLUE)Running NPU sidecar device tests (real OpenVINO)...$(NC)"
	@echo "$(YELLOW)Set NPU_EMBEDDING_TEST_DEVICE=NPU on the NPU host to exercise the device.$(NC)"
	@cd $(NPU_SIDECAR_DIR) && $(NPU_SIDECAR_PY) -m pytest tests_device/ -q -p no:warnings
	@echo "$(GREEN)✓ NPU sidecar device tests passed$(NC)"

.PHONY: clean-npu-sidecar
clean-npu-sidecar: ## Remove the NPU sidecar virtualenv (rebuilt on next use)
	@rm -rf $(NPU_SIDECAR_VENV)

.PHONY: integration-test-orchestration
integration-test-orchestration: ## Run orchestrator E2E integration tests in Docker (Ollama via local CPU container; pass GPU_HOST=<host> for a remote GPU)
	@$(MAKE) integration-test QUICBAAS_TEST_FILTER="./test/integration/orchestration/..." OLLAMA_CPU=$${OLLAMA_CPU:-1}

.PHONY: integration-test-orchestrator
integration-test-orchestrator: ## Run the orchestrator integration suite and the multi-protocol CLI orchestrator inference tests (Ollama via local CPU container; pass GPU_HOST=<host> for a remote GPU)
	@$(MAKE) integration-test QUICBAAS_TEST_FILTER="./test/integration/orchestrator/..."
	@$(MAKE) integration-test QUICBAAS_TEST_FILTER="-run TestOrchestratorInference ./test/integration/cli/..." OLLAMA_CPU=$${OLLAMA_CPU:-1}

.PHONY: integration-test-agents
integration-test-agents: ## Run full E2E agent orchestration tests with real agents (requires Docker + host OIDC credentials)
	@echo "$(BLUE)Running E2E agent orchestration tests...$(NC)"
	@if [ ! -d "$$HOME/.claude" ]; then \
		echo "$(YELLOW)WARNING: ~/.claude not found - Claude Code agents may not authenticate$(NC)"; \
	fi
	@COMPOSE_FILE="deployments/agents/docker-compose.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_AGENT)"; \
	trap '$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	if command -v nvidia-smi > /dev/null 2>&1 && nvidia-smi > /dev/null 2>&1; then \
		echo "$(GREEN)  ✓ GPU detected - enabling GPU acceleration$(NC)"; \
		COMPOSE_FILE="$$COMPOSE_FILE -f deployments/agents/docker-compose.gpu.yml"; \
	else \
		echo "$(YELLOW)  ⚠ No GPU detected - CPU inference only$(NC)"; \
	fi; \
	echo "$(YELLOW)Building agent containers...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE build 2>&1 | tail -5; \
	echo "$(YELLOW)Starting agent orchestration environment...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE up -d --wait quicbaas ollama 2>&1 | tail -10; \
	echo "$(YELLOW)Unsealing the server over the API...$(NC)"; \
	WAIT_COMPOSE="$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE"; \
	WAIT_STACK_SEAL_PASSPHRASE=agents-integration-test-passphrase; export WAIT_STACK_SEAL_PASSPHRASE; \
	COMPOSE="$$WAIT_COMPOSE" bash test/integration/wait_stack.sh unseal-services /data/certs/ca-chain.crt 120 quicbaas || exit 1; \
	echo "$(YELLOW)Pulling Ollama models...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull all-minilm 2>&1 | tail -1; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE exec -T ollama ollama pull tinyllama 2>&1 | tail -1; \
	QUICBAAS_ADDR=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port quicbaas 8080); \
	OLLAMA_ADDR=$$($(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE port ollama 11434); \
	QUICBAAS_PORT=$${QUICBAAS_ADDR##*:}; \
	OLLAMA_PORT=$${OLLAMA_ADDR##*:}; \
	echo "$(GREEN)Environment ready$(NC)"; \
	echo "$(BLUE)Running E2E agent orchestration tests...$(NC)"; \
	QUICBAAS_URL=http://localhost:$$QUICBAAS_PORT \
		OLLAMA_URL=http://localhost:$$OLLAMA_PORT \
		GOTOOLCHAIN=go$(GO_VERSION) \
		$(GOTEST) -v -tags 'integration agents' -timeout 600s \
		./test/integration/agents/... 2>&1 | tee integration-test-agents.log; \
	TEST_EXIT=$${PIPESTATUS[0]}; \
	echo "$(BLUE)Stopping agent environment...$(NC)"; \
	$(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local; \
	if [ $$TEST_EXIT -eq 0 ]; then \
		echo "$(GREEN)✓ E2E agent orchestration tests PASSED$(NC)"; \
	else \
		echo "$(RED)✗ E2E agent orchestration tests FAILED$(NC)"; \
	fi; \
	exit $$TEST_EXIT

# =============================================================================
# UI wire contract (pkg/uicontract)
# =============================================================================
#
# Compares the TypeScript SDK's hand-written response types against the Go
# structs the server serialises. Untagged on purpose: a contract test some
# build pass omits is a contract nothing checks.

.PHONY: test-uicontract
test-uicontract: ## Run the TypeScript/Go wire contract test
	@echo "$(BLUE)Running UI wire contract test...$(NC)"
	$(GOTEST) -v -count=1 ./pkg/uicontract/...

.PHONY: coverage-uicontract
coverage-uicontract: ## Generate coverage report for the uicontract package
	@mkdir -p $(COVERAGE_DIR)
	$(GOTEST) -v -count=1 -coverprofile=$(COVERAGE_DIR)/coverage-uicontract.out -covermode=atomic ./pkg/uicontract/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-uicontract.out -o $(COVERAGE_DIR)/coverage-uicontract.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-uicontract.out | grep total

.PHONY: coverage-orchestration
coverage-orchestration: ## Generate coverage report for orchestration package
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags 'rag mcp $(BUILD_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-orchestration.out -covermode=atomic ./pkg/orchestration/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-orchestration.out -o $(COVERAGE_DIR)/coverage-orchestration.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-orchestration.out | grep total

.PHONY: bench-orchestration
bench-orchestration: ## Run orchestration package benchmarks
	@echo "$(BLUE)Running orchestration benchmarks...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags 'rag mcp $(BUILD_TAGS)' -bench=. -benchmem -run=^$$ ./pkg/orchestration/...

# =============================================================================
# Pooled Provider Account Tests (the `quicbaas account` surface)
#
# The account surface spans six transports plus the SDK and CLI, so its
# targets fan out across every package that carries a piece of it rather than
# a single directory.
# =============================================================================

ACCOUNT_PKGS := ./pkg/service/... ./pkg/api/rest/... ./pkg/api/grpc/... ./pkg/api/mcp/... ./cmd/quicbaas/...

.PHONY: test-account
test-account: ## Run pooled provider account unit tests (service + all transports + CLI)
	@echo "$(BLUE)Running pooled provider account tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -count=1 -tags '$(BUILD_TAGS)' -run 'Account' $(ACCOUNT_PKGS)
	@echo "$(BLUE)Running SDK account client + transport tests...$(NC)"
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -count=1 -run 'Account' ./client/account/... ./transport/...

.PHONY: coverage-account
coverage-account: ## Generate coverage report for the pooled provider account surface
	@mkdir -p $(COVERAGE_DIR)
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -coverprofile=../../$(COVERAGE_DIR)/coverage-account.out -covermode=atomic ./client/account/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-account.out -o $(COVERAGE_DIR)/coverage-account.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-account.out | grep total

.PHONY: bench-account
bench-account: ## Run pooled provider account benchmarks
	@echo "$(BLUE)Running pooled provider account benchmarks...$(NC)"
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -bench=. -benchmem -run=^$$ ./client/account/...

.PHONY: test-registry
test-registry: ## Run service registry unit tests (storage, service, every transport, SDK client, CLI)
	@echo "$(BLUE)Running service registry unit tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race -tags '$(TEST_TAGS)' ./pkg/registry/...
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race -tags '$(TEST_TAGS)' -run 'Registry' ./pkg/service/ ./pkg/api/grpc/ ./pkg/api/rest/ ./pkg/api/mcp/ ./cmd/quicbaas/
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race ./client/registry/... && \
		GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race -run 'Registry' ./transport/...

.PHONY: coverage-registry
coverage-registry: ## Generate coverage report for the service registry packages
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-registry.out -covermode=atomic ./pkg/registry/...
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-registry.out | grep total
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -cover ./client/registry/...

.PHONY: bench-registry
bench-registry: ## Run service registry benchmarks
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -bench=. -benchmem -run=^$$ ./pkg/registry/...

.PHONY: integration-test-registry
integration-test-registry: ## Run service registry CLI integration tests (all transports, in the devcontainer)
	@$(MAKE) integration-test WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 QUICBAAS_TEST_FILTER="-run TestServiceRegistry ./test/integration/cli/..."

.PHONY: integration-test-services
integration-test-services: ## Run service plane integration tests (a real node started WithServicePlane, in the devcontainer)
	@$(MAKE) integration-test QUICBAAS_TEST_FILTER="./test/integration/services/..."

.PHONY: test-attestation
test-attestation: ## Run attestation Verifier unit tests (service, every transport, SDK, CLI)
	@echo "$(BLUE)Running attestation unit tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race -tags '$(TEST_TAGS)' -run 'Attestation|Verifier|ComparePCRBaseline' ./pkg/service/... ./pkg/api/grpc/ ./pkg/api/rest/ ./pkg/api/mcp/ ./cmd/quicbaas/
	cd sdk/go && GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -race -run 'Attestation' . ./transport/...

.PHONY: coverage-attestation
coverage-attestation: ## Generate coverage report for the attestation Verifier
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -tags '$(TEST_TAGS)' -run 'Verifier|ComparePCRBaseline|Attestation' -coverprofile=$(COVERAGE_DIR)/coverage-attestation.out -covermode=atomic ./pkg/service/
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-attestation.out | grep -E 'attestation_verifier.go|total'

.PHONY: bench-attestation
bench-attestation: ## Run attestation Verifier benchmarks
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -tags '$(TEST_TAGS)' -bench='Appraise' -benchmem -run=^$$ ./pkg/service/

.PHONY: integration-test-attestation
integration-test-attestation: ## Run attestation Verifier CLI integration tests (all transports, in the devcontainer)
	@$(MAKE) integration-test WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 QUICBAAS_TEST_FILTER="-run TestAttestationVerifier ./test/integration/cli/..."

.PHONY: integration-test-barrier
integration-test-barrier: ## Run system barrier CLI integration tests (init, unseal, seal, rekey, recovery, Shamir custody; all six transports, in the devcontainer)
	@$(MAKE) integration-test WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 QUICBAAS_TEST_FILTER="-run TestBarrier ./test/integration/cli/..."

.PHONY: integration-test-account
integration-test-account: ## Run pooled provider account CLI integration tests (all transports, in the devcontainer)
	@$(MAKE) integration-test WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 QUICBAAS_TEST_FILTER="-run TestAgentAccount ./test/integration/cli/..."

.PHONY: integration-test-agent-catalog
integration-test-agent-catalog: ## Run tenant Agent catalog CLI integration tests: own agents, each with its account and model (all transports, in the devcontainer)
	@$(MAKE) integration-test WITH_REST=1 WITH_QUIC=1 WITH_MCP=1 QUICBAAS_TEST_FILTER="-run TestAgentCatalog ./test/integration/cli/..."

# SPEC row kubernetes-build-tag is a property of the build, not of a running
# node, so its suite drives the Go toolchain on the default tag set
# (BUILD_TAGS, without kubernetes) and on it plus kubernetes: no k8s.io module
# in the shipped binaries, the CRI endpoint's descriptive error without the
# tag, and no unit, key release, policy or image package behind it. No Docker.
.PHONY: integration-test-kubernetes-build-tag
integration-test-kubernetes-build-tag: ## Run the kubernetes build tag integration tests (default build links no k8s.io; stub error without the tag)
	@echo "$(BLUE)Running kubernetes build tag integration tests...$(NC)"
	QUICBAAS_BUILD_TAGS='$(strip $(BUILD_TAGS))' GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -timeout 15m -tags 'integration $(strip $(BUILD_TAGS))' ./test/integration/kubernetes_build_tag/...

.PHONY: integration-test-plugin-namespace
integration-test-plugin-namespace: ## Run the plugin namespace guard suite (guards pass on the shipped tags; a planted reserved name fails the build). No Docker.
	@echo "$(BLUE)Running plugin namespace guard integration tests...$(NC)"
	QUICBAAS_BUILD_TAGS='$(strip $(BUILD_TAGS))' GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -timeout 15m -tags 'integration $(strip $(BUILD_TAGS))' ./test/integration/plugin_namespace/...

.PHONY: integration-test-plugin-ingress
integration-test-plugin-ingress: ## Run the plugin ingress host listener suite (TCP and UDP on loopback: client address delivered, rate limit, removed port, signed approved list). No Docker.
	@echo "$(BLUE)Running plugin ingress host listener integration tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -timeout 10m -tags 'integration $(strip $(BUILD_TAGS))' ./test/integration/plugin_ingress/...

# =============================================================================
# KV Store Adapter Tests
# =============================================================================

.PHONY: test-kvstore
test-kvstore: ## Run kvstore package unit tests
	@echo "$(BLUE)Running kvstore tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -count=1 -tags '$(BUILD_TAGS)' ./pkg/kvstore/...

.PHONY: coverage-kvstore
coverage-kvstore: ## Generate coverage report for kvstore package
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags '$(BUILD_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-kvstore.out -covermode=atomic ./pkg/kvstore/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-kvstore.out -o $(COVERAGE_DIR)/coverage-kvstore.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-kvstore.out | grep total

.PHONY: bench-kvstore
bench-kvstore: ## Run kvstore package benchmarks
	@echo "$(BLUE)Running kvstore benchmarks...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -v -race -tags '$(BUILD_TAGS)' -bench=. -benchmem -run=^$$ ./pkg/kvstore/...

# =============================================================================
# Go SDK Tests
# =============================================================================

# The `grep -v '/test/'` in test-sdk-go and test-sdk-go-coverage is a tracked
# exclusion, not an oversight: it keeps sdk/go/test/integration -- the
# docker-compose harness -- out of the per-push gate: it needs Docker and is slow.
# Its compose file builds the server from test/integration/Dockerfile.dev, which
# resolves first-party modules from published tags (no sibling checkouts, no
# go.work), so the image builds on a runner. It runs, off the gate, in the
# `sdk-go-integration` job of .github/workflows/nightly.yml (workflow_dispatch,
# the coordinator's nightly full tier) via `make integration-test-sdk-go`.
# Moving it into ci.yml is a deliberate change, not an automatic one.
.PHONY: test-sdk-go
test-sdk-go: ## Run Go SDK unit tests (excludes integration tests)
	@echo "$(BLUE)Running Go SDK unit tests...$(NC)"
	@cd sdk/go || exit 1; $(call go_packages,./...,/test/); \
	CGO_ENABLED=1 $(TEST_CPU_ENV) go test -v -race -count=1 $(TEST_CPU_FLAGS) $$pkgs
	@# go-qrdb builds its RAG client only under qrdb_vector, so the re-export of it (qrdb_rag.go and the REST and MCP adapters, #1672) needs a tagged pass.
	cd sdk/go && CGO_ENABLED=1 $(TEST_CPU_ENV) go test -race -count=1 $(TEST_CPU_FLAGS) -tags qrdb_vector -run 'QRDBRAG' . ./transport/rest/ ./transport/mcp/
	@# The mock-transport suite (#3438): no build tag and no server, so it runs here; go_packages above drops every /test/ package.
	cd sdk/go && CGO_ENABLED=1 $(TEST_CPU_ENV) go test -race -count=1 $(TEST_CPU_FLAGS) ./test/mock/...
	@# The RAG tests build only under the rag tag, the MCP ones under mcp too, so the untagged pass above leaves them out (#3438).
	cd sdk/go && CGO_ENABLED=1 $(TEST_CPU_ENV) go test -race -count=1 $(TEST_CPU_FLAGS) -tags 'rag' -run 'TestEmbeddedRAG' ./transport/embedded/
	cd sdk/go && CGO_ENABLED=1 $(TEST_CPU_ENV) go test -race -count=1 $(TEST_CPU_FLAGS) -tags 'rag' -run 'TestRAGHandler_RoundTrip' ./transport/grpc/
	cd sdk/go && CGO_ENABLED=1 $(TEST_CPU_ENV) go test -race -count=1 $(TEST_CPU_FLAGS) -tags 'mcp rag' -run 'TestRAGClient_MCP' ./transport/mcp/
	@echo "$(GREEN)✓ Go SDK unit tests passed$(NC)"

.PHONY: test-sdk-go-coverage
test-sdk-go-coverage: ## Run Go SDK tests with coverage report (excludes integration tests)
	@echo "$(BLUE)Running Go SDK tests with coverage...$(NC)"
	@cd sdk/go || exit 1; $(call go_packages,./...,/test/); \
	go test -coverprofile=coverage.out -covermode=atomic $$pkgs
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@cd sdk/go && go tool cover -func=coverage.out | grep -E "^(github|total)"
	@echo ""

.PHONY: test-sdk-go-coverage-html
test-sdk-go-coverage-html: test-sdk-go-coverage ## Generate HTML coverage report for Go SDK
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@cd sdk/go && go tool cover -html=coverage.out -o coverage.html
	@echo "$(GREEN)Coverage report generated: sdk/go/coverage.html$(NC)"

# Note: integration-test-sdk-go is defined in the dynamic section above

.PHONY: integration-test-plugin-kit
# plugin-kit (#3571): the release proto artifact is packed from this tree and a
# plugin proto outside the repository compiles against it alone (protoc is
# required here; the unit run skips those tests without it), and a client built
# by WithHostSocket from a unit's environment completes mutual TLS on a host
# socket on the quicbaas and go-qrdb sub-clients and presents a renewed
# certificate on its next handshake.
integration-test-plugin-kit: ## Run the plugin-kit integration tests (proto artifact, host socket client)
	@echo "$(BLUE)Running plugin-kit integration tests...$(NC)"
	@PROTOPACK_REQUIRE_PROTOC=1 $(GOTEST) -count=1 ./scripts/release/protopack/...
	@cd sdk/go && $(GOTEST) -race -count=1 -run 'TestWithHostSocket' .
	@echo "$(GREEN)✓ plugin-kit integration tests passed$(NC)"

.PHONY: integration-test-sdk-go-mock
integration-test-sdk-go-mock: ## Run Go SDK mock-based tests only (no Docker required)
	@echo "$(BLUE)Running Go SDK mock-based tests...$(NC)"
	@cd sdk/go && MOCK_ONLY=true go test -v -race -count=1 ./test/integration/... ./test/mock/...
	@echo "$(GREEN)✓ Go SDK mock tests passed$(NC)"

.PHONY: bench-sdk-go
bench-sdk-go: ## Run Go SDK benchmarks
	@echo "$(BLUE)Running Go SDK benchmarks...$(NC)"
	@cd sdk/go && go test -bench=. -benchmem ./...

# ==============================================================================
# Secrets Config Resolution Package Targets
# ==============================================================================

.PHONY: test-secrets-resolver
test-secrets-resolver: ## Run secrets config resolution unit tests
	@echo "$(BLUE)Running secrets resolver unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 ./pkg/config/secrets/...
	@echo "$(GREEN)✓ Secrets resolver tests passed$(NC)"

.PHONY: coverage-secrets-resolver
coverage-secrets-resolver: ## Generate coverage report for secrets resolver
	@echo "$(BLUE)Running secrets resolver tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/secrets-resolver.out -covermode=atomic ./pkg/config/secrets/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/secrets-resolver.out | grep -E "^(github|total)"
	@echo ""

.PHONY: coverage-secrets-resolver-html
coverage-secrets-resolver-html: coverage-secrets-resolver ## Generate HTML coverage report for secrets resolver
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@go tool cover -html=$(COVERAGE_DIR)/secrets-resolver.out -o $(COVERAGE_DIR)/secrets-resolver.html
	@echo "$(GREEN)Coverage report generated: $(COVERAGE_DIR)/secrets-resolver.html$(NC)"

.PHONY: bench-secrets-resolver
bench-secrets-resolver: ## Run secrets resolver benchmarks
	@echo "$(BLUE)Running secrets resolver benchmarks...$(NC)"
	@$(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) ./pkg/config/secrets/...

# ==============================================================================
# Dynamic Secrets / Credential Lease Targets
# ==============================================================================
#
# The capability Security().DynamicSecrets() exposes: the lease manager whose
# state lives in the embedded qrdb node (pkg/lease), the credential generator SPI
# (pkg/credentials), the service handler, and the pooled-credential DELIVERY
# grants built over the same lease manager (go-quicbaas#902).

DYNSECRETS_PKGS = ./pkg/lease/... ./pkg/credentials/...

.PHONY: test-dynamic-secrets
test-dynamic-secrets: ## Run dynamic secrets + credential lease unit tests
	@echo "$(BLUE)Running dynamic secrets and credential lease tests...$(NC)"
	@$(GOTEST) -v -race -count=1 -tags '$(TEST_TAGS)' $(DYNSECRETS_PKGS)
	@echo "$(BLUE)Running the service handler and the delivery-grant surface...$(NC)"
	@$(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' \
		-run 'DynamicSecret|Lease|Grant|Materialize' \
		./pkg/service/... ./pkg/server/... ./pkg/orchestration/... ./pkg/fleet/...
	@echo "$(GREEN)✓ Dynamic secrets tests passed$(NC)"

.PHONY: coverage-dynamic-secrets
coverage-dynamic-secrets: ## Generate coverage report for the dynamic secrets subsystem
	@echo "$(BLUE)Running dynamic secrets tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/dynamic-secrets.out -covermode=atomic $(DYNSECRETS_PKGS)
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/dynamic-secrets.out | grep -E "^(github|total)"
	@echo ""

.PHONY: bench-dynamic-secrets
bench-dynamic-secrets: ## Run lease manager benchmarks
	@echo "$(BLUE)Running lease manager benchmarks...$(NC)"
	@$(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) -tags '$(TEST_TAGS)' ./pkg/lease/...

# =============================================================================
# File Storage Targets
# =============================================================================

.PHONY: test-storage-file
test-storage-file: ## Run file storage unit tests
	@echo "$(BLUE)Running file storage unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 ./pkg/storage/file/...

.PHONY: coverage-storage-file
coverage-storage-file: ## Generate coverage report for file storage
	@echo "$(BLUE)Running file storage tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -tags '$(TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/storage-file.out -covermode=atomic ./pkg/storage/file/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/storage-file.out | grep -E "^(github|total)"
	@echo ""

.PHONY: coverage-storage-file-html
coverage-storage-file-html: coverage-storage-file ## Generate HTML coverage report for file storage
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@go tool cover -html=$(COVERAGE_DIR)/storage-file.out -o $(COVERAGE_DIR)/storage-file.html
	@echo "$(GREEN)Coverage report generated: $(COVERAGE_DIR)/storage-file.html$(NC)"

.PHONY: integration-test-storage-file
integration-test-storage-file: ## Run file storage integration tests
	@echo "$(BLUE)Running file storage integration tests...$(NC)"
	@$(GOTEST) -v -race -count=1 -tags=integration ./pkg/storage/file/...

.PHONY: bench-storage-file
bench-storage-file: ## Run file storage benchmarks
	@echo "$(BLUE)Running file storage benchmarks...$(NC)"
	@$(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) ./pkg/storage/file/...

# =============================================================================
# HNSW Distance Functions (go-qrdb)
# =============================================================================
# The HNSW distance tests live in go-qrdb and run in go-qrdb's own CI.
# They were previously delegated into .deps/go-qrdb, a vendored sibling
# working-tree copy removed at the 2026-08-13 dependency-resolution cutover
# (deps resolve from Gitea as tagged modules; nothing builds from .deps).

.PHONY: test-hnsw-distance
test-hnsw-distance: ## (moved) HNSW tests run in go-qrdb's own repo/CI
	@echo "test-hnsw-distance moved to go-qrdb (dependency-resolution.md); run it there."

.PHONY: bench-hnsw-distance
bench-hnsw-distance: ## (moved) HNSW benchmarks run in go-qrdb's own repo/CI
	@echo "bench-hnsw-distance moved to go-qrdb (dependency-resolution.md); run it there."

.PHONY: coverage-hnsw-distance
coverage-hnsw-distance: ## (moved) HNSW coverage runs in go-qrdb's own repo/CI
	@echo "coverage-hnsw-distance moved to go-qrdb (dependency-resolution.md); run it there."


# ==============================================================================
# Vector Filter Tests
# ==============================================================================

.PHONY: test-vector-filter
test-vector-filter: ## Run vector filter unit tests
	@echo "$(BLUE)Running vector filter unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 ./pkg/vector/filter/...

.PHONY: coverage-vector-filter
coverage-vector-filter: ## Generate vector filter coverage report
	@echo "$(BLUE)Running vector filter tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -coverprofile=$(COVERAGE_DIR)/vector-filter.out -covermode=atomic ./pkg/vector/filter/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/vector-filter.out | grep -E "^(github|total)"
	@echo ""

.PHONY: coverage-vector-filter-html
coverage-vector-filter-html: coverage-vector-filter ## Generate HTML coverage report for vector filter
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@go tool cover -html=$(COVERAGE_DIR)/vector-filter.out -o $(COVERAGE_DIR)/vector-filter.html
	@echo "$(GREEN)Coverage report generated: $(COVERAGE_DIR)/vector-filter.html$(NC)"

.PHONY: bench-vector-filter
bench-vector-filter: ## Run vector filter benchmarks
	@echo "$(BLUE)Running vector filter benchmarks...$(NC)"
	@$(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) ./pkg/vector/filter/...

# ==============================================================================
# Vector Scalar Index Tests
# ==============================================================================

.PHONY: test-vector-scalar-index
test-vector-scalar-index: ## Run scalar index unit tests (go-qrdb)
	@echo "$(BLUE)Running scalar index unit tests...$(NC)"
	@echo "test-vector-scalar-index moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: coverage-vector-scalar-index
coverage-vector-scalar-index: ## Generate scalar index coverage (go-qrdb)
	@echo "$(BLUE)Running scalar index coverage...$(NC)"
	@echo "coverage-vector-scalar-index moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: bench-vector-scalar-index
bench-vector-scalar-index: ## Run scalar index benchmarks (go-qrdb)
	@echo "$(BLUE)Running scalar index benchmarks...$(NC)"
	@echo "bench-vector-scalar-index moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

# ==============================================================================
# GPU Vector Index Tests
# ==============================================================================

# GPU Build Configuration
WITH_GPU ?= 0

ifeq ($(WITH_GPU),1)
  BUILD_TAGS += gpu
  CGO_ENABLED := 1
endif

.PHONY: test-vector-gpu
test-vector-gpu: ## Run GPU unit tests (stubs without GPU hardware)
	@echo "$(BLUE)Running GPU vector index unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 -tags 'vector qrdb_vector' ./pkg/server/...
	@echo "test-vector-gpu moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: coverage-vector-gpu
coverage-vector-gpu: ## Generate GPU vector index coverage (go-qrdb)
	@echo "$(BLUE)Running GPU vector index coverage...$(NC)"
	@echo "coverage-vector-gpu moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: bench-vector-gpu
bench-vector-gpu: ## Run GPU benchmarks (requires GPU hardware)
	@echo "$(BLUE)Running GPU vector index benchmarks...$(NC)"
	@echo "bench-vector-gpu moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: build-gpu
build-gpu: ## Build with GPU acceleration (requires NVIDIA cuVS)
	WITH_GPU=1 $(MAKE) build


# ==============================================================================
# Vector Quantization Tests
# ==============================================================================

.PHONY: test-vector-quantization
test-vector-quantization: ## Run quantization unit tests (go-qrdb)
	@echo "$(BLUE)Running vector quantization unit tests...$(NC)"
	@echo "test-vector-quantization moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: coverage-vector-quantization
coverage-vector-quantization: ## Generate quantization coverage (go-qrdb)
	@echo "$(BLUE)Running vector quantization coverage...$(NC)"
	@echo "coverage-vector-quantization moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: bench-vector-quantization
bench-vector-quantization: ## Run quantization benchmarks (go-qrdb)
	@echo "$(BLUE)Running vector quantization benchmarks...$(NC)"
	@echo "bench-vector-quantization moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."
# ==============================================================================
# Vector Distributed Search Tests
# ==============================================================================

.PHONY: test-vector-distributed
test-vector-distributed: ## Run distributed search unit tests
	@echo "$(BLUE)Running distributed search unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 -run 'TestMerge|TestDistributed|TestShardRouter|TestDedup|TestResultHeap' ./pkg/service/...

.PHONY: coverage-vector-distributed
coverage-vector-distributed: ## Generate distributed search coverage
	@echo "$(BLUE)Running distributed search tests with coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -coverprofile=$(COVERAGE_DIR)/vector-distributed.out -covermode=atomic -run 'TestMerge|TestDistributed|TestShardRouter|TestDedup|TestResultHeap' ./pkg/service/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/vector-distributed.out | grep -E "^(github|total)"
	@echo ""

.PHONY: coverage-vector-distributed-html
coverage-vector-distributed-html: coverage-vector-distributed ## Generate HTML coverage report for distributed search
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@go tool cover -html=$(COVERAGE_DIR)/vector-distributed.out -o $(COVERAGE_DIR)/vector-distributed.html
	@echo "$(GREEN)Coverage report generated: $(COVERAGE_DIR)/vector-distributed.html$(NC)"

.PHONY: bench-vector-distributed
bench-vector-distributed: ## Run distributed search benchmarks
	@echo "$(BLUE)Running distributed search benchmarks...$(NC)"
	@$(GOTEST) -bench=BenchmarkMerge -benchmem -benchtime=$(BENCHTIME) ./pkg/service/...

# ==============================================================================
# Auto-Index Recommender Tests
# ==============================================================================

.PHONY: test-vector-autoindex
test-vector-autoindex: ## Run auto-index recommender tests
	@echo "$(BLUE)Running auto-index recommender unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 ./pkg/vector/autoindex/...

.PHONY: coverage-vector-autoindex
coverage-vector-autoindex: ## Generate auto-index coverage
	@echo "$(BLUE)Running auto-index recommender coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -coverprofile=$(COVERAGE_DIR)/vector-autoindex.out -covermode=atomic ./pkg/vector/autoindex/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/vector-autoindex.out | grep -E "^(github|total)"
	@echo ""

.PHONY: coverage-vector-autoindex-html
coverage-vector-autoindex-html: coverage-vector-autoindex ## Generate HTML coverage report for auto-index
	@echo "$(BLUE)Generating HTML coverage report...$(NC)"
	@go tool cover -html=$(COVERAGE_DIR)/vector-autoindex.out -o $(COVERAGE_DIR)/vector-autoindex.html
	@echo "$(GREEN)Coverage report generated: $(COVERAGE_DIR)/vector-autoindex.html$(NC)"

# ==============================================================================
# Compaction State Machine Tests
# ==============================================================================

.PHONY: test-vector-compaction
test-vector-compaction: ## Run compaction state machine tests
	@echo "$(BLUE)Running compaction state machine unit tests...$(NC)"
	@$(GOTEST) -v -race -count=1 -run 'TestCompaction|TestInvalidTransition' ./pkg/service/...

.PHONY: coverage-vector-compaction
coverage-vector-compaction: ## Generate compaction state machine coverage
	@echo "$(BLUE)Running compaction state machine coverage...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@$(GOTEST) -coverprofile=$(COVERAGE_DIR)/vector-compaction.out -covermode=atomic -run 'TestCompaction|TestInvalidTransition' ./pkg/service/...
	@echo ""
	@echo "$(GREEN)Coverage Summary:$(NC)"
	@go tool cover -func=$(COVERAGE_DIR)/vector-compaction.out | grep vector_compaction
	@echo ""

# ==============================================================================
# Bloom Filter Tests (go-qrdb)
# ==============================================================================

.PHONY: test-vector-bloom
test-vector-bloom: ## Run bloom filter unit tests (go-qrdb)
	@echo "$(BLUE)Running bloom filter unit tests...$(NC)"
	@echo "test-vector-bloom moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: coverage-vector-bloom
coverage-vector-bloom: ## Generate bloom filter coverage (go-qrdb)
	@echo "$(BLUE)Running bloom filter coverage...$(NC)"
	@echo "coverage-vector-bloom moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

.PHONY: bench-vector-bloom
bench-vector-bloom: ## Run bloom filter benchmarks (go-qrdb)
	@echo "$(BLUE)Running bloom filter benchmarks...$(NC)"
	@echo "bench-vector-bloom moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

# ==============================================================================
# Aggregate Vector Coverage
# ==============================================================================

.PHONY: coverage-vector
coverage-vector: ## Run all vector package coverage
	@echo "$(BLUE)Running all vector coverage targets...$(NC)"
	@$(MAKE) coverage-hnsw-distance
	@$(MAKE) coverage-vector-filter
	@$(MAKE) coverage-vector-scalar-index
	@$(MAKE) coverage-vector-gpu
	@$(MAKE) coverage-vector-quantization
	@$(MAKE) coverage-vector-autoindex
	@$(MAKE) coverage-vector-compaction
	@$(MAKE) coverage-vector-distributed
	@echo "coverage-vector-bloom moved to go-qrdb (dependency-resolution.md); .deps was removed at the 2026-08-13 cutover."

# ==============================================================================
# Cross-Project Naming + Consistency (Phase 14 of seal→barrier rename)
# ==============================================================================

.PHONY: verify-naming
verify-naming: ## Fail if the retired product word is back, or Seal* ships outside the documented alias surface
	@echo "$(BLUE)verify-naming: scanning for the retired product word and non-aliased Seal* code paths...$(NC)"
	@$(GOCMD) run ./scripts/verifynaming

.PHONY: check-reciprocal-pins
check-reciprocal-pins: ## Fail when this repo's modules pin each other, or a shared first-party dep, inconsistently
	@echo "$(BLUE)check-reciprocal-pins: comparing module pins across go.mod files...$(NC)"
	@scripts/check-reciprocal-pins.sh

.PHONY: verify-cli-flags
verify-cli-flags: ## Diff the init flag set of xkmsctl against quicbaas (STRICT=1 to fail on drift)
	@echo "$(BLUE)verify-cli-flags: comparing the xkmsctl and quicbaas init flag surfaces...$(NC)"
	@$(GOCMD) run ./scripts/verifycliflags $(if $(filter 1,$(STRICT)),-strict,)

.PHONY: verify-api-shapes
verify-api-shapes: ## Diff QuicBaaS Barrier*/Ceremony*/Bootstrap* TS types and their fields against go-qrdb canonical Go types
	@echo "$(BLUE)verify-api-shapes: comparing TypeScript types against go-qrdb canonical Go types...$(NC)"
	@$(GOCMD) run ./scripts/verifyapishapes

.PHONY: verify-public-surface
# The public-surface table's gate (SPEC row public-surface-stability, #3527):
# runs the guard of every surface and extension contract in pkg/publicsurface
# (route goldens, proto-breaking, verify-api-shapes, verify-cli-flags STRICT=1).
# A guard that fails, is skipped or does not run fails the target.
verify-public-surface: ## Run every guard of the public-surface table (pkg/publicsurface); a skipped guard fails
	@echo "$(BLUE)verify-public-surface: running the guard of every public surface and extension contract...$(NC)"
	@$(GOCMD) run ./scripts/verifypublicsurface

# Read a Makefile variable from a gate: `make print-DOCKER_LOCAL_IMAGES`. The
# gates under scripts/ ask make for the variables a producer may name, because
# make is the authority on what $(DOCKER_IMAGE) expands to.
print-%:
	@echo "$($*)"

.PHONY: verify-clean-docker
verify-clean-docker: ## Fail if clean-docker reaches beyond this project's image tags or hides a failure
	@echo "$(BLUE)verify-clean-docker: checking cleanup scope and failure propagation...$(NC)"
	@$(GOCMD) run ./scripts/verifycleandocker

.PHONY: verify-integration-teardown
verify-integration-teardown: ## Fail if the integration stack can outlive a run that left early
	@echo "$(BLUE)verify-integration-teardown: checking the stack comes down on the early-exit path...$(NC)"
	@$(GOCMD) run ./scripts/verifyteardown

# GOMODAUTH_TOKEN_FILE must be set: the decoy token file's path relative to the gate's throwaway HOME, e.g. `.gate/tokens.env`.
.PHONY: verify-gomodauth
verify-gomodauth: ## Fail if a Docker test build receives module credentials, or the staged secret file is not empty and 0600
	@echo "$(BLUE)verify-gomodauth: checking module credentials are staged on any host and cleared after the build...$(NC)"
	@$(GOCMD) run ./scripts/verifygomodauth

.PHONY: verify
verify: verify-naming verify-cli-flags verify-api-shapes verify-clean-docker verify-integration-teardown verify-gomodauth ## Run all cross-project verifications
	@echo "$(GREEN)All verifications OK$(NC)"

# =============================================================================
# Server Package Tests
# =============================================================================

.PHONY: coverage-server-iam
coverage-server-iam: ## Generate coverage report for pkg/server (IAM always compiled)
	@mkdir -p $(COVERAGE_DIR)
	$(GOTEST) -count=1 -tags '$(IAM_TEST_TAGS)' -coverprofile=$(COVERAGE_DIR)/coverage-server-iam.out -covermode=atomic ./pkg/server/
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-server-iam.out -o $(COVERAGE_DIR)/coverage-server-iam.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-server-iam.out | tail -1

.PHONY: coverage-server-full
coverage-server-full: ## Merge unit + integration coverage for pkg/server (real daemon-boot coverage)
	@echo "$(BLUE)Generating combined coverage for pkg/server/...$(NC)"
	@mkdir -p $(COVERAGE_DIR)
	@echo "$(YELLOW)Stage 1/3: unit coverage (covermode=atomic, full integration tags)$(NC)"
	@# covermode=atomic matches the daemon binary, which is built with
	@# 'go build -cover -covermode=atomic' so that runtime/coverage.WriteCountersDir
	@# can flush deterministically on graceful shutdown. Matching modes lets
	@# gocovmerge union the unit profile with the daemon's textfmt profile.
	@# Full integration build tags are used so the instrumented source blocks line
	@# up with the daemon binary (which is built with the same tag set).
	@$(GOTEST) -count=1 -tags '$(INTEGRATION_BUILD_TAGS)' \
		-coverpkg=github.com/jeremyhahn/go-quicbaas/pkg/server \
		-coverprofile=$(COVERAGE_DIR)/coverage-server-unit.out \
		-covermode=atomic ./pkg/server/
	@echo "$(YELLOW)Stage 2/3: daemon-boot coverage from the running cluster$(NC)"
	@if [ "$$INTEGRATION_COVERAGE" = "1" ]; then \
		echo "$(BLUE)Building coverage-instrumented daemon and running the integration cluster...$(NC)"; \
		COVDATA_BASE=$$(pwd)/$(COVERAGE_DIR)/covdata; \
		rm -rf "$$COVDATA_BASE"; \
		mkdir -p "$$COVDATA_BASE/node1" "$$COVDATA_BASE/node2" "$$COVDATA_BASE/node3"; \
		chmod -R 0777 "$$COVDATA_BASE"; \
		COVER=1 \
		QUICBAAS_NODE_GOCOVERDIR=/covdata \
		QUICBAAS_COVDATA_DIR_NODE1="$$COVDATA_BASE/node1" \
		QUICBAAS_COVDATA_DIR_NODE2="$$COVDATA_BASE/node2" \
		QUICBAAS_COVDATA_DIR_NODE3="$$COVDATA_BASE/node3" \
		$(MAKE) integration-test || true; \
		echo "$(YELLOW)Extracting daemon coverage from $$COVDATA_BASE (covdata textfmt)...$(NC)"; \
		COVDIRS=$$(find "$$COVDATA_BASE" -maxdepth 1 -mindepth 1 -type d | paste -sd, -); \
		if [ -n "$$COVDIRS" ] && [ -n "$$(find "$$COVDATA_BASE" -name 'covmeta.*' -print -quit)" ]; then \
			$(GOCMD) tool covdata textfmt -i="$$COVDIRS" -o=$(COVERAGE_DIR)/coverage-server-integration-raw.out; \
			echo "mode: atomic" > $(COVERAGE_DIR)/coverage-server-integration.out; \
			grep "github.com/jeremyhahn/go-quicbaas/pkg/server/" $(COVERAGE_DIR)/coverage-server-integration-raw.out >> $(COVERAGE_DIR)/coverage-server-integration.out || true; \
			echo "$(GREEN)  ✓ Daemon coverage extracted ($$(go tool cover -func=$(COVERAGE_DIR)/coverage-server-integration.out 2>/dev/null | tail -1 | awk '{print $$NF}') from daemon boot)$(NC)"; \
		else \
			echo "$(RED)  ✗ No covdata emitted by the daemon (covmeta.* missing under $$COVDATA_BASE)$(NC)"; \
			echo "$(RED)    The instrumented daemon did not flush coverage — check graceful shutdown / GOCOVERDIR.$(NC)"; \
			echo "mode: atomic" > $(COVERAGE_DIR)/coverage-server-integration.out; \
		fi; \
	else \
		echo "$(YELLOW)Skipping integration stage (set INTEGRATION_COVERAGE=1 to include)$(NC)"; \
		echo "mode: atomic" > $(COVERAGE_DIR)/coverage-server-integration.out; \
	fi
	@echo "$(YELLOW)Stage 3/3: merging unit + daemon-boot profiles$(NC)"
	@$(GOCMD) run github.com/wadey/gocovmerge@latest \
		$(COVERAGE_DIR)/coverage-server-unit.out \
		$(COVERAGE_DIR)/coverage-server-integration.out \
		> $(COVERAGE_DIR)/coverage-server-merged.out 2>$(COVERAGE_DIR)/gocovmerge.err || \
		{ echo "$(RED)gocovmerge failed:$(NC)"; cat $(COVERAGE_DIR)/gocovmerge.err; \
		  cp $(COVERAGE_DIR)/coverage-server-unit.out $(COVERAGE_DIR)/coverage-server-merged.out; }
	@$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-server-merged.out -o $(COVERAGE_DIR)/coverage-server-merged.html
	@echo "$(GREEN)Combined coverage report: $(COVERAGE_DIR)/coverage-server-merged.html$(NC)"
	@echo "$(BLUE)Unit-only:$(NC)"; $(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-server-unit.out | tail -1
	@echo "$(BLUE)Combined (unit + daemon-boot):$(NC)"; $(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-server-merged.out | tail -1

SUBMODULE_TAGS := sdk/go
# Builds never resolve through a workspace: modules come from Gitea tags
# (dependency-resolution.md §2). Immunizes against stray go.work files.
export GOWORK=off

# ---- dependency-resolution.md targets (2026-08-13 cutover) ----
# SUBMODULE_TAGS lists nested modules tagged in lockstep with the root
# (release-versioning.md P2). deps-latest runs before compiling in a
# consumer repo; release-alpha publishes this repo's next -alpha tag to dev.
# deps-latest picks the highest tag INCLUDING -alpha prereleases — bare
# 'go get @latest' ignores prereleases and would downgrade to legacy v0.0.0.

.PHONY: release-alpha deps-latest changelog

# changelog folds changelog.d/*.md into a new CHANGELOG.md section and empties
# changelog.d (handbook release-versioning §5). Commit the result before
# tagging; release.yml does not run it. VERSION must come from the command
# line: the file-derived default is the version already released.
changelog: ## Fold changelog.d fragments into CHANGELOG.md (make changelog VERSION=vX.Y.Z)
	@$(GOCMD) run ./scripts/changelog -version '$(if $(filter command line,$(origin VERSION)),$(VERSION))'

release-alpha:
	@V=$$(git describe --tags --abbrev=0 --match 'v*' 2>/dev/null || echo v0.0.0-alpha); \
	NEXT=$$(echo $$V | awk -F'[.-]' '{printf "v%s.%s.%d-alpha", substr($$1,2), $$2, $$3+1}'); \
	echo $${NEXT#v} > VERSION && git add VERSION && git commit -q -m "chore(release): $$NEXT" || true; \
	git tag $$NEXT; \
	for s in $(SUBMODULE_TAGS); do git tag "$$s/$$NEXT"; done; \
	git push dev HEAD --tags && echo "Tagged $$NEXT"

# deps-check is the fifth CI stage (handbook ci-standard.md section 1): it fails
# when a direct requirement of either module, first-party or third-party, is
# behind its latest release and its go.mod line carries no comment giving the
# reason (devops.md section 9). It is the one stage that needs a module proxy at
# run time, so it does not inherit GOPROXY=off from the toolchain image:
# DEPS_CHECK_GOPROXY defaults to the fleet cache when DEVCACHE_GOPROXY is set,
# then the public proxy. First-party modules resolve through the proxy and the
# checksum database like any other.
DEPS_CHECK_GOPROXY ?= $(if $(DEVCACHE_GOPROXY),$(DEVCACHE_GOPROXY)|)https://proxy.golang.org
DEPS_CHECK_MODULES := . sdk/go
# The JSON fields scripts/depscheck reads, written by a template rather than
# `-json`: `-json` also resolves each module's retractions and deprecation,
# which fetches go.mod files into the module cache and stalls on the toolchain
# image's read-only cache. Update carries the latest release's time: depscheck
# reports a release younger than 7 days and fails one with no time (#1704).
DEPS_CHECK_TEMPLATE := {"Path":"{{.Path}}","Version":"{{.Version}}","Main":{{.Main}}{{with .Update}},"Update":{"Version":"{{.Version}}"{{with .Time}},"Time":"{{.UTC.Format "2006-01-02T15:04:05Z07:00"}}"{{end}}}{{end}}{{with .Replace}},"Replace":{"Path":"{{.Path}}"}{{end}}{{with .Error}},"Error":{"Err":{{printf "%q" .Err}}}{{end}}}

# The go command keeps the checksum database's state in $GOPATH/pkg/sumdb, and
# the toolchain image's GOPATH is read-only, so deps-check points GOPATH at a
# temporary directory. GOMODCACHE is pinned first so the module cache stays
# where it was. Checksum verification stays on.
.PHONY: deps-check
deps-check: ## Fail when a direct dependency is behind its latest release without a reason in go.mod
	@set -e; \
	export GOWORK=off GOPROXY='$(DEPS_CHECK_GOPROXY)' GOFLAGS=-mod=readonly GIT_TERMINAL_PROMPT=0; \
	export GOMODCACHE="$$($(GOCMD) env GOMODCACHE)"; \
	sumdb_gopath="$$(mktemp -d -t quicbaas-$(RUN_ID_SLUG)-gopath.XXXXXX)"; \
	trap 'rm -rf "$$sumdb_gopath"' EXIT; \
	export GOPATH="$$sumdb_gopath"; \
	status=0; \
	for dir in $(DEPS_CHECK_MODULES); do \
		listing="$$(mktemp -t quicbaas-$(RUN_ID_SLUG)-deps.XXXXXX)"; \
		direct="$$($(GOCMD) list -C "$$dir" -m -f '{{if not (or .Main .Indirect)}}{{.Path}}{{end}}' all)"; \
		$(GOCMD) list -C "$$dir" -e -m -u -f '$(DEPS_CHECK_TEMPLATE)' $$direct > "$$listing"; \
		$(GOCMD) run ./scripts/depscheck "$$dir/go.mod" < "$$listing" || status=1; \
		rm -f "$$listing"; \
	done; \
	exit $$status

# The devcontainer images every CI stage runs in (handbook devcontainer.md,
# ci-standard.md section 2): `toolchain` for build, unit tests, lint, security
# and deps-check; `integration` for the integration tests. The toolchain tag is
# a hash of everything the toolchain image is built from, so a commit that
# changes none of it reuses the image already built. The integration image
# holds the whole source tree, so its tag is the commit, plus `-dirty-` and a
# hash of the uncommitted changes when the tree is not clean: any source change
# gives a new tag and never reuses a stale image. GO_VERSION and GO_IMAGE_DIGEST reach
# the compose file from pkg/version/toolchain.mk; private modules reach the
# build through the gomodauth secret (docs/testing/private-modules.md), and the
# fleet's module cache through DEVCACHE_GOPROXY (devops.md section 2a) as the
# goproxy secret, never a build argument: a build argument is recorded in the
# image history, and scripts/ci-image-history.sh refuses a private address there.
DEVCONTAINER_DIR := build/docker/devcontainer
DEVCONTAINER_REPO := $(APP_NAME)-devcontainer
DEVCONTAINER_INPUTS := $(DEVCONTAINER_DIR)/Dockerfile $(DEVCONTAINER_DIR)/npm-tar-stream.js $(DEVCONTAINER_DIR)/npm-tar-stream_test.js \
	pkg/version/toolchain.mk go.mod go.sum sdk/go/go.mod sdk/go/go.sum \
	sdk/typescript/package.json sdk/typescript/package-lock.json sdk/typescript/svelte-security/package.json \
	sdk/javascript/package.json sdk/javascript/package-lock.json
DEVCONTAINER_HASH = $(shell cat $(DEVCONTAINER_INPUTS) | sha256sum | cut -c1-16)
TOOLCHAIN_IMAGE = $(DEVCONTAINER_REPO):toolchain-$(DEVCONTAINER_HASH)
SOURCE_DIRTY = $(shell if [ -n "$$(git status --porcelain)" ]; then \
	printf -- '-dirty-%s' "$$( { git status --porcelain; git diff HEAD; } | sha256sum | cut -c1-12)"; fi)
# CI names the integration image per run (ci-template IT_IMAGE), so its
# trivy and teardown steps find the image this built.
INTEGRATION_IMAGE = $(or $(IT_IMAGE),$(DEVCONTAINER_REPO):integration-$(shell git rev-parse HEAD)$(SOURCE_DIRTY))
# The Go build cache the integration node and test-runner image builds start
# from, passed to both Dockerfiles as the `gocache` build context (#3481). The
# default is an empty seed directory; CI passes the hosted Go cache it
# restored. Only compile results come from it: the binaries are built from
# the build's own sources.
IT_GOCACHE_DIR ?= $(CURDIR)/build/docker/gocache-seed
export IT_GOCACHE_DIR
DEVCONTAINER_COMPOSE = TOOLCHAIN_IMAGE='$(TOOLCHAIN_IMAGE)' \
	INTEGRATION_IMAGE='$(INTEGRATION_IMAGE)' QUICBAAS_INTEGRATION_IMAGE='$(INTEGRATION_IMAGE)' \
	INTEGRATION_BUILD_TAGS='$(strip $(INTEGRATION_BUILD_TAGS))' \
	QUICBAAS_BUILD_TAGS='$(strip $(BUILD_TAGS))' \
	GO_VERSION='$(GO_VERSION)' GO_IMAGE_DIGEST='$(GO_IMAGE_DIGEST)' \
	DEVCONTAINER_GOPROXY_FILE="$${devcontainer_goproxy:-/dev/null}" \
	DEVCONTAINER_APT_PROXY_FILE="$${devcontainer_apt_proxy:-/dev/null}" \
	DEVCONTAINER_NPM_REGISTRY_FILE="$${devcontainer_npm_registry:-/dev/null}" \
	GOMODAUTH_ENV='$(GOMODAUTH_ENV)' RUN_UID="$$(id -u)" RUN_GID="$$(id -g)" \
	$(DOCKER) compose -f $(DEVCONTAINER_DIR)/compose.yaml
# The plain `docker build` arguments compose.yaml's x-build gives every
# service: the repository root as context, the Dockerfile, the build args, the
# gomodauth secret (the included integration compose file's) and the goproxy,
# devcache_apt_proxy and devcache_npm_registry secrets.
DEVCONTAINER_DOCKER_BUILD = DOCKER_BUILDKIT=1 $(DOCKER) build -f $(DEVCONTAINER_DIR)/Dockerfile \
	--build-arg GO_VERSION='$(GO_VERSION)' --build-arg GO_IMAGE_DIGEST='$(GO_IMAGE_DIGEST)' \
	--secret id=gomodauth,src='$(GOMODAUTH_ENV)' \
	--secret id=goproxy,src="$$devcontainer_goproxy" \
	--secret id=devcache_apt_proxy,src="$${devcontainer_apt_proxy:-/dev/null}" \
	--secret id=devcache_npm_registry,src="$${devcontainer_npm_registry:-/dev/null}" \
	--build-context gocache='$(IT_GOCACHE_DIR)'
# Builds the named compose services with the module credentials staged for the
# build only, unless CI handed them over in MODULE_ENV_FILE, and the dev
# caches' addresses (DEVCACHE_GOPROXY, DEVCACHE_APT_PROXY and
# DEVCACHE_NPM_REGISTRY, each empty when unset) in private temporary files the
# EXIT trap deletes. A docker without
# the compose plugin (#2503) builds each service with plain `docker build`,
# with the target, build args, secret and tag compose.yaml gives it. On both
# paths the toolchain image is skipped when the daemon already holds its tag.
DEVCONTAINER_BUILD = devcontainer_goproxy=$$(mktemp) && devcontainer_apt_proxy=$$(mktemp) && devcontainer_npm_registry=$$(mktemp) || exit 1; \
	trap 'rm -f -- "$$devcontainer_goproxy" "$$devcontainer_apt_proxy" "$$devcontainer_npm_registry"; $(GOMODAUTH_CLEAR)' EXIT; \
	printf '%s' "$${DEVCACHE_GOPROXY:-}" > "$$devcontainer_goproxy"; \
	printf '%s' "$${DEVCACHE_APT_PROXY:-}" > "$$devcontainer_apt_proxy"; \
	printf '%s' "$${DEVCACHE_NPM_REGISTRY:-}" > "$$devcontainer_npm_registry"; \
	$(if $(strip $(MODULE_ENV_FILE)),,$(MAKE) --no-print-directory stage-gomodauth;) \
	devcontainer_build() { \
		svcs=; \
		for svc in "$$@"; do \
			if [ "$$svc" = toolchain ] && $(DOCKER) image inspect '$(TOOLCHAIN_IMAGE)' >/dev/null 2>&1; then \
				echo "the daemon holds $(TOOLCHAIN_IMAGE); no build"; continue; \
			fi; \
			svcs="$$svcs $$svc"; \
		done; \
		[ -n "$$svcs" ] || return 0; \
		set -- $$svcs; \
		if $(DOCKER) compose version >/dev/null 2>&1; then \
			$(DEVCONTAINER_COMPOSE) build "$$@"; return; \
		fi; \
		for svc in "$$@"; do \
			case $$svc in \
			toolchain) \
				$(DEVCONTAINER_DOCKER_BUILD) --target toolchain -t '$(TOOLCHAIN_IMAGE)' . || return 1 ;; \
			integration) \
				$(DEVCONTAINER_DOCKER_BUILD) --target integration \
					--build-arg BUILD_TAGS='$(strip $(INTEGRATION_BUILD_TAGS))' --build-arg COVER="$${COVER:-}" \
					-t '$(INTEGRATION_IMAGE)' . || return 1 ;; \
			*) echo "devcontainer build: unknown service $$svc" >&2; return 2 ;; \
			esac; \
		done; \
	}; devcontainer_build

.PHONY: toolchain-image
toolchain-image: ## Print the toolchain image tag, hashed from the files it is built from
	@echo "$(TOOLCHAIN_IMAGE)"

# ci-template v1.85.0: the integration image's tag (IT_IMAGE in CI), which
# scripts/ci-image-cache.sh saves and loads when the integration-image job
# hands its one build to the integration shards.
.PHONY: it-image
it-image: ## Print the integration image tag
	@echo "$(INTEGRATION_IMAGE)"

.PHONY: docker-build
docker-build: ## Build both devcontainer images, toolchain and integration
	@$(DEVCONTAINER_BUILD) toolchain integration

# A docs-only pull request's CI runs lint alone, in the toolchain image
# (DS-3161).
.PHONY: docker-build-toolchain-image
docker-build-toolchain-image: ## Build the toolchain devcontainer image alone
	@$(DEVCONTAINER_BUILD) toolchain

# ci-template v1.30 (devcontainer.md section 6): the lint and lint-gates jobs
# build the toolchain image alone under the template's target name.
.PHONY: docker-build-toolchain
docker-build-toolchain: docker-build-toolchain-image ## Build the toolchain devcontainer image alone (ci-template name)

# The integration image is the node image of the integration compose stack
# (go-quicbaas#1383): the targets that drive that stack build it first and hand
# its tag to compose as QUICBAAS_INTEGRATION_IMAGE.
.PHONY: docker-build-integration-image
docker-build-integration-image: ## Build the integration devcontainer image, the integration stack's node image
	@$(DEVCONTAINER_BUILD) integration

# CI saves the Go build cache the integration node image's build left as the
# next runs' IT_GOCACHE_DIR (#3481): this exports the Dockerfile's
# integration-gocache stage to IT_GOCACHE_OUT. With the args and the gocache
# context of the docker-build-integration-image before it, the build stage is
# a layer cache hit and only the export runs.
.PHONY: it-image-gocache
it-image-gocache: ## Export the integration node image build's Go build cache to IT_GOCACHE_OUT
	@test -n '$(strip $(IT_GOCACHE_OUT))' || { echo "$(RED)Error: set IT_GOCACHE_OUT, the directory the Go build cache is exported to$(NC)" >&2; exit 2; }
	@devcontainer_goproxy=$$(mktemp) && devcontainer_apt_proxy=$$(mktemp) && devcontainer_npm_registry=$$(mktemp) || exit 1; \
	trap 'rm -f -- "$$devcontainer_goproxy" "$$devcontainer_apt_proxy" "$$devcontainer_npm_registry"; $(GOMODAUTH_CLEAR)' EXIT; \
	printf '%s' "$${DEVCACHE_GOPROXY:-}" > "$$devcontainer_goproxy"; \
	printf '%s' "$${DEVCACHE_APT_PROXY:-}" > "$$devcontainer_apt_proxy"; \
	printf '%s' "$${DEVCACHE_NPM_REGISTRY:-}" > "$$devcontainer_npm_registry"; \
	$(if $(strip $(MODULE_ENV_FILE)),,$(MAKE) --no-print-directory stage-gomodauth;) \
	$(DEVCONTAINER_DOCKER_BUILD) --target integration-gocache \
		--build-arg BUILD_TAGS='$(strip $(INTEGRATION_BUILD_TAGS))' --build-arg COVER="$${COVER:-}" \
		--output type=local,dest='$(IT_GOCACHE_OUT)' .

integration-test integration-bench cluster-down-integration integration-images: export QUICBAAS_INTEGRATION_IMAGE = $(INTEGRATION_IMAGE)
integration-test integration-bench cluster-down-integration integration-images: export IT_TEST_IMAGE := $(IT_TEST_IMAGE)

# CI builds the integration node image and the compose test-runner image, with
# every integration test binary pre-built in it, once per run, in two separate
# jobs that run in parallel (#3002, #3507): integration-image builds the node
# image, and integration-test-image runs make integration-images
# IT_NODE_IMAGE=skip, which builds the test-runner image without building the
# node image a second time. The shards load both and run make integration-test
# IT_PREBUILT=1, which builds neither. IT_BUILD_SERVICES names every compose
# service with a build: section, as the old shard path built them all with a
# bare compose build; integration-test stays last. test/buildgates pins the
# list to the compose file, so a new build: section cannot be left unbuilt.
IT_BUILD_SERVICES := integration-test

# IT_NODE_IMAGE=skip makes integration-images build the test-runner image alone
# (#3507); the default builds the node image first, as a developer's
# make integration-images always has.
IT_NODE_IMAGE ?= build

.PHONY: it-fixture-tags
it-fixture-tags: ## Print the fixture images' handover tags (#3463), as CI saves them with the test-runner image
	@echo $(IT_FIXTURE_TAGS)

.PHONY: integration-images
integration-images: ## Build the integration node image and the test-runner image (with its test binaries) once
ifneq ($(IT_NODE_IMAGE),skip)
	@$(MAKE) --no-print-directory docker-build-integration-image
endif
	@$(MAKE) --no-print-directory it-fixtures
	@$(MAKE) --no-print-directory stage-gomodauth
	@set -o pipefail; \
	trap '$(GOMODAUTH_CLEAR)' EXIT; \
	echo "$(YELLOW)Building $(IT_TEST_IMAGE) (build tags: $(INTEGRATION_BUILD_TAGS))...$(NC)"; \
	$(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_INTEGRATION) -f test/integration/docker-compose.integration.yml build --build-arg BUILD_TAGS="$(strip $(INTEGRATION_BUILD_TAGS))" $(IT_BUILD_SERVICES)

# The fixture images under their handover tags (#3463), as integration-images
# leaves them. A self-hosted CI shard that takes the run's test-runner image
# from another shard on its host pulls the ones the host lacks.
.PHONY: it-fixtures
it-fixtures: ## Pull the fixture images and tag them with their handover tags
	@set -o pipefail; \
	for svc in $(IT_FIXTURE_SERVICES); do \
		ref=$$($(DOCKER_COMPOSE) -p $(COMPOSE_PROJECT_INTEGRATION) -f test/integration/docker-compose.integration.yml config --images $$svc) || exit 1; \
		[ -n "$$ref" ] || { echo "$(RED)no image for fixture service $$svc in the compose file$(NC)" >&2; exit 1; }; \
		echo "$(YELLOW)Pulling fixture $$ref as $(call it_fixture_tag,$$svc)...$(NC)"; \
		$(DOCKER) pull -q "$$ref" >/dev/null || exit 1; \
		$(DOCKER) tag "$$ref" "$(call it_fixture_tag,$$svc)" || exit 1; \
	done

.PHONY: docker-run
docker-run: ## Run CMD in the toolchain compose service (e.g. CMD='make test'), building the image when it is missing
	@if [ -z '$(strip $(CMD))' ]; then \
		echo "$(RED)Error: set CMD, e.g. make docker-run CMD='make test'$(NC)"; \
		exit 2; \
	fi
	@if ! $(DOCKER) image inspect '$(TOOLCHAIN_IMAGE)' >/dev/null 2>&1; then \
		$(DEVCONTAINER_BUILD) toolchain; \
	fi
	@$(DEVCONTAINER_COMPOSE) run --rm --no-deps -e DEVCACHE_GOPROXY toolchain $(CMD)

deps-latest:
	@GOWORK=off sh -c ' \
	SELF=$$(go list -m); \
	for m in $$(go list -m -f "{{if not .Indirect}}{{.Path}}{{end}}" all 2>/dev/null | grep "^github.com/jeremyhahn/" | grep -vx "$$SELF"); do \
	  case "$$(go list -m -f "{{if .Replace}}{{.Replace.Path}}{{end}}" "$$m" 2>/dev/null)" in .*|/*) continue;; esac; \
	  V=$$(go list -m -versions "$$m" 2>/dev/null | tr " " "\n" | tail -1); \
	  if [ -n "$$V" ] && [ "$$V" != "$$m" ]; then go get "$$m@$$V" || exit 1; fi; \
	done; go mod tidy'

# =============================================================================
# Issue triage (pkg/sdlc triage runner)
# =============================================================================
#
# Triage is the front half of the factory loop: which issues are ready to be
# worked. Its tests live beside the rest of the sdlc module, so test-sdlc is
# the whole module and test-triage is the narrow pass a lane working on the
# runner iterates with.

.PHONY: test-sdlc
test-sdlc: ## Run SDLC module unit tests (bindings, delivery, runner, triage)
	@echo "$(BLUE)Running SDLC module tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' ./pkg/sdlc/...
	@echo "$(GREEN)SDLC module unit tests passed$(NC)"

.PHONY: test-triage
test-triage: ## Run issue-triage unit tests (verdict, prompt, runner, scheduler)
	@echo "$(BLUE)Running issue triage tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' \
		-run 'Triage|TriageRunner|TriageScheduler|TriageSweep|WebhookIngest_Wakes' ./pkg/sdlc/...
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' \
		-run 'Triage' ./pkg/server/...
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' \
		-run 'ProjectCapacity|CountLiveJobLeases|JobLeasePolicy' ./pkg/orchestration/...
	@echo "$(GREEN)Issue triage unit tests passed$(NC)"

.PHONY: coverage-sdlc
coverage-sdlc: ## Generate coverage report for the SDLC module
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -tags '$(TEST_TAGS)' \
		-coverprofile=$(COVERAGE_DIR)/coverage-sdlc.out -covermode=atomic ./pkg/sdlc/...
	$(GOCMD) tool cover -html=$(COVERAGE_DIR)/coverage-sdlc.out -o $(COVERAGE_DIR)/coverage-sdlc.html
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-sdlc.out | grep total

.PHONY: test-prompts
test-prompts: ## Run prompt-set unit tests (registry, store, resolver, seeder)
	@echo "$(BLUE)Running prompt-set tests...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' ./pkg/orchestration/prompts/...
	@echo "$(GREEN)Prompt-set unit tests passed$(NC)"

.PHONY: coverage-prompts
coverage-prompts: ## Generate coverage report for the prompt-set package
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -tags '$(TEST_TAGS)' \
		-coverprofile=$(COVERAGE_DIR)/coverage-prompts.out -covermode=atomic ./pkg/orchestration/prompts/...
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-prompts.out | grep total

# The in-process container runtime's libcontainer engine is linux && cgo, so
# its unit, coverage and benchmark targets run with cgo on.
.PHONY: test-containerruntime
test-containerruntime: ## Run in-process container runtime unit tests (cgo)
	@echo "$(BLUE)Running container runtime tests...$(NC)"
	CGO_ENABLED=1 GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' ./internal/containerruntime/...
	@echo "$(GREEN)Container runtime unit tests passed$(NC)"

# The CRI server is served over that runtime, so it is linux && cgo too.
.PHONY: test-cri
test-cri: ## Run Kubernetes CRI server unit tests (cgo)
	@echo "$(BLUE)Running CRI server tests...$(NC)"
	CGO_ENABLED=1 GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' ./pkg/kubernetes/cri/...
	@echo "$(GREEN)CRI server unit tests passed$(NC)"

.PHONY: coverage-containerruntime
coverage-containerruntime: ## Generate coverage report for the in-process container runtime (cgo)
	@mkdir -p $(COVERAGE_DIR)
	CGO_ENABLED=1 GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -tags '$(TEST_TAGS)' \
		-coverprofile=$(COVERAGE_DIR)/coverage-containerruntime.out -covermode=atomic ./internal/containerruntime/...
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-containerruntime.out | grep total

.PHONY: bench-containerruntime
bench-containerruntime: ## Run in-process container runtime benchmarks (cgo)
	@echo "$(BLUE)Running container runtime benchmarks...$(NC)"
	CGO_ENABLED=1 GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -race -count=1 -tags '$(TEST_TAGS)' -bench=. -benchmem -run=^$$ ./internal/containerruntime/...

# Runs internal/containerruntime end to end in a privileged container against a
# local registry: real pulls, storage-unpacked root filesystems and
# libcontainer containers. The EXIT trap tears the stack down on every path,
# and the test container's exit code is the target's.
.PHONY: integration-test-containerruntime
integration-test-containerruntime: ## Run in-process container runtime integration tests in Docker (local registry, privileged)
	@echo "$(BLUE)Running container runtime integration tests...$(NC)"
	@$(MAKE) --no-print-directory stage-gomodauth
	@COMPOSE_FILE="test/integration/containerruntime/docker-compose.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_CONTAINERRUNTIME)"; \
	apt_proxy=$$(mktemp) || exit 1; \
	trap 'rm -f "$$apt_proxy"; $(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	printf '%s' "$$DEVCACHE_APT_PROXY" > "$$apt_proxy"; \
	CONTAINERRUNTIME_APT_PROXY_FILE="$$apt_proxy" GOMODAUTH_ENV="$(GOMODAUTH_ENV)" $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE \
		up --build --abort-on-container-exit --exit-code-from test; \
	RESULT=$$?; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)Container runtime integration tests passed$(NC)"; \
	else \
		echo "$(RED)Container runtime integration tests failed (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

# Runs an agent built with the kubernetes tag in a privileged container and
# drives its CRI endpoint with the upstream k8s.io/cri-api client. Torn down
# as integration-test-containerruntime is.
.PHONY: integration-test-kubernetes-cri
integration-test-kubernetes-cri: ## Run Kubernetes CRI endpoint integration tests in Docker (privileged)
	@echo "$(BLUE)Running Kubernetes CRI integration tests...$(NC)"
	@$(MAKE) --no-print-directory stage-gomodauth
	@COMPOSE_FILE="test/integration/kubernetes-cri/docker-compose.yml"; \
	COMPOSE_PROJECT_NAME="$(COMPOSE_PROJECT_KUBERNETES_CRI)"; \
	apt_proxy=$$(mktemp) || exit 1; \
	trap 'rm -f "$$apt_proxy"; $(GOMODAUTH_CLEAR); $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE down --volumes --remove-orphans --rmi local >/dev/null 2>&1 || true' EXIT; \
	printf '%s' "$$DEVCACHE_APT_PROXY" > "$$apt_proxy"; \
	KUBERNETES_CRI_APT_PROXY_FILE="$$apt_proxy" GOMODAUTH_ENV="$(GOMODAUTH_ENV)" $(DOCKER_COMPOSE) -p $$COMPOSE_PROJECT_NAME -f $$COMPOSE_FILE \
		up --build --abort-on-container-exit --exit-code-from test; \
	RESULT=$$?; \
	if [ $$RESULT -eq 0 ]; then \
		echo "$(GREEN)Kubernetes CRI integration tests passed$(NC)"; \
	else \
		echo "$(RED)Kubernetes CRI integration tests failed (exit $$RESULT)$(NC)"; \
	fi; \
	exit $$RESULT

.PHONY: coverage-triage
coverage-triage: ## Report coverage of the issue-triage sources specifically
	@mkdir -p $(COVERAGE_DIR)
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -count=1 -tags '$(TEST_TAGS)' \
		-coverprofile=$(COVERAGE_DIR)/coverage-triage.out -covermode=atomic ./pkg/sdlc/...
	$(GOCMD) tool cover -func=$(COVERAGE_DIR)/coverage-triage.out | grep -E 'triage_|^total'

.PHONY: bench-sdlc
bench-sdlc: ## Run SDLC module benchmarks
	@echo "$(BLUE)Running SDLC module benchmarks...$(NC)"
	GOTOOLCHAIN=go$(GO_VERSION) $(GOTEST) -bench=. -benchmem -benchtime=$(BENCHTIME) \
		-run=^$$ -tags '$(TEST_TAGS)' ./pkg/sdlc/...
	@echo "$(GREEN)SDLC module benchmarks completed$(NC)"
