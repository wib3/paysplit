# paysplit

Project author: **Wealth Ibe**.

## Live sandbox

I verified the hosted API and PostgreSQL readiness on 10 December 2026. Both checks returned HTTP 200. [Health](https://paysplit-sandbox.onrender.com/health) · [Database readiness](https://paysplit-sandbox.onrender.com/ready) · [OpenAPI 3.1](docs/openapi.yaml)

```sh
curl -fsS https://paysplit-sandbox.onrender.com/health
curl -fsS https://paysplit-sandbox.onrender.com/ready
```

## Go split engine and ledger

The salary package takes confirmed, available NGN receipts and authorized rule snapshots. It posts each receipt once, allocates Wallet balances and creates beneficiary reservations. A confirmed payout result settles or releases the reservation in the ledger.

## API foundation

- `GET /health` reports whether the process is serving.
- `GET /ready` pings PostgreSQL and returns 503 if the database is unavailable.
- `POST /webhooks/dojah` accepts signed Dojah EasyOnboard (`kyc_widget`) events. It verifies `x-dojah-signature` against the exact raw request bytes using the per-subscription webhook secret, then stores only a digest and minimal status summary. It never logs or stores raw event JSON, identity numbers, or document URLs.
- `POST /v1/kyc/sessions` requires a Supabase Auth bearer token. The API verifies the token using the Supabase project's OIDC signing keys, takes the user ID from its verified `sub`, creates an opaque reference, and registers that reference to the user before returning widget launch values.
- The session endpoint returns only the Dojah app ID, public key, published widget ID, and generated `reference_id`. It accepts no user fields and does not send identity data or user metadata to Dojah. The browser/mobile client uses the returned values with Dojah's hosted widget; a client success callback is not an approval.
- Authenticated KYC-session launch is sandbox-only. Live session configuration is rejected until production access and pricing are confirmed.
- Dojah events are matched to a trusted, pre-registered PaySplit verification attempt by `reference_id`. Unknown references are held as minimal unmatched events and never create or approve a user.
- A Dojah `Completed` event only approves when the overall result, Government Data step, and liveness step all pass. Missing, false, or unknown outcomes remain non-approved. Stale nonterminal and duplicate events cannot overwrite a final decision.
- Responses include a generated `X-Request-ID`; session responses use `Cache-Control: no-store`, and error responses use the shared JSON envelope.

The webhook is disabled until `DOJAH_WEBHOOK_SECRET` is configured. Set `DOJAH_ENVIRONMENT` to `sandbox` or `live` to keep provider environments separate. Keep the subscription secret out of source control and logs. Do not register the Dojah subscription until the endpoint is deployed at a public HTTPS address and the verification-attempt creation flow is ready.

To enable `POST /v1/kyc/sessions`, set `SUPABASE_URL`, `DOJAH_APP_ID`, `DOJAH_PUBLIC_KEY`, and `DOJAH_WIDGET_ID` together. The API discovers the Supabase Auth issuer and verifies access-token signatures and claims with the project's public signing keys; configure Supabase to use asymmetric signing keys. Never provide a Supabase service-role key, Dojah API secret, or webhook secret to the client. The three Dojah widget settings above are intended for client launch. Keep `DOJAH_ENVIRONMENT=sandbox`; the application rejects live session configuration for this milestone.

The client calls `POST /v1/kyc/sessions` with `Authorization: Bearer <Supabase access token>` and an empty body. It then initializes Dojah's published EasyOnboard widget with the returned `app_id`, `public_key`, `widget_id`, and `reference_id`. Do not add a `user_id` or identity details to the request, widget metadata, or logs. The server stores the user/reference association before sending the launch values. Dojah's client callback is only a UI signal; the signed webhook remains authoritative.

## Core product API

Customer routes require a Supabase bearer token and are scoped to its verified `sub`. `GET /v1/kyc/status` returns the authoritative verification state. Financial actions (`POST /v1/split-executions/run-now` and the operator sandbox pay-in) are refused until KYC is approved; configuration routes stay open, which matches the requirement that unverified users may prepare rules but not disburse.

- Wallets: `GET/POST /v1/wallets`, `GET/PATCH/DELETE /v1/wallets/{id}`.
- Beneficiaries: `GET/POST /v1/beneficiaries`, `GET/PATCH/DELETE /v1/beneficiaries/{id}`. Account numbers are masked in every response.
- Split rules: `GET/POST /v1/split-rules`, `GET/PATCH/DELETE /v1/split-rules/{id}`. Each destination has one rule, priority is 1–10, and exactly one of `fixed_kobo` or `basis_points` is set.
- Execution: `POST /v1/split-executions/run-now` claims the oldest confirmed, unallocated salary receipt and runs the active rules. `GET /v1/split-executions` and `/{receipt_id}` show each allocation and skip reason.
- Balances and history: `GET /v1/balances`, `GET /v1/transactions`.

Amounts are integer kobo on the wire as decimal strings. The ledger stays the source of truth: balances are summed from posted lines, and each journal is a balanced two-legged posting. A Wallet or Beneficiary with money or an open payout reservation cannot be deleted, and one rule per destination is enforced by a unique constraint.

The API does not run migrations on startup. Apply the Goose migrations, including `00002_dojah_kyc.sql` and `00003_destinations.sql`, before using the product routes. The deployment binary in `cmd/migrate` applies them with a PostgreSQL session lock.

Run locally with Go 1.26+ and PostgreSQL:

```sh
cp .env.example .env
set -a && . ./.env && set +a
go run ./cmd/api
```

Then check `http://localhost:8080/health` and `http://localhost:8080/ready`.

Run the allocation, webhook, and API tests with Go 1.26 or newer:

```sh
go test ./...
```

Set `PAYSPLIT_TEST_DATABASE_URL` to a disposable PostgreSQL database with permission to create schemas. The integration tests apply all Goose migrations in a temporary schema and remove it after the test.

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

## Simulate a salary pay-in and split

The operator route verifies a Squad sandbox credit and feeds the verified net amount into the same split engine used for automatic salary processing. The selected user must have approved KYC.

```sh
curl --silent --show-error --fail-with-body \
  -H "Authorization: Bearer ${SQUAD_PAY_IN_CHECK_TOKEN}" \
  -H 'Content-Type: application/json' \
  --data '{"user_id":"<Supabase user id>","reference":"EXAMPLE_TEST_REFERENCE"}' \
  http://localhost:8080/v1/sandbox/squad/pay-ins
```

The response contains the salary receipt, its monthly cycle, the allocation breakdown and the Squad evidence. Replaying a recorded reference returns the existing execution instead of creating a second receipt. A reserved beneficiary payout is settled or released with:

```sh
curl --silent --show-error --fail-with-body \
  -H "Authorization: Bearer ${SQUAD_PAY_IN_CHECK_TOKEN}" \
  -H 'Content-Type: application/json' \
  --data '{"outcome":"paid"}' \
  http://localhost:8080/v1/sandbox/squad/payouts/<allocation id>/resolve
```

Use `failed_funds_available` to release a definitively failed reservation back to the salary balance. Both outcomes are idempotent.

## Beneficiary payouts

Set `PAYOUT_PROVIDER=squad`, `PAYOUT_PROVIDER=payaza` or `PAYOUT_PROVIDER=flutterwave` to enable real transfers. Every reserved beneficiary allocation then gets one immutable payout instruction, and the pay-in and Run Now responses include the submitted attempts. The instruction is stored before the provider call, so a captured reference is never used to pay twice; a pending or unknown outcome keeps the reservation and is resolved by re-querying the stored reference.

- `POST /v1/payouts/{allocationID}` submits (or re-queries) the instruction.
- `POST /v1/payouts/{allocationID}/reconcile` re-queries the provider.
- `GET /v1/payouts/{allocationID}` returns the stored attempt.

All three require the operator bearer token. A final success settles the reservation against provider funds; a definitive failure or reversal releases it back to salary. For Payaza, set `PAYAZA_PUBLIC_KEY`, `PAYAZA_ACCOUNT_REFERENCE` (from the dashboard account details), and `PAYAZA_TRANSACTION_PIN`, plus optionally `PAYAZA_ENVIRONMENT` (default `sandbox`) and the sender fields. The adapter follows Payaza's guides: a fixed `/live` base, `Authorization: Payaza <base64 public key>`, `X-TenantID` of `test` or `live`, and naira major-unit amounts. It maps the documented statuses conservatively: `NIP_SUCCESS` settles, `NIP_FAILURE` releases, and `TRANSACTION_INITIATED`, `NIP_PENDING` and `ESCROW_SUCCESS` stay pending for requery. The Squad adapter sends kobo and appends the merchant ID to the reference as Squad requires.

For Flutterwave, set `FLUTTERWAVE_SECRET_KEY` (test or live). The adapter uses the v3 transfer endpoint with bearer auth, naira major-unit amounts, merchant references, and status lookup by reference; `NEW` and `PENDING` stay open, `SUCCESSFUL` settles, and `FAILED` releases. Provider transfer contracts were implemented from their public documentation and exercised with HTTP fixtures; the live sandbox payout itself remains to be confirmed with real test credentials.

The [OpenAPI 3.1 file](docs/openapi.yaml) describes the HTTP endpoints.

## Deploy the sandbox API

I selected Render’s free web service and free PostgreSQL instance for the assessment. The [Blueprint](render.yaml) builds the API and migration binaries, applies the bundled migrations, and then starts the API. Render uses `/ready` for the web service health check. The database accepts private connections on Render. Free web services spin down when idle and free databases expire after 30 days. [Render free plans](https://render.com/docs/free) · [Blueprint reference](https://render.com/docs/blueprint-spec)

Open the [Deploy to Render link](https://render.com/deploy?repo=https%3A%2F%2Fgithub.com%2Fwib3%2Fpaysplit%2Ftree%2Fdeploy%2F20-render-sandbox) from a Render account and choose **Apply** with both resources on the **Free** plan. Open the service URL once the deploy is live and run the health and database checks.

```sh
API_URL='https://your-service.onrender.com'
curl -fsS "$API_URL/health"
curl -fsS "$API_URL/ready"
```

Set optional provider values from `.env.example` in the Render service’s **Environment** settings. Use the Dojah sandbox and test user tokens from the configured Supabase project. Use the Squad test credential and a separate operator token for the pay-in check. Dojah’s callback URL is the HTTPS service URL followed by `/webhooks/dojah`.

For review, start with `/health` and `/ready`, then exercise the configured KYC session and Squad pay-in routes in the [OpenAPI contract](docs/openapi.yaml). Squad reported credits and a zero payout ledger balance for the recorded deposit test. The funded split and beneficiary payout remain unverified. [Sandbox evidence](docs/tool-choices.md#squad)

## Git workflow

1. I start with a GitHub issue that says what I’m changing and how I’ll check it. I reuse the issue if one already covers the work.
2. From the issue’s **Development** section, I create a linked branch from the current remote default branch. For a design like this one, I use `docs/<issue-number>-backend-design`. I fetch it and check it out locally before editing.
3. I commit and push each milestone separately. I use my configured Git identity as the sole commit author. I use a subject that says what changed, such as `Document salary payout reconciliation`. In the commit body I record the check I ran and its result.
4. When an error needs investigation, I open a GitHub issue linked to the original requirement. I include the failing commit SHA, environment, steps to reproduce, expected result and actual redacted error. I remove credentials, identity data and bank details from examples and logs.
5. Once the fix passes, I add a link to the fixing commit and name the test or reproduction check that passed in the investigation issue.
6. I open a pull request against the remote default branch, list the checks for each milestone and include `Closes #<issue-number>` with the actual requirement number.
