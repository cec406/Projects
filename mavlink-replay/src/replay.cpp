#include "mavlink_replay/mavlink_replay.hpp"

#include <sstream>

namespace mavlink_replay {

namespace {

template <class... Ts>
struct Overloaded : Ts... {
    using Ts::operator()...;
};

} // namespace

SourceStatistics& Replay::source(SourceKey key) {
    return sources_[key];
}

MessageStatistics& Replay::message(SourceKey key, std::uint32_t message_id) {
    auto& src = source(key);
    auto [it, inserted] = src.messages.try_emplace(message_id);
    if (inserted) {
        it->second.message_id = message_id;
        it->second.name = std::string(message_name(message_id));
    }
    return it->second;
}

void Replay::observe_signature(const FrameInfo& frame) {
    if (!frame.signature_present) {
        return;
    }
    const SourceKey key{frame.system_id, frame.component_id};
    auto& src = source(key);
    if (src.signature_blocks == 0) {
        diagnostics_.push_back(Diagnostic{
            "signature_unverified",
            frame.stream_offset,
            frame.system_id,
            frame.component_id,
            frame.message_id,
            "MAVLink 2 signature block skipped structurally; cryptographic authentication is not implemented",
            std::nullopt,
            std::nullopt,
        });
    }
    ++src.signature_blocks;
    ++totals_.signature_blocks;
}

void Replay::observe_valid_frame(const FrameInfo& frame, bool decoded,
                                 const std::string& decode_reason) {
    const SourceKey key{frame.system_id, frame.component_id};
    auto& src = source(key);
    auto& msg = message(key, frame.message_id);

    ++src.crc_valid_frames;
    ++totals_.crc_valid_frames;

    if (decoded) {
        ++src.decoded_messages;
        ++totals_.decoded_messages;
        ++msg.decoded;
    } else {
        ++src.decode_errors;
        ++totals_.decode_errors;
        ++msg.decode_errors;
        diagnostics_.push_back(Diagnostic{
            "decode_error",
            frame.stream_offset,
            frame.system_id,
            frame.component_id,
            frame.message_id,
            decode_reason,
            std::nullopt,
            std::nullopt,
        });
    }

    observe_signature(frame);

    auto& seq_state = sequences_[key];
    if (!seq_state.initialized) {
        seq_state.initialized = true;
        seq_state.last = frame.sequence;
        src.first_sequence = frame.sequence;
        src.last_sequence = frame.sequence;
        return;
    }

    const std::uint8_t delta = static_cast<std::uint8_t>(frame.sequence - seq_state.last);
    if (delta == 1) {
        seq_state.last = frame.sequence;
        src.last_sequence = frame.sequence;
        return;
    }

    if (delta == 0) {
        ++src.duplicate_frames;
        ++totals_.duplicate_frames;
        diagnostics_.push_back(Diagnostic{
            "duplicate_sequence",
            frame.stream_offset,
            frame.system_id,
            frame.component_id,
            frame.message_id,
            "repeated sequence " + std::to_string(frame.sequence),
            std::nullopt,
            std::nullopt,
        });
        return;
    }

    if (delta < 128) {
        const std::uint64_t missing = static_cast<std::uint64_t>(delta - 1);
        const std::uint8_t expected = static_cast<std::uint8_t>(seq_state.last + 1);
        ++src.sequence_gaps;
        ++totals_.sequence_gaps;
        src.missing_messages += missing;
        totals_.missing_messages += missing;
        seq_state.last = frame.sequence;
        src.last_sequence = frame.sequence;

        std::ostringstream detail;
        detail << "expected sequence " << static_cast<unsigned>(expected)
               << ", got " << static_cast<unsigned>(frame.sequence)
               << " (missing " << missing << ")";
        diagnostics_.push_back(Diagnostic{
            "sequence_gap",
            frame.stream_offset,
            frame.system_id,
            frame.component_id,
            frame.message_id,
            detail.str(),
            std::nullopt,
            std::nullopt,
        });
        return;
    }

    ++src.out_of_order_frames;
    ++totals_.out_of_order_frames;
    std::ostringstream detail;
    detail << "out-of-order sequence " << static_cast<unsigned>(frame.sequence)
           << " after " << static_cast<unsigned>(seq_state.last);
    diagnostics_.push_back(Diagnostic{
        "out_of_order_sequence",
        frame.stream_offset,
        frame.system_id,
        frame.component_id,
        frame.message_id,
        detail.str(),
        std::nullopt,
        std::nullopt,
    });
}

void Replay::consume(const Event& event) {
    if (!std::holds_alternative<Noise>(event)) {
        active_noise_.reset();
    }

    std::visit(
        Overloaded{
            [&](const Message& ev) {
                observe_valid_frame(ev.frame, true);
                messages_.push_back(ev);
            },
            [&](const DecodeError& ev) {
                observe_valid_frame(ev.frame, false, ev.reason);
            },
            [&](const UnknownMessage& ev) {
                const SourceKey key{ev.frame.system_id, ev.frame.component_id};
                auto& src = source(key);
                auto& msg = message(key, ev.frame.message_id);
                ++src.unknown_messages;
                ++totals_.unknown_messages;
                ++msg.unknown;
                observe_signature(ev.frame);
                unknown_messages_.push_back(ev);
                diagnostics_.push_back(Diagnostic{
                    "unknown_message",
                    ev.frame.stream_offset,
                    ev.frame.system_id,
                    ev.frame.component_id,
                    ev.frame.message_id,
                    "structurally framed unknown message ID; CRC not verified without dialect CRC_EXTRA",
                    std::nullopt,
                    std::nullopt,
                });
            },
            [&](const CrcError& ev) {
                const SourceKey key{ev.frame.system_id, ev.frame.component_id};
                auto& src = source(key);
                auto& msg = message(key, ev.frame.message_id);
                ++src.crc_errors;
                ++totals_.crc_errors;
                ++msg.crc_errors;

                std::ostringstream detail;
                detail << "CRC mismatch on " << message_name(ev.frame.message_id)
                       << " (" << ev.frame.message_id << ")";
                diagnostics_.push_back(Diagnostic{
                    "crc_error",
                    ev.frame.stream_offset,
                    ev.frame.system_id,
                    ev.frame.component_id,
                    ev.frame.message_id,
                    detail.str(),
                    ev.computed,
                    ev.received,
                });
            },
            [&](const UnsupportedIncompat& ev) {
                const SourceKey key{ev.frame.system_id, ev.frame.component_id};
                auto& src = source(key);
                ++src.unsupported_incompat_frames;
                ++totals_.unsupported_incompat_frames;
                std::ostringstream detail;
                detail << "unsupported incompatibility flags 0x"
                       << std::hex << static_cast<unsigned>(ev.unsupported_flags);
                diagnostics_.push_back(Diagnostic{
                    "unsupported_incompat",
                    ev.frame.stream_offset,
                    ev.frame.system_id,
                    ev.frame.component_id,
                    ev.frame.message_id,
                    detail.str(),
                    std::nullopt,
                    std::nullopt,
                });
            },
            [&](const Noise& ev) {
                totals_.noise_bytes += ev.count;
                if (active_noise_.has_value() &&
                    active_noise_->first + active_noise_->second == ev.stream_offset &&
                    !diagnostics_.empty() &&
                    diagnostics_.back().kind == "noise_bytes") {
                    active_noise_->second += ev.count;
                    diagnostics_.back().detail =
                        "skipped " + std::to_string(active_noise_->second) +
                        " non-frame byte(s) while synchronizing";
                } else {
                    active_noise_ = std::make_pair(ev.stream_offset, ev.count);
                    diagnostics_.push_back(Diagnostic{
                        "noise_bytes",
                        ev.stream_offset,
                        0,
                        0,
                        0,
                        "skipped " + std::to_string(ev.count) +
                            " non-frame byte(s) while synchronizing",
                        std::nullopt,
                        std::nullopt,
                    });
                }
            },
            [&](const TruncatedFrame& ev) {
                ++totals_.truncated_frames;
                totals_.truncated_bytes += ev.buffered_bytes;
                std::ostringstream detail;
                detail << "truncated trailing frame at EOF (" << ev.buffered_bytes << " byte(s)";
                if (ev.expected_bytes > 0) {
                    detail << ", expected " << ev.expected_bytes;
                }
                detail << ")";
                diagnostics_.push_back(Diagnostic{
                    "truncated_frame",
                    ev.stream_offset,
                    0,
                    0,
                    0,
                    detail.str(),
                    std::nullopt,
                    std::nullopt,
                });
            },
        },
        event);
}

void Replay::consume(const std::vector<Event>& events) {
    for (const auto& ev : events) {
        consume(ev);
    }
}

Report Replay::report(std::uint64_t bytes_read) const {
    Report out{};
    out.bytes_read = bytes_read;
    out.totals = totals_;
    out.sources = sources_;
    out.messages = messages_;
    out.unknown_messages = unknown_messages_;
    out.diagnostics = diagnostics_;
    return out;
}

} // namespace mavlink_replay
