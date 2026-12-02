# Expected reports

These golden files are generated from the synthetic fixtures by the CLI and
reviewed as part of the test suite. They intentionally contain no host paths,
wall-clock generation times, or platform-specific data.

From the project root, regenerate a changed report with commands such as:

```sh
build/stock-reconcile \
  --opening fixtures/passing/opening.csv \
  --movements fixtures/passing/movements.csv \
  --format json --output expected/passing/report.json
```

The blocked fixture exits with status 1 by design. Use `--strict` when
regenerating its reports. Review every diff rather than treating golden files
as an automatic approval mechanism.
