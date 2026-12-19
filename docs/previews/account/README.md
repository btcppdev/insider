# Account preview

Local review at `http://127.0.0.1:8905/`, using the actual account, receipt,
newsletter, gift and checkout templates with synthetic in-memory data. Includes
yearly card, prepaid Lightning and unpaid-renewal states. No real provider,
database, email, or external account calls. Changes reset on restart.

Copy `preview_test.go.txt` to `internal/insider/local_account_preview_test.go`,
compile with `go test -c -o /private/tmp/insider-account-preview ./internal/insider`,
then remove that copied file. Launch with:

```sh
env -i PATH=/usr/bin:/bin INSIDER_ACCOUNT_PREVIEW=1 /private/tmp/insider-account-preview -test.run '^TestLocalAccountPreview$' -test.timeout=0
```

The fixture must not be left in the ordinary test suite. It is a preview server,
not an automated test. Buttons only change in-memory sample records. The displayed
tax and Bitcoin amounts are illustrative, not a tax or exchange-rate calculation.
