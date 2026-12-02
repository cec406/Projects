#include "mavlink_replay/codec.hpp"
#include "mavlink_replay/report.hpp"
#include "mavlink_replay/pacing.hpp"
#include <bit>
#include <algorithm>
#include <fstream>
#include <iostream>
#include <iterator>
#include <random>
#include <stdexcept>

using namespace mavlink_replay;
namespace {
int checks = 0;
void check(bool condition, const char* message) {
    ++checks;
    if (!condition) throw std::runtime_error(message);
}
std::vector<std::uint8_t> load(const std::string& path) {
    std::ifstream in(path, std::ios::binary);
    if (!in) throw std::runtime_error("cannot read " + path);
    return {std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>()};
}
Report parse(const std::vector<std::uint8_t>& bytes, std::size_t chunk) {
    StreamParser parser;
    Replay replay;
    for (std::size_t i = 0; i < bytes.size(); i += chunk)
        replay.consume(parser.feed(std::span(bytes).subspan(i, std::min(chunk, bytes.size() - i))));
    replay.consume(parser.finish());
    check(parser.finish().empty(), "finish must be idempotent");
    return replay.report(parser.bytes_read());
}
void test_fixtures(const std::string& dir) {
    auto valid = load(dir + "/valid.bin");
    auto report = parse(valid, valid.size());
    check(report.totals.decoded_messages == 4, "valid messages");
    check(report.totals.crc_errors == 0, "valid CRC");
    check(report.totals.sequence_gaps == 0, "valid sequence");
    const auto& gps = std::get<GpsRawInt>(report.messages.at(1).data);
    check(gps.latitude_deg_e7 == 374000000 && gps.longitude_deg_e7 == -1220000000, "GPS signed coordinates");
    check(gps.yaw_cdeg == 1234 && gps.horizontal_accuracy_mm == 100, "GPS extensions");
    auto one = parse(load(dir + "/fragmented-read.bin"), 1);
    check(format_json_report(report) == format_json_report(one), "fragmentation changes report");
    auto corrupt = parse(load(dir + "/corrupt-crc.bin"), 1);
    check(corrupt.totals.crc_errors == 1 && corrupt.totals.decoded_messages == 2, "CRC recovery");
    check(corrupt.totals.missing_messages == 1, "CRC gap");
    auto gap = parse(load(dir + "/sequence-gap.bin"), 7);
    check(gap.totals.sequence_gaps == 1 && gap.totals.missing_messages == 2, "wrap and source sequence");
    check(gap.totals.duplicate_frames == 1, "duplicate sequence");
    auto unknown = parse(load(dir + "/unknown.bin"), 3);
    check(unknown.totals.unknown_messages == 1 && unknown.unknown_messages.at(0).frame.message_id == 0x12345, "24-bit unknown ID");
    check(unknown.totals.missing_messages == 1, "unknown does not advance sequence");
    auto truncated = parse(load(dir + "/truncated.bin"), 2);
    check(truncated.totals.truncated_frames == 1 && truncated.totals.decoded_messages == 1, "truncated EOF");
    auto signed_report = parse(load(dir + "/signature-present.bin"), 1);
    check(signed_report.totals.signature_blocks == 1 && signed_report.messages.at(0).frame.signature_present, "signature structural handling");
    auto noise = load(dir + "/noise-resync.bin");
    auto noise_all = parse(noise, noise.size());
    auto noise_one = parse(noise, 1);
    check(noise_all.totals.crc_errors == 1 && noise_all.totals.decoded_messages == 1, "noise recovery");
    check(format_json_report(noise_all) == format_json_report(noise_one), "noise fragmentation invariance");
}
void test_edges() {
    const std::string known = "123456789";
    check(crc_calculate(std::span(reinterpret_cast<const std::uint8_t*>(known.data()), known.size())) == 0x6f91, "X25 check vector");
    Heartbeat hb{};
    hb.custom_mode = 1;
    auto frame = encode_message(hb);
    check(frame[1] == 1, "trailing zero trimming");
    auto report = parse(frame, 1);
    check(std::get<Heartbeat>(report.messages.at(0).data).custom_mode == 1, "zero fill");
    std::vector<std::uint8_t> long_payload(10, 1);
    report = parse(encode_raw_frame(0, long_payload, 50), 2);
    check(report.totals.decode_errors == 1 && report.totals.crc_valid_frames == 1, "oversized layout");
    EncodeOptions opts; opts.incompatibility_flags = 2;
    auto bad = encode_message(hb, opts);
    auto good = encode_message(hb);
    bad.insert(bad.end(), good.begin(), good.end());
    report = parse(bad, 1);
    check(report.totals.unsupported_incompat_frames == 1 && report.totals.decoded_messages == 1, "unsupported incompatibility");
    // Reject unsupported flags as soon as the header arrives, before its fake
    // 255-byte payload can swallow or delay the following valid frame.
    std::vector<std::uint8_t> hostile{0xfd, 255, 2, 0, 0, 1, 1, 0, 0, 0};
    StreamParser early;
    auto early_events = early.feed(hostile);
    check(!early_events.empty() && std::holds_alternative<UnsupportedIncompat>(early_events.front()), "incompat rejected at header boundary");
    hostile.insert(hostile.end(), good.begin(), good.end());
    for (auto chunk : {std::size_t{1}, hostile.size()}) {
        auto result = parse(hostile, chunk);
        check(result.totals.unsupported_incompat_frames == 1 && result.totals.decoded_messages == 1 && result.totals.truncated_frames == 0, "early incompat rejection");
    }
    // A plausible supported candidate cannot safely be abandoned at EOF:
    // the embedded valid-looking frame may actually be its payload.
    hostile[2] = 0;
    report = parse(hostile, 1);
    check(report.totals.truncated_frames == 1 && report.totals.decoded_messages == 0, "plausible false frame conceals later frame at EOF");

    auto invalid = [&](std::uint32_t id, std::size_t length, EncodeOptions options) {
        try { (void)encode_raw_frame(id, std::vector<std::uint8_t>(length), 50, options); }
        catch (const std::invalid_argument&) { return true; }
        return false;
    };
    check(invalid(0, 256, {}), "reject oversized wire payload");
    check(invalid(0x1000000, 1, {}), "reject oversized message id");
    EncodeOptions no_trim; no_trim.trim_trailing_zeros = false;
    const auto max_frame = encode_raw_frame(0xffffff, std::vector<std::uint8_t>(255, 1), 50, no_trim);
    check(max_frame.size() == 267 && max_frame[1] == 255 && max_frame[7] == 255 && max_frame[9] == 255, "maximum ID and payload allowed");
    EncodeOptions signed_flag; signed_flag.incompatibility_flags = 1;
    check(invalid(0, 1, signed_flag), "reject signed flag without signature");
    signed_flag.signature = std::array<std::uint8_t, 13>{};
    auto signed_frame = encode_raw_frame(0, std::vector<std::uint8_t>{1}, 50, signed_flag);
    check(signed_frame.size() == 26 && parse(signed_frame, 1).totals.signature_blocks == 1, "signed frame complete");
    EncodeOptions automatic_signature; automatic_signature.signature = std::array<std::uint8_t, 13>{};
    check(encode_message(hb, automatic_signature).at(2) == 1, "signature sets flag");
    std::optional<std::uint64_t> watermark;
    check(replay_delay_us(watermark, 4000000) == 0, "initial timestamp");
    check(replay_delay_us(watermark, 2000000) == 0 && *watermark == 4000000, "backwards watermark");
    check(replay_delay_us(watermark, 4000000) == 0, "recovery to watermark");
    check(replay_delay_us(watermark, 4500000) == 500000 && *watermark == 4500000, "forward watermark");
    check(replay_delay_us(watermark, 9000000) == 1000000 && *watermark == 9000000, "capped delay watermark");
    for (std::size_t n = 1; n < good.size(); ++n) {
        auto prefix = std::vector<std::uint8_t>(good.begin(), good.begin() + static_cast<std::ptrdiff_t>(n));
        check(parse(prefix, 1).totals.truncated_frames == 1, "every truncated prefix");
    }
    EncodeOptions a; a.sequence = 10;
    EncodeOptions b; b.sequence = 9;
    auto ordered = encode_message(hb, a);
    auto late = encode_message(hb, b);
    ordered.insert(ordered.end(), late.begin(), late.end());
    check(parse(ordered, 5).totals.out_of_order_frames == 1, "out of order");
}
std::vector<std::uint8_t> from_hex(std::string_view text) {
    std::vector<std::uint8_t> bytes;
    for (std::size_t i = 0; i < text.size(); i += 2)
        bytes.push_back(static_cast<std::uint8_t>(std::stoul(std::string(text.substr(i, 2)), nullptr, 16)));
    return bytes;
}
void test_pymavlink_vectors() {
    // Generated independently with pymavlink 2.4.50 dialects.v20.common.
    const auto hb = from_hex("fd0900000001010000002a00000002035104033583");
    const auto att = from_hex("fd1c00000905071e000078050000cdcccc3dcdcc4cbe9a99993e0ad7233c0ad7a33c8fc2f53c9366");
    const auto pos = from_hex("fd1c00000a0507210000dc050000e4c94a169c4648b76ce20100881300006400ceff00002823fb13");
    const auto gps = from_hex("fd3400000b050718000050d412000000000080c94a16004748b73ae2010050005a00fa003930030c60e4010064000000c80000002c01000090010000d204c491");
    auto h = parse(hb, 1);
    check(h.totals.decoded_messages == 1 && std::get<Heartbeat>(h.messages.at(0).data).custom_mode == 42, "pymavlink heartbeat decode");
    check(encode_message(h.messages.at(0).data) == hb, "pymavlink heartbeat encode");
    auto a = parse(att, 1);
    check(a.totals.decoded_messages == 1 && std::bit_cast<std::uint32_t>(std::get<Attitude>(a.messages.at(0).data).roll_rad) == 0x3dcccccdu, "pymavlink attitude decode");
    auto p = parse(pos, 1);
    check(p.totals.decoded_messages == 1 && std::get<GlobalPositionInt>(p.messages.at(0).data).velocity_y_cm_s == -50, "pymavlink position decode");
    auto g = parse(gps, 1);
    check(g.totals.decoded_messages == 1 && std::get<GpsRawInt>(g.messages.at(0).data).yaw_cdeg == 1234, "pymavlink GPS decode");
    for (const auto* r : {&a, &p, &g}) {
        const auto& m = r->messages.at(0);
        EncodeOptions opts; opts.sequence = m.frame.sequence; opts.system_id = m.frame.system_id; opts.component_id = m.frame.component_id;
        const auto& expected = m.frame.message_id == 30 ? att : m.frame.message_id == 33 ? pos : gps;
        check(encode_message(m.data, opts) == expected, "pymavlink encode byte equality");
    }
}
void fuzz_smoke() {
    std::mt19937 rng(0x406);
    for (int i = 0; i < 2000; ++i) {
        std::vector<std::uint8_t> input(rng() % 1024);
        for (auto& b : input) b = static_cast<std::uint8_t>(rng());
        auto a = parse(input, input.empty() ? 1 : input.size());
        auto b = parse(input, 1 + rng() % 31);
        check(format_json_report(a) == format_json_report(b), "random fragment invariance");
    }
}
}
int main(int argc, char** argv) {
    try {
        if (argc != 2) throw std::runtime_error("usage: replay-tests <fixture directory>");
        test_fixtures(argv[1]); test_edges(); test_pymavlink_vectors(); fuzz_smoke();
        std::cout << "PASS " << checks << " checks (2000 deterministic malformed-input cases)\n";
        return 0;
    } catch (const std::exception& e) {
        std::cerr << "FAIL: " << e.what() << '\n'; return 1;
    }
}
