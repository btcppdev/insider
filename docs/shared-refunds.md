# Shared refund integration

Bitcoin++ commerce owns original payment evidence, refunds, approved access
decisions and payout accounting. Insider receives authenticated financial facts
and keeps receipt presentation records plus its own reading-access grants.
Ordinary cancellation does not generate a refund. Permanent-closure Bitcoin
payouts are paid by an administrator from the wallet and recorded centrally;
Insider must not implement a separate provider ledger or initiate payouts.

The shared reversal event carries `adjustment_amount_cents` and, when known,
`adjustment_amount_satoshis`. The original `settled_sats` remains unchanged.
Missing Bitcoin amounts remain undisplayed; they are never reconstructed from
a USD exchange rate. Bitcoin adjustments appear on the account receipt and in
both HTML/plain-text adjustment emails. Replayed events cannot alter the stored
Bitcoin amount, and known cumulative Bitcoin adjustments cannot exceed the
original settlement.

Positive Bitcoin adjustments may have `adjustment_amount_cents: 0` when their
USD accounting value is below a cent. These require known original Bitcoin
settlement evidence; zero-value adjustments, negative cents, and Bitcoin amounts
on card refunds are rejected. The account receipt and HTML/plain-text email
continue to display the exact satoshis. Insider consumes the centrally verified
amounts; it does not calculate USD/tax allocation or decide how to pay dust-sized
refunds.

September 30: the full race suite passes with fresh PostgreSQL database
`insider_subcent_refunds_20260930` and the queue-only mailer fixture enabled.
Memory/PostgreSQL tests cover zero-cent and positive-cent Bitcoin adjustments,
replay integrity and Bitcoin balance limits. HTTP tests verify zero-cent
fulfillment, replay, email/account receipt output and invalid adjustment rejection.
Log: `/private/tmp/insider-subcent-refunds-20260930.log`.

Standalone membership/article reversals require the central administrator's
`access_action` (`retain` or `revoke`). Both actions record the financial reversal;
`retain` preserves the existing grant, while `revoke` revokes it. Replays cannot
change the decision. Settlements cannot carry adjustment or access-action fields.
Public-access contribution reversals remain a separate reviewed workflow.

## Local verification — September 29, 2026

- Shared Bitcoin++ branch: `codex/alerts-current` in
  `/Users/niftynei/dev/notifs/target/btcpp-alerts-current`.
- Website branch: `codex/shared-refund-receipts`, based on Insider `main`.
- Fresh Insider database: `insider_refund_receipts_20260929` on local port 55483.
- Memory and PostgreSQL tests cover Bitcoin adjustment persistence, changed
  replay rejection, original Bitcoin limits and membership retain/revoke.
- Article tests cover retain, conflicting decision replay, then revoke in both
  stores. HTTP tests cover card/Bitcoin refunds with each access action, email
  handoff to a local fixture and the account receipt's Bitcoin amount.
- Focused race tests passed:
  `/private/tmp/insider-bitcoin-receipts-focused-20260929.log`.
- The initial full race run found a pointer-check panic in
  `fiatjaf.com/nostr.writeJSONString` (`event.go:245`), recorded in
  `/private/tmp/insider-bitcoin-receipts-20260929.log`. Pinning upstream
  `v0.0.0-20260928115942-58e4c715304e` fixes that pointer arithmetic. The full
  `go test -race ./cmd/... ./internal/...` suite now passes with PostgreSQL
  enabled and pointer checks intact: `/private/tmp/insider-full-race-20260929.log`.
- The updated vendor hash was verified by a successful local Nix package build:
  `/private/tmp/insider-nix-build-20260929.log`, output
  `/nix/store/piwrw9ks2dgijal7rpxxxdyv46kz2k6n-btcpp-insider-0.1.0`.

Three missing module checksums for already selected versions were added; dependency
versions were not changed in that repair. The subsequent fix updates only the
selected Nostr version in `go.mod`. The unshipped consolidated schema was tested
in a fresh database, without bypassing migration checksums. The Insider backend
worktree has since been rebased onto shared commerce and its full fresh-database
acceptance suite passes; see [branch reconciliation](billing.md#current-branch-reconciliation).
Direct mailer delivery has since replaced the local-test campaign relay.
Remaining work includes verified manual payout recording and rehearsing actual
configured providers.
A local package build is not production deployment.
