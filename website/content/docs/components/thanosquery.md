---
weight: 30
toc: true
title: ThanosQuery
summary: Documentation for Thanos Operator components
slug: thanosquery.md
draft: false
description: Documentation for Thanos Operator components
---

The `ThanosQuery` CRD manages the Thanos Querier which provides a global PromQL query view across all types of Thanos data sources through the StoreAPI. It automatically discovers and connects to Store API endpoints and optionally can deploy a Query Frontend for improved query response times.

## Overview

ThanosQuery consists of two main components:

- **Query**: The core querying engine that federates data from multiple StoreAPI endpoints
- **Query Frontend** (Optional): Provides query caching, splitting, and retry logic

## Architecture

```
┌─────────────────┐    ┌─────────────────┐    ┌─────────────────┐
│     Grafana     │    │     Perses      │    │  Other Clients  │
│                 │    │                 │    │                 │
└─────────┬───────┘    └─────────┬───────┘    └─────────┬───────┘
          │                      │                      │
          └──────────────────────┼──────────────────────┘
                                 │ PromQL Queries
                                 ▼
                    ┌─────────────────────┐
                    │  Thanos Query       │
                    │  Frontend           │
                    │  (Optional)         │
                    └─────────┬───────────┘
                              │
                              ▼
                    ┌─────────────────────┐
                    │  Thanos Query       │
                    │                     │
                    └─────────┬───────────┘
                              │
              ┌───────────────┼───────────────┐
              │               │               │
              ▼               ▼               ▼
    ┌─────────────────┐ ┌─────────────────┐ ┌─────────────────┐
    │ ThanosStore     │ │ ThanosReceive   │ │ Prometheus      │
    │ (Historical)    │ │ (Recent)        │ │ Sidecar         │
    └─────────────────┘ └─────────────────┘ └─────────────────┘
```

## Basic Configuration

### Minimal Example

```yaml
apiVersion: monitoring.thanos.io/v1alpha1
kind: ThanosQuery
metadata:
  name: example-query
spec:
  customStoreLabelSelector:
    matchLabels:
      operator.thanos.io/store-api: "true"
  imagePullPolicy: IfNotPresent
  labels:
    some-label: xyz
  logFormat: logfmt
  replicaLabels:
    - prometheus_replica
    - replica
    - rule_replica
  queryFrontend:
    compressResponses: true
    imagePullPolicy: IfNotPresent
    labelsMaxRetries: 3
    logFormat: logfmt
    logQueriesLongerThan: 10s
    queryLabelSelector:
      matchLabels:
        operator.thanos.io/query-api: "true"
    queryRangeMaxRetries: 3
    replicas: 2
  replicas: 1
```

## StoreAPI Discovery

The operator lists Services in the ThanosQuery's namespace that match `customStoreLabelSelector` and expose a port named `grpc`. Services without a `grpc` port are skipped. Labels on a Service select how it is linked:

| Service label                              | Endpoint file entry                                             |
|--------------------------------------------|-----------------------------------------------------------------|
| none                                       | `address: dnssrv+_grpc._tcp.<svc>.<ns>.svc`                     |
| `operator.thanos.io/endpoint-group`        | `address: dnssrv+_grpc._tcp.<svc>.<ns>.svc`, `group: true`      |
| `operator.thanos.io/endpoint-strict`       | `address: <svc>.<ns>.svc:<port>`, `strict: true`                |
| `operator.thanos.io/endpoint-group-strict` | `address: <svc>.<ns>.svc:<port>`, `group: true`, `strict: true` |

With Thanos v0.38.0 or later, the endpoints are written to `endpoints.yaml` in the ConfigMap `thanos-query-<name>`. The ConfigMap is mounted at `/etc/thanos-operator/endpoint-sd` and passed with `--endpoint.sd-config-file`. Adding or removing a StoreAPI changes only the ConfigMap, so querier pods are not restarted. A change reaches the querier after the kubelet syncs the ConfigMap volume (up to about a minute by default) and the querier rereads the file (every 5s). Override the interval with `--endpoint.sd-config-reload-interval` in `additionalArgs`. If the file cannot be parsed, the querier logs `failed to reload endpoint config` and keeps its last good list.

For release tags older than v0.38.0, the operator passes the endpoints as `--endpoint*` flags instead, and each change rolls the querier.

To add StoreAPIs from other namespaces or clusters, pass `--endpoint`, `--endpoint-group`, `--endpoint-strict` or `--endpoint-group-strict` in `additionalArgs`. Thanos merges them with the endpoint file and drops duplicate addresses. `--endpoint.sd-config-file` and `--endpoint.sd-config` are rejected in `additionalArgs`, because they would replace or conflict with the operator's file. Volume mounts that overlap `/etc/thanos-operator/endpoint-sd` are rejected as well.

To see what a querier is linked to, read the ConfigMap and compare it with the querier's `/api/v1/stores`:

```sh
kubectl get configmap thanos-query-<name> -n <ns> -o jsonpath='{.data.endpoints\.yaml}'
```

---

Found a typo, inconsistency or missing information in our docs? Help us to improve [Thanos Operator](https://thanos-operator.dev) documentation by proposing a fix [on GitHub here](https://github.com/thanos-community/thanos-operator/edit/main/docs/components/thanosquery.md) :heart:
