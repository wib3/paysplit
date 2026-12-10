# PaySplit backend tool choices

Project author: **Wealth Ibe**. Sources checked on **9 December 2026**.

I chose Go for the three-day backend assessment. Each stack option uses PostgreSQL for the ledger, unique constraints and durable jobs. The provider and deployment choices are open for review.

- **Documented** means I could confirm the capability or limit in an official public source.
- **Sandbox-tested** records a dated observation from my own free test account. I include the provider environment, endpoint and result with identifiers and credentials removed.
- **Unverified** marks access, cost or behavior that I still need to confirm. The providers’ synthetic fixtures exercise their real test APIs.

## Application stack

All three options need the same SQL guarantees. The salary claim, journal and payout job commit together. The worker claims jobs with row locks, keeps a durable retry schedule and uses the provider’s reference to reconcile a crash after submission. I would run concurrency and recovery tests against PostgreSQL. [PostgreSQL row locks](https://www.postgresql.org/docs/current/explicit-locking.html)

| Option | Migrations, ledger and idempotency | OpenAPI, tests and workers | Three-day trade-off |
| --- | --- | --- | --- |
| **TypeScript · NestJS · Prisma · Jest** | Prisma Migrate keeps migrations in the repo and supports custom SQL for database-level constraints. Use an interactive transaction when locking a salary receipt and writing its journal and outbox. Keep the SQL for row locks and job claiming in the transaction. | NestJS modules can share adapters between HTTP handlers and a job-runner entry point. Use Jest for split rules and run integration tests against PostgreSQL. Nest generates an OpenAPI document. Check the target version and generated schemas against 3.1 in a spike. | I’d pick this if TypeScript is where I can move fastest and the contract spike works. Prisma is convenient for CRUD. The ledger still needs explicit SQL and careful migration review. [NestJS OpenAPI](https://docs.nestjs.com/openapi/introduction) · [Prisma migrations](https://www.prisma.io/docs/orm/v7/prisma-migrate/workflows/customizing-migrations) · [Prisma transactions](https://www.prisma.io/docs/orm/fundamentals/transactions) · [Jest](https://jestjs.io/docs/getting-started) |
| **Python · FastAPI · SQLAlchemy · Alembic · pytest** | Alembic owns reviewed schema changes. A SQLAlchemy transaction owns the lock, journal and outbox. Use explicit SQL where job claiming or a database constraint needs it. | FastAPI generates OpenAPI 3.1 and serves Swagger UI. Use pytest for rules, HTTP and concurrent database transactions. Run due jobs through a separate entry point or a bounded scheduled invocation using persisted database state. | I’d pick this to get to an agreed contract and behavior tests early. The main cost is defining transaction and session lifetimes so worker and request paths use the same posting logic. [FastAPI reference](https://fastapi.tiangolo.com/reference/fastapi/#fastapi.FastAPI.openapi_version) · [SQLAlchemy transactions](https://docs.sqlalchemy.org/en/20/orm/session_transaction.html) · [Alembic](https://alembic.sqlalchemy.org/en/latest/tutorial.html) · [pytest](https://docs.pytest.org/en/stable/) |
| **Go · chi · pgx · goose · Go tests** | Write SQL migrations in goose and explicit pgx transactions for locking, guarded state changes and balanced postings. SQL access to claims, outbox work and unique references is straightforward to inspect. | chi handles routing. Maintain the OpenAPI 3.1 file and check it against real responses. Use `go test` for rules and PostgreSQL concurrency tests. A separate binary command can run the same application logic for due jobs. | I’d pick this if I can build Go handlers, request validation and contract checks quickly. This option gives me the most direct control of the SQL and requires more work to keep request validation and the contract in sync. [chi](https://github.com/go-chi/chi) · [pgx](https://pkg.go.dev/github.com/jackc/pgx/v5) · [goose](https://pressly.github.io/goose/) · [Go testing](https://pkg.go.dev/testing) |

For any option, I would start with migrations, deterministic allocation tests and a PostgreSQL test that races two triggers for one receipt. Those tests cover the boundaries where a provider sandbox alone cannot demonstrate correctness.

## Authentication, database, hosting and email

| Capability | Documented options | Unverified for this project |
| --- | --- | --- |
| **Auth** | Supabase Auth covers email/password, signed access tokens and session management. Its Free plan lists 50,000 monthly active users. The default mailer sends to authorized team addresses at two messages per hour. Custom SMTP or a Send Email Hook works on Free. Firebase Auth’s Spark plan offers email/password auth, which can be paired with a separate PostgreSQL database. [Supabase Auth](https://supabase.com/docs/guides/auth) · [SMTP limits](https://supabase.com/docs/guides/auth/auth-smtp) · [Supabase pricing](https://supabase.com/pricing) · [Firebase password auth](https://firebase.google.com/docs/auth/web/password-auth) · [Firebase pricing](https://firebase.google.com/pricing) | Exercise sign-up, confirmation, reset and session expiry on both clients. Check allowed redirect URLs, email limits and server-side role validation. |
| **PostgreSQL** | Supabase Free lists two active projects, 500 MB per database and pausing after a week of inactivity. Neon Free lists 1 GB of storage and 100 CU-hours per project, with scale-to-zero. Render’s free database expires after 30 days. [Supabase pricing](https://supabase.com/pricing) · [Neon pricing](https://neon.com/pricing) · [Render free limits](https://render.com/docs/free) | Run a migration through the selected connection mode. Verify cross-worker locks, recovery after idle or pause, and resource limits for the demo. |
| **API and scheduling** | Render’s free web service sleeps after 15 idle minutes, can take about a minute to wake and has an ephemeral filesystem. Render Cron has a $1 minimum per job per month. Supabase Cron runs scheduled PostgreSQL work and keeps job history. Vercel Hobby cron runs at most once a day per job, with up to 59 minutes of timing drift. I’d test Render for the API and Supabase Cron to wake bounded handlers for persisted jobs. Vercel is an option for a serverless endpoint with an external scheduler. [Render free hosting](https://render.com/docs/free) · [Render Cron pricing](https://render.com/docs/cronjobs) · [Supabase Cron](https://supabase.com/docs/guides/cron) · [Vercel Cron limits](https://vercel.com/docs/schedules/cron-jobs/usage-and-pricing) | Check free cron availability and HTTP invocation, worker runtime, wake-up latency, callback retries and missed-work recovery. Keep retries and due times in PostgreSQL across restarts. Make a provider call only after the job is durably accepted. |
| **Transactional email** | Brevo lists up to 300 messages a day once approved to send. Resend lists 3,000 a month and 100 a day on Free, and restricts its test domain to the account owner’s email. Mailtrap’s Email Sandbox Free lists 50 captured test messages per month and provides a test inbox. [Brevo pricing](https://www.brevo.com/pricing/) · [Resend pricing](https://resend.com/pricing) · [Resend test-domain limits](https://resend.com/docs/knowledge-base/403-error-resend-dev-domain) · [Mailtrap pricing](https://mailtrap.io/pricing/) · [Mailtrap Email Sandbox](https://docs.mailtrap.io/email-sandbox/overview) | Check account approval and sender or domain requirements without buying a domain. Exercise verification and reset links, and capture a sandbox receipt and failure notification. Use a test inbox if the demo permits captured delivery. |

## Nigeria payments

On 9–10 December 2026, I evaluated five providers for a reusable NGN collection account, a simulated salary credit, and a beneficiary transfer funded by that same deposit. The full deposit-to-payout flow remains unverified.

### Paystack

- **Documented.** Paystack’s own OpenAPI definitions describe creating and assigning a dedicated virtual account, requerying it for new transactions, verifying a transaction by reference, initiating a transfer and verifying it by transfer reference. The balance ledger endpoint provides another reconciliation input. [Dedicated account](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/dedicated_account.yaml) · [Requery](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/dedicated_account_requery.yaml) · [Verify a transaction](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/transaction_verify_%7Breference%7D.yaml) · [Transfers](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/transfer.yaml) · [Verify a transfer](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/transfer_verify_%7Breference%7D.yaml) · [Balance ledger](https://github.com/PaystackOSS/openapi/blob/main/src/assets/openapi/paths/balance_ledger.yaml)
- **Sandbox-tested.** On 9 December 2026, Paystack returned HTTP 403 with “Dedicated NUBAN is not available for your business” when I requested a dedicated account. I completed a ₦100 test card checkout and verified that Paystack returned a successful transaction in Test Mode.
- **Unverified.** Provision a reusable NGN account with a free test key, simulate a salary transfer into that specific account and capture an authenticated provider callback. Confirm the exact webhook scheme and retry window, whether a confirmed receipt funds the payout balance, any approval or transfer PIN/OTP gate, and how timeout, failure, reversal and same-reference retry behave. Requery reports incoming transactions. The test needs a provider-generated credit as its starting point. Confirm the custody model behind PaySplit Wallets and the Wallet-to-salary path. Paystack’s webhooks and Nigeria pricing pages returned HTTP 403 during this review; prices and callback behavior still need confirmation. [Webhooks](https://paystack.com/docs/payments/webhooks/) · [Nigeria pricing](https://paystack.com/ng/pricing)

### Flutterwave

- **Documented.** Flutterwave’s NGN guide describes static virtual accounts, asks for NIN or BVN, and shows an incoming transfer event. The v3 webhook guide describes the `verif-hash` check and retries when enabled. The transaction verification endpoint checks the provider’s result. Collections can settle to a bank account or a payout balance, depending on configuration. [NGN virtual accounts](https://developer.flutterwave.com/docs/virtual-accounts/ngn) · [v3 webhooks](https://developer.flutterwave.com/docs/webhooks) · [Transaction verification](https://developer.flutterwave.com/docs/transaction-verification) · [Settlements](https://developer.flutterwave.com/docs/payment-operations/settlements)
- **Documented.** Flutterwave documents payouts from the provider balance, test scenarios for pending and terminal payouts, lookup by provider ID or listing by merchant reference, and a retry endpoint for a failed transfer. Published Nigerian transfer fees use NGN 10, 25 and 50 tiers plus applicable VAT. Its wallet-to-wallet product uses Flutterwave merchant balances. [Bank payouts](https://developer.flutterwave.com/docs/payout-outflow/bank-account-transfer) · [Testing](https://developer.flutterwave.com/docs/testing) · [Transfer lookup](https://developer.flutterwave.com/api/transfers/get-a-transfer) · [Transfer list](https://developer.flutterwave.com/api/transfers/get-all-transfers) · [Failed transfer retry](https://developer.flutterwave.com/api/transfers/transfer-retry) · [Nigeria pricing](https://flutterwave.com/ng/pricing) · [Flutterwave wallets](https://developer.flutterwave.com/docs/payout-outflow/wallet-to-wallet)
- **Sandbox-tested.** On 9 December 2026, I created a permanent NGN virtual account in Flutterwave v3 Test Mode and received HTTP 200. The Test Mode wallet balance request also returned HTTP 200 with a balance of zero. I asked Flutterwave how to simulate an incoming transfer to that account and make the proceeds available for a test payout.
- **Unverified.** Test both account-provisioning identity paths and confirm whether the free account can simulate a credit to a static NGN account and get the actual provider callback. Verify the provider can make that receipt spendable for payouts and supply settlement and fee evidence. Exercise an ambiguous timeout, duplicate reference and callback, reversal, payout permissions and fees. Ask specifically whether a PaySplit Wallet allocation can return to the user’s salary balance under the provider’s operating model.

### Squad

- **Sandbox-tested.** On 9 December 2026, I recorded two Squad sandbox virtual-account payments of ₦10,000 each. Each payment incurred a ₦25 fee. Squad reported ₦9,975 net per payment and ₦19,950 net across both payments.
- **Sandbox-tested.** I queried the sandbox customer transaction history and received HTTP 200 with two NGN credits to the same static virtual account. The reported gross, fee and net amounts matched the settlement figures above. Both entries showed `merchant_settlement_date` as `null`.
- **Sandbox-tested.** After checking those settlements, I called `GET /merchant/balance?currency_id=NGN` in the Squad sandbox. It returned HTTP 200 with an NGN ledger balance of ₦0.
- **Sandbox-tested.** I checked the sandbox Settlement page, where the ₦19,950 batch showed **PaySplit** as the destination label and Available Balance of ₦0. The Bank Account tile prompted me to complete KYC to add bank details.
- **Sandbox-tested.** I called `GET /virtual-account/merchant/accounts`. It returned HTTP 200, and the virtual account record showed a populated `beneficiary_account`. Squad documents that field as the configured bank destination. [Squad virtual account API](https://docs.squadco.com/Virtual-accounts/api-specifications/)
- **Sandbox-tested.** The business virtual-account request returned HTTP 400 with “Beneficiary account is required” when I omitted `beneficiary_account`. A later ledger balance check still returned ₦0. I asked Squad to trace a test deposit and confirm whether those proceeds could credit the sandbox payout ledger.
- **Unverified.** Squad transfers draw from its ledger. I still need to trace the posted settlement credit, confirm whether those proceeds can fund a payout, and verify a test beneficiary transfer. [Squad transfer API](https://docs.squadco.com/Transfer-API/transfer-apis/)

### Kora

- **Documented.** Kora describes fixed NGN virtual accounts, bank code `000` for provisioning in its sandbox, and a separate endpoint for simulating credits. It also documents drawing payouts against a positive Kora balance. [NGN virtual accounts](https://developers.korapay.com/docs/virtual-bank-accounts-ngn) · [Kora payout API](https://developers.korapay.com/docs/payout-via-api)
- **Unverified.** On 10 December 2026, my signup email was verified and the merchant signup page showed **Account check in progress**. I obtained access to the support portal. Merchant Test Mode credentials, fixed-account creation, and a payout funded by a test deposit are pending.

### Monnify

- **Documented.** Monnify’s Developer dashboard describes an Account Transfer Simulator for accounts created in Test Mode. [Developer dashboard](https://app.monnify.com/developer#simulator)
- **Sandbox-tested.** On 10 December 2026, I reached Monnify’s test credential screen and opened the Account Transfer Simulator from the dashboard. The simulator showed an access block, and a direct request to the same official URL reproduced HTTP 403. Monnify support escalated the access issue to its integrations team.
- **Unverified.** A simulated credit into a reserved account, settlement to the disbursement wallet, and a beneficiary transfer funded by that deposit remain pending.

## Nigeria verification

| Provider | Documented | Unverified in the free account |
| --- | --- | --- |
| **Dojah** | Supports BVN or NIN matched with a selfie, a separate liveness check, and hosted flows with backend-verified results. Its sandbox publishes synthetic BVN, NIN and OTP fixtures and states that test calls draw no wallet funds. Pricing advertises test credentials and paid API calls starting at $0.06 on the starting tier. [BVN/NIN face match](https://docs.dojah.io/api-reference/individual-verification/nigeria/bvn-nin-selfie) · [Liveness](https://docs.dojah.io/api-reference/face-auth/liveness-check) · [Hosted callbacks](https://docs.dojah.io/api-reference/hosted-flows-easyonboard/flow-results-webhooks) · [Sandbox](https://docs.dojah.io/api-reference/get-started/sandbox-test-data) · [Pricing](https://dojah.io/pricing) | Confirm hosted BVN and NIN with liveness on the same session and free keys, plus web and mobile capture, challenge and retry behavior, and a verified result callback. |
| **Smile ID** | Biometric KYC lists Nigerian BVN and NIN V2, checks identity and matches a live person to the ID photo, and delivers its verdict asynchronously. Sandbox docs list Nigeria fixtures. The webhook guide describes signature validation. The public pricing route leads to a sales inquiry. [Nigeria coverage](https://docs.usesmileid.com/id-coverage/verify-with-id-number/nigeria) · [Biometric KYC](https://docs.usesmileid.com/products/onboarding-with-biometrics/biometric-kyc) · [Sandbox](https://docs.usesmileid.com/developer-resources/essentials/testing-in-sandbox) · [Webhook verification](https://docs.usesmileid.com/developer-resources/essentials/verification-webhooks/receive-webhooks/configure-your-webhook-server) · [Pricing inquiry](https://smile.id/talk-to-an-expert) | Confirm signup gives access to Biometric KYC for both identities and synthetic liveness results at zero cost. Check callback recovery, the intended SDK and any account quotas or onboarding review. |
| **Prembly** | Documents BVN-with-Face and NIN-with-Face, separate passive liveness, and an SDK for active capture. It documents signed webhooks and says sandbox checks are uncharged and have a separate callback URL. Its public pricing page did not establish a quota for this combination. [Biometric channels](https://docs.prembly.com/guides/products/biometrics/channels) · [Sandbox changelog, 26 November 2026](https://docs.prembly.com/changelog/2026-11-26-account-and-settings) · [Webhook verification](https://docs.prembly.com/guides/developers/webhooks/verifying) · [Pricing](https://www.prembly.com/pricing) | Confirm access to both Nigerian face matches and liveness in one test onboarding flow. Check approval requirements, any required minimum credit, retry and failure fixtures, and a verified callback or authenticated lookup. |

### Dojah BVN sandbox result

On 9 December 2026, I sent `GET /api/v1/kyc/bvn` to the Dojah sandbox and received HTTP 200. The response reported a confidence of `100` for both the first-name and last-name matches, and a date-of-birth status of `true`.

The returned identifier differed from my example input, and I omitted the phone field. I’m treating this as evidence of the fields returned in that sandbox response.

### Dojah EasyOnboard sandbox sessions

On 9 December 2026, I checked **EasyOnboard → Verifications** in my Dojah sandbox. The updated view showed three distinct sessions with these creation times and results.

| Created | Status | Reason shown |
| --- | --- | --- |
| 09:19 | Successful | Successful Verification |
| 11:30 | Ongoing | — |
| 11:31 | Failed | Liveness check failed |

I opened the 09:19 session and saw an overall status of **Successful** with **Automatic** review. Government Data displayed a NIN result. Liveness was enabled, and its view displayed a face capture. The expanded **Timeline** showed these events in order.

1. `verification type nin selected`
2. `government-data step completed`
3. `selfie step completed`
4. `verification successful`
5. `verification ended`

I recorded a successful provider-hosted Nigerian NIN and selfie workflow based on the overall verdict and completed steps. A separate liveness verdict or score is unverified. The selfie explanation for the 11:31 liveness failure was truncated.

When I expanded **WEBHOOK** in the 09:19 session, I saw **Failed**, a last-sent field and the **Resend Webhook** action. The HTTP status, failure cause and PaySplit’s receipt of the event are unverified. Once I deploy and configure a PaySplit sandbox HTTPS receiver, I’ll resend the event and verify that the receiver authenticates it and processes repeat deliveries only once.

I would continue with Dojah because it publishes free fixtures and an integration path for both the ID and liveness checks. Smile ID is the alternative if its Biometric KYC is available to my sandbox account and proves both paths with one authoritative verdict. Prembly is worth a spike if its free account enables the face and liveness channels together.

## Documentation and decision before implementation

- I use GitHub Markdown and Mermaid for design review and put reproduction evidence and check results on the issue and PR. [GitHub diagram support](https://docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/creating-diagrams)
- I would version a reviewed OpenAPI 3.1 YAML file as the contract, lint it with Redocly CLI and use Swagger UI to exercise it. Use the issued canonical contract when available. I would include short curl examples with synthetic IDs and redact credentials in evidence. [OpenAPI 3.1.1](https://spec.openapis.org/oas/v3.1.1.html) · [Redocly lint](https://redocly.com/docs/cli/commands/lint) · [Swagger UI](https://github.com/swagger-api/swagger-ui) · [curl reference](https://curl.se/docs/manpage.html)

I chose **Go, chi, pgx, goose and PostgreSQL** for PaySplit. I have used Go with chi, pgx and PostgreSQL for APIs before, and I want explicit SQL for the ledger transactions. I’m considering **Supabase Auth and Cron**, a **Render** test deployment and **Brevo** if sender approval fits the timebox. I would use a Mailtrap test inbox if capture is sufficient for the review. I continue with **Dojah** for verification, with **Smile ID** as the alternative. I will choose the payment rail after confirming attributable settlement, an authenticated callback, and a reconciled beneficiary transfer in the same sandbox.
