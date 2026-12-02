#pragma once

#include <algorithm>
#include <cstdint>
#include <optional>

namespace mavlink_replay {

// Return an approximate wait, preserving a high-water mark across backwards
// timestamps. The one-second cap applies only to the wait, not the watermark.
inline std::uint64_t replay_delay_us(std::optional<std::uint64_t>& watermark,
                                     std::uint64_t timestamp) noexcept {
    if (!watermark) {
        watermark = timestamp;
        return 0;
    }
    if (timestamp <= *watermark) return 0;
    const auto delay = std::min<std::uint64_t>(timestamp - *watermark, 1'000'000);
    watermark = timestamp;
    return delay;
}

} // namespace mavlink_replay
