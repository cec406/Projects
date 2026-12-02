#pragma once

#include "mavlink_replay/mavlink_replay.hpp"

#include <array>
#include <cstdint>
#include <optional>
#include <span>
#include <vector>

namespace mavlink_replay {

inline constexpr std::uint8_t kMavlink2Stx = 0xFD;
inline constexpr std::uint8_t kIncompatFlagSigned = 0x01;

struct MessageSpec {
    std::uint32_t message_id{};
    std::string_view name;
    std::uint8_t crc_extra{};
    std::uint8_t max_wire_size{};
};

[[nodiscard]] std::optional<MessageSpec> find_message_spec(std::uint32_t message_id) noexcept;

// MAVLink X.25 (CRC-16/MCRF4XX) accumulator.
[[nodiscard]] std::uint16_t crc_accumulate(std::uint8_t byte, std::uint16_t crc) noexcept;
[[nodiscard]] std::uint16_t crc_calculate(std::span<const std::uint8_t> bytes,
                                          std::optional<std::uint8_t> crc_extra = std::nullopt) noexcept;

struct EncodeOptions {
    std::uint8_t sequence{};
    std::uint8_t system_id{1};
    std::uint8_t component_id{1};
    std::uint8_t incompatibility_flags{};
    std::uint8_t compatibility_flags{};
    bool trim_trailing_zeros{true};
    std::optional<std::array<std::uint8_t, kMavlink2SignatureSize>> signature{};
};

// Encodes one of the documented telemetry messages into a valid MAVLink v2 frame.
[[nodiscard]] std::vector<std::uint8_t> encode_message(const TelemetryData& data,
                                                       const EncodeOptions& options = {});

// Encodes an arbitrary message ID with an explicit CRC extra (used by tests and
// synthetic capture generators to construct valid unknown-message fixtures).
// Throws std::invalid_argument for payloads over 255 bytes, IDs over 24 bits,
// or a signed flag without a signature block. Signatures are never computed.
[[nodiscard]] std::vector<std::uint8_t> encode_raw_frame(
    std::uint32_t message_id,
    std::span<const std::uint8_t> payload,
    std::uint8_t crc_extra,
    const EncodeOptions& options = {});

} // namespace mavlink_replay
