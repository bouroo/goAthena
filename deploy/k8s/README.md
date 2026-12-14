# goAthena on Kubernetes

Plain manifest set for the M10 deploy slice: login/char Deployments (2
replicas each, stateless), a map StatefulSet with a headless service, a
one-shot migration Job, a ConfigMap, a placeholder Secret and an optional
game-data PVC. No operators, no CRDs, no helm. Agones is post-v1 (plan §3).

## Apply

```
# 0. prerequisites you provide yourself:
#    - a MariaDB service named `mariadb` in namespace `goathena`
#      (or edit secret.yaml/configmap.yaml DSNs to your host)
#    - a Valkey service named `valkey` in namespace `goathena`
#    - an image at ghcr.io/bouroo/goathena:latest (CI builds it with
#      push: false today — push or retag before applying), or edit the
#      image: line in every workload file
# 1. replace every CHANGE_ME in secret.yaml
kubectl apply -f deploy/k8s/
# or: kubectl apply -k deploy/k8s
```

Apply order is not special: `kubectl apply -f` on the directory creates the
namespace first only alphabetically, so for a cold cluster apply
`namespace.yaml`, `secret.yaml`, `configmap.yaml` before the workloads
(`-k` handles the order for you).

## Migrations

`goathena migrate` is the only writer of DDL (plan §3). Two mechanisms, both
using the image's own entrypoint because the distroless image has no shell:

- **Primary: init container on every workload.** Each pod runs
  `/goathena migrate -config /app/config.yaml` before its main container.
  `Migrator.Up` skips versions already recorded as finished
  (internal/persistence/migrate.go), so this is idempotent and cheap, and it
  is what makes role pods *wait* for the schema without any inter-pod
  coordination.
- **Cold cluster: migration-job.yaml.** A standalone one-shot Job for the
  first apply (`backoffLimit: 0` — a failed migration is re-run by hand after
  the cause is fixed, never retried forever). Optional once the init
  containers exist; kept because the plan names the Job shape.

A migration recorded as started but not finished is a hard error
(`ErrDirtyMigration`); the init container then fails and the pod stays
Init:0/1 until an operator resolves the half-applied schema.

## Probes

- Liveness: `httpGet /healthz` on the control plane port 8080 — always 200
  while the process runs (internal/platform/health).
- Readiness: `httpGet /readyz` on 8080 — 200 only when the MariaDB ping and
  the Valkey ping pass. It carries `initialDelaySeconds` (10 for login/char,
  15 for map) so a pod is not probed to death while the dependencies answer.
- `/metrics` is served on the same 8080 port for scraping; no Service is
  declared for it — point your monitoring stack at the pods directly.

## Security context

Every container: `runAsNonRoot: true`, `readOnlyRootFilesystem: true`,
`allowPrivilegeEscalation: false`, `capabilities.drop: [ALL]`, seccomp
`RuntimeDefault`, and the image's own nonroot uid 65532 (distroless
`nonroot:nonroot`, Containerfile).

No `emptyDir` is mounted, deliberately: the process writes nothing to disk.
Logs go to stdout, telemetry is OTLP-over-gRPC plus an in-memory Prometheus
registry (internal/platform/telemetry) — there is no file exporter — and the
game data is read-only. If a future milestone adds file-backed state, mount
an `emptyDir` at the path it writes to; `readOnlyRootFilesystem` will refuse
anything else.

## Game data (optional)

The rAthena tree (`db/pre-re/map_cache.dat`, `mob_db.yml`, spawn scripts) is
NOT in the image: `third_party/` is excluded from the build context
(.dockerignore). The map StatefulSet therefore boots with the game-data
paths EMPTY in the ConfigMap:

- no `map_cache` → walk requests are not validated against a grid (warning
  at boot),
- no `spawn_files` → the shard claims its maps but spawns nothing,
- no `data_dir` → mobs use packet defaults, drops keep the fixed 100% Jellopy.

To turn the data on, in `statefulset-map.yaml`:

1. populate the `goathena-gamedata` PVC (pvc-gamedata.yaml) with the
   `third_party/rathenaThailand` submodule content,
2. uncomment the `gamedata` volume + volumeMount and the
   `GOATHENA_MAP_CACHE` / `GOATHENA_MAP_SPAWN_FILES` / `GOATHENA_MAP_DATA_DIR`
   env vars.

The mount path is `/app/third_party/rathenaThailand` because the config
paths are relative to WORKDIR `/app`. Do not uncomment the env vars before
the PVC is populated: a configured-but-missing file stops the boot
(`mapcache.Open` / `world.LoadSpawnFiles` fail on open errors).

## Split roles: how clients reach char and map

The handoff packets carry literal IPv4 addresses, never DNS names
(`protocol.CharServer` in AC_ACCEPT_LOGIN; `zone.Endpoint.IPv4()` in
ZC_NPCACK_SERVERMOVE), so every advertised address must be an IP a client can
dial. Two env overrides make that work per pod:

- **Map shard advertisement.** The map StatefulSet sets
  `GOATHENA_ZONE_DEFAULT_IP` from the downward API (`status.podIP`), so each
  replica registers the maps it serves at its own pod IP in the zone
  directory. The port is the listener's own (`portOf(cfg.Listen.Map)`,
  default `:5121`); `GOATHENA_ZONE_DEFAULT_PORT` exists for the zone
  directory fallback endpoint but the manifest leaves it unset so the
  registered port always matches the listener. A client from outside the
  cluster cannot dial a pod IP: either run the shards on nodes with
  routable pod IPs, or front each StatefulSet with a Service and set
  `GOATHENA_ZONE_DEFAULT_IP` to that Service's address (one address per
  StatefulSet — that is why shards are per-StatefulSet anyway).
- **Char server advertisement.** `service-char.yaml` pins
  `clusterIP: 10.96.0.61` and `deployment-login.yaml` sets
  `GOATHENA_AUTH_CHAR_SERVERS: "10.96.0.61:6121"`, so login answers
  AC_ACCEPT_LOGIN with the char Service's address instead of falling back to
  its own local listener (`127.0.0.1:6121`). The format is a
  comma-separated list of `ip:port` or `name:ip:port`; a malformed entry
  fails the boot naming the variable. The ClusterIP is only dialable from
  inside the cluster: for remote clients, front `goathena-char` with a
  LoadBalancer/NodePort and put the address clients reach in
  `GOATHENA_AUTH_CHAR_SERVERS` instead (change both files together — the
  pinned ClusterIP exists so the advertised address survives a Service
  recreate).

### Prerequisite: the cluster service CIDR must contain 10.96.0.61

The pinned ClusterIP above assumes a cluster whose service CIDR includes
10.96.0.61 — the kubeadm default (10.96.0.0/12). Other distributions and
managed clusters differ: k3s uses 10.43.0.0/16, many managed clusters use
100.64.0.0/16. On such a cluster `kubectl apply` on service-char.yaml fails
with "ClusterIP not within configured CIDR". The pin stays (the game client
dials a literal IPv4, so the advertised address must be stable), but pick an
address inside YOUR cluster's service CIDR, changing exactly two places:

1. `service-char.yaml`: `clusterIP:` value,
2. `deployment-login.yaml`: the matching `GOATHENA_AUTH_CHAR_SERVERS` value
   (`<new-ip>:6121`).

Check your cluster's CIDR with `kubectl cluster-info dump | grep -m1
service-cluster-ip-range` or your provider's docs.

## Known limitations

1. **Shard map assignment is per-StatefulSet, not per-pod.** One
   StatefulSet template gives all replicas the same `GOATHENA_MAP_MAPS`, so
   replicas above 1 would claim the same maps and overwrite each other's
   registration. The shipped manifest runs `replicas: 1`; scale by adding
   one StatefulSet per shard with a disjoint map set.
2. **Secrets are placeholders.** `secret.yaml` carries `CHANGE_ME` values;
   the ConfigMap's DSN/password are overridden by env from the Secret at
   boot, but nothing in this manifest set creates MariaDB or Valkey — you
   provide those services (or edit the DSN/host values).
3. **No ingress/LB for game ports.** login/char Services are ClusterIP;
   game clients normally arrive from outside the cluster, so front
   `goathena-login:6900` and `goathena-char:6121` with a LoadBalancer or
   NodePort per your cluster. The addresses clients then dial for the char
   handoff and the map handoff are the ones you set in
   `GOATHENA_AUTH_CHAR_SERVERS` and `GOATHENA_ZONE_DEFAULT_IP`
   (section "Split roles").
4. **No PodDisruptionBudget, no NetworkPolicy, no metrics Service.** Left
   out to stay boring; add per cluster policy.
