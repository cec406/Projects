#include "mavlink_replay/codec.hpp"

#include <algorithm>
#include <array>
#include <bit>
#include <cstring>

namespace mavlink_replay {

namespace {

[[nodiscard]] std::uint16_t read_u16_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    return static_cast<std::uint16_t>(buf[offset]) |
           static_cast<std::uint16_t>(static_cast<std::uint16_t>(buf[offset + 1]) << 8);
}

[[nodiscard]] std::uint32_t read_u32_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    return static_cast<std::uint32_t>(buf[offset]) |
           (static_cast<std::uint32_t>(buf[offset + 1]) << 8) |
           (static_cast<std::uint32_t>(buf[offset + 2]) << 16) |
           (static_cast<std::uint32_t>(buf[offset + 3]) << 24);
}

[[nodiscard]] std::uint64_t read_u64_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    std::uint64_t value = 0;
    for (std::size_t i = 0; i < 8; ++i) {
        value |= static_cast<std::uint64_t>(buf[offset + i]) << (8u * i);
    }
    return value;
}

[[nodiscard]] std::int16_t read_i16_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    return static_cast<std::int16_t>(read_u16_le(buf, offset));
}

[[nodiscard]] std::int32_t read_i32_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    return static_cast<std::int32_t>(read_u32_le(buf, offset));
}

[[nodiscard]] float read_f32_le(std::span<const std::uint8_t> buf, std::size_t offset) noexcept {
    return std::bit_cast<float>(read_u32_le(buf, offset));
}

[[nodiscard]] std::optional<TelemetryData> decode_payload(
    const MessageSpec& spec,
    std::span<const std::uint8_t> payload,
    std::string& error_out) {
    if (payload.size() > spec.max_wire_size) {
        error_out = "payload length (" + std::to_string(payload.size()) +
                    ") exceeds documented layout (" +
                    std::to_string(spec.max_wire_size) + ")";
        return std::nullopt;
    }

    // MAVLink v2 truncates trailing zero bytes on wire; zero-fill missing tail bytes.
    std::array<std::uint8_t, 64> padded{};
    std::copy(payload.begin(), payload.end(), padded.begin());
    const std::span<const std::uint8_t> view(padded.data(), spec.max_wire_size);

    switch (spec.message_id) {
    case 0: {
        Heartbeat msg{};
        msg.custom_mode = read_u32_le(view, 0);
        msg.type = view[4];
        msg.autopilot = view[5];
        msg.base_mode = view[6];
        msg.system_status = view[7];
        msg.mavlink_version = view[8];
        return msg;
    }
    case 24: {
        GpsRawInt msg{};
        msg.time_usec = read_u64_le(view, 0);
        msg.latitude_deg_e7 = read_i32_le(view, 8);
        msg.longitude_deg_e7 = read_i32_le(view, 12);
        msg.altitude_mm = read_i32_le(view, 16);
        msg.eph = read_u16_le(view, 20);
        msg.epv = read_u16_le(view, 22);
        msg.velocity_cm_s = read_u16_le(view, 24);
        msg.course_over_ground_cdeg = read_u16_le(view, 26);
        msg.fix_type = view[28];
        msg.satellites_visible = view[29];
        msg.ellipsoid_altitude_mm = read_i32_le(view, 30);
        msg.horizontal_accuracy_mm = read_u32_le(view, 34);
        msg.vertical_accuracy_mm = read_u32_le(view, 38);
        msg.velocity_accuracy_mm_s = read_u32_le(view, 42);
        msg.heading_accuracy_cdeg = read_u32_le(view, 46);
        msg.yaw_cdeg = read_u16_le(view, 50);
        return msg;
    }
    case 30: {
        Attitude msg{};
        msg.time_boot_ms = read_u32_le(view, 0);
        msg.roll_rad = read_f32_le(view, 4);
        msg.pitch_rad = read_f32_le(view, 8);
        msg.yaw_rad = read_f32_le(view, 12);
        msg.roll_speed_rad_s = read_f32_le(view, 16);
        msg.pitch_speed_rad_s = read_f32_le(view, 20);
        msg.yaw_speed_rad_s = read_f32_le(view, 24);
        return msg;
    }
    case 33: {
        GlobalPositionInt msg{};
        msg.time_boot_ms = read_u32_le(view, 0);
        msg.latitude_deg_e7 = read_i32_le(view, 4);
        msg.longitude_deg_e7 = read_i32_le(view, 8);
        msg.altitude_mm = read_i32_le(view, 12);
        msg.relative_altitude_mm = read_i32_le(view, 16);
        msg.velocity_x_cm_s = read_i16_le(view, 20);
        msg.velocity_y_cm_s = read_i16_le(view, 22);
        msg.velocity_z_cm_s = read_i16_le(view, 24);
        msg.heading_cdeg = read_u16_le(view, 26);
        return msg;
    }
    default:
        error_out = "unsupported message ID";
        return std::nullopt;
    }
}

[[nodiscard]] std::size_t expected_frame_size(std::span<const std::uint8_t> header) noexcept {
    const std::size_t payload_len = header[1];
    const std::uint8_t incompat = header[2];
    const std::size_t sig_len = (incompat & kIncompatFlagSigned) != 0 ? kMavlink2SignatureSize : 0;
    return kMavlink2HeaderSize + payload_len + kMavlink2ChecksumSize + sig_len;
}

[[nodiscard]] FrameInfo parse_frame_info(std::span<const std::uint8_t> header,
                                         std::uint64_t stream_offset) noexcept {
    FrameInfo info{};
    info.stream_offset = stream_offset;
    info.payload_length = header[1];
    info.incompatibility_flags = header[2];
    info.compatibility_flags = header[3];
    info.sequence = header[4];
    info.system_id = header[5];
    info.component_id = header[6];
    info.message_id = static_cast<std::uint32_t>(header[7]) |
                      (static_cast<std::uint32_t>(header[8]) << 8) |
                      (static_cast<std::uint32_t>(header[9]) << 16);
    info.signature_present = (info.incompatibility_flags & kIncompatFlagSigned) != 0;
    return info;
}

} // namespace

std::vector<Event> StreamParser::feed(std::span<const std::uint8_t> bytes) {
    std::vector<Event> events;
    if (finished_ || bytes.empty()) {
        return events;
    }

    if (pending_.empty()) {
        pending_offset_ = bytes_read_;
    }

    pending_.insert(pending_.end(), bytes.begin(), bytes.end());
    bytes_read_ += bytes.size();

    std::size_t pos = 0;
    std::optional<std::uint64_t> noise_start;
    std::uint64_t noise_count = 0;

    auto flush_noise = [&]() {
        if (noise_start.has_value() && noise_count > 0) {
            events.push_back(Noise{*noise_start, noise_count});
            noise_start.reset();
            noise_count = 0;
        }
    };

    while (pos < pending_.size()) {
        if (pending_[pos] != kMavlink2Stx) {
            if (!noise_start.has_value()) {
                noise_start = pending_offset_ + pos;
            }
            ++noise_count;
            ++pos;
            continue;
        }

        flush_noise();

        const std::size_t available = pending_.size() - pos;
        if (available < kMavlink2HeaderSize) {
            break;
        }

        const std::span<const std::uint8_t> header(pending_.data() + pos, kMavlink2HeaderSize);
        const std::size_t frame_size = expected_frame_size(header);
        const std::uint64_t frame_offset = pending_offset_ + pos;
        const FrameInfo info = parse_frame_info(header, frame_offset);
        const std::uint8_t unsupported_flags =
            static_cast<std::uint8_t>(info.incompatibility_flags & ~kIncompatFlagSigned);

        if (unsupported_flags != 0) {
            events.push_back(UnsupportedIncompat{info, unsupported_flags});
            // Resynchronize 1 byte forward in case 0xFD appeared inside noise.
            ++pos;
            continue;
        }

        if (available < frame_size) {
            break;
        }

        const std::optional<MessageSpec> spec = find_message_spec(info.message_id);
        if (!spec.has_value()) {
            // Without the full dialect CRC_EXTRA table, unknown messages are
            // structurally framed (including optional 13-byte signature block)
            // and reported explicitly as CRC-unverified.
            events.push_back(UnknownMessage{info});
            pos += frame_size;
            continue;
        }

        const std::span<const std::uint8_t> crc_input(
            pending_.data() + pos + 1,
            (kMavlink2HeaderSize - 1) + info.payload_length);
        const std::size_t crc_offset = pos + kMavlink2HeaderSize + info.payload_length;
        const std::uint16_t received_crc = read_u16_le(pending_, crc_offset);
        const std::uint16_t computed_crc = crc_calculate(crc_input, spec->crc_extra);

        if (computed_crc != received_crc) {
            events.push_back(CrcError{info, computed_crc, received_crc});
            // Resynchronize 1 byte forward so a false 0xFD header does not hide a
            // valid frame immediately behind it.
            ++pos;
            continue;
        }

        const std::span<const std::uint8_t> payload(
            pending_.data() + pos + kMavlink2HeaderSize,
            info.payload_length);

        std::string decode_error;
        if (auto decoded = decode_payload(*spec, payload, decode_error)) {
            events.push_back(Message{info, std::move(*decoded)});
        } else {
            events.push_back(DecodeError{info, std::move(decode_error)});
        }

        pos += frame_size;
    }

    flush_noise();

    if (pos > 0) {
        pending_.erase(pending_.begin(), pending_.begin() + static_cast<std::ptrdiff_t>(pos));
        pending_offset_ += pos;
    }

    return events;
}

std::vector<Event> StreamParser::finish() {
    std::vector<Event> events;
    if (finished_) {
        return events;
    }
    finished_ = true;

    if (!pending_.empty()) {
        std::size_t expected = 0;
        if (pending_.size() >= kMavlink2HeaderSize) {
            expected = expected_frame_size(
                std::span<const std::uint8_t>(pending_.data(), kMavlink2HeaderSize));
        }
        events.push_back(TruncatedFrame{pending_offset_, pending_.size(), expected});
        pending_.clear();
        pending_offset_ = bytes_read_;
    }

    return events;
}

} // namespace mavlink_replay
