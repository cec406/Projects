#include "mavlink_replay/codec.hpp"
#include <chrono>
#include <iostream>
#include <vector>

using namespace mavlink_replay;
int main() {
    constexpr std::size_t frames = 1000000;
    Heartbeat hb{};
    hb.custom_mode = 42; hb.type = 2; hb.autopilot = 3; hb.base_mode = 81; hb.system_status = 4; hb.mavlink_version = 3;
    const auto frame = encode_message(hb);
    std::vector<std::uint8_t> input;
    input.reserve(frame.size() * frames);
    for (std::size_t i = 0; i < frames; ++i) input.insert(input.end(), frame.begin(), frame.end());
    StreamParser parser;
    std::size_t decoded = 0;
    const auto start = std::chrono::steady_clock::now();
    for (std::size_t i = 0; i < input.size(); i += 4096) {
        const auto events = parser.feed(std::span(input).subspan(i, std::min<std::size_t>(4096, input.size() - i)));
        for (const auto& event : events) if (std::holds_alternative<Message>(event)) ++decoded;
    }
    const auto tail = parser.finish();
    const auto elapsed = std::chrono::duration<double>(std::chrono::steady_clock::now() - start).count();
    if (decoded != frames || !tail.empty()) return 1;
    std::cout << "{\n  \"frames\": " << frames << ",\n  \"bytes\": " << input.size()
              << ",\n  \"chunk_bytes\": 4096,\n  \"elapsed_seconds\": " << elapsed
              << ",\n  \"frames_per_second\": " << static_cast<std::uint64_t>(frames / elapsed)
              << ",\n  \"mib_per_second\": " << (input.size() / (1024.0 * 1024.0) / elapsed) << "\n}\n";
}
