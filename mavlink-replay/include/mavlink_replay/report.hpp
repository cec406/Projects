#pragma once

#include "mavlink_replay/mavlink_replay.hpp"

#include <string>

namespace mavlink_replay {

struct ReportRenderOptions {
    bool include_messages{false};
    bool include_diagnostics{true};
    std::string input_label;
    std::string mode{"batch"};
};

[[nodiscard]] std::string format_text_report(const Report& report,
                                             const ReportRenderOptions& options = {});

[[nodiscard]] std::string format_json_report(const Report& report,
                                             const ReportRenderOptions& options = {});

} // namespace mavlink_replay
