#include "mavlink_replay/codec.hpp"

#include <bit>
#include <cstring>
#include <stdexcept>

namespace mavlink_replay {

namespace {

void write_u16_le(std::vector<std::uint8_t>& out, std::size_t offset, std::uint16_t v) {
    out[offset + 0] = static_cast<std::uint8_t>(v & 0xFFu);
    out[offset + 1] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
}

void write_u32_le(std::vector<std::uint8_t>& out, std::size_t offset, std::uint32_t v) {
    out[offset + 0] = static_cast<std::uint8_t>(v & 0xFFu);
    out[offset + 1] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
    out[offset + 2] = static_cast<std::uint8_t>((v >> 16) & 0xFFu);
    out[offset + 3] = static_cast<std::uint8_t>((v >> 24) & 0xFFu);
}

void write_u64_le(std::vector<std::uint8_t>& out, std::size_t offset, std::uint64_t v) {
    for (std::size_t i = 0; i < 8; ++i) {
        out[offset + i] = static_cast<std::uint8_t>((v >> (8u * i)) & 0xFFu);
    }
}

void write_i16_le(std::vector<std::uint8_t>& out, std::size_t offset, std::int16_t v) {
    write_u16_le(out, offset, static_cast<std::uint16_t>(v));
}

void write_i32_le(std::vector<std::uint8_t>& out, std::size_t offset, std::int32_t v) {
    write_u32_le(out, offset, static_cast<std::uint32_t>(v));
}

void write_f32_le(std::vector<std::uint8_t>& out, std::size_t offset, float v) {
    write_u32_le(out, offset, std::bit_cast<std::uint32_t>(v));
}

} // namespace

std::optional<MessageSpec> find_message_spec(std::uint32_t message_id) noexcept {
    switch (message_id) {
    case 0:
        return MessageSpec{0, "HEARTBEAT", 50, 9};
    case 24:
        return MessageSpec{24, "GPS_RAW_INT", 24, 52};
    case 30:
        return MessageSpec{30, "ATTITUDE", 39, 28};
    case 33:
        return MessageSpec{33, "GLOBAL_POSITION_INT", 104, 28};
    default:
        return std::nullopt;
    }
}

bool is_supported_message(std::uint32_t message_id) noexcept {
    return find_message_spec(message_id).has_value();
}

std::string_view message_name(std::uint32_t message_id) noexcept {
    if (const auto spec = find_message_spec(message_id)) {
        return spec->name;
    }
    return "UNKNOWN";
}

std::uint16_t crc_accumulate(std::uint8_t byte, std::uint16_t crc) noexcept {
    std::uint8_t tmp = static_cast<std::uint8_t>(byte ^ static_cast<std::uint8_t>(crc & 0xFFu));
    tmp = static_cast<std::uint8_t>(tmp ^ static_cast<std::uint8_t>(tmp << 4));
    return static_cast<std::uint16_t>(
        (crc >> 8) ^
        (static_cast<std::uint16_t>(tmp) << 8) ^
        (static_cast<std::uint16_t>(tmp) << 3) ^
        (static_cast<std::uint16_t>(tmp) >> 4));
}

std::uint16_t crc_calculate(std::span<const std::uint8_t> bytes,
                            std::optional<std::uint8_t> crc_extra) noexcept {
    std::uint16_t crc = 0xFFFFu;
    for (const std::uint8_t byte : bytes) {
        crc = crc_accumulate(byte, crc);
    }
    if (crc_extra.has_value()) {
        crc = crc_accumulate(*crc_extra, crc);
    }
    return crc;
}

std::vector<std::uint8_t> encode_raw_frame(std::uint32_t message_id,
                                           std::span<const std::uint8_t> payload,
                                           std::uint8_t crc_extra,
                                           const EncodeOptions& options) {
    if (payload.size() > 255 || message_id > 0xFFFFFFu) {
        throw std::invalid_argument("MAVLink 2 payload exceeds 255 bytes or message ID exceeds 24 bits");
    }
    if ((options.incompatibility_flags & kIncompatFlagSigned) != 0 && !options.signature) {
        throw std::invalid_argument("signed flag requires a 13-byte signature block");
    }
    std::size_t payload_len = payload.size();
    if (options.trim_trailing_zeros) {
        while (payload_len > 1 && payload[payload_len - 1] == 0) {
            --payload_len;
        }
    }

    std::uint8_t incompat = options.incompatibility_flags;
    if (options.signature.has_value()) {
        incompat = static_cast<std::uint8_t>(incompat | kIncompatFlagSigned);
    }

    const std::size_t sig_size = options.signature.has_value() ? kMavlink2SignatureSize : 0;
    std::vector<std::uint8_t> frame;
    frame.reserve(kMavlink2HeaderSize + payload_len + kMavlink2ChecksumSize + sig_size);

    frame.push_back(kMavlink2Stx);
    frame.push_back(static_cast<std::uint8_t>(payload_len));
    frame.push_back(incompat);
    frame.push_back(options.compatibility_flags);
    frame.push_back(options.sequence);
    frame.push_back(options.system_id);
    frame.push_back(options.component_id);
    frame.push_back(static_cast<std::uint8_t>(message_id & 0xFFu));
    frame.push_back(static_cast<std::uint8_t>((message_id >> 8) & 0xFFu));
    frame.push_back(static_cast<std::uint8_t>((message_id >> 16) & 0xFFu));

    frame.insert(frame.end(), payload.begin(),
                 payload.begin() + static_cast<std::ptrdiff_t>(payload_len));

    const std::uint16_t crc = crc_calculate(
        std::span<const std::uint8_t>(frame.data() + 1, frame.size() - 1),
        crc_extra);

    frame.push_back(static_cast<std::uint8_t>(crc & 0xFFu));
    frame.push_back(static_cast<std::uint8_t>((crc >> 8) & 0xFFu));

    if (options.signature.has_value()) {
        frame.insert(frame.end(), options.signature->begin(), options.signature->end());
    }

    return frame;
}

std::vector<std::uint8_t> encode_message(const TelemetryData& data,
                                         const EncodeOptions& options) {
    return std::visit(
        [&](const auto& msg) -> std::vector<std::uint8_t> {
            using T = std::decay_t<decltype(msg)>;
            if constexpr (std::is_same_v<T, Heartbeat>) {
                std::vector<std::uint8_t> payload(9, 0);
                write_u32_le(payload, 0, msg.custom_mode);
                payload[4] = msg.type;
                payload[5] = msg.autopilot;
                payload[6] = msg.base_mode;
                payload[7] = msg.system_status;
                payload[8] = msg.mavlink_version;
                return encode_raw_frame(0, payload, 50, options);
            } else if constexpr (std::is_same_v<T, GpsRawInt>) {
                std::vector<std::uint8_t> payload(52, 0);
                write_u64_le(payload, 0, msg.time_usec);
                write_i32_le(payload, 8, msg.latitude_deg_e7);
                write_i32_le(payload, 12, msg.longitude_deg_e7);
                write_i32_le(payload, 16, msg.altitude_mm);
                write_u16_le(payload, 20, msg.eph);
                write_u16_le(payload, 22, msg.epv);
                write_u16_le(payload, 24, msg.velocity_cm_s);
                write_u16_le(payload, 26, msg.course_over_ground_cdeg);
                payload[28] = msg.fix_type;
                payload[29] = msg.satellites_visible;
                write_i32_le(payload, 30, msg.ellipsoid_altitude_mm);
                write_u32_le(payload, 34, msg.horizontal_accuracy_mm);
                write_u32_le(payload, 38, msg.vertical_accuracy_mm);
                write_u32_le(payload, 42, msg.velocity_accuracy_mm_s);
                write_u32_le(payload, 46, msg.heading_accuracy_cdeg);
                write_u16_le(payload, 50, msg.yaw_cdeg);
                return encode_raw_frame(24, payload, 24, options);
            } else if constexpr (std::is_same_v<T, Attitude>) {
                std::vector<std::uint8_t> payload(28, 0);
                write_u32_le(payload, 0, msg.time_boot_ms);
                write_f32_le(payload, 4, msg.roll_rad);
                write_f32_le(payload, 8, msg.pitch_rad);
                write_f32_le(payload, 12, msg.yaw_rad);
                write_f32_le(payload, 16, msg.roll_speed_rad_s);
                write_f32_le(payload, 20, msg.pitch_speed_rad_s);
                write_f32_le(payload, 24, msg.yaw_speed_rad_s);
                return encode_raw_frame(30, payload, 39, options);
            } else {
                std::vector<std::uint8_t> payload(28, 0);
                write_u32_le(payload, 0, msg.time_boot_ms);
                write_i32_le(payload, 4, msg.latitude_deg_e7);
                write_i32_le(payload, 8, msg.longitude_deg_e7);
                write_i32_le(payload, 12, msg.altitude_mm);
                write_i32_le(payload, 16, msg.relative_altitude_mm);
                write_i16_le(payload, 20, msg.velocity_x_cm_s);
                write_i16_le(payload, 22, msg.velocity_y_cm_s);
                write_i16_le(payload, 24, msg.velocity_z_cm_s);
                write_u16_le(payload, 26, msg.heading_cdeg);
                return encode_raw_frame(33, payload, 104, options);
            }
        },
        data);
}

} // namespace mavlink_replay
