# MAVLink Telemetry Replay

A **synthetic UAS telemetry diagnostics lab** in modern C++20. It ingests raw MAVLink v2 byte streams and turns packet-level integrity problems into reproducible, source-specific reports. This is a portfolio exercise for field-deployed software work: building observability around fragmented edge links, making failures inspectable, and keeping assumptions explicit. It is **not** a flight controller, weapon system, full MAVLink implementation, or evidence of hardware testing or certification. All included data is fictional and generated locally; do not use this tool for safety-critical decisions.

## Build and run

No third-party runtime libraries; C++20 and standard platform libraries only. CMake 3.16+ or GNU Make. Python 3 is optional for CMake CLI integration tests and required to regenerate fixtures (and for `make test`):

```sh
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build
ctest --test-dir build --output-on-failure
./build/mavlink-replay replay fixtures/valid.bin --messages
./build/mavlink-replay fixtures/corrupt-crc.bin --format json --chunk-size 1
./build/mavlink-replay fixtures/sequence-gap.bin --strict
./build/replay-benchmark
```

Alternatively run `make`, `make test`, and `make clean`. To use Zig's C++ driver with Make: `make CXX='/path/to/zig c++'`. If neither build tool is installed, a direct compiler invocation is:

```sh
c++ -std=c++20 -O2 -Wall -Wextra -Wpedantic -Werror -Iinclude \
  src/codec.cpp src/parser.cpp src/replay.cpp src/report.cpp cli/main.cpp -o mavlink-replay
c++ -std=c++20 -O2 -Wall -Wextra -Wpedantic -Werror -Iinclude \
  src/codec.cpp src/parser.cpp src/replay.cpp src/report.cpp tests/tests.cpp -o replay-tests
./replay-tests fixtures
```

Use `-` as the input path for stdin. `--chunk-size N` changes reads, not frame boundaries. `--messages` includes individual decoded records. Default output is deterministic text; `--format json` emits JSON. `--strict` returns 2 for CRC/decode errors, sequence gaps, unsupported incompatibility flags, or truncated frames; 0 otherwise, 1 for usage/I/O errors. Unknowns, noise, duplicates and signatures alone are not strict failures. Use `--help` for all options.

Example excerpt for `fixtures/valid.bin --messages`:

```text
CRC-valid known frames: 4
Decoded messages: 4
CRC errors: 0
[21] 1:1 seq=1 GPS_RAW_INT (24) fix=3 sats=12 lat=37.4000000 lon=-122.0000000 alt_m=123.450 vel_mps=2.50
```

`--rate-hz` sleeps after each decoded message during analysis; `--real-time` uses successive decoded GPS `time_usec` or attitude/position `time_boot_ms` values, with each positive delay capped at one second. These are approximate processing delays, not accurate transport replay: captures have no arrival timestamps, timestamp domains and sources may differ, backwards times are ignored, and output appears only at completion. Neither option paces bytes within a read chunk. Backwards timestamps do not lower the prior high-water mark. Values for `--rate-hz` must be between 0.001 and 1000000; the two pacing options are mutually exclusive. Replay-only options are rejected in listen mode and listen-only options are rejected in replay mode. Report output write failures return status 1.

Optional POSIX UDP diagnostics, local loopback only is recommended:

```sh
# Terminal 1
./build/mavlink-replay udp-listen 127.0.0.1:14550 --timeout-ms 3000 --format json
# Terminal 2
./build/mavlink-replay fixtures/valid.bin --udp-send 127.0.0.1:14550 --chunk-size 16
```

Each read chunk is one datagram. UDP may drop, reorder or duplicate datagrams; the listener concatenates their bytes in arrival order and does not separate senders. Sender forwarding happens before processing delays, so pacing does **not** guarantee paced UDP transmission. `--udp-send` rejects chunks above 60000 bytes; send failures are errors, but successful send does not mean delivery. Listener terminates on idle timeout (default 5 s), `--max-packets`, or Ctrl-C. IPv4 host:port is the tested form; no transport security or access control.

## Architecture and protocol

`StreamParser` (`src/parser.cpp`) incrementally buffers a candidate (up to a 280-byte complete MAVLink v2 frame after each feed), finds `0xFD`, parses 9 header bytes, a 24-bit little-endian ID, payload, two-byte little-endian checksum, and optionally a 13-byte signature block. X.25 starts at `0xffff`, covers header excluding magic plus payload, then the message-specific CRC extra. The parser accepts arbitrary read boundaries and concatenation. On a known-message CRC failure or unsupported incompatibility flags it advances one byte and searches again; unsupported flags are rejected as soon as the header is complete, without waiting for its declared payload. Ordinary non-magic bytes are noise. Incomplete final candidates are reported by `finish()`. A false magic with a plausible length can delay resynchronization until enough bytes arrive. In particular, an incomplete plausible false frame at EOF may conceal a complete valid frame later in its bytes: `finish()` reports the candidate as truncated and does not scan inside it, since a valid-looking embedded frame might actually be payload. A structurally plausible **unknown** frame is consumed whole without CRC verification and can conceal embedded frames. No byte stream can unambiguously resynchronize an untrusted unknown dialect without its CRC extra. For large `feed` calls memory temporarily includes the entire input chunk. Report aggregation retains messages and diagnostics in memory; this is a small-capture lab, not an unbounded daemon.

`Replay` (`src/replay.cpp`) collects ordered events and source/message statistics. Sequence tracking is keyed by `(system_id, component_id)` and advances only on known CRC-valid frames, including frames whose payload layout is rejected. Forward modulo-256 delta 2..127 counts one gap with delta-1 missing; delta 0 is duplicate; delta 128..255 is classified out-of-order and does not move the watermark. Wrap 255→0 is normal. Resets, large gaps, routing/filtering, reorder and unknown/CRC-failed frames can make this estimate ambiguous; gaps do not prove actual packet loss. Non-frame noise during resynchronization can include bytes of an invalid frame.

Supported MAVLink **common** dialect messages and CRC extras:

| ID | Message | CRC extra | Max payload bytes |
|---:|---|---:|---:|
| 0 | HEARTBEAT | 50 | 9 |
| 24 | GPS_RAW_INT | 24 | 52 |
| 30 | ATTITUDE | 39 | 28 |
| 33 | GLOBAL_POSITION_INT | 104 | 28 |

Fields are decoded little-endian. MAVLink v2 trailing-zero truncation is zero-filled, including partially present GPS extension fields. Payloads longer than our documented layout are CRC checked then reported as decode errors (future extensions aren't interpreted). Unknown IDs, including 24-bit IDs, are surfaced and counted as **CRC-unverified**; no assumed CRC extra, payload interpretation, or sequence update. Unknown incompatibility flags cause rejection; compatibility flags are tolerated. A signed flag makes the parser structurally skip 13 signature bytes: **no signature authentication, key handling, replay protection, or claim of verification**. MAVLink v1, other dialects, semantic validation and commands are not supported. The public encoder rejects IDs above `0xffffff`, payloads longer than 255 bytes, and the signed flag without a 13-byte signature block by throwing `std::invalid_argument`; providing a block sets the flag automatically. It does not generate or authenticate signatures.

## Fixtures and testing

`python3 tools/generate_fixtures.py` regenerates all checked-in `fixtures/*.bin` deterministically using only the Python standard library. Files are raw concatenated MAVLink v2 frames, not timestamped tlogs or pcap files:

- `valid.bin`: all four types, GPS extension fields and signed coordinates.
- `fragmented-read.bin`: identical bytes; read with `--chunk-size 1` to test fragmentation.
- `corrupt-crc.bin`: corrupted frame followed by valid frame; gap visible.
- `sequence-gap.bin`: wrap, per-source tracking and duplicate.
- `unknown.bin`: unknown 24-bit ID; deliberately not CRC-verified by this project.
- `truncated.bin`: partial frame at EOF.
- `signature-present.bin`: synthetic signature bytes, not authenticated.
- `noise-resync.bin`: garbage and CRC corruption before a valid frame.

Dependency-free tests cover the independent `123456789` X.25 check, fixture field values, CRC and resync, zero-fill, oversized payloads, signature handling, sequence wrap/source isolation, all truncated prefixes, and 2,000 deterministic random malformed streams compared across fragment sizes. The Python generator is independent of the C++ encoder. Tests also use four synthetic fixed vectors independently generated with official `pymavlink` 2.4.50 `dialects.v20.common`: `MAVLink(None, srcSystem=1, srcComponent=1)` and `MAVLink_heartbeat_message(2,3,81,42,4,3)` at sequence 0, plus attitude, position and GPS using source 5:7 and sequences 9–11 (values are in `tests/tests.cpp`). Both decoding and byte-for-byte re-encoding are checked; pymavlink is not needed to run tests. `tools/pymavlink_vectors.py` reproduces the vector bytes when that optional development dependency is installed. This is not an external interoperability certification. Python CLI integration tests cover mode validation, JSON, float precision, non-UTF-8 labels, and stdout failures (`/dev/full` when present). The CMake test suites also passed locally under Clang AddressSanitizer and UndefinedBehaviorSanitizer (leak detection disabled in that run). Continuous fuzzing and hardware-in-the-loop tests remain future work.

## JSON report contract

Top level has `tool`, `version`, `intended_use`, `signature_verification_implemented`, `mode`, `input`, `bytes_read`, `totals`, and `sources`. Each source contains IDs, counters, nullable `first_sequence`/`last_sequence`, and a sorted `messages` array with ID, name, decoded/decode-error/CRC-error/unknown counters. Totals also include noise and truncation counts. Unless `--no-diagnostics`, `diagnostics` is an ordered array of `kind`, byte `stream_offset`, source/message IDs (zero for stream-level events), `detail`, and nullable numeric `computed_crc`/`received_crc`. With `--messages`, `messages` contains CRC-valid decoded frames and named fields in wire units; `signature_present` is structural and `signature_verified` is always false. Finite floats are emitted with `max_digits10` precision for float32 round trips; non-finite floats are JSON null. To guarantee valid UTF-8 even for arbitrary filesystem input names, all string bytes >= 0x80 are escaped individually as `\u00XX` (a byte-preserving Latin-1 mapping, **not** UTF-8 decoding; even valid multibyte UTF-8 labels are represented as separate byte code points). Recover original bytes by Latin-1 encoding the parsed string. Unknown payload bytes are not emitted. Keys and array ordering are deterministic for a given capture and options; input labels and mode naturally vary.

## Benchmark

`reports/benchmark.json` records one actual local measurement, environment and scope. Reproduce with `./build/replay-benchmark`, or compile `tests/benchmark.cpp` with the direct command above in place of `cli/main.cpp`. It measures parser/event throughput on one pre-generated in-memory synthetic HEARTBEAT stream, not JSON/report aggregation, UDP, real traffic, sustained field behavior or end-to-end latency. Single run, no isolation: compare only with care.
