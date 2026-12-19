# First-time membership flow review

Run from any directory:

```sh
python3 docs/previews/signup-flow/serve.py
```

Open http://127.0.0.1:8904/. Pass `--port` to choose another port. The server
binds to loopback and exposes only this preview directory and Insider's public
static assets. No database, OAuth credentials, email, or payment APIs are used.

The page shows the new-reader email path from an article through membership
selection, email confirmation, either payment provider, and the return to the
article, alongside the simpler free-newsletter path. Both provision a default
bitcoin++ profile without showing a profile form or OAuth consent. Card renews;
Lightning buys a fixed term. Switch terms
or payment branches at the top. Screen buttons move through the storyboard.
Optional screen notes stay in browser localStorage; Copy notes exports them
to the clipboard. The page can also be printed.

These are deliberately condensed screen studies of the local implementation,
not screenshots or a production payment rehearsal. The sample article, inbox, Stripe,
wallet, and receipt are illustrative. The QR is a demonstration fixture and
the visible invoice is not payable; sats prices are illustrative, not quotes.
Do not present the storyboard as evidence of provider or delivery testing.

Source references, reviewed 2026-12-18:

- Insider: `web/templates/article.tmpl`, `checkout.tmpl`, `checkout_signup.tmpl`,
  `web/static/checkout.js`, `checkout_signup*.go`, `subscriptions_http.go`,
  `account.go`, `checkout_http.go`, and `receipts.go` under `internal/insider`.
- Shared account creation: `internal/emaildirectory/client.go` and
  `internal/insider/email_directory.go`.

The earlier OAuth/profile detour has been replaced by local email-first signup.
Checkout choices now persist on the server; a verified reader resumes the same
checkout key across tabs. Memory/PostgreSQL tests cover identity, one-use links,
expiry, retries, unchanged newsletter consent, and preserved payment context.
The local demo browser exercise uses a fake payment. A production email and
provider rehearsal remains outstanding. Membership-to-article funding described
on the final screen also remains pending its paired deployment.
