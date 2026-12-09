# PaySplit backend design

Project author: **Wealth Ibe**. Review draft.

I propose a Nigeria-first API for the web and mobile clients. The PaySplit PRD v1.2 governs product behavior, the backend role brief sets the Nigeria KYC and dedicated salary account requirements, and the project scope calls for integer money, double-entry accounting and real provider sandboxes. I use the PRD and role brief’s dedicated collection account as the funding source where the general scope also mentions bank linking. Provider and stack options are in [Backend tool choices](tool-choices.md).

## Backend boundaries

- The API owns sessions, permissions, onboarding, wallets, beneficiaries, rules, history, receipts and statements. An email-verified user can access the dashboard and prepare configurations. The unverified tier has zero disbursement privileges. The approved tier uses provider and product limits. The server checks ownership, KYC, account eligibility, limits and authorization when a restricted action is requested and again before dispatching money.
- PostgreSQL stores verification attempts, provider account mappings, confirmed salary receipts, split executions and allocation snapshots, payout attempts, journals, reconciliation cases, audit events and durable work. The split engine and ledger use PaySplit references and states. A region router selects the verification adapter, and a payments adapter translates provider accounts, balances and events.
- Authenticated provider callbacks enter a durable inbox. The API verifies the callback using the applicable provider scheme and acknowledges after storing a deduplication key and the minimum data needed for processing. Where a provider omits a stable event ID, the adapter uses a deterministic event fingerprint and protects each financial posting with its own unique key. A database-backed worker resolves events, runs due work and records notifications in an outbox alongside the corresponding state change.
- Customer routes scope records to the authenticated user. Admin test pay-ins require a separate permission, an approved user, a provisioned account and a test environment. The provider generates the pay-in event that starts the same flow used by other salary receipts. Audit records identify the actor and action, use opaque references and mask identity and bank details.

## Nigeria identity verification

I would start with a provider-hosted capture flow where it supports both web and mobile. Each verification attempt is bound to the signed-in user and the provider’s attempt or session reference. The user selects **BVN or NIN**. The provider verifies the selected identity and issues a verification-code challenge if its flow requires one. An expired challenge can be restarted under the provider’s retry policy. The liveness check uses a fresh capture and ties its verdict to the same verified identity. Where available, the provider matches the capture to the identity record. A client return from capture prompts a status refresh. A verified provider result or authenticated status lookup supplies the actual decisions.

The API exposes `not_started`, `in_progress`, `pending_review`, `action_required`, `approved`, `rejected` and `reverification_required`. It retains the checks that passed where the provider allows resuming. Approval requires identity and liveness to pass on the current attempt. If eligibility changes, the backend blocks new disbursements and continues reconciling transfers already sent. Keep provider credentials server-side. Prefer provider capture so PaySplit can retain references and outcomes instead of raw identifiers and biometric images. If an adapter must receive those inputs, restrict access and retention and omit the inputs from logs, audit records and API reads.

```mermaid
flowchart TD
    Email["Email verified and Nigeria profile saved"] --> Choose{"Choose one ID"}
    Choose -->|BVN| Identity["Verify identity with provider"]
    Choose -->|NIN| Identity
    Identity --> Challenge{"Provider requires a code?"}
    Challenge -->|Yes| Code["Complete provider challenge"]
    Challenge -->|No| IDResult{"Authoritative identity result"}
    Code --> IDResult
    IDResult -->|Passed| Live["Capture liveness for the same identity"]
    IDResult -->|Review or retry| Action["Pending review, action required or rejected"]
    Live --> LiveResult{"Authoritative liveness result"}
    LiveResult -->|Review or retry| Action
    LiveResult -->|Passed| Approved["KYC approved"]
    Approved --> Gate{"Provider account eligibility met?"}
    Gate -->|Yes| Account["Provision dedicated NGN salary account"]
    Gate -->|Awaiting eligibility| Wait["Show account setup status"]
```

Source: PaySplit PRD v1.2, FR-03–FR-07 and §9.5. The country routes, identity challenge parameters and provider result mappings are open contract decisions.

## From salary receipt to split execution

The employer pays into the user’s dedicated NGN collection account. I would use the provider’s cleared, spendable state to release funds for allocation. The adapter must confirm the provider account, receipt reference, amount, currency and that state through an authenticated lookup or equivalent authoritative settlement evidence. The worker records the receipt under a unique provider, environment and payment reference. In one database transaction it posts the salary credit and queues split evaluation. An unclassified credit can appear in history once confirmed while staying ineligible for automatic splitting. Test pay-ins carry an explicit sandbox classification and a trace to the initiating administrator.

```mermaid
flowchart TD
    Receive["Provider credits the dedicated salary account"] --> Inbox["Authenticate callback and store event"]
    Inbox --> Confirm{"Credit confirmed and spendable?"}
    Confirm -->|Await confirmation| Lookup["Schedule status lookup"]
    Lookup --> Confirm
    Confirm -->|Yes| Post["Post salary receipt once and queue split evaluation"]
    Post --> Claim{"Can this request claim the receipt and cycle?"}
    Manual["Run Now review and confirmation"] --> Claim
    Claim -->|Yes| Rules["Claim, snapshot rules and allocate in one transaction"]
    Claim -->|Blocked or already claimed| Status["Show blocker or existing execution"]
    Rules --> Wallet["Wallet allocation posts a liability transfer"]
    Rules --> Payout["Beneficiary allocation reserves funds and queues payout"]
    Rules --> Remainder["Skipped allocations and remainder stay in salary"]
    Payout --> Reconcile["Submit by stable reference and reconcile provider outcome"]
    Reconcile -->|Success| Settle["Settle reserved payout"]
    Reconcile -->|Final failure| Release["Release reserve to salary"]
    Reconcile -->|Uncertain| Hold["Keep reserve and query again"]
    Hold --> Reconcile
```

### The pay cycle and Run Now

I propose one execution per eligible receipt and monthly cycle in the first pass. Use the provider’s confirmation timestamp in `Africa/Lagos` to assign the cycle. Keep the user’s expected day as a reminder and forecast. For days 29–31, use the last calendar day of a shorter month. A periodic job picks up unprocessed eligible receipts, retries and lookups from the same durable queue after outages. Multiple credits in a cycle, off-cycle salary and the timestamp to use around month boundaries need a product decision. Until then, keep further credits visible but on hold for split eligibility review.

Automatic and manual runs use the same transaction. Lock the user’s salary account and receipt in a fixed order, check available and still-unclaimed funds, and claim the receipt and cycle using unique constraints on `salary_receipt_id` and `(user_id, cycle_key)`. The claim, rule snapshots, ledger postings and payout jobs commit together. The winning execution records `automatic` or `manual`. Jobs read the existing result on replay. For Run Now, I propose a short-lived preview tied to the receipt, rules and availability. On confirmation, the API rechecks the preview and the eligibility and balance controls. The winning execution consumes the receipt’s split eligibility, including its remainder. Released or returned funds increase the salary balance with their source references preserved.

### Allocation rules

1. Read active rules owned by the user, with one rule per destination. Sort by ascending priority 1–10, then creation time and immutable rule ID. Snapshot the rule and destination version so edits preserve the audit history and an in-flight payout continues to point to the authorized recipient.
2. For fixed rules, use the specified kobo. For percentage rules, multiply the **original confirmed eligible salary** by integer basis points and round down to whole kobo. I propose accepting two decimal places for percentages. Configuration validates individual values, caps active percentage totals at 100% and shows when fixed plus percentage requests exceed an available preview.
3. For each rule, check the full request against the available balance of the claimed receipt after earlier postings and holds. When it cannot be funded in full, record `skipped` with a reason and the requested and available amounts, then continue. Record a rounded-zero result as skipped. An external transfer reserves funds immediately. The reservation reduces availability even while the transfer is pending. I propose that a later release goes back to salary and preserves the recorded skip for that run.
4. Record the remaining funds in the salary account. Show posted Wallet allocations, pending and completed payouts, and the spendable remainder separately. Use `pending` while any leg remains open, `successful` when all applicable legs succeed, `partially_completed` when some succeed and others fail or are skipped, and `failed` when no allocation succeeds on a completed attempt. I propose a preview result of `no_active_rules` with the receipt still unclaimed when there are no active rules.

Source: PaySplit PRD v1.2, FR-07–FR-08, FR-14–FR-20, FR-28 and FR-32, and §§9.1–9.4.

## Double-entry ledger

Use integer kobo internally and explicit `NGN` on each journal. Post a unique journal per financial action and phase, with source references to the receipt, execution and allocation, and payout attempt or provider movement where applicable. Post all lines in the same transaction and enforce debit total = credit total before commit. Once posted, entries are immutable. Salary, Wallet and reserved balances are customer liabilities. Their balances equal credits less debits on posted lines. Provider funds are an asset. Transaction history, dashboard, receipts and statements come from the same journals and operation states.

I propose the following postings for pooled provider funds. The provider must confirm where credits become spendable and how they fund outbound transfers. If a provider reports an actual debit before a payout reaches final success, record a provider-backed payout-in-transit asset at debit and clear it on success or confirmed refund. The base example assumes the provider debit and settlement can be recorded together.

| Financial event | Debit | Credit |
| --- | --- | --- |
| Confirmed, available salary | Provider funds | User salary available |
| Rule funds a Wallet | User salary available | User Wallet available |
| Rule reserves a beneficiary payout | User salary available | User payout reserved |
| Provider confirms payout settlement | User payout reserved | Provider funds |
| Final failure with funds still held by PaySplit | User payout reserved | User salary available |
| Previously settled payout is reversed and funds are credited by provider | Provider funds | User salary available |
| Approved Wallet-to-salary movement | User Wallet available | User salary available |

For a payout-in-transit, debit that asset and credit provider funds as soon as the provider debit is confirmed. On success, debit user payout reserved and credit payout-in-transit. On confirmed refund, debit provider funds and credit payout-in-transit before releasing the reserve. A reversal on a completed payment gets a new linked journal. A reversed incoming salary, mismatched fee or missing refund goes to a reconciliation case for review. For the example I assume zero user-facing fees. Before enabling fees, decide who pays, how to reserve and display them, and how to post them from actual provider records.

### Worked example

A confirmed salary of **NGN 600,000** posts a debit to provider funds and a credit to user salary available for **60,000,000 kobo**. The four rules below run in order. Display values are in NGN.

| Priority | Rule | Posts or reserves | Salary available |
| --- | --- | ---: | ---: |
| 1 | 10% to a giving Wallet | 60,000 | 540,000 |
| 2 | Fixed payout to one beneficiary | 100,000 | 440,000 |
| 3 | Fixed payout to another beneficiary | 50,000 | 390,000 |
| 4 | Fixed allocation to a savings Wallet | 200,000 | 190,000 |

While both transfers are pending, the Wallets total NGN 260,000, the holds total NGN 150,000 and the salary available is NGN 190,000. Both settlements debit the holds and credit provider funds. That leaves NGN 450,000 of provider funds backing NGN 260,000 in Wallets and NGN 190,000 in salary. If the NGN 50,000 transfer definitively fails without a provider debit, releasing its reserve increases salary available to NGN 240,000. The other transfer can still settle and the execution ends partially completed.

Source: PaySplit PRD v1.2, FR-20, FR-22 and FR-27–FR-28, and the assessment scope §§5–6.

## Payout retries and reconciliation

- Create one payout instruction per beneficiary allocation. Persist the PaySplit transfer reference and provider idempotency key before submission, plus the immutable recipient, amount and currency. Workers claim due jobs with expiring leases. Database uniqueness protects local effects, while the provider’s behavior under duplicate submissions is a sandbox acceptance check.
- Treat a timeout or lost response as `pending` with an unknown outcome. Keep the money reserved and look up the original provider ID or submission reference. Record the lookup and use bounded backoff for transient errors. An empty lookup may reflect replication lag. Resubmit only within a documented deduplication window with the same key, or after authoritative evidence that the prior attempt cannot pay. Keep the original instruction and record every attempt. Escalate unresolved cases for operator review with the reserve held.
- Apply signed callbacks and independent status lookups through the same guarded transitions. Compare environment, account, immutable reference, recipient where available, amount, currency, fees and status. Deduplicate events and journal phases independently. Late nonterminal callbacks leave settled state intact. A later provider reversal is a distinct event linked to the completed transfer. Confirm final failure and recoverability of funds before releasing the reserve.
- Sweep overdue transfers and reconcilable receipts, and compare provider transaction lists or statements against internal receipts, payouts and asset balances. Reconcile over overlapping time windows with a saved cursor and stable provider references. Put missing, unmatched, stale or amount/status mismatches into an auditable case queue. Track the last successful sweep and oldest unresolved item. Record the case resolution and any approved correcting journal with evidence.
- Expose split and payout states separately in history, with the captured rule, requested and settled amounts, reason code and references. Generate receipts for financial movements after posting and account statements from posted lines. Queue notifications for KYC decisions, salary received, split outcomes, insufficient funds and transfer failures or retries.

## Free sandbox checks

| Check | Evidence I need before choosing an adapter |
| --- | --- |
| Nigeria KYC | Approved and rejected paths for both BVN and NIN with provider test data. Confirm any challenge, liveness linked to the identity, retry or manual review, callback authenticity and status lookup in the free account. |
| Dedicated collection | A reusable NGN account issued to an eligible synthetic user on the test rail, and an admin-triggerable simulated transfer into that account. Confirm a signed callback, duplicate delivery handling, provider lookup, and the exact state and balance proving funds are available for transfer. |
| Beneficiary payouts | Test recipient setup, funding the test payout balance from the collection flow or an explicitly reconciled provider settlement, submission by stable reference, lookup after a lost response, success, definitive failure, reversal/return and duplicate-key behavior. Confirm fees, limits, payout enablement and callback retry windows. |
| Reconciliation and Wallet movement | Provider lists or statements exposing the IDs, currencies, balances, fees and statuses needed to reconcile. Confirm how the operating model backs internal Wallet allocations and whether it allows a Wallet credit back to salary, including limits and any separate provider movement. |
| Auth, hosting and email | Free sign-up, confirmation, sign-in, reset and session expiry, a reachable callback host through cold starts, recovery of queued work after restarts, scheduler frequency and quotas, and receipt email delivery to approved test recipients. |

Provider-specific findings and dates belong in [Backend tool choices](tool-choices.md).

## Decisions for the OpenAPI 3.1 contract

The PRD defines product behavior and the scope mentions a canonical contract for web and mobile. I would obtain that reference and agree on the wire formats below before freezing operation IDs, SDK generation or compatibility rules. I would use Wealth Ibe as `info.contact.name` in the PaySplit contract.

| Area | Proposed contract or decision to settle |
| --- | --- |
| Auth and access | Decide the sign-up, verification, refresh and password reset operations and callback URLs for web and mobile. Agree on bearer token or cookie handling, authorization scopes for customers and admins, and stable errors for missing KYC, permissions and account readiness. |
| KYC | Model BVN and NIN as an explicit tagged choice using JSON Schema `oneOf`. Agree on hosted session creation, optional challenge submission, expiry and resume, result polling and status/reason enums. Determine any conditional provider-required data for account provisioning and how to keep it out of read responses. |
| Money and scheduling | I propose decimal strings of integer kobo on the wire for JavaScript interoperability, `NGN`, and integer basis points for input percentages. Agree on max values, rounding and fee presentation, expected salary day and timezone, eligible salary classification, cycle boundaries and extra receipts in a cycle. Timestamps use RFC 3339. |
| Rules and Run Now | Publish one rule per destination and action/state transitions. Agree on how clients update priorities, preview/confirm a run, handle a stale preview or concurrent claim, receive `202 Accepted` with a status resource, and tell a skip from a failure. Confirm whether a lower-priority rule that depends on held funds should skip or wait for settlement. |
| Payments and idempotency | Define which writes require `Idempotency-Key`, key scope and retention, same-body replay and conflict for changed input. Specify provider callback endpoints and authentication separately from customer routes. Decide how the contract exposes collection readiness, payout hold and reversal states, and Wallet-to-salary availability. |
| History, statements and errors | Agree on stable transaction IDs, status/reason fields, cursor order, filters, receipt eligibility, CSV/PDF formats, statement periods and export access. Agree on a consistent error schema with a machine-readable code and correlation ID. |

Proposed Run Now response after the server claims a reviewed receipt. The run is available for polling with `GET /v1/split-executions/split_test_001`.

```json
{
  "id": "split_test_001",
  "salaryReceiptId": "salary_test_001",
  "trigger": "manual",
  "status": "pending",
  "salary": { "currency": "NGN", "amountMinor": "60000000" }
}
```

## Requirements used in this draft

- **PaySplit Backend Engineer Assessment Brief v0.1**, §§1, 3–4. Nigeria KYC, a dedicated collection account, sandbox integrations and backend deliverables.
- **PaySplit PRD v1.2**, §§6–9 and §§14–15. KYC states and eligibility, confirmed-funds behavior, split semantics, ledger, admin simulation and release decisions.
- **PaySplit Assessment Project Scope**, §§3–6, 8–9 and Appendices A–B. Integer money, double entry, idempotency, reconciliation, scheduling, free tools and provider adapters.
