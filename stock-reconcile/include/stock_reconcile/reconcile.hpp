#ifndef STOCK_RECONCILE_RECONCILE_HPP
#define STOCK_RECONCILE_RECONCILE_HPP

#include <cstddef>
#include <cstdint>
#include <string>
#include <string_view>
#include <vector>

namespace stock {

enum class Severity { warning, error };

struct Diagnostic {
    Severity severity{Severity::error};
    std::string code;
    std::string message;
    std::string source;
    std::size_t line{0};
    std::string event_id;
    std::string sku;
    std::string location;
};

struct Balance {
    std::string sku;
    std::string location;
    std::int64_t quantity{0};
    std::int64_t reorder_level{0};
    bool low_stock{false};
};

struct Summary {
    std::size_t opening_rows{0};
    std::size_t locations{0};
    std::size_t movement_rows{0};
    std::size_t applied_movements{0};
    std::size_t replayed_movements{0};
    std::size_t errors{0};
    std::size_t warnings{0};
    std::size_t low_stock{0};
};

struct Report {
    bool strict{false};
    bool has_errors{false};
    Summary summary;
    std::vector<Diagnostic> diagnostics;
    std::vector<Balance> balances;
};

struct Options {
    // Strict mode is all-or-nothing: any error suppresses all balances.
    // Warnings, including low-stock notices and identical replays, do not block.
    bool strict{false};
};

Report reconcile(std::string_view opening_csv,
                 std::string_view movements_csv,
                 Options options = {});

std::string to_json(const Report& report);
std::string to_text(const Report& report);

} // namespace stock

#endif
