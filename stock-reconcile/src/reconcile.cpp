#include "stock_reconcile/reconcile.hpp"

#include "stock_reconcile/csv.hpp"

#include <algorithm>
#include <charconv>
#include <limits>
#include <map>
#include <optional>
#include <set>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

namespace stock {
namespace {

using Quantity = std::int64_t;

struct Key {
    std::string sku;
    std::string location;

    auto operator<=>(const Key&) const = default;
};

struct Movement {
    std::size_t line{0};
    std::string event_id;
    std::string sku;
    std::string location;
    Quantity quantity{0};
    std::optional<std::string> timestamp;

    bool operator==(const Movement& other) const {
        return event_id == other.event_id && sku == other.sku &&
               location == other.location && quantity == other.quantity &&
               timestamp == other.timestamp;
    }
};

const std::vector<std::string> opening_header{
    "sku", "location", "quantity", "reorder_level"};
const std::vector<std::string> movement_header{
    "event_id", "sku", "location", "quantity"};
const std::vector<std::string> timed_movement_header{
    "event_id", "sku", "location", "quantity", "timestamp"};

void add(Report& report,
         Severity severity,
         std::string code,
         std::string message,
         std::string source,
         std::size_t line = 0,
         std::string event_id = {},
         std::string sku = {},
         std::string location = {}) {
    report.diagnostics.push_back(Diagnostic{severity,
                                            std::move(code),
                                            std::move(message),
                                            std::move(source),
                                            line,
                                            std::move(event_id),
                                            std::move(sku),
                                            std::move(location)});
}

bool parse_integer(std::string_view text, Quantity& value) {
    if (text.empty()) {
        return false;
    }
    if (text.front() == '+') {
        text.remove_prefix(1);
        if (text.empty() || text.front() == '-' || text.front() == '+') {
            return false;
        }
    }
    const char* first = text.data();
    const char* last = first + text.size();
    const auto result = std::from_chars(first, last, value, 10);
    return result.ec == std::errc{} && result.ptr == last;
}

bool ascii_alphanumeric(char value) {
    return (value >= 'A' && value <= 'Z') || (value >= 'a' && value <= 'z') ||
           (value >= '0' && value <= '9');
}

bool is_token(std::string_view text, std::size_t maximum_size) {
    if (text.empty() || text.size() > maximum_size || !ascii_alphanumeric(text.front())) {
        return false;
    }
    return std::all_of(text.begin(), text.end(), [](char value) {
        return ascii_alphanumeric(value) || value == '_' || value == '-' || value == '.';
    });
}

bool digits(std::string_view text, std::size_t position, std::size_t count, int& value) {
    if (position + count > text.size()) {
        return false;
    }
    value = 0;
    for (std::size_t offset = 0; offset < count; ++offset) {
        const char character = text[position + offset];
        if (character < '0' || character > '9') {
            return false;
        }
        value = value * 10 + (character - '0');
    }
    return true;
}

bool is_leap_year(int year) {
    return year % 4 == 0 && (year % 100 != 0 || year % 400 == 0);
}

bool valid_iso_timestamp(std::string_view text) {
    // YYYY-MM-DDTHH:MM:SS, with optional fractional seconds and Z or ±HH:MM.
    if (text.size() < 20 || text[4] != '-' || text[7] != '-' || text[10] != 'T' ||
        text[13] != ':' || text[16] != ':') {
        return false;
    }

    int year = 0;
    int month = 0;
    int day = 0;
    int hour = 0;
    int minute = 0;
    int second = 0;
    if (!digits(text, 0, 4, year) || !digits(text, 5, 2, month) ||
        !digits(text, 8, 2, day) || !digits(text, 11, 2, hour) ||
        !digits(text, 14, 2, minute) || !digits(text, 17, 2, second)) {
        return false;
    }
    if (month < 1 || month > 12 || hour > 23 || minute > 59 || second > 59) {
        return false;
    }
    constexpr int month_days[]{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31};
    int maximum_day = month_days[static_cast<std::size_t>(month - 1)];
    if (month == 2 && is_leap_year(year)) {
        maximum_day = 29;
    }
    if (day < 1 || day > maximum_day) {
        return false;
    }

    std::size_t position = 19;
    if (position < text.size() && text[position] == '.') {
        ++position;
        const std::size_t first_fraction = position;
        while (position < text.size() && text[position] >= '0' && text[position] <= '9') {
            ++position;
        }
        if (position == first_fraction) {
            return false;
        }
    }
    if (position == text.size() - 1 && text[position] == 'Z') {
        return true;
    }
    if (position + 6 != text.size() ||
        (text[position] != '+' && text[position] != '-') || text[position + 3] != ':') {
        return false;
    }
    int zone_hour = 0;
    int zone_minute = 0;
    if (!digits(text, position + 1, 2, zone_hour) ||
        !digits(text, position + 4, 2, zone_minute)) {
        return false;
    }
    return zone_minute <= 59 && (zone_hour < 14 || (zone_hour == 14 && zone_minute == 0));
}

std::string header_names(const std::vector<std::string>& header) {
    std::string result;
    for (const auto& name : header) {
        if (!result.empty()) {
            result += ',';
        }
        result += name;
    }
    return result;
}

std::optional<csv::Document> checked_document(Report& report,
                                              std::string_view input,
                                              std::string source) {
    csv::Result parsed = csv::parse(input);
    if (parsed.error) {
        add(report,
            Severity::error,
            "malformed_csv",
            parsed.error->message,
            std::move(source),
            parsed.error->line);
        return std::nullopt;
    }
    return std::move(parsed.document);
}

void validate_opening(Report& report,
                      const csv::Document& document,
                      std::map<Key, Quantity>& balances,
                      std::map<Key, Quantity>& reorder_levels) {
    if (document.header != opening_header) {
        add(report,
            Severity::error,
            "invalid_header",
            "opening header must be exactly: " + header_names(opening_header),
            "opening");
        return;
    }

    for (const auto& row : document.rows) {
        if (row.fields.size() != opening_header.size()) {
            add(report,
                Severity::error,
                "malformed_row",
                "opening row must contain exactly 4 fields",
                "opening",
                row.line);
            continue;
        }

        const auto& sku = row.fields[0];
        const auto& location = row.fields[1];
        const auto& quantity_text = row.fields[2];
        const auto& reorder_text = row.fields[3];
        bool valid = true;
        for (const auto& field : row.fields) {
            if (field.empty()) {
                add(report,
                    Severity::error,
                    "required_field",
                    "all opening fields are required",
                    "opening",
                    row.line,
                    {},
                    sku,
                    location);
                valid = false;
                break;
            }
        }
        if (!is_token(sku, 64)) {
            add(report,
                Severity::error,
                "invalid_sku",
                "SKU must be 1-64 ASCII letters, digits, '.', '_' or '-' and start alphanumeric",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        }
        if (!is_token(location, 64)) {
            add(report,
                Severity::error,
                "invalid_location",
                "location must be 1-64 ASCII letters, digits, '.', '_' or '-' and start alphanumeric",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        }
        Quantity quantity = 0;
        if (!parse_integer(quantity_text, quantity)) {
            add(report,
                Severity::error,
                "invalid_quantity",
                "opening quantity must be a signed 64-bit integer",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        } else if (quantity < 0) {
            add(report,
                Severity::error,
                "negative_opening",
                "opening quantity cannot be negative",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        }
        Quantity reorder_level = 0;
        if (!parse_integer(reorder_text, reorder_level)) {
            add(report,
                Severity::error,
                "invalid_reorder_level",
                "reorder level must be a signed 64-bit integer",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        } else if (reorder_level < 0) {
            add(report,
                Severity::error,
                "invalid_reorder_level",
                "reorder level cannot be negative",
                "opening",
                row.line,
                {},
                sku,
                location);
            valid = false;
        }
        if (!valid) {
            continue;
        }

        Key key{sku, location};
        if (balances.contains(key)) {
            add(report,
                Severity::error,
                "duplicate_opening",
                "duplicate opening balance; the first valid row is retained",
                "opening",
                row.line,
                {},
                sku,
                location);
            continue;
        }
        balances.emplace(key, quantity);
        reorder_levels.emplace(std::move(key), reorder_level);
    }
}

std::vector<Movement> validate_movements(Report& report, const csv::Document& document) {
    const bool timed = document.header == timed_movement_header;
    if (document.header != movement_header && !timed) {
        add(report,
            Severity::error,
            "invalid_header",
            "movements header must be exactly: " + header_names(movement_header) +
                " (with an optional final timestamp column)",
            "movements");
        return {};
    }

    std::vector<Movement> movements;
    for (const auto& row : document.rows) {
        const std::size_t expected_fields = timed ? 5U : 4U;
        if (row.fields.size() != expected_fields) {
            add(report,
                Severity::error,
                "malformed_row",
                "movement row has the wrong number of fields",
                "movements",
                row.line);
            continue;
        }
        const auto& event_id = row.fields[0];
        const auto& sku = row.fields[1];
        const auto& location = row.fields[2];
        const auto& quantity_text = row.fields[3];
        bool valid = true;
        for (std::size_t index = 0; index < 4; ++index) {
            if (row.fields[index].empty()) {
                add(report,
                    Severity::error,
                    "required_field",
                    "event_id, sku, location and quantity are required",
                    "movements",
                    row.line,
                    event_id,
                    sku,
                    location);
                valid = false;
                break;
            }
        }
        if (!is_token(event_id, 128)) {
            add(report,
                Severity::error,
                "invalid_event_id",
                "event ID must be 1-128 ASCII letters, digits, '.', '_' or '-' and start alphanumeric",
                "movements",
                row.line,
                event_id,
                sku,
                location);
            valid = false;
        }
        if (!is_token(sku, 64)) {
            add(report,
                Severity::error,
                "invalid_sku",
                "SKU must be 1-64 ASCII letters, digits, '.', '_' or '-' and start alphanumeric",
                "movements",
                row.line,
                event_id,
                sku,
                location);
            valid = false;
        }
        if (!is_token(location, 64)) {
            add(report,
                Severity::error,
                "invalid_location",
                "location must be 1-64 ASCII letters, digits, '.', '_' or '-' and start alphanumeric",
                "movements",
                row.line,
                event_id,
                sku,
                location);
            valid = false;
        }
        Quantity quantity = 0;
        if (!parse_integer(quantity_text, quantity)) {
            add(report,
                Severity::error,
                "invalid_quantity",
                "movement quantity must be a signed 64-bit integer",
                "movements",
                row.line,
                event_id,
                sku,
                location);
            valid = false;
        } else if (quantity == 0) {
            add(report,
                Severity::error,
                "zero_movement",
                "movement quantity cannot be zero",
                "movements",
                row.line,
                event_id,
                sku,
                location);
            valid = false;
        }
        std::optional<std::string> timestamp;
        if (timed && !row.fields[4].empty()) {
            if (!valid_iso_timestamp(row.fields[4])) {
                add(report,
                    Severity::error,
                    "invalid_timestamp",
                    "timestamp must be ISO 8601: YYYY-MM-DDTHH:MM:SS with optional fraction and Z or numeric offset",
                    "movements",
                    row.line,
                    event_id,
                    sku,
                    location);
                valid = false;
            } else {
                timestamp = row.fields[4];
            }
        }
        if (valid) {
            movements.push_back(
                Movement{row.line, event_id, sku, location, quantity, std::move(timestamp)});
        }
    }
    return movements;
}

void apply_movements(Report& report,
                     const std::vector<Movement>& movements,
                     std::map<Key, Quantity>& balances) {
    std::set<std::string> known_skus;
    for (const auto& [key, quantity] : balances) {
        (void)quantity;
        known_skus.insert(key.sku);
    }

    std::map<std::string, Movement> seen_events;
    for (const auto& movement : movements) {
        const auto seen = seen_events.find(movement.event_id);
        if (seen != seen_events.end()) {
            if (seen->second == movement) {
                ++report.summary.replayed_movements;
                add(report,
                    Severity::warning,
                    "identical_replay",
                    "identical event ID replay ignored",
                    "movements",
                    movement.line,
                    movement.event_id,
                    movement.sku,
                    movement.location);
            } else {
                add(report,
                    Severity::error,
                    "conflicting_duplicate",
                    "event ID was already used for a different movement; this row is ignored",
                    "movements",
                    movement.line,
                    movement.event_id,
                    movement.sku,
                    movement.location);
            }
            continue;
        }
        seen_events.emplace(movement.event_id, movement);

        Key key{movement.sku, movement.location};
        auto balance = balances.find(key);
        if (balance == balances.end()) {
            const bool unknown_sku = !known_skus.contains(movement.sku);
            add(report,
                Severity::error,
                unknown_sku ? "unknown_sku" : "unknown_location",
                unknown_sku ? "movement references a SKU with no opening balance"
                            : "movement references a SKU at a location with no opening balance",
                "movements",
                movement.line,
                movement.event_id,
                movement.sku,
                movement.location);
            continue;
        }

        const Quantity current = balance->second;
        const Quantity delta = movement.quantity;
        if (delta > 0 && current > std::numeric_limits<Quantity>::max() - delta) {
            add(report,
                Severity::error,
                "quantity_overflow",
                "movement would exceed the signed 64-bit quantity limit; balance is unchanged",
                "movements",
                movement.line,
                movement.event_id,
                movement.sku,
                movement.location);
            continue;
        }
        if (delta < 0 && current < std::numeric_limits<Quantity>::min() - delta) {
            add(report,
                Severity::error,
                "quantity_underflow",
                "movement would exceed the signed 64-bit quantity limit; balance is unchanged",
                "movements",
                movement.line,
                movement.event_id,
                movement.sku,
                movement.location);
            continue;
        }

        balance->second = current + delta;
        ++report.summary.applied_movements;
        if (balance->second < 0) {
            add(report,
                Severity::error,
                "negative_balance",
                "movement results in a negative on-hand balance of " +
                    std::to_string(balance->second),
                "movements",
                movement.line,
                movement.event_id,
                movement.sku,
                movement.location);
        }
    }
}

int source_rank(std::string_view source) {
    if (source == "opening") {
        return 0;
    }
    if (source == "movements") {
        return 1;
    }
    return 2;
}

void sort_diagnostics(Report& report) {
    std::stable_sort(report.diagnostics.begin(),
                     report.diagnostics.end(),
                     [](const Diagnostic& left, const Diagnostic& right) {
                         const int left_rank = source_rank(left.source);
                         const int right_rank = source_rank(right.source);
                         if (left_rank != right_rank) {
                             return left_rank < right_rank;
                         }
                         return std::tie(left.line,
                                         left.code,
                                         left.event_id,
                                         left.sku,
                                         left.location,
                                         left.message) <
                                std::tie(right.line,
                                         right.code,
                                         right.event_id,
                                         right.sku,
                                         right.location,
                                         right.message);
                     });
}

} // namespace

Report reconcile(std::string_view opening_csv, std::string_view movements_csv, Options options) {
    Report report;
    report.strict = options.strict;

    auto opening = checked_document(report, opening_csv, "opening");
    auto movements = checked_document(report, movements_csv, "movements");

    std::map<Key, Quantity> balances;
    std::map<Key, Quantity> reorder_levels;
    if (opening) {
        report.summary.opening_rows = opening->rows.size();
        validate_opening(report, *opening, balances, reorder_levels);
    }

    std::vector<Movement> valid_movements;
    if (movements) {
        report.summary.movement_rows = movements->rows.size();
        valid_movements = validate_movements(report, *movements);
    }
    apply_movements(report, valid_movements, balances);

    report.summary.locations = balances.size();
    report.summary.errors = static_cast<std::size_t>(std::count_if(
        report.diagnostics.begin(), report.diagnostics.end(), [](const Diagnostic& diagnostic) {
            return diagnostic.severity == Severity::error;
        }));
    report.has_errors = report.summary.errors != 0;

    if (!(report.strict && report.has_errors)) {
        for (const auto& [key, quantity] : balances) {
            const Quantity reorder_level = reorder_levels.at(key);
            const bool low_stock = quantity <= reorder_level;
            report.balances.push_back(Balance{key.sku, key.location, quantity, reorder_level, low_stock});
            if (low_stock) {
                ++report.summary.low_stock;
                add(report,
                    Severity::warning,
                    "low_stock",
                    "on-hand quantity is at or below the reorder level",
                    "inventory",
                    0,
                    {},
                    key.sku,
                    key.location);
            }
        }
    } else {
        balances.clear();
    }

    sort_diagnostics(report);
    report.summary.warnings = static_cast<std::size_t>(std::count_if(
        report.diagnostics.begin(), report.diagnostics.end(), [](const Diagnostic& diagnostic) {
            return diagnostic.severity == Severity::warning;
        }));
    return report;
}

} // namespace stock
