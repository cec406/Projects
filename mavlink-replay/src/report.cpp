#include "mavlink_replay/report.hpp"

#include <cmath>
#include <iomanip>
#include <limits>
#include <locale>
#include <sstream>

namespace mavlink_replay {

namespace {

std::string json_escape(std::string_view input) {
    std::ostringstream out;
    out << '"';
    for (const unsigned char c : input) {
        switch (c) {
        case '"':
            out << "\\\"";
            break;
        case '\\':
            out << "\\\\";
            break;
        case '\b':
            out << "\\b";
            break;
        case '\f':
            out << "\\f";
            break;
        case '\n':
            out << "\\n";
            break;
        case '\r':
            out << "\\r";
            break;
        case '\t':
            out << "\\t";
            break;
        default:
            if (c < 0x20u || c >= 0x80u) {
                out << "\\u" << std::hex << std::setw(4) << std::setfill('0')
                    << static_cast<unsigned>(c) << std::dec;
            } else {
                out << static_cast<char>(c);
            }
            break;
        }
    }
    out << '"';
    return out.str();
}

void write_json_float(std::ostringstream& out, float value) {
    if (!std::isfinite(value)) {
        out << "null";
        return;
    }
    out << std::setprecision(std::numeric_limits<float>::max_digits10) << value;
}

std::string format_hex16(std::uint16_t value) {
    std::ostringstream out;
    out << "0x" << std::hex << std::uppercase << std::setw(4) << std::setfill('0') << value;
    return out.str();
}

void write_text_message_line(std::ostringstream& out, const Message& msg) {
    out << "  [" << msg.frame.stream_offset << "] "
        << static_cast<unsigned>(msg.frame.system_id) << ":"
        << static_cast<unsigned>(msg.frame.component_id)
        << " seq=" << static_cast<unsigned>(msg.frame.sequence)
        << " " << message_name(msg.frame.message_id)
        << " (" << msg.frame.message_id << ")";
    if (msg.frame.signature_present) {
        out << " [signed:unverified]";
    }

    std::visit(
        [&](const auto& data) {
            using T = std::decay_t<decltype(data)>;
            if constexpr (std::is_same_v<T, Heartbeat>) {
                out << " type=" << static_cast<unsigned>(data.type)
                    << " autopilot=" << static_cast<unsigned>(data.autopilot)
                    << " base_mode=0x" << std::hex << static_cast<unsigned>(data.base_mode) << std::dec
                    << " custom_mode=" << data.custom_mode
                    << " system_status=" << static_cast<unsigned>(data.system_status)
                    << " mavlink_ver=" << static_cast<unsigned>(data.mavlink_version);
            } else if constexpr (std::is_same_v<T, GpsRawInt>) {
                out << std::fixed << std::setprecision(7)
                    << " fix=" << static_cast<unsigned>(data.fix_type)
                    << " sats=" << static_cast<unsigned>(data.satellites_visible)
                    << " lat=" << (static_cast<double>(data.latitude_deg_e7) / 1e7)
                    << " lon=" << (static_cast<double>(data.longitude_deg_e7) / 1e7)
                    << std::setprecision(3)
                    << " alt_m=" << (static_cast<double>(data.altitude_mm) / 1000.0)
                    << std::setprecision(2)
                    << " vel_mps=" << (static_cast<double>(data.velocity_cm_s) / 100.0);
            } else if constexpr (std::is_same_v<T, Attitude>) {
                out << std::fixed << std::setprecision(4)
                    << " t_boot_ms=" << data.time_boot_ms
                    << " roll=" << data.roll_rad
                    << " pitch=" << data.pitch_rad
                    << " yaw=" << data.yaw_rad;
            } else {
                out << std::fixed << std::setprecision(7)
                    << " t_boot_ms=" << data.time_boot_ms
                    << " lat=" << (static_cast<double>(data.latitude_deg_e7) / 1e7)
                    << " lon=" << (static_cast<double>(data.longitude_deg_e7) / 1e7)
                    << std::setprecision(3)
                    << " rel_alt_m=" << (static_cast<double>(data.relative_altitude_mm) / 1000.0)
                    << std::setprecision(2)
                    << " hdg_deg=" << (static_cast<double>(data.heading_cdeg) / 100.0);
            }
        },
        msg.data);
    out << '\n';
}

void write_json_message(std::ostringstream& out, const Message& msg, int indent) {
    const std::string pad(static_cast<std::size_t>(indent), ' ');
    const std::string pad2(static_cast<std::size_t>(indent + 2), ' ');
    const std::string pad3(static_cast<std::size_t>(indent + 4), ' ');

    out << pad << "{\n"
        << pad2 << "\"stream_offset\": " << msg.frame.stream_offset << ",\n"
        << pad2 << "\"system_id\": " << static_cast<unsigned>(msg.frame.system_id) << ",\n"
        << pad2 << "\"component_id\": " << static_cast<unsigned>(msg.frame.component_id) << ",\n"
        << pad2 << "\"sequence\": " << static_cast<unsigned>(msg.frame.sequence) << ",\n"
        << pad2 << "\"message_id\": " << msg.frame.message_id << ",\n"
        << pad2 << "\"message_name\": " << json_escape(message_name(msg.frame.message_id)) << ",\n"
        << pad2 << "\"payload_length\": " << static_cast<unsigned>(msg.frame.payload_length) << ",\n"
        << pad2 << "\"signature_present\": " << (msg.frame.signature_present ? "true" : "false") << ",\n"
        << pad2 << "\"signature_verified\": false,\n"
        << pad2 << "\"fields\": {\n";

    std::visit(
        [&](const auto& data) {
            using T = std::decay_t<decltype(data)>;
            if constexpr (std::is_same_v<T, Heartbeat>) {
                out << pad3 << "\"custom_mode\": " << data.custom_mode << ",\n"
                    << pad3 << "\"type\": " << static_cast<unsigned>(data.type) << ",\n"
                    << pad3 << "\"autopilot\": " << static_cast<unsigned>(data.autopilot) << ",\n"
                    << pad3 << "\"base_mode\": " << static_cast<unsigned>(data.base_mode) << ",\n"
                    << pad3 << "\"system_status\": " << static_cast<unsigned>(data.system_status) << ",\n"
                    << pad3 << "\"mavlink_version\": " << static_cast<unsigned>(data.mavlink_version) << '\n';
            } else if constexpr (std::is_same_v<T, GpsRawInt>) {
                out << pad3 << "\"time_usec\": " << data.time_usec << ",\n"
                    << pad3 << "\"fix_type\": " << static_cast<unsigned>(data.fix_type) << ",\n"
                    << pad3 << "\"latitude_deg_e7\": " << data.latitude_deg_e7 << ",\n"
                    << pad3 << "\"longitude_deg_e7\": " << data.longitude_deg_e7 << ",\n"
                    << pad3 << "\"altitude_mm\": " << data.altitude_mm << ",\n"
                    << pad3 << "\"eph\": " << data.eph << ",\n"
                    << pad3 << "\"epv\": " << data.epv << ",\n"
                    << pad3 << "\"velocity_cm_s\": " << data.velocity_cm_s << ",\n"
                    << pad3 << "\"course_over_ground_cdeg\": " << data.course_over_ground_cdeg << ",\n"
                    << pad3 << "\"satellites_visible\": " << static_cast<unsigned>(data.satellites_visible) << ",\n"
                    << pad3 << "\"ellipsoid_altitude_mm\": " << data.ellipsoid_altitude_mm << ",\n"
                    << pad3 << "\"horizontal_accuracy_mm\": " << data.horizontal_accuracy_mm << ",\n"
                    << pad3 << "\"vertical_accuracy_mm\": " << data.vertical_accuracy_mm << ",\n"
                    << pad3 << "\"velocity_accuracy_mm_s\": " << data.velocity_accuracy_mm_s << ",\n"
                    << pad3 << "\"heading_accuracy_cdeg\": " << data.heading_accuracy_cdeg << ",\n"
                    << pad3 << "\"yaw_cdeg\": " << data.yaw_cdeg << '\n';
            } else if constexpr (std::is_same_v<T, Attitude>) {
                out << pad3 << "\"time_boot_ms\": " << data.time_boot_ms << ",\n"
                    << pad3 << "\"roll_rad\": ";
                write_json_float(out, data.roll_rad);
                out << ",\n" << pad3 << "\"pitch_rad\": ";
                write_json_float(out, data.pitch_rad);
                out << ",\n" << pad3 << "\"yaw_rad\": ";
                write_json_float(out, data.yaw_rad);
                out << ",\n" << pad3 << "\"roll_speed_rad_s\": ";
                write_json_float(out, data.roll_speed_rad_s);
                out << ",\n" << pad3 << "\"pitch_speed_rad_s\": ";
                write_json_float(out, data.pitch_speed_rad_s);
                out << ",\n" << pad3 << "\"yaw_speed_rad_s\": ";
                write_json_float(out, data.yaw_speed_rad_s);
                out << '\n';
            } else {
                out << pad3 << "\"time_boot_ms\": " << data.time_boot_ms << ",\n"
                    << pad3 << "\"latitude_deg_e7\": " << data.latitude_deg_e7 << ",\n"
                    << pad3 << "\"longitude_deg_e7\": " << data.longitude_deg_e7 << ",\n"
                    << pad3 << "\"altitude_mm\": " << data.altitude_mm << ",\n"
                    << pad3 << "\"relative_altitude_mm\": " << data.relative_altitude_mm << ",\n"
                    << pad3 << "\"velocity_x_cm_s\": " << data.velocity_x_cm_s << ",\n"
                    << pad3 << "\"velocity_y_cm_s\": " << data.velocity_y_cm_s << ",\n"
                    << pad3 << "\"velocity_z_cm_s\": " << data.velocity_z_cm_s << ",\n"
                    << pad3 << "\"heading_cdeg\": " << data.heading_cdeg << '\n';
            }
        },
        msg.data);

    out << pad2 << "}\n" << pad << "}";
}

} // namespace

std::string format_text_report(const Report& report, const ReportRenderOptions& options) {
    std::ostringstream out;
    out << "MAVLink Telemetry Replay v" << kVersion << '\n';
    if (!options.input_label.empty()) {
        out << "Input: " << options.input_label << '\n';
    }
    out << "Mode: " << options.mode << '\n';
    out << "Bytes read: " << report.bytes_read << '\n';
    out << '\n';

    out << "Summary:\n"
        << "  CRC-valid known frames: " << report.totals.crc_valid_frames << '\n'
        << "  Decoded messages: " << report.totals.decoded_messages << '\n'
        << "  Decode errors: " << report.totals.decode_errors << '\n'
        << "  CRC errors: " << report.totals.crc_errors << '\n'
        << "  Unknown messages (CRC-unverified): " << report.totals.unknown_messages << '\n'
        << "  Unsupported incompat frames: " << report.totals.unsupported_incompat_frames << '\n'
        << "  Signature blocks skipped (unverified): " << report.totals.signature_blocks << '\n'
        << "  Sequence gaps: " << report.totals.sequence_gaps
        << " (missing messages: " << report.totals.missing_messages << ")\n"
        << "  Duplicate frames: " << report.totals.duplicate_frames << '\n'
        << "  Out-of-order frames: " << report.totals.out_of_order_frames << '\n'
        << "  Noise bytes skipped: " << report.totals.noise_bytes << '\n'
        << "  Truncated trailing frames: " << report.totals.truncated_frames
        << " (" << report.totals.truncated_bytes << " bytes)\n";

    if (!report.sources.empty()) {
        out << "\nSources:\n";
        for (const auto& [key, src] : report.sources) {
            out << "  System " << static_cast<unsigned>(key.system_id)
                << " / Component " << static_cast<unsigned>(key.component_id) << '\n'
                << "    crc_valid=" << src.crc_valid_frames
                << " decoded=" << src.decoded_messages
                << " decode_errors=" << src.decode_errors
                << " crc_errors=" << src.crc_errors
                << " unknown=" << src.unknown_messages
                << " signatures_unverified=" << src.signature_blocks << '\n'
                << "    sequence_gaps=" << src.sequence_gaps
                << " missing=" << src.missing_messages
                << " duplicates=" << src.duplicate_frames
                << " out_of_order=" << src.out_of_order_frames;
            if (src.first_sequence.has_value() && src.last_sequence.has_value()) {
                out << " seq_range=[" << static_cast<unsigned>(*src.first_sequence)
                    << ".." << static_cast<unsigned>(*src.last_sequence) << "]";
            }
            out << '\n';

            for (const auto& [msg_id, msg] : src.messages) {
                out << "      msg " << msg_id << " (" << msg.name << "):"
                    << " decoded=" << msg.decoded
                    << " decode_errors=" << msg.decode_errors
                    << " crc_errors=" << msg.crc_errors
                    << " unknown=" << msg.unknown << '\n';
            }
        }
    }

    if (options.include_messages && !report.messages.empty()) {
        out << "\nDecoded Messages:\n";
        for (const auto& msg : report.messages) {
            write_text_message_line(out, msg);
        }
    }

    if (options.include_diagnostics && !report.diagnostics.empty()) {
        out << "\nDiagnostics:\n";
        for (const auto& diag : report.diagnostics) {
            out << "  [" << diag.stream_offset << "] " << diag.kind;
            if (diag.system_id != 0 || diag.component_id != 0 || diag.message_id != 0) {
                out << " src=" << static_cast<unsigned>(diag.system_id)
                    << ":" << static_cast<unsigned>(diag.component_id)
                    << " msg=" << diag.message_id;
            }
            out << " - " << diag.detail;
            if (diag.computed_crc.has_value() && diag.received_crc.has_value()) {
                out << " (computed " << format_hex16(*diag.computed_crc)
                    << ", received " << format_hex16(*diag.received_crc) << ")";
            }
            out << '\n';
        }
    }

    return out.str();
}

std::string format_json_report(const Report& report, const ReportRenderOptions& options) {
    std::ostringstream out;
    out.imbue(std::locale::classic());
    out << "{\n"
        << "  \"tool\": \"mavlink-replay\",\n"
        << "  \"version\": " << json_escape(kVersion) << ",\n"
        << "  \"intended_use\": \"synthetic telemetry diagnostics\",\n"
        << "  \"signature_verification_implemented\": false,\n"
        << "  \"mode\": " << json_escape(options.mode) << ",\n"
        << "  \"input\": " << json_escape(options.input_label) << ",\n"
        << "  \"bytes_read\": " << report.bytes_read << ",\n"
        << "  \"totals\": {\n"
        << "    \"crc_valid_frames\": " << report.totals.crc_valid_frames << ",\n"
        << "    \"decoded_messages\": " << report.totals.decoded_messages << ",\n"
        << "    \"decode_errors\": " << report.totals.decode_errors << ",\n"
        << "    \"crc_errors\": " << report.totals.crc_errors << ",\n"
        << "    \"unknown_messages\": " << report.totals.unknown_messages << ",\n"
        << "    \"unsupported_incompat_frames\": " << report.totals.unsupported_incompat_frames << ",\n"
        << "    \"signature_blocks\": " << report.totals.signature_blocks << ",\n"
        << "    \"sequence_gaps\": " << report.totals.sequence_gaps << ",\n"
        << "    \"missing_messages\": " << report.totals.missing_messages << ",\n"
        << "    \"duplicate_frames\": " << report.totals.duplicate_frames << ",\n"
        << "    \"out_of_order_frames\": " << report.totals.out_of_order_frames << ",\n"
        << "    \"noise_bytes\": " << report.totals.noise_bytes << ",\n"
        << "    \"truncated_frames\": " << report.totals.truncated_frames << ",\n"
        << "    \"truncated_bytes\": " << report.totals.truncated_bytes << "\n"
        << "  },\n"
        << "  \"sources\": [\n";

    std::size_t src_idx = 0;
    for (const auto& [key, src] : report.sources) {
        out << "    {\n"
            << "      \"system_id\": " << static_cast<unsigned>(key.system_id) << ",\n"
            << "      \"component_id\": " << static_cast<unsigned>(key.component_id) << ",\n"
            << "      \"crc_valid_frames\": " << src.crc_valid_frames << ",\n"
            << "      \"decoded_messages\": " << src.decoded_messages << ",\n"
            << "      \"decode_errors\": " << src.decode_errors << ",\n"
            << "      \"crc_errors\": " << src.crc_errors << ",\n"
            << "      \"unknown_messages\": " << src.unknown_messages << ",\n"
            << "      \"unsupported_incompat_frames\": " << src.unsupported_incompat_frames << ",\n"
            << "      \"signature_blocks\": " << src.signature_blocks << ",\n"
            << "      \"sequence_gaps\": " << src.sequence_gaps << ",\n"
            << "      \"missing_messages\": " << src.missing_messages << ",\n"
            << "      \"duplicate_frames\": " << src.duplicate_frames << ",\n"
            << "      \"out_of_order_frames\": " << src.out_of_order_frames << ",\n"
            << "      \"first_sequence\": ";
        if (src.first_sequence.has_value()) {
            out << static_cast<unsigned>(*src.first_sequence);
        } else {
            out << "null";
        }
        out << ",\n      \"last_sequence\": ";
        if (src.last_sequence.has_value()) {
            out << static_cast<unsigned>(*src.last_sequence);
        } else {
            out << "null";
        }
        out << ",\n      \"messages\": [\n";

        std::size_t msg_idx = 0;
        for (const auto& [msg_id, msg] : src.messages) {
            out << "        {\n"
                << "          \"message_id\": " << msg_id << ",\n"
                << "          \"name\": " << json_escape(msg.name) << ",\n"
                << "          \"decoded\": " << msg.decoded << ",\n"
                << "          \"decode_errors\": " << msg.decode_errors << ",\n"
                << "          \"crc_errors\": " << msg.crc_errors << ",\n"
                << "          \"unknown\": " << msg.unknown << "\n"
                << "        }";
            if (++msg_idx < src.messages.size()) {
                out << ',';
            }
            out << '\n';
        }
        out << "      ]\n"
            << "    }";
        if (++src_idx < report.sources.size()) {
            out << ',';
        }
        out << '\n';
    }
    out << "  ]";

    if (options.include_messages) {
        out << ",\n  \"messages\": [\n";
        for (std::size_t i = 0; i < report.messages.size(); ++i) {
            write_json_message(out, report.messages[i], 4);
            if (i + 1 < report.messages.size()) {
                out << ',';
            }
            out << '\n';
        }
        out << "  ]";
    }

    if (options.include_diagnostics) {
        out << ",\n  \"diagnostics\": [\n";
        for (std::size_t i = 0; i < report.diagnostics.size(); ++i) {
            const auto& diag = report.diagnostics[i];
            out << "    {\n"
                << "      \"kind\": " << json_escape(diag.kind) << ",\n"
                << "      \"stream_offset\": " << diag.stream_offset << ",\n"
                << "      \"system_id\": " << static_cast<unsigned>(diag.system_id) << ",\n"
                << "      \"component_id\": " << static_cast<unsigned>(diag.component_id) << ",\n"
                << "      \"message_id\": " << diag.message_id << ",\n"
                << "      \"detail\": " << json_escape(diag.detail) << ",\n"
                << "      \"computed_crc\": ";
            if (diag.computed_crc.has_value()) {
                out << *diag.computed_crc;
            } else {
                out << "null";
            }
            out << ",\n      \"received_crc\": ";
            if (diag.received_crc.has_value()) {
                out << *diag.received_crc;
            } else {
                out << "null";
            }
            out << "\n    }";
            if (i + 1 < report.diagnostics.size()) {
                out << ',';
            }
            out << '\n';
        }
        out << "  ]";
    }

    out << "\n}\n";
    return out.str();
}

} // namespace mavlink_replay
