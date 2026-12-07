# Stacktrace API

## Start

On a fresh database, set `ADMIN_PASSWORD` in `.env`. Migrations run on startup.
Use a direct PostgreSQL connection for `DB_URL`.

```sh
docker compose up -d
```

Rebuild:

```sh
docker compose up --build -d
```

## Stop

```sh
docker compose down
```

## Reset

Delete all local database data and rebuild against the current schema. Set
`ADMIN_PASSWORD` in `.env` for the fresh database.

```sh
docker compose down --volumes
docker compose up --build -d
```

## Migrations

Run manual migrations before starting the API.

Status:

```sh
docker compose run --rm --entrypoint sh app -c \
  'goose -dir /app/migrations postgres "$DB_URL" status'
```

Apply:

```sh
docker compose run --rm --build --entrypoint sh app -c \
  'goose -dir /app/migrations postgres "$DB_URL" up'
```

Rollback:

```sh
docker compose run --rm --entrypoint sh app -c \
  'goose -dir /app/migrations postgres "$DB_URL" down'
```
