# paysplit

Project author: **Wealth Ibe**.

## Go split engine and ledger

The salary package takes confirmed, available NGN receipts and authorized rule snapshots. It posts each receipt once, allocates Wallet balances and creates beneficiary reservations. A confirmed payout result settles or releases the reservation in the ledger.

## API foundation

- `GET /health` reports whether the process is serving.
- `GET /ready` pings PostgreSQL and returns 503 if the database is unavailable.
- `POST /webhooks/dojah` accepts signed Dojah EasyOnboard (`kyc_widget`) events. It verifies `x-dojah-signature` against the exact raw request bytes using the per-subscription webhook secret, then stores only a digest and minimal status summary. It never logs or stores raw event JSON, identity numbers, or document URLs.
- Dojah events are matched to a trusted, pre-registered PaySplit verification attempt by `reference_id`. Unknown references are held as minimal unmatched events and never create or approve a user. The application does not yet provide a customer KYC-session creation route; a trusted application flow must call the KYC store's attempt-registration method before launching the hosted widget.
- A Dojah `Completed` event only approves when the overall result, Government Data step, and liveness step all pass. Missing, false, or unknown outcomes remain non-approved. Stale nonterminal and duplicate events cannot overwrite a final decision.
- Responses include a generated `X-Request-ID`; error responses use the shared JSON envelope.

The webhook is disabled until `DOJAH_WEBHOOK_SECRET` is configured. Set `DOJAH_ENVIRONMENT` to `sandbox` or `live` to keep provider environments separate. Keep the subscription secret out of source control and logs. Do not register the Dojah subscription until the endpoint is deployed at a public HTTPS address and the verification-attempt creation flow is ready.

The API does not run migrations on startup. Apply the Goose migrations, including `00002_dojah_kyc.sql`, separately before using the webhook. Configure the KYC attempt creation flow to register a unique `reference_id` and its signed-in PaySplit user before opening the hosted flow.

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

## Git workflow

1. I start with a GitHub issue that says what I’m changing and how I’ll check it. I reuse the issue if one already covers the work.
2. From the issue’s **Development** section, I create a linked branch from the current remote default branch. For a design like this one, I use `docs/<issue-number>-backend-design`. I fetch it and check it out locally before editing.
3. I commit and push each milestone separately. I use my configured Git identity as the sole commit author. I use a subject that says what changed, such as `Document salary payout reconciliation`. In the commit body I record the check I ran and its result.
4. When an error needs investigation, I open a GitHub issue linked to the original requirement. I include the failing commit SHA, environment, steps to reproduce, expected result and actual redacted error. I remove credentials, identity data and bank details from examples and logs.
5. Once the fix passes, I add a link to the fixing commit and name the test or reproduction check that passed in the investigation issue.
6. I open a pull request against the remote default branch, list the checks for each milestone and include `Closes #<issue-number>` with the actual requirement number.
