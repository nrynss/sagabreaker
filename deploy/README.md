# Deployment

Operational runbook: [`../docs/operations.md`](../docs/operations.md).

```sh
cp deploy/.env.example deploy/.env   # fill in privately; never commit .env
docker compose -f deploy/docker-compose.yml up -d --build
curl http://127.0.0.1:8080/healthz
```

- `docker-compose.yml` — single service, loopback bind by default,
  persistent `sagabreaker-data` volume at `/data`, read-only rootfs,
  healthcheck. Traefik labels are included (commented) in the file.
- `backup.sh` / `restore.sh` — stop-copy-start backup and restore of
  the whole data volume (SQLite + WAL + originals + corpus ledger).
- `smoke.sh` — no-web-directory binary smoke test (health, embedded
  UI, stored atlas after corpus precompute, restart and
  restore-from-copy preserve public links, cross-session privacy).
  See `../docs/operations.md` for the exact verification steps.
