# PaySplit Backend — Submission Plan

**Purpose:** A practical submission checklist based on the supplied PRD v1.2, Assessment Project Scope, Backend Engineer brief v0.1, and the current repository audit.

**Assessment constraint:** Three days; free tools only; sandbox/test mode only; no real money or real identity data. Prefer a narrow, correct, demonstrable backend over a broad but unfinished one.

**Repository reviewed:** `github.com/wib3/paysplit`, commit `206e7d6` (`main`). This plan is a separate document and does not modify the repository.

---

## 1. What the submission needs to prove

A reviewer should be able to clone the repository, configure documented test credentials, run the tests, understand the API, and see one complete sandbox flow working. The flow should demonstrate the hard parts identified in the scope: money correctness, ledger integrity, idempotency under retries/concurrency, authoritative provider status, authorization, and useful documentation.

### Required submission package

- [ ] **Repository** with a clear README: setup, architecture, environment variables, how to run, and how to test.
- [ ] **Working API deployment** on a free host where feasible, with a live URL and a smoke test.
- [ ] **OpenAPI contract** and a way to exercise it (Postman collection or synthetic-data curl examples).
- [ ] **Three-to-five-minute demo** showing the end-to-end path and at least one meaningful failure/duplicate-safety case.
- [ ] **Tool-choice writeup** explaining languages, frameworks, database, host, KYC and payment sandboxes, and why they were selected.
- [ ] **Evidence** that integrations are real sandbox integrations, not mocked; redact keys, IDs that should be private, identity information, and account details.

### Functional coverage expected for the Backend Engineer

- [ ] Authentication and session/password recovery, with protected endpoints properly authorized.
- [ ] Nigeria KYC (BVN or NIN plus required liveness) through a real sandbox; disbursement blocked until approval.
- [ ] A dedicated collection account and a confirmed sandbox pay-in that starts the split flow.
- [ ] Wallets, Beneficiaries, and fixed/percentage split rules with priorities.
- [ ] Automatic and manual execution paths, with no duplicate allocation for the same pay-cycle instruction.
- [ ] Beneficiary payout via the selected sandbox provider; safe handling of pending, failed, delayed, and repeated results.
- [ ] Integer minor-unit money, a balanced/traceable ledger, and balances derived from financial records.
- [ ] Webhook/status reconciliation, history, and a receipt/statement path.
- [ ] Sensitive actions audited; secrets and personal data protected.
- [ ] Key transactional notifications/email (at least verification/result and execution/failure outcomes, or a clearly documented sandbox substitute if sender restrictions prevent delivery).

> The PRD is the product behavior reference. In particular, Wallet allocations are internal ledger movements; direct Wallet withdrawals are excluded unless approved. The backend brief’s wording about moving funds to savings should be read alongside that product definition and provider operating constraints.

---

## 2. Current repo status from the audit

### Already present

- [x] Go module with a focused `internal/salary` package.
- [x] Deterministic allocation logic: priority ordering, integer kobo, basis-point percentages rounded down, and skip outcomes for rounded-zero/insufficient-funds cases.
- [x] PostgreSQL migration for salary receipts, split executions/allocations, accounts, and balanced ledger journals.
- [x] Transactional receipt processing and uniqueness protection for duplicate receipt references and split claims.
- [x] Salary, Wallet, and payout-reserve ledger postings; payout settlement/release method guarded against conflicting final results.
- [x] Unit and PostgreSQL integration test code, including concurrent trigger tests.
- [x] Backend design and tool-choice documents with honest distinctions between documented, sandbox-tested, and unverified provider behavior.

### Important limitations to close or state clearly

- [ ] The repo currently has **no API server or endpoints**, auth, KYC adapter, payment adapter, webhook receiver, worker/scheduler, admin workflow, deployment configuration, or OpenAPI document.
- [ ] The current integration test code was **not exercised against PostgreSQL** in this audit because `PAYSPLIT_TEST_DATABASE_URL` was not configured. A passing `go test ./...` alone does not prove the database behavior; those tests skip without the URL.
- [ ] The ledger code accepts a receipt described as already authenticated/available and relies on its caller to enforce that; there is no provider verification path wired into it yet.
- [ ] Payout resolution assumes a trusted caller has already authoritatively confirmed the outcome; that caller/integration is not present yet.
- [ ] The migration’s unique constraint on `(environment, user_id, cycle_key)` appears to apply to sandbox as well as live. Verify this against admin test-pay-in needs and the intended non-sandbox-only rule before relying on repeated sandbox demos.
- [ ] Existing docs are substantial design/evidence material, but they do not substitute for the live API, deployed service, OpenAPI contract, and end-to-end demo required by the brief.

**Audit checks run:** `go test ./...`, `go test -race -count=1 ./...`, and `go vet ./...` passed in this environment. PostgreSQL integration tests did not run without a configured test database.

---

## 3. Recommended submission strategy

Build **one thin vertical slice** around the existing salary package. Do not try to implement every feature of the full PRD in three days. Make the chosen sandbox path explicit, reduce scope transparently, and ensure the features shown in the demo really work.

### The minimum credible demo flow

1. Register/sign in a synthetic user; prove a protected route rejects an unauthenticated request.
2. Complete one real sandbox KYC flow, including identity plus liveness; show a non-approved status cannot execute a restricted action.
3. Provision or use the provider’s eligible dedicated test collection account.
4. Create one Wallet, one Beneficiary, and a couple of rules; show priority and integer-kobo allocation.
5. Trigger a **provider-generated sandbox credit** and verify it through the provider’s authoritative lookup or documented equivalent before recording it as available.
6. Run the split automatically or through the manual Run Now path; show Wallet posting, payout reservation, remainder, and the trace back to the receipt/rule.
7. Resolve a beneficiary payout from the provider’s verified final status; demonstrate a replay/duplicate trigger does not double-post or double-pay.
8. Show history/receipt or a clearly scoped statement export, plus the test logs and reconciliation evidence.

If provider constraints prevent a fully connected end-to-end path, disclose exactly which segment is unverified. Do not present a mocked segment as a real integration.

---

## 4. Three-day execution order

This is a prioritization guide, not a claim that every full-PRD feature can be completed in three days.

### Day 1 — Lock the contract and prove the rails

- [ ] Confirm whether Talent Nation has a canonical OpenAPI contract/reference API; use it as the contract source if supplied.
- [ ] Pick one payment provider and one Nigerian KYC provider based on a real sandbox spike, not documentation alone.
- [ ] Prove: sandbox credentials work; KYC identity + liveness can reach an authoritative status; a dedicated account can be provisioned; a provider-generated test credit can be verified; a test payout can be submitted and looked up.
- [ ] Record unresolved provider gates and evidence in `docs/tool-choices.md`; redact all secrets and sensitive data.
- [ ] Set up a disposable PostgreSQL database and run `go test -race -count=1 ./...` with `PAYSPLIT_TEST_DATABASE_URL` actually set. Capture the result.
- [ ] Resolve the sandbox-vs-live cycle uniqueness behavior before relying on admin test pay-ins.
- [ ] Define the narrow demo path and its API operations/statuses before building handlers.

**Day 1 exit gate:** selected providers have a proven sandbox path, or there is a documented blocker and a deliberate fallback. No feature work is built atop unverified assumptions.

### Day 2 — Build the narrow working API path

- [ ] Add a runnable API entry point and configuration validation; keep the existing salary engine vendor-independent.
- [ ] Implement the smallest useful API surface for auth/access, KYC session/status, account details, Wallet/Beneficiary/rules, salary receipt confirmation, execution, and payout status.
- [ ] Add the selected provider adapters behind interfaces; callbacks must be verified and then reconciled by authoritative lookup before financial state changes.
- [ ] Add durable/idempotent handling around the critical money-changing operations. Keep the original receipt/reference and trace all split/payout outcomes to it.
- [ ] Enforce KYC and ownership in the backend, not only in any client or demo script.
- [ ] Generate/maintain the OpenAPI contract and include synthetic curl examples or a Postman collection.
- [ ] Add a basic job runner or scheduled invocation for automatic processing; manual trigger must use the same claim/execution logic.

**Day 2 exit gate:** a local, repeatable vertical slice works with sandbox integrations and PostgreSQL; invalid auth/KYC and duplicate requests fail safely.

### Day 3 — Verify, deploy, and package

- [ ] Run unit tests, PostgreSQL integration tests, race tests, and the smoke test from a clean setup.
- [ ] Test at least: allocation rounding/insufficient funds, unbalanced posting rejection, duplicate receipt, concurrent trigger, payout pending/unknown, final success, final failure/release, and KYC gate.
- [ ] Add security basics: no secret in repo/client/logs; request validation; ownership checks; redacted structured logging; sensible request limits/timeouts.
- [ ] Deploy on a free host if feasible; configure sandbox webhook URLs and an external schedule or explain any cold-start/scheduler limitation.
- [ ] Update README with exact setup, env var names, migration/test commands, API URL, OpenAPI/Postman links, and known limitations.
- [ ] Update tool-choice writeup with final choices and dated sandbox evidence, marking any remaining behavior **unverified**.
- [ ] Record a short demo using synthetic data. Show the happy path plus one rejection/replay case; ensure no credentials or personal data appear on screen.

**Day 3 exit gate:** the repository can be run from the README, tests (including DB tests) are evidenced, deployment is reachable or its limitation is stated, and demo/documentation links are ready.

---

## 5. Scope priorities

### Must prove for the assessment

1. **Money correctness:** integer minor units, deterministic allocation, balances traceable to ledger postings.
2. **No duplicate financial effects:** idempotent receipt/execution/payout references and safe concurrency.
3. **Authoritative provider integration:** real KYC and payments sandbox calls; never trust an unverified callback alone.
4. **KYC and authorization gates:** direct API calls cannot bypass eligibility or ownership.
5. **Failure behavior:** pending/uncertain outcomes retain reserves; only confirmed failure releases funds; no blind resubmission.
6. **API usability:** coherent contract, consistent statuses/errors, runnable examples.
7. **Evidence and communication:** clean README, truthful tool-choice report, working demo, explicit known limitations.

### Implement only if the primary path is already safe

- Broad admin analytics and extensive settings screens.
- Multiple providers/regions; implement one region/provider well behind an adapter first.
- PDF statements, push/SMS, MFA, elaborate metrics dashboards, cached balances.
- Full production-grade account closure/export, multi-tier financial operations, extensive admin workflows.

These are valuable product requirements, but they should not displace the core money path and test evidence under the assessment timebox. If a required PRD feature is deferred, state it explicitly in the submission rather than implying it is done.

---

## 6. Submission-ready README sections

1. **Project and status** — what is implemented in this assessment and what is intentionally out of scope.
2. **Architecture** — API → core/ports → provider adapters → PostgreSQL/worker; include one flow diagram.
3. **Prerequisites and quickstart** — Go version, PostgreSQL version, commands to configure, migrate, run, and test.
4. **Environment variables** — names and purpose only; no real values.
5. **Tests** — unit test command and exact command for PostgreSQL integration/race tests.
6. **API contract** — OpenAPI file, live docs (if deployed), Postman/curl examples.
7. **Sandbox setup** — which provider accounts are needed, test-mode setup, webhook registration, synthetic fixtures.
8. **Deployment** — live URL, health endpoint, scheduler details, and known free-tier limitations.
9. **Demo** — video link and the flows shown.
10. **Security and limitations** — KYC caveats, provider behaviors still unverified, no-real-money warning, and known missing features.
11. **Tool choices** — link to `docs/tool-choices.md`.

---

## 7. Evidence checklist

- [ ] Redacted sandbox API request/response showing authentication.
- [ ] KYC approved and rejected/action-required examples; callback/lookup behavior stated accurately.
- [ ] Dedicated account provisioning and provider-generated credit confirmation evidence.
- [ ] Payout submission and authoritative status lookup evidence, including a failure/pending case if sandbox permits.
- [ ] PostgreSQL integration test output with the test database configured (not skipped).
- [ ] Race/concurrency test output for duplicate receipt/execution protection.
- [ ] OpenAPI lint output and sample API request/response.
- [ ] Deployment smoke-test output and a successful webhook delivery/replay check.
- [ ] Demo recording reviewed for accidental exposure of keys, account numbers, identity data, or private IDs.

Use synthetic user data and redact identifiers. Never commit `.env`, credentials, BVN/NIN values, biometric images, or full bank/account numbers.

---

## 8. Final review questions before submission

- [ ] Can a new reviewer follow the README and run the API without asking for undocumented steps?
- [ ] Does every money amount use integer minor units and explicit currency?
- [ ] Can the reviewer trace a payout to the exact confirmed receipt and rule snapshot?
- [ ] Can a duplicate webhook or concurrent trigger produce a second financial effect?
- [ ] Does an unknown provider outcome keep funds reserved rather than marking a false success/failure?
- [ ] Are provider callbacks authenticated, deduplicated, and checked against an authoritative lookup?
- [ ] Are all restricted operations blocked server-side for non-approved users?
- [ ] Do the docs distinguish **implemented**, **sandbox-tested**, **documented**, and **unverified** behavior?
- [ ] Are the deployment, API contract, demo video, and tool-choice writeup linked from the README?

*This plan is intentionally an assessment submission plan, not the full production roadmap from the expanded checklist.*
