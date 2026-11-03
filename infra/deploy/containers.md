# Containers on the VPS

The record of every Docker container on `cockpit.harshsaw.ca`'s host, what
it belongs to, and what may be done with it. Checked 29 Oct 2026 with
`docker ps -a`. Update this file when a container is added, removed or
recreated.

This project's containers carry the label `org.remote-orchestrator.role`,
so they can be listed together:

```sh
docker ps -a --filter label=org.remote-orchestrator.role \
  --format '{{.Names}}  {{.Label "org.remote-orchestrator.role"}}  {{.Status}}  {{.Ports}}'
```

The production database container predates the label and cannot be given
one without recreating it (see "Production's own Postgres" below).

## This project (remote orchestrator)

| Container | Role | Port | Made by | Data | Notes |
|---|---|---|---|---|---|
| `remote-orchestrator-postgres-1` | **production database** (`ro_prod`) and, in the same cluster, the old development databases (`remote_orchestrator`, `remote_orchestrator_test`) | 127.0.0.1:5432 | `docker compose`, project `remote-orchestrator`, from `/tmp/opencode/ro-fresh` (the 17 Oct incident) | volume `remote-orchestrator_postgres-data` | **Never stop, recreate or `compose down` it.** `infra/deploy/install.sh` uses it by name (`PG=`, `docker exec`); `ro-control-plane` and, after `install.sh users` (CB6), `ro-backup` reach it over TCP (before that, `ro-backup` uses `RO_BACKUP_CONTAINER`). `install.sh users` rotates its superuser `ro`'s password (root-only, `/etc/remote-orchestrator/postgres-superuser.env`) and adds the read-only role `ro_backup`. Restart policy `unless-stopped` |
| `ro-ci-postgres` | CI tests' Postgres (`ro-ci-check`) | 127.0.0.1:5434 | `infra/ci/install.sh` | tmpfs: nothing kept | Label `ci-postgres` from the next time it is created. Safe to recreate: `install.sh` makes it again |
| `ro-dev-postgres-1` | development Postgres (`task infra:up`) | 127.0.0.1:5440 | `compose.yaml`, project `ro-dev` | volume `ro-dev_postgres-data` | Not created yet. Label `dev-postgres`. Its own project, port and volume, so `task infra:up` and `infra:down` can't reach production (review F-20) |
| `ro-build100-pg` | throwaway Postgres from a builder agent (PR #100, 26 Oct) | 127.0.0.1:5454 | `docker run` by hand | anonymous volume | **Stale.** Remove with the owner's go-ahead: `docker rm -f -v ro-build100-pg` |

Services that are not containers: `ro-control-plane`, `ro-web`, `ro-ci`,
`ro-release` and the deploy path unit run under systemd
(`infra/deploy/systemd`, `infra/ci`).

## Other projects on this host

| Container | Compose project (folder) | Port | Notes |
|---|---|---|---|
| `acp-hub-1`, `acp-postgres-1` | `acp` (`/home/ubuntu/agentic-control-plane/infrastructure/hub`, which no longer exists) | 127.0.0.1:8080, :5433 | From Aug 2026, before this repository's current layout. `acp-hub-1` holds 8080, the documented dev control-plane port (F-20). The owner decides whether it is still used |
| `acp-sandbox-code-server-1` | `acp-sandbox` (`…/sandbox/code-server`, gone too) | 127.0.0.1:8443 | Same age and origin; owner decides |
| `uptime-kuma` | none (`docker run`) | | Monitoring; checks `/login` every minute |
| `codeexpo-frontend`, `codeexpo-backend` | `project-idx-codesandbox` (`/mnt/data/Project-IDX-Codesandbox`) | 0.0.0.0:50001–50004 | Another project |
| `document-rag`, `qdrant` | `document_rag` (`/mnt/data/AIProjects/document_RAG`) | 127.0.0.1:6000, :6333 | Another project |

Leftovers, not removed: 27 dangling volumes (26 anonymous, plus
`brightbridge_brightbridge_pg` with no container), about 2.3 GB, and 11.7 GB
of unused images. Look before pruning: `docker volume prune` would also take
a named volume whose container happens to be gone.

## Production's own Postgres (proposal, not done)

Production shares a cluster with the old development databases, in a
container that belongs to a compose project in `/tmp`. The split below
gives `ro_prod` a container of its own. **It is the owner's call and needs
the owner present:** it stops the control plane for the restore.

1. Add `infra/deploy/postgres/compose.yaml`: project `ro-prod`, container
   `ro-prod-postgres`, label `org.remote-orchestrator.role=prod-postgres`,
   `postgres:17-alpine`, 127.0.0.1:5435, named volume
   `ro-prod_postgres-data`, `restart: unless-stopped`, its own superuser
   password in a root-only env file.
2. Start it, then create the `ro_prod` role and database (as
   `infra/deploy/install.sh` does today).
3. Take the deploy lock, so `ro-release` can't deploy halfway through, and
   stop `ro-control-plane`.
4. `docker exec remote-orchestrator-postgres-1 pg_dump -Fc -U ro ro_prod`,
   then `pg_restore` into the new container. Compare row counts table by
   table.
5. Point `RO_DATABASE_URL` in `/etc/remote-orchestrator/control-plane.env`
   at :5435, and set `PG=` in `infra/deploy/install.sh` in the same PR.
   Run `install.sh users` again: it creates `ro_backup` in the new cluster
   and points `backup.env` at it (it reads the address from
   `control-plane.env`); rotate the new superuser's password as it does.
6. Start `ro-control-plane`, check `/api/v1/workers` (401) and a sign-in,
   and run a backup by hand.
7. Leave the old container running, read-only for production's purposes,
   for a week. Then drop `ro_prod` from it. Removing it altogether is
   another go-ahead.

Rollback until step 7: point `RO_DATABASE_URL` back at :5432 and restart.
Anything written in between is then lost, so decide within minutes.
