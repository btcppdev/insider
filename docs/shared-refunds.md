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
- The full race suite is not green: the existing Nostr dependency panics in
  `fiatjaf.com/nostr.writeJSONString` (`event.go:245`) under pointer checking.
  See `/private/tmp/insider-bitcoin-receipts-20260929.log`.

Three missing module checksums for already selected versions were added; dependency
versions were not changed. The unshipped consolidated schema was tested in a fresh
database, without bypassing migration checksums. Remaining work includes the Nostr
failure, reconciling the older Insider backend worktree with shared commerce,
integrating this website branch and rehearsing actual configured providers.
