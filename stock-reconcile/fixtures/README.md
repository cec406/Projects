# Synthetic fixtures

All data is fictional, deterministic, and safe to redistribute. Timestamps are
examples only; the tool does not read the wall clock.

- `passing/`: five effective movements and one identical replay. Two final
  balances are low stock, which are warnings rather than failures. Quoting,
  explicit `+` signs, fractional seconds, and numeric UTC offsets are covered.
- `blocked/`: intentionally invalid data for `--strict`. It covers duplicate
  opening rows, negative balances, identical and conflicting event IDs,
  unknown SKUs/locations, overflow and underflow, zero movements, invalid
  calendar timestamps, wrong field counts, and missing event IDs.

The matching text and JSON reports are checked in under `../expected/`.
Regenerate them only after reviewing a deliberate behavior change.
