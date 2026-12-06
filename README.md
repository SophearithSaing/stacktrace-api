# Stacktrace API

## Start

On a fresh database, set `ADMIN_PASSWORD` in `.env` and apply the migrations:

```sh
docker compose run --rm --build --entrypoint sh app -c \
  'goose -dir /app/migrations postgres "$DB_URL" up'
```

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

Delete all local database data, then follow **Start**:

```sh
docker compose down --volumes
```

## Migrations

Status:

```sh
docker compose exec app sh -c 'goose -dir /app/migrations postgres "$DB_URL" status'
```

Apply:

```sh
docker compose exec app sh -c 'goose -dir /app/migrations postgres "$DB_URL" up'
```

Rollback:

```sh
docker compose exec app sh -c 'goose -dir /app/migrations postgres "$DB_URL" down'
```
