# paysplit

Project author: **Wealth Ibe**.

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
