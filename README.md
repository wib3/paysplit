# paysplit

Project author: **Wealth Ibe**.

## Go split engine and ledger

The salary package takes confirmed, available NGN receipts and authorized rule snapshots. It posts each receipt once, allocates Wallet balances and creates beneficiary reservations. A confirmed payout result settles or releases the reservation in the ledger.

## API foundation

The HTTP API exposes liveness and database-readiness checks, plus an opt-in Squad sandbox pay-in check.

- `GET /health` reports whether the process is serving.
- `GET /ready` pings PostgreSQL and returns 503 if the database is unavailable.
- Responses include a generated `X-Request-ID`; error responses use the shared JSON envelope.

Run locally with Go 1.26+ and PostgreSQL:

```sh
cp .env.example .env
set -a && . ./.env && set +a
go run ./cmd/api
```

Then check `http://localhost:8080/health` and `http://localhost:8080/ready`. The API currently does not run migrations on startup; apply the Goose migration separately when you need the salary tables.

Run the allocation and API tests with Go 1.26 or newer.

```sh
go test ./...
```

Set `PAYSPLIT_TEST_DATABASE_URL` to a disposable PostgreSQL database with permission to create schemas. The integration tests apply the Goose migration in a temporary schema and remove it after the test.

```sh
PAYSPLIT_TEST_DATABASE_URL='postgres://localhost:5432/paysplit_test?sslmode=disable' go test -race -count=1 ./...
```

## Check a Squad sandbox salary pay-in

I use this test-mode API to check a Squad virtual-account credit and the merchant’s NGN ledger balance before making a salary receipt available to the split engine.

In your local `.env`, set `ENV=test`. Set `SQUAD_TEST_SECRET_KEY` and `SQUAD_TEST_CUSTOMER_ID` for your Squad test customer. Set `SQUAD_PAY_IN_CHECK_TOKEN` to a separate operator token generated with `openssl rand -hex 32`. Load `.env` in both terminals, start the API with `go run ./cmd/api`, and replace `EXAMPLE_TEST_REFERENCE` below with the reference from Squad’s sandbox transaction history.

```sh
curl --silent --show-error --fail-with-body \
  -H "Authorization: Bearer ${SQUAD_PAY_IN_CHECK_TOKEN}" \
  -H 'Content-Type: application/json' \
  --data '{"reference":"EXAMPLE_TEST_REFERENCE"}' \
  http://localhost:8080/v1/sandbox/squad/pay-in-check
```

An HTTP `200` means Squad reported a matching confirmed credit. The response includes the gross, fee and net amount in kobo, the presence of a merchant settlement date, and the current merchant-wide ledger balance. `insufficient_ledger_balance` means the ledger balance is below this receipt’s net amount. A posted settlement date and enough merchant balance still require evidence that the receipt funded the ledger. [Squad customer transactions](https://docs.squadco.com/Virtual-accounts/api-specifications/) · [Squad ledger balance](https://docs.squadco.com/Transfer-API/ledger-balance/)

The [OpenAPI 3.1 file](docs/openapi.yaml) describes the HTTP endpoints.

## Git workflow

1. I start with a GitHub issue that says what I’m changing and how I’ll check it. I reuse the issue if one already covers the work.
2. From the issue’s **Development** section, I create a linked branch from the current remote default branch. For a design like this one, I use `docs/<issue-number>-backend-design`. I fetch it and check it out locally before editing.
3. I commit and push each milestone separately. I use my configured Git identity as the sole commit author. I use a subject that says what changed, such as `Document salary payout reconciliation`. In the commit body I record the check I ran and its result.
4. When an error needs investigation, I open a GitHub issue linked to the original requirement. I include the failing commit SHA, environment, steps to reproduce, expected result and actual redacted error. I remove credentials, identity data and bank details from examples and logs.
5. Once the fix passes, I add a link to the fixing commit and name the test or reproduction check that passed in the investigation issue.
6. I open a pull request against the remote default branch, list the checks for each milestone and include `Closes #<issue-number>` with the actual requirement number.
