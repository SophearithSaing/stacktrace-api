# Stacktrace API

## Start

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

Delete all local database data and rebuild:

```sh
docker compose down --volumes
docker compose up --build -d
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
