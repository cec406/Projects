#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <compare>
#include <utility>
#include <map>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <variant>
#include <vector>

namespace mavlink_replay {

inline constexpr std::string_view kVersion = "1.0.0";
inline constexpr std::size_t kMavlink2HeaderSize = 10;
inline constexpr std::size_t kMavlink2ChecksumSize = 2;
inline constexpr std::size_t kMavlink2SignatureSize = 13;
inline constexpr std::size_t kMavlink2MaxFrameSize = 280;

struct Heartbeat {
    std::uint32_t custom_mode{};
    std::uint8_t type{};
    std::uint8_t autopilot{};
    std::uint8_t base_mode{};
    std::uint8_t system_status{};
    std::uint8_t mavlink_version{};
};

struct GpsRawInt {
    std::uint64_t time_usec{};
    std::uint8_t fix_type{};
    std::int32_t latitude_deg_e7{};
    std::int32_t longitude_deg_e7{};
    std::int32_t altitude_mm{};
    std::uint16_t eph{};
    std::uint16_t epv{};
    std::uint16_t velocity_cm_s{};
    std::uint16_t course_over_ground_cdeg{};
    std::uint8_t satellites_visible{};
    // MAVLink 2 extension fields. Missing bytes are deterministically zero-filled.
    std::int32_t ellipsoid_altitude_mm{};
    std::uint32_t horizontal_accuracy_mm{};
    std::uint32_t vertical_accuracy_mm{};
    std::uint32_t velocity_accuracy_mm_s{};
    std::uint32_t heading_accuracy_cdeg{};
    std::uint16_t yaw_cdeg{};
};

struct Attitude {
    std::uint32_t time_boot_ms{};
    float roll_rad{};
    float pitch_rad{};
    float yaw_rad{};
    float roll_speed_rad_s{};
    float pitch_speed_rad_s{};
    float yaw_speed_rad_s{};
};

struct GlobalPositionInt {
    std::uint32_t time_boot_ms{};
    std::int32_t latitude_deg_e7{};
    std::int32_t longitude_deg_e7{};
    std::int32_t altitude_mm{};
    std::int32_t relative_altitude_mm{};
    std::int16_t velocity_x_cm_s{};
    std::int16_t velocity_y_cm_s{};
    std::int16_t velocity_z_cm_s{};
    std::uint16_t heading_cdeg{};
};

using TelemetryData = std::variant<Heartbeat, GpsRawInt, Attitude, GlobalPositionInt>;

struct FrameInfo {
    std::uint64_t stream_offset{};
    std::uint8_t sequence{};
    std::uint8_t system_id{};
    std::uint8_t component_id{};
    std::uint32_t message_id{};
    std::uint8_t payload_length{};
    std::uint8_t incompatibility_flags{};
    std::uint8_t compatibility_flags{};
    bool signature_present{};
};

struct Message {
    FrameInfo frame;
    TelemetryData data;
};

struct UnknownMessage {
    FrameInfo frame;
};

struct CrcError {
    FrameInfo frame;
    std::uint16_t computed{};
    std::uint16_t received{};
};

struct DecodeError {
    FrameInfo frame;
    std::string reason;
};

struct UnsupportedIncompat {
    FrameInfo frame;
    std::uint8_t unsupported_flags{};
};

struct Noise {
    std::uint64_t stream_offset{};
    std::uint64_t count{};
};

struct TruncatedFrame {
    std::uint64_t stream_offset{};
    std::size_t buffered_bytes{};
    // Zero when fewer than ten bytes were available and total size was unknown.
    std::size_t expected_bytes{};
};

using Event = std::variant<Message, UnknownMessage, CrcError, DecodeError,
                           UnsupportedIncompat, Noise, TruncatedFrame>;

// Incremental MAVLink 2 parser. It accepts arbitrary fragment boundaries and raw
// concatenated streams. Unknown message CRCs cannot be checked without a dialect
// CRC extra and are therefore surfaced as UnknownMessage, never as Message.
class StreamParser {
public:
    std::vector<Event> feed(std::span<const std::uint8_t> bytes);
    std::vector<Event> finish();

    [[nodiscard]] std::uint64_t bytes_read() const noexcept { return bytes_read_; }
    [[nodiscard]] bool finished() const noexcept { return finished_; }

private:
    std::vector<std::uint8_t> pending_;
    std::uint64_t pending_offset_{};
    std::uint64_t bytes_read_{};
    bool finished_{};
};

struct SourceKey {
    std::uint8_t system_id{};
    std::uint8_t component_id{};

    auto operator<=>(const SourceKey&) const = default;
};

struct MessageStatistics {
    std::uint32_t message_id{};
    std::string name;
    std::uint64_t decoded{};
    std::uint64_t decode_errors{};
    std::uint64_t crc_errors{};
    std::uint64_t unknown{};
};

struct SourceStatistics {
    std::uint64_t crc_valid_frames{};
    std::uint64_t decoded_messages{};
    std::uint64_t decode_errors{};
    std::uint64_t crc_errors{};
    std::uint64_t unknown_messages{};
    std::uint64_t unsupported_incompat_frames{};
    std::uint64_t signature_blocks{};
    std::uint64_t sequence_gaps{};
    std::uint64_t missing_messages{};
    std::uint64_t duplicate_frames{};
    std::uint64_t out_of_order_frames{};
    std::optional<std::uint8_t> first_sequence;
    std::optional<std::uint8_t> last_sequence;
    std::map<std::uint32_t, MessageStatistics> messages;
};

struct Totals {
    std::uint64_t crc_valid_frames{};
    std::uint64_t decoded_messages{};
    std::uint64_t decode_errors{};
    std::uint64_t crc_errors{};
    std::uint64_t unknown_messages{};
    std::uint64_t unsupported_incompat_frames{};
    std::uint64_t signature_blocks{};
    std::uint64_t sequence_gaps{};
    std::uint64_t missing_messages{};
    std::uint64_t duplicate_frames{};
    std::uint64_t out_of_order_frames{};
    std::uint64_t noise_bytes{};
    std::uint64_t truncated_frames{};
    std::uint64_t truncated_bytes{};
};

struct Diagnostic {
    std::string kind;
    std::uint64_t stream_offset{};
    std::uint8_t system_id{};
    std::uint8_t component_id{};
    std::uint32_t message_id{};
    std::string detail;
    std::optional<std::uint16_t> computed_crc;
    std::optional<std::uint16_t> received_crc;
};

struct Report {
    std::uint64_t bytes_read{};
    Totals totals;
    std::map<SourceKey, SourceStatistics> sources;
    std::vector<Message> messages;
    std::vector<UnknownMessage> unknown_messages;
    std::vector<Diagnostic> diagnostics;
};

// Aggregates parser events into deterministic per-source and per-message data.
// Only CRC-valid known frames advance sequence tracking. Unknown frames are
// counted separately because their CRC cannot be validated without the dialect.
class Replay {
public:
    void consume(const Event& event);
    void consume(const std::vector<Event>& events);

    [[nodiscard]] Report report(std::uint64_t bytes_read) const;

private:
    struct SequenceState {
        bool initialized{};
        std::uint8_t last{};
    };

    void observe_valid_frame(const FrameInfo& frame, bool decoded,
                             const std::string& decode_reason = {});
    void observe_signature(const FrameInfo& frame);
    SourceStatistics& source(SourceKey key);
    MessageStatistics& message(SourceKey key, std::uint32_t message_id);

    Totals totals_;
    std::map<SourceKey, SourceStatistics> sources_;
    std::map<SourceKey, SequenceState> sequences_;
    std::vector<Message> messages_;
    std::vector<UnknownMessage> unknown_messages_;
    std::vector<Diagnostic> diagnostics_;
    std::optional<std::pair<std::uint64_t, std::uint64_t>> active_noise_;
};

[[nodiscard]] bool is_supported_message(std::uint32_t message_id) noexcept;
[[nodiscard]] std::string_view message_name(std::uint32_t message_id) noexcept;

} // namespace mavlink_replay
