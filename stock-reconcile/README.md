# Stock Reconcile

Stock Reconcile is an offline, deterministic inventory reconciliation CLI and
reusable C++20 library. It combines opening stock with signed stock movements,
explains every rejected row, deduplicates event replays, checks 64-bit quantity
arithmetic, and produces operator-friendly text or stable JSON.

It is designed for forward-deployed and shop-floor workflows: inputs are plain
CSV, reports are plain text/JSON, builds require only a C++20 standard library,
and no network service, database, package manager, code generator, or runtime
installation is needed.

## Highlights

- RFC 4180-style quoted CSV: commas, escaped quotes, CRLF, and quoted newlines.
- Exact schemas, required fields, token validation, and signed 64-bit integers.
- Optional ISO 8601 timestamps with real calendar and UTC-offset validation.
- Idempotent handling of identical event-ID replays; conflicting duplicates are
  errors and are never applied twice.
- Unknown-SKU and unknown-location detection, negative-balance detection,
  checked overflow/underflow, and inclusive reorder thresholds.
- Strict mode suppresses **all** balances if any error exists; non-strict mode
  retains best-effort balances for diagnosis.
- Stable ordering and reproducible golden reports with no generation timestamp.
- Dependency-free unit, golden-file, and CLI integration tests.

## Build

### CMake

CMake 3.16 or newer and a C++20 compiler are sufficient:

```sh
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build
ctest --test-dir build --output-on-failure
```

The CLI is `build/stock-reconcile` (plus the platform's executable suffix).
Tests are enabled by default; use `-DBUILD_TESTING=OFF` for a
library/CLI-only build.

### Makefile fallback

```sh
make
make test
make check       # tests plus sample runs
```

`CXX` and `BUILD_DIR` are overridable. For a compiler driver that needs an
argument, quote the whole command:

```sh
make CXX="zig c++" BUILD_DIR=build-zig check
```

Every CMake target and Makefile compilation uses C++20 with
`-Wall -Wextra -Wpedantic -Werror`. There are no third-party dependencies.

## Quick start

Run the passing synthetic example:

```sh
build/stock-reconcile \
  --opening fixtures/passing/opening.csv \
  --movements fixtures/passing/movements.csv
```

Produce machine-readable output:

```sh
build/stock-reconcile \
  --opening fixtures/passing/opening.csv \
  --movements fixtures/passing/movements.csv \
  --format json --output reconciliation.json
```

Run the deliberately invalid example in strict mode:

```sh
build/stock-reconcile \
  --opening fixtures/blocked/opening.csv \
  --movements fixtures/blocked/movements.csv \
  --strict --format text
# prints a diagnostics-only report and exits 1
```

The exact expected reports are checked in at `expected/passing/report.{txt,json}`
and `expected/blocked/report.{txt,json}`. The passing example finishes with two
low-stock warnings and one ignored identical replay. The blocked example has
13 intentional errors and no balance output.

## CLI

```text
stock-reconcile --opening FILE --movements FILE [OPTIONS]

--format text|json  Report format; default text
--strict            Suppress all balances when any error is present
--output FILE       Write to FILE instead of stdout; '-' means stdout
-h, --help          Show usage
--version           Show the version
```

Reports go to stdout unless `--output` is given. Usage and I/O failures go to
stderr. A successful report may contain warnings. Validation errors are still
included in a report and produce exit status 1.

### Exit codes

| Code | Meaning |
| ---: | --- |
| 0 | Report produced with no errors; warnings are allowed |
| 1 | Input validation or reconciliation errors; report produced |
| 2 | Invalid command-line usage |
| 3 | Opening or movement input could not be opened/read |
| 4 | Output failure or caught internal failure |

### Strict versus non-strict

Both modes perform the same validation and return exit 1 when errors exist.
The difference is balance reporting:

- **Non-strict (default):** emits best-effort balances for valid opening rows.
  Invalid movements are skipped; arithmetic failures leave the prior balance
  unchanged; a valid movement that creates a negative balance remains visible.
- **Strict:** if at least one error exists, emits no balances and no low-stock
  warnings. This prevents a downstream consumer from accidentally accepting a
  partial reconciliation. Diagnostics and summary counts remain available.

Strict mode does not treat warnings as errors. In particular, an identical
replay or low-stock condition does not block an otherwise valid report.

## CSV formats

Files are read as bytes; no locale-specific conversion or trimming is done.
Blank records are ignored. Spaces inside fields are data, not padding. A UTF-8
BOM is not stripped because headers must match exactly.

### Opening stock

Header, in exactly this order and case:

```csv
sku,location,quantity,reorder_level
```

Example:

```csv
sku,location,quantity,reorder_level
BOLT-M8,MAIN,40,10
BOLT-M8,SERVICE_VAN,8,4
FILTER-A,MAIN,6,5
```

- `sku`, `location`, `quantity`, and `reorder_level` are required.
- Opening quantity and reorder level must be nonnegative signed 64-bit
  integers. An explicit leading `+` is accepted.
- Each `(sku, location)` pair may occur once. For a duplicate, the first valid
  row is retained for non-strict diagnostics and the later row is an error.
- The same SKU may have balances at multiple locations.

### Signed movements

Either exact header is accepted:

```csv
event_id,sku,location,quantity
```

```csv
event_id,sku,location,quantity,timestamp
```

Example:

```csv
event_id,sku,location,quantity,timestamp
receipt-1042,BOLT-M8,MAIN,+24,2026-01-15T08:30:00Z
issue-884,BOLT-M8,MAIN,-6,2026-01-15T09:00:00.250Z
```

- `event_id`, `sku`, `location`, and `quantity` are required and nonzero
  movement quantities are signed 64-bit integers. Negative means issue/
  consumption; positive means receipt/return/adjustment.
- If the timestamp column is present, individual cells may be empty. A
  nonempty timestamp uses `YYYY-MM-DDTHH:MM:SS`, optionally followed by
  fractional seconds and either `Z` or `+HH:MM`/`-HH:MM`.
- Dates, leap years, hours/minutes/seconds, fractions, and offsets are checked.
  Offsets may range from `-14:00` to `+14:00`; leap seconds are not accepted.
  Timestamps document provenance only: movement application remains in file
  order, not timestamp order.
- A movement needs an opening balance for its exact SKU and location. A SKU
  absent everywhere reports `unknown_sku`; a known SKU at an unopened location
  reports `unknown_location`.

### Identifier rules

SKUs and locations contain 1-64 ASCII letters, digits, `.`, `_`, or `-`; event
IDs use the same alphabet with a 128-byte limit. All must begin with an ASCII
letter or digit. Quoting allows CSV syntax to be represented safely, but does
not relax these identifier rules.

### Event-ID replay semantics

The first syntactically valid occurrence of an event ID is the reference event.
A later occurrence is compared by parsed SKU, location, quantity, and optional
timestamp:

- Identical event: `identical_replay` warning; ignored, so it is applied once.
  Numeric spellings such as `+1` and `1` compare equally.
- Different event: `conflicting_duplicate` error; the later row is ignored.

An event rejected during initial row validation does not reserve its ID. Event
uniqueness is scoped to one invocation, not persisted between invocations.

## Reconciliation rules

Movements are applied in their input row order after opening and movement row
validation. This makes consumption sequencing explicit and reproducible.
`std::map` ordering sorts final balances by SKU and then location. Diagnostics
are stably sorted by source (`opening`, `movements`, `inventory`), source line,
code, and identifiers. Reports never include input paths or the current time.

Arithmetic uses checked signed 64-bit operations:

- Positive overflow and negative underflow are errors and leave that balance
  unchanged.
- A representable negative result is applied, then reported as
  `negative_balance`.
- The complete range `[-9223372036854775808, 9223372036854775807]` is supported.

A final balance is low stock when `quantity <= reorder_level`. Thus zero stock
with a zero reorder level is intentionally low stock. Low-stock notices are
warnings. Summary `applied_movements` excludes invalid, unknown, duplicate,
overflowing, and underflowing movements, but includes valid movements that
produce negative balances. In a blocked strict report it describes validation
work performed, not balances approved for use.

## Reports

### Text

Text reports contain status, strictness, summary counts, contextual diagnostics
with 1-based physical source lines, and a tabular balance section. A line number
points to the beginning of a logical CSV record, including when a quoted field
spans later physical lines.

### JSON

JSON has a stable key order, two-space indentation, and a trailing newline. It
is UTF-8 compatible, escapes control characters, and writes quantities as JSON
numbers rather than strings. Top-level fields are:

- `schema_version`: currently `1`.
- `status`: `ok`, `low_stock`, `completed_with_errors`, or `blocked`.
- `strict`: whether strict all-or-nothing balances were requested.
- `summary`: the counters described above.
- `diagnostics`: `severity`, `code`, `message`, `source`, nullable `line`, and
  `event_id`/`sku`/`location` context (empty when not applicable).
- `balances`: sorted `sku`, `location`, `quantity`, `reorder_level`, and
  `low_stock`; empty when strict mode is blocked.

JSON has no NaN, infinity, floating-point quantities, locale-formatted numbers,
or platform-dependent object iteration. Consumers using JavaScript should
account for its safe-integer limit when processing extreme int64 values.

## Library API

Include the public umbrella header for reconciliation and reporting:

```cpp
#include <stock_reconcile/reconcile.hpp>
#include <fstream>
#include <iostream>

// Read files with your preferred RAII stream/error policy first.
const stock::Report report = stock::reconcile(
    opening_csv_string,
    movements_csv_string,
    stock::Options{.strict = true});

std::cout << stock::to_json(report);
if (report.has_errors) {
    // Reject this reconciliation; report.balances is empty in strict mode.
}
```

The function accepts `std::string_view`, does no file I/O, does not access the
environment or clock, and returns all diagnostics rather than throwing for bad
input. Allocation failure follows normal C++ exception rules. `Report`,
`Diagnostic`, `Balance`, and `Summary` are value types suitable for embedding.

The lower-level CSV parser is separately available:

```cpp
#include <stock_reconcile/csv.hpp>

stock::csv::Result parsed = stock::csv::parse(csv_bytes);
if (parsed.error) {
    // parsed.error->line and parsed.error->message
}
```

Link the `stock_reconcile` CMake target, or compile `src/csv.cpp`,
`src/reconcile.cpp`, and `src/report.cpp` with `include/` on the include path.
The CLI is a thin adapter over this API.

## Architecture

```text
include/stock_reconcile/
  csv.hpp             CSV value types and parser interface
  reconcile.hpp       Public domain/report API and renderers
src/
  csv.cpp             State-machine CSV lexer/parser
  reconcile.cpp       Row validation, replay handling, checked reconciliation
  report.cpp          Deterministic text and JSON serialization
  main.cpp            Argument parsing, RAII file I/O, exit-code mapping
fixtures/             Synthetic passing and deliberately blocked inputs
expected/             Reviewed text and JSON golden reports
tests/
  test_main.cpp       Custom dependency-free unit/golden harness
  cli_tests.cmake     CLI exit-code, stdout, and output-file checks
```

There is one directional dependency from reconciliation to the CSV parser;
rendering depends only on public report values. No globals hold inventory
state, and separate invocations cannot leak data into each other.

## Tests and reproducibility

The test executable covers quoted/malformed CSV, exact headers, missing fields,
integer boundaries, invalid identifiers, calendar validation, duplicate opening
rows, replay/conflict handling, unknown references, negative balances,
overflow/underflow, low-stock behavior, strict suppression, deterministic
rendering, JSON escaping, and all four golden reports.

CTest additionally runs `tests/cli_tests.cmake`, which checks passing and
blocked stdout, exit codes 0/1/2/3, and `--output` file content. `make test`
performs equivalent golden CLI checks using standard `diff`. Both CTest suites
also passed locally with Clang AddressSanitizer and UndefinedBehaviorSanitizer
(leak detection disabled in that run).

All fixtures are synthetic. There are no downloaded test corpora or runtime
data files. Build products belong in the ignored build directory and are not
part of the source distribution.

## Limitations and operational notes

- This is a file-based reconciliation engine, not a transactional inventory
  database. It does not provide concurrent-writer locking, durable event
  storage, authentication, or distributed deduplication.
- Replay identity lasts only for the current input file set. Persist event IDs
  upstream if deduplication across separate runs is required.
- Movements are deliberately not sorted by timestamp. Operators must supply the
  intended application order, especially when negative stock is prohibited.
- Quantities are integral and use one implicit unit per SKU. Unit conversions,
  lot/serial genealogy, expiration, costing, and fractional quantities are out
  of scope.
- CSV is loaded into memory to collect deterministic diagnostics; extremely
  large files are bounded by available memory rather than streamed row by row.
- Non-strict balances are diagnostic best effort and must not be treated as an
  approved inventory snapshot when `has_errors`/exit 1 is present.
- Text output is intended for people; use JSON for automation and check both
  `status` and the process exit code.
