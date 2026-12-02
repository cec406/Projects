#include "mavlink_replay/mavlink_replay.hpp"
#include "mavlink_replay/report.hpp"
#include "mavlink_replay/pacing.hpp"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cerrno>
#include <cmath>
#include <limits>
#include <csignal>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <iostream>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <thread>
#include <vector>

#if defined(__unix__) || defined(__APPLE__)
#include <arpa/inet.h>
#include <cerrno>
#include <netdb.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>
#define MAVLINK_REPLAY_HAS_POSIX_UDP 1
#else
#define MAVLINK_REPLAY_HAS_POSIX_UDP 0
#endif

namespace {

using namespace mavlink_replay;

std::atomic<bool> g_stop_requested{false};

void handle_signal(int) {
    g_stop_requested.store(true, std::memory_order_relaxed);
}

void print_usage(std::ostream& out) {
    out << "MAVLink Telemetry Replay v" << kVersion << " (Synthetic UAS Diagnostics Lab)\n"
        << "\n"
        << "Usage:\n"
        << "  mavlink-replay replay <file|-> [options]\n"
        << "  mavlink-replay <file|-> [options]\n"
        << "  mavlink-replay udp-listen <host:port> [options]\n"
        << "\n"
        << "Replay Options:\n"
        << "  --format <text|json>   Output format (default: text)\n"
        << "  --chunk-size <bytes>   Read chunk size for incremental parsing (default: 4096)\n"
        << "  --messages             Include decoded telemetry records in output\n"
        << "  --no-diagnostics       Omit individual diagnostic entries\n"
        << "  --rate-hz <hz>         Sleep after each decoded message at a fixed rate\n"
        << "  --real-time            Pace replay using synthetic message timestamps (capped at 1s/step)\n"
        << "  --udp-send <host:port> Forward read chunks over UDP while replaying (optional)\n"
        << "  --strict               Exit with status 2 if integrity errors/gaps are detected\n"
        << "\n"
        << "UDP Listen Options:\n"
        << "  --format <text|json>   Output format (default: text)\n"
        << "  --messages             Include decoded telemetry records in output\n"
        << "  --no-diagnostics       Omit individual diagnostic entries\n"
        << "  --timeout-ms <ms>      Stop after idle timeout (default: 5000, 0 = wait for Ctrl-C)\n"
        << "  --max-packets <n>      Stop after receiving n datagrams (default: unlimited)\n"
        << "  --strict               Exit with status 2 if integrity errors/gaps are detected\n"
        << "\n"
        << "General:\n"
        << "  --help                 Show this help message\n"
        << "  --version              Show version\n";
}

struct HostPort {
    std::string host;
    std::string port;
};

std::optional<HostPort> parse_host_port(std::string_view spec) {
    const std::size_t colon = spec.rfind(':');
    if (colon == std::string_view::npos || colon == 0 || colon + 1 >= spec.size()) {
        return std::nullopt;
    }
    return HostPort{std::string(spec.substr(0, colon)), std::string(spec.substr(colon + 1))};
}

std::optional<std::uint64_t> parse_u64(std::string_view s) {
    if (s.empty()) {
        return std::nullopt;
    }
    char* end = nullptr;
    const std::string copy(s);
    errno = 0;
    const unsigned long long val = std::strtoull(copy.c_str(), &end, 10);
    if (s.front() == '-' || end == copy.c_str() || *end != '\0' || errno == ERANGE) {
        return std::nullopt;
    }
    return static_cast<std::uint64_t>(val);
}

std::optional<double> parse_positive_double(std::string_view s) {
    if (s.empty()) {
        return std::nullopt;
    }
    char* end = nullptr;
    const std::string copy(s);
    const double val = std::strtod(copy.c_str(), &end);
    if (end == copy.c_str() || *end != '\0' || !std::isfinite(val) || val < 0.001 || val > 1000000.0) {
        return std::nullopt;
    }
    return val;
}

std::optional<std::uint64_t> extract_timestamp_us(const TelemetryData& data) {
    return std::visit(
        [](const auto& msg) -> std::optional<std::uint64_t> {
            using T = std::decay_t<decltype(msg)>;
            if constexpr (std::is_same_v<T, GpsRawInt>) {
                return msg.time_usec;
            } else if constexpr (std::is_same_v<T, Attitude> ||
                                 std::is_same_v<T, GlobalPositionInt>) {
                return static_cast<std::uint64_t>(msg.time_boot_ms) * 1000ULL;
            } else {
                return std::nullopt;
            }
        },
        data);
}

class UdpSender {
public:
    UdpSender() = default;
    ~UdpSender() { close_socket(); }
    UdpSender(const UdpSender&) = delete;
    UdpSender& operator=(const UdpSender&) = delete;

    bool connect_target(const HostPort& target, std::string& error) {
#if !MAVLINK_REPLAY_HAS_POSIX_UDP
        (void)target;
        error = "UDP is not supported on this platform";
        return false;
#else
        struct addrinfo hints{};
        hints.ai_family = AF_UNSPEC;
        hints.ai_socktype = SOCK_DGRAM;

        struct addrinfo* result = nullptr;
        const int rc = ::getaddrinfo(target.host.c_str(), target.port.c_str(), &hints, &result);
        if (rc != 0) {
            error = std::string("getaddrinfo failed: ") + ::gai_strerror(rc);
            return false;
        }

        for (struct addrinfo* rp = result; rp != nullptr; rp = rp->ai_next) {
            const int fd = ::socket(rp->ai_family, rp->ai_socktype, rp->ai_protocol);
            if (fd < 0) {
                continue;
            }
            if (::connect(fd, rp->ai_addr, rp->ai_addrlen) == 0) {
                fd_ = fd;
                break;
            }
            ::close(fd);
        }
        ::freeaddrinfo(result);

        if (fd_ < 0) {
            error = "failed to create/connect UDP socket to " + target.host + ":" + target.port;
            return false;
        }
        return true;
#endif
    }

    bool send_bytes(std::span<const std::uint8_t> data) {
#if MAVLINK_REPLAY_HAS_POSIX_UDP
        if (fd_ >= 0 && !data.empty()) {
            return ::send(fd_, data.data(), data.size(), 0) == static_cast<ssize_t>(data.size());
        }
#else
        (void)data;
#endif
        return true;
    }

private:
    void close_socket() {
#if MAVLINK_REPLAY_HAS_POSIX_UDP
        if (fd_ >= 0) {
            ::close(fd_);
            fd_ = -1;
        }
#endif
    }

    int fd_{-1};
};

bool has_integrity_findings(const Report& report) {
    return report.totals.crc_errors > 0 ||
           report.totals.decode_errors > 0 ||
           report.totals.sequence_gaps > 0 ||
           report.totals.unsupported_incompat_frames > 0 ||
           report.totals.truncated_frames > 0;
}

bool flush_stdout() {
    std::cout.flush();
    if (std::cout) return true;
    std::cerr << "Error: failed to write to stdout\n";
    return false;
}

int emit_report(const Report& report, const std::string& format,
                const ReportRenderOptions& options, bool strict) {
    if (format == "json") {
        std::cout << format_json_report(report, options);
    } else {
        std::cout << format_text_report(report, options);
    }
    if (!flush_stdout()) return 1;
    if (strict && has_integrity_findings(report)) {
        return 2;
    }
    return 0;
}

struct CliOptions {
    std::string command;
    std::string target;
    std::string format{"text"};
    std::size_t chunk_size{4096};
    bool chunk_size_supplied{false};
    bool include_messages{false};
    bool include_diagnostics{true};
    std::optional<double> rate_hz;
    bool real_time{false};
    std::optional<HostPort> udp_send;
    std::uint64_t timeout_ms{5000};
    bool timeout_supplied{false};
    std::optional<std::uint64_t> max_packets;
    bool strict{false};
};

int run_replay(const CliOptions& opts) {
    UdpSender udp_sender;
    if (opts.udp_send.has_value()) {
        std::string err;
        if (!udp_sender.connect_target(*opts.udp_send, err)) {
            std::cerr << "Error: " << err << '\n';
            return 1;
        }
    }

    std::istream* stream = nullptr;
    std::ifstream file;
    if (opts.target == "-") {
        stream = &std::cin;
    } else {
        file.open(opts.target, std::ios::binary);
        if (!file) {
            std::cerr << "Error: cannot open capture file '" << opts.target << "'\n";
            return 1;
        }
        stream = &file;
    }

    StreamParser parser;
    Replay replay;
    std::vector<std::uint8_t> buffer(opts.chunk_size);
    std::optional<std::uint64_t> prev_timestamp_us;

    const auto rate_interval = opts.rate_hz.has_value()
        ? std::chrono::duration_cast<std::chrono::steady_clock::duration>(
              std::chrono::duration<double>(1.0 / *opts.rate_hz))
        : std::chrono::steady_clock::duration::zero();

    while (stream->good()) {
        stream->read(reinterpret_cast<char*>(buffer.data()),
                     static_cast<std::streamsize>(buffer.size()));
        const std::streamsize got = stream->gcount();
        if (got <= 0) {
            break;
        }

        const std::span<const std::uint8_t> chunk(buffer.data(), static_cast<std::size_t>(got));
        if (opts.udp_send.has_value()) {
            if (!udp_sender.send_bytes(chunk)) {
                std::cerr << "Error: UDP send failed: " << std::strerror(errno) << '\n';
                return 1;
            }
        }

        const auto events = parser.feed(chunk);
        for (const auto& ev : events) {
            replay.consume(ev);

            if (opts.real_time) {
                if (const auto* msg = std::get_if<Message>(&ev)) {
                    if (const auto ts = extract_timestamp_us(msg->data)) {
                        const auto delta_us = replay_delay_us(prev_timestamp_us, *ts);
                        if (delta_us != 0) {
                            std::this_thread::sleep_for(std::chrono::microseconds(delta_us));
                        }
                    }
                }
            } else if (opts.rate_hz.has_value() && std::holds_alternative<Message>(ev)) {
                std::this_thread::sleep_for(rate_interval);
            }
        }
    }

    if (stream->bad()) {
        std::cerr << "Error: I/O error while reading '" << opts.target << "'\n";
        return 1;
    }

    replay.consume(parser.finish());
    const Report report = replay.report(parser.bytes_read());

    ReportRenderOptions render_opts;
    render_opts.include_messages = opts.include_messages;
    render_opts.include_diagnostics = opts.include_diagnostics;
    render_opts.input_label = opts.target == "-" ? "<stdin>" : opts.target;
    render_opts.mode = opts.real_time ? "replay-realtime"
                     : (opts.rate_hz.has_value() ? "replay-paced" : "replay");

    return emit_report(report, opts.format, render_opts, opts.strict);
}

int run_udp_listen(const CliOptions& opts) {
#if !MAVLINK_REPLAY_HAS_POSIX_UDP
    (void)opts;
    std::cerr << "Error: UDP listen is only supported on POSIX platforms\n";
    return 1;
#else
    const auto hp = parse_host_port(opts.target);
    if (!hp.has_value()) {
        std::cerr << "Error: expected <host:port> for udp-listen, got '" << opts.target << "'\n";
        return 1;
    }

    struct addrinfo hints{};
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_DGRAM;
    hints.ai_flags = AI_PASSIVE;

    struct addrinfo* result = nullptr;
    const int rc = ::getaddrinfo(hp->host.c_str(), hp->port.c_str(), &hints, &result);
    if (rc != 0) {
        std::cerr << "Error: getaddrinfo failed: " << ::gai_strerror(rc) << '\n';
        return 1;
    }

    int fd = -1;
    for (struct addrinfo* rp = result; rp != nullptr; rp = rp->ai_next) {
        fd = ::socket(rp->ai_family, rp->ai_socktype, rp->ai_protocol);
        if (fd < 0) {
            continue;
        }
        const int reuse = 1;
        (void)::setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, sizeof(reuse));
        if (::bind(fd, rp->ai_addr, rp->ai_addrlen) == 0) {
            break;
        }
        ::close(fd);
        fd = -1;
    }
    ::freeaddrinfo(result);

    if (fd < 0) {
        std::cerr << "Error: could not bind UDP socket to " << opts.target << '\n';
        return 1;
    }

    std::signal(SIGINT, handle_signal);
    std::signal(SIGTERM, handle_signal);

    StreamParser parser;
    Replay replay;
    std::vector<std::uint8_t> datagram(65536);
    std::uint64_t packets = 0;

    while (!g_stop_requested.load(std::memory_order_relaxed)) {
        if (opts.max_packets.has_value() && packets >= *opts.max_packets) {
            break;
        }

        struct pollfd pfd{};
        pfd.fd = fd;
        pfd.events = POLLIN;
        const int poll_timeout = opts.timeout_ms == 0
            ? -1
            : static_cast<int>(std::min<std::uint64_t>(opts.timeout_ms, 2147483647ULL));

        const int ready = ::poll(&pfd, 1, poll_timeout);
        if (ready < 0) {
            if (errno == EINTR) {
                continue;
            }
            std::cerr << "Error: poll failed: " << std::strerror(errno) << '\n';
            ::close(fd);
            return 1;
        }
        if (ready == 0) {
            break;
        }

        const ssize_t got = ::recvfrom(fd, datagram.data(), datagram.size(), 0, nullptr, nullptr);
        if (got < 0) {
            if (errno == EINTR) {
                continue;
            }
            std::cerr << "Error: recvfrom failed: " << std::strerror(errno) << '\n';
            ::close(fd);
            return 1;
        }

        ++packets;
        replay.consume(parser.feed(
            std::span<const std::uint8_t>(datagram.data(), static_cast<std::size_t>(got))));
    }

    ::close(fd);
    replay.consume(parser.finish());
    const Report report = replay.report(parser.bytes_read());

    ReportRenderOptions render_opts;
    render_opts.include_messages = opts.include_messages;
    render_opts.include_diagnostics = opts.include_diagnostics;
    render_opts.input_label = "udp://" + opts.target + " (" + std::to_string(packets) + " datagram(s))";
    render_opts.mode = "udp-listen";

    return emit_report(report, opts.format, render_opts, opts.strict);
#endif
}

} // namespace

int main(int argc, char** argv) {
    if (argc < 2) {
        print_usage(std::cerr);
        return 1;
    }

    CliOptions opts;
    std::vector<std::string_view> positional;

    for (int i = 1; i < argc; ++i) {
        const std::string_view arg(argv[i]);
        if (arg == "--help" || arg == "-h") {
            print_usage(std::cout);
            return flush_stdout() ? 0 : 1;
        }
        if (arg == "--version" || arg == "-v") {
            std::cout << "mavlink-replay " << kVersion << '\n';
            return flush_stdout() ? 0 : 1;
        }
        if (arg == "--messages") {
            opts.include_messages = true;
            continue;
        }
        if (arg == "--no-diagnostics") {
            opts.include_diagnostics = false;
            continue;
        }
        if (arg == "--real-time") {
            opts.real_time = true;
            continue;
        }
        if (arg == "--strict") {
            opts.strict = true;
            continue;
        }

        auto need_value = [&](std::string_view flag) -> std::optional<std::string_view> {
            if (i + 1 >= argc) {
                std::cerr << "Error: missing value for " << flag << '\n';
                return std::nullopt;
            }
            return std::string_view(argv[++i]);
        };

        if (arg == "--format") {
            const auto val = need_value(arg);
            if (!val) return 1;
            if (*val != "text" && *val != "json") {
                std::cerr << "Error: --format must be 'text' or 'json'\n";
                return 1;
            }
            opts.format = std::string(*val);
        } else if (arg == "--chunk-size") {
            const auto val = need_value(arg);
            if (!val) return 1;
            const auto parsed = parse_u64(*val);
            if (!parsed || *parsed == 0 || *parsed > 16 * 1024 * 1024) {
                std::cerr << "Error: --chunk-size must be between 1 and 16777216\n";
                return 1;
            }
            opts.chunk_size = static_cast<std::size_t>(*parsed);
            opts.chunk_size_supplied = true;
        } else if (arg == "--rate-hz") {
            const auto val = need_value(arg);
            if (!val) return 1;
            const auto parsed = parse_positive_double(*val);
            if (!parsed) {
                std::cerr << "Error: --rate-hz must be between 0.001 and 1000000\n";
                return 1;
            }
            opts.rate_hz = *parsed;
        } else if (arg == "--udp-send") {
            const auto val = need_value(arg);
            if (!val) return 1;
            const auto parsed = parse_host_port(*val);
            if (!parsed) {
                std::cerr << "Error: --udp-send must be <host:port>\n";
                return 1;
            }
            opts.udp_send = parsed;
        } else if (arg == "--timeout-ms") {
            const auto val = need_value(arg);
            if (!val) return 1;
            const auto parsed = parse_u64(*val);
            if (!parsed) {
                std::cerr << "Error: --timeout-ms must be an integer >= 0\n";
                return 1;
            }
            opts.timeout_ms = *parsed;
            opts.timeout_supplied = true;
        } else if (arg == "--max-packets") {
            const auto val = need_value(arg);
            if (!val) return 1;
            const auto parsed = parse_u64(*val);
            if (!parsed || *parsed == 0) {
                std::cerr << "Error: --max-packets must be >= 1\n";
                return 1;
            }
            opts.max_packets = *parsed;
        } else if (!arg.empty() && arg[0] == '-' && arg.size() > 1) {
            std::cerr << "Error: unknown option '" << arg << "'\n";
            return 1;
        } else {
            positional.push_back(arg);
        }
    }

    if (positional.empty()) {
        print_usage(std::cerr);
        return 1;
    }

    if (positional[0] == "replay" || positional[0] == "udp-listen") {
        if (positional.size() != 2) {
            std::cerr << "Error: command '" << positional[0] << "' requires a single target argument\n";
            return 1;
        }
        opts.command = std::string(positional[0]);
        opts.target = std::string(positional[1]);
    } else if (positional.size() == 1) {
        opts.command = "replay";
        opts.target = std::string(positional[0]);
    } else {
        std::cerr << "Error: unexpected positional arguments\n";
        return 1;
    }

    if (opts.command == "udp-listen" &&
        (opts.udp_send || opts.real_time || opts.rate_hz || opts.chunk_size_supplied)) {
        std::cerr << "Error: --udp-send, --real-time, --rate-hz and --chunk-size are replay-only\n";
        return 1;
    }
    if (opts.command == "replay" && (opts.timeout_supplied || opts.max_packets)) {
        std::cerr << "Error: --timeout-ms and --max-packets are udp-listen-only\n";
        return 1;
    }
    if (opts.real_time && opts.rate_hz.has_value()) {
        std::cerr << "Error: --real-time and --rate-hz are mutually exclusive\n";
        return 1;
    }
    if (opts.udp_send.has_value() && opts.chunk_size > 60000) {
        std::cerr << "Error: UDP forwarding requires --chunk-size <= 60000\n";
        return 1;
    }
    if (opts.command == "udp-listen") {
        return run_udp_listen(opts);
    }
    return run_replay(opts);
}
