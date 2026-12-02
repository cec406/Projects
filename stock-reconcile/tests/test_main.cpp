#include "stock_reconcile/csv.hpp"
#include "stock_reconcile/reconcile.hpp"

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <exception>
#include <fstream>
#include <functional>
#include <iostream>
#include <limits>
#include <sstream>
#include <stdexcept>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace {

struct Test {
    std::string name;
    std::function<void()> function;
};

std::vector<Test>& tests() {
    static std::vector<Test> registry;
    return registry;
}

struct Registrar {
    Registrar(std::string name, std::function<void()> function) {
        tests().push_back(Test{std::move(name), std::move(function)});
    }
};

void require(bool condition, const char* expression, int line) {
    if (!condition) {
        throw std::runtime_error("line " + std::to_string(line) + ": check failed: " + expression);
    }
}

template <typename Left, typename Right>
void require_equal(const Left& left,
                   const Right& right,
                   const char* expression,
                   int line) {
    if (!(left == right)) {
        std::ostringstream message;
        message << "line " << line << ": check failed: " << expression << "\n  left:  " << left
                << "\n  right: " << right;
        throw std::runtime_error(message.str());
    }
}

#define TEST(name)                                                                                 \
    void name();                                                                                   \
    const Registrar registrar_##name(#name, name);                                                 \
    void name()
#define CHECK(expression) require(static_cast<bool>(expression), #expression, __LINE__)
#define CHECK_EQ(left, right) require_equal((left), (right), #left " == " #right, __LINE__)

const std::string opening_header = "sku,location,quantity,reorder_level\n";
const std::string movement_header = "event_id,sku,location,quantity\n";

stock::Report run(std::string_view opening, std::string_view movements, bool strict = false) {
    return stock::reconcile(opening, movements, stock::Options{.strict = strict});
}

std::size_t diagnostic_count(const stock::Report& report, std::string_view code) {
    return static_cast<std::size_t>(std::count_if(
        report.diagnostics.begin(), report.diagnostics.end(), [&](const stock::Diagnostic& item) {
            return item.code == code;
        }));
}

const stock::Balance& balance(const stock::Report& report,
                              std::string_view sku,
                              std::string_view location) {
    const auto found = std::find_if(report.balances.begin(),
                                    report.balances.end(),
                                    [&](const stock::Balance& item) {
                                        return item.sku == sku && item.location == location;
                                    });
    if (found == report.balances.end()) {
        throw std::runtime_error("requested balance is absent");
    }
    return *found;
}

std::string read_file(const std::string& relative_path) {
    const std::string path = std::string(STOCK_RECONCILE_SOURCE_DIR) + '/' + relative_path;
    std::ifstream input(path, std::ios::binary);
    if (!input) {
        throw std::runtime_error("cannot read test file: " + path);
    }
    std::ostringstream contents;
    contents << input.rdbuf();
    return contents.str();
}

TEST(csv_handles_quotes_crlf_and_embedded_newlines) {
    const auto result = stock::csv::parse(
        "a,b,c\r\n\"hello, world\",\"say \"\"hi\"\"\",\"first\r\nsecond\"\r\n");
    CHECK(result.document.has_value());
    CHECK(!result.error.has_value());
    CHECK_EQ(result.document->rows.size(), std::size_t{1});
    CHECK_EQ(result.document->rows[0].line, std::size_t{2});
    CHECK_EQ(result.document->rows[0].fields[0], std::string("hello, world"));
    CHECK_EQ(result.document->rows[0].fields[1], std::string("say \"hi\""));
    CHECK_EQ(result.document->rows[0].fields[2], std::string("first\nsecond"));
}

TEST(csv_rejects_unterminated_and_misplaced_quotes) {
    const auto unterminated = stock::csv::parse("a,b\n\"open,value\n");
    CHECK(unterminated.error.has_value());
    CHECK_EQ(unterminated.error->line, std::size_t{2});
    CHECK(stock::csv::parse("a,b\n\"closed\"junk,value\n").error.has_value());
    CHECK(stock::csv::parse("a,b\nun\"quoted,value\n").error.has_value());
}

TEST(csv_ignores_blank_records_and_accepts_final_record_without_newline) {
    const auto result = stock::csv::parse("a,b\n\n1,2\n\r\n3,4");
    CHECK(result.document.has_value());
    CHECK_EQ(result.document->rows.size(), std::size_t{2});
    CHECK_EQ(result.document->rows[1].line, std::size_t{5});
    CHECK_EQ(result.document->rows[1].fields[1], std::string("4"));
}

TEST(headers_are_exact) {
    auto report = run("SKU,location,quantity,reorder_level\nA,MAIN,1,0\n",
                      movement_header);
    CHECK(report.has_errors);
    CHECK_EQ(diagnostic_count(report, "invalid_header"), std::size_t{1});
    report = run(opening_header + "A,MAIN,1,0\n",
                 "event_id,sku,quantity,location\ne,A,1,MAIN\n");
    CHECK_EQ(diagnostic_count(report, "invalid_header"), std::size_t{1});
    report = run(opening_header + "A,MAIN,1,0\n",
                 "event_id,sku,location,quantity,timestamp,note\n");
    CHECK_EQ(diagnostic_count(report, "invalid_header"), std::size_t{1});
}

TEST(balances_are_sorted_by_sku_then_location) {
    const std::string opening = opening_header +
        "ZULU,MAIN,2,0\nALPHA,Z,4,0\nALPHA,A,3,0\n";
    const auto report = run(opening, movement_header);
    CHECK(!report.has_errors);
    CHECK_EQ(report.balances.size(), std::size_t{3});
    CHECK_EQ(report.balances[0].sku, std::string("ALPHA"));
    CHECK_EQ(report.balances[0].location, std::string("A"));
    CHECK_EQ(report.balances[1].location, std::string("Z"));
    CHECK_EQ(report.balances[2].sku, std::string("ZULU"));
}

TEST(quoted_valid_fields_and_signed_quantities_are_supported) {
    const auto report = run(opening_header + "\"SKU-1\",\"MAIN\",+10,0\n",
                            movement_header + "\"event.1\",\"SKU-1\",MAIN,+5\n");
    CHECK(!report.has_errors);
    CHECK_EQ(balance(report, "SKU-1", "MAIN").quantity, std::int64_t{15});
}

TEST(required_fields_and_row_width_are_checked) {
    const auto report = run(opening_header + "A,MAIN,,0\nB,MAIN,1\n",
                            movement_header + ",A,MAIN,1\ne,A,MAIN,1,extra\n");
    CHECK_EQ(diagnostic_count(report, "required_field"), std::size_t{2});
    CHECK_EQ(diagnostic_count(report, "malformed_row"), std::size_t{2});
}

TEST(integer_ranges_zero_and_opening_signs_are_checked) {
    auto report = run(opening_header +
                          "A,MAIN,9223372036854775808,0\nB,MAIN,+-1,0\n",
                      movement_header + "e,A,MAIN,0\n");
    CHECK_EQ(diagnostic_count(report, "invalid_quantity"), std::size_t{2});
    CHECK_EQ(diagnostic_count(report, "zero_movement"), std::size_t{1});
    report = run(opening_header + "A,MAIN,-1,-2\n", movement_header);
    CHECK_EQ(diagnostic_count(report, "negative_opening"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "invalid_reorder_level"), std::size_t{1});
}

TEST(tokens_reject_whitespace_punctuation_and_bad_initial_characters) {
    const auto report = run(opening_header + "BAD SKU,MAIN,1,0\nA,-BAD,1,0\n",
                            movement_header + "_event,A,MAIN,1\n");
    CHECK_EQ(diagnostic_count(report, "invalid_sku"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "invalid_location"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "invalid_event_id"), std::size_t{1});
}

TEST(iso_timestamps_accept_fraction_offsets_and_empty_cells) {
    const std::string opening = opening_header + "A,MAIN,10,0\n";
    const std::string movements =
        "event_id,sku,location,quantity,timestamp\n"
        "e1,A,MAIN,1,2028-02-29T23:59:59Z\n"
        "e2,A,MAIN,1,2026-01-01T00:00:00.123456+14:00\n"
        "e3,A,MAIN,1,\n";
    const auto report = run(opening, movements);
    CHECK(!report.has_errors);
    CHECK_EQ(report.summary.applied_movements, std::size_t{3});
}

TEST(iso_timestamps_reject_bad_calendars_formats_and_offsets) {
    const std::vector<std::string> invalid{
        "2025-02-29T00:00:00Z",
        "2026-04-31T00:00:00Z",
        "2026-01-01 00:00:00Z",
        "2026-01-01T24:00:00Z",
        "2026-01-01T00:00:60Z",
        "2026-01-01T00:00:00.Z",
        "2026-01-01T00:00:00+14:01",
        "2026-01-01T00:00:00+01:99",
        "2026-01-01T00:00:00",
    };
    for (std::size_t index = 0; index < invalid.size(); ++index) {
        const std::string movements =
            "event_id,sku,location,quantity,timestamp\ne,A,MAIN,1," + invalid[index] + "\n";
        const auto report = run(opening_header + "A,MAIN,1,0\n", movements);
        CHECK_EQ(diagnostic_count(report, "invalid_timestamp"), std::size_t{1});
    }
}

TEST(duplicate_opening_keeps_first_valid_row) {
    const auto report = run(opening_header + "A,MAIN,2,0\nA,MAIN,9,0\n", movement_header);
    CHECK_EQ(diagnostic_count(report, "duplicate_opening"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity, std::int64_t{2});
}

TEST(identical_replay_is_applied_only_once) {
    const auto report = run(opening_header + "A,MAIN,10,0\n",
                            movement_header + "e,A,MAIN,+1\ne,A,MAIN,1\n");
    CHECK(!report.has_errors);
    CHECK_EQ(report.summary.applied_movements, std::size_t{1});
    CHECK_EQ(report.summary.replayed_movements, std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "identical_replay"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity, std::int64_t{11});
}

TEST(conflicting_duplicate_is_an_error_and_is_ignored) {
    const auto report = run(opening_header + "A,MAIN,10,0\n",
                            movement_header + "e,A,MAIN,1\ne,A,MAIN,2\n");
    CHECK_EQ(diagnostic_count(report, "conflicting_duplicate"), std::size_t{1});
    CHECK_EQ(report.summary.applied_movements, std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity, std::int64_t{11});
}

TEST(unknown_sku_and_unknown_location_are_distinguished) {
    const auto report = run(opening_header + "A,MAIN,10,0\n",
                            movement_header + "e1,B,MAIN,1\ne2,A,SECONDARY,1\n");
    CHECK_EQ(diagnostic_count(report, "unknown_sku"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "unknown_location"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity, std::int64_t{10});
}

TEST(negative_balance_is_visible_non_strict_and_suppressed_in_strict_mode) {
    const std::string opening = opening_header + "A,MAIN,1,0\n";
    const std::string movements = movement_header + "e,A,MAIN,-2\n";
    auto report = run(opening, movements);
    CHECK(report.has_errors);
    CHECK_EQ(diagnostic_count(report, "negative_balance"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity, std::int64_t{-1});
    report = run(opening, movements, true);
    CHECK(report.balances.empty());
    CHECK_EQ(report.summary.errors, std::size_t{1});
}

TEST(overflow_and_underflow_leave_balances_unchanged) {
    auto report = run(opening_header + "A,MAIN,9223372036854775807,0\n",
                      movement_header + "e,A,MAIN,1\n");
    CHECK_EQ(diagnostic_count(report, "quantity_overflow"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity,
             std::numeric_limits<std::int64_t>::max());
    report = run(opening_header + "A,MAIN,0,0\n",
                 movement_header + "min,A,MAIN,-9223372036854775808\ne,A,MAIN,-1\n");
    CHECK_EQ(diagnostic_count(report, "quantity_underflow"), std::size_t{1});
    CHECK_EQ(balance(report, "A", "MAIN").quantity,
             std::numeric_limits<std::int64_t>::min());
}

TEST(low_stock_is_inclusive_and_does_not_block_strict_mode) {
    const auto report = run(opening_header + "A,MAIN,2,2\nB,MAIN,3,2\n",
                            movement_header,
                            true);
    CHECK(!report.has_errors);
    CHECK_EQ(report.summary.low_stock, std::size_t{1});
    CHECK_EQ(report.summary.warnings, std::size_t{1});
    CHECK(balance(report, "A", "MAIN").low_stock);
    CHECK(!balance(report, "B", "MAIN").low_stock);
    CHECK_EQ(report.balances.size(), std::size_t{2});
}

TEST(output_is_deterministic_and_diagnostics_have_stable_order) {
    const std::string opening = opening_header + "A,MAIN,1,0\n";
    const std::string movements = movement_header + "z,B,MAIN,1\na,A,MAIN,0\n";
    const auto first = run(opening, movements);
    const auto second = run(opening, movements);
    CHECK_EQ(stock::to_json(first), stock::to_json(second));
    CHECK_EQ(stock::to_text(first), stock::to_text(second));
    CHECK(first.diagnostics[0].line <= first.diagnostics[1].line);
}

TEST(json_escapes_control_characters_and_uses_integer_quantities) {
    stock::Report report;
    report.balances.push_back(stock::Balance{"A\"\\\n", "MAIN", -4, 2, true});
    report.diagnostics.push_back(stock::Diagnostic{stock::Severity::warning,
                                                   "test",
                                                   std::string("control\x01", 8),
                                                   "test",
                                                   0,
                                                   {},
                                                   {},
                                                   {}});
    const std::string json = stock::to_json(report);
    CHECK(json.find("A\\\"\\\\\\n") != std::string::npos);
    CHECK(json.find("control\\u0001") != std::string::npos);
    CHECK(json.find("\"quantity\": -4") != std::string::npos);
    CHECK(json.find("\"line\": null") != std::string::npos);
}

TEST(text_report_explains_strict_suppression) {
    const auto report = run(opening_header + "A,MAIN,1,0\n",
                            movement_header + "e,A,MAIN,-2\n",
                            true);
    const std::string text = stock::to_text(report);
    CHECK(text.find("Status: blocked") != std::string::npos);
    CHECK(text.find("suppressed because strict mode encountered errors") != std::string::npos);
}

TEST(empty_inputs_are_reported_as_header_errors) {
    const auto report = run("", "");
    CHECK(report.has_errors);
    CHECK_EQ(diagnostic_count(report, "invalid_header"), std::size_t{2});
    CHECK(report.balances.empty());
}

TEST(passing_fixture_matches_json_and_text_golden_reports) {
    const auto report = run(read_file("fixtures/passing/opening.csv"),
                            read_file("fixtures/passing/movements.csv"));
    CHECK(!report.has_errors);
    CHECK_EQ(report.summary.applied_movements, std::size_t{5});
    CHECK_EQ(report.summary.replayed_movements, std::size_t{1});
    CHECK_EQ(report.summary.low_stock, std::size_t{2});
    CHECK_EQ(stock::to_json(report), read_file("expected/passing/report.json"));
    CHECK_EQ(stock::to_text(report), read_file("expected/passing/report.txt"));
}

TEST(blocked_fixture_matches_strict_json_and_text_golden_reports) {
    const auto report = run(read_file("fixtures/blocked/opening.csv"),
                            read_file("fixtures/blocked/movements.csv"),
                            true);
    CHECK(report.has_errors);
    CHECK(report.balances.empty());
    CHECK_EQ(diagnostic_count(report, "quantity_overflow"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "quantity_underflow"), std::size_t{1});
    CHECK_EQ(diagnostic_count(report, "conflicting_duplicate"), std::size_t{1});
    CHECK_EQ(stock::to_json(report), read_file("expected/blocked/report.json"));
    CHECK_EQ(stock::to_text(report), read_file("expected/blocked/report.txt"));
}

} // namespace

int main() {
    std::size_t failures = 0;
    for (const auto& test : tests()) {
        try {
            test.function();
            std::cout << "[PASS] " << test.name << '\n';
        } catch (const std::exception& exception) {
            ++failures;
            std::cerr << "[FAIL] " << test.name << "\n" << exception.what() << '\n';
        } catch (...) {
            ++failures;
            std::cerr << "[FAIL] " << test.name << "\nunknown exception\n";
        }
    }
    std::cout << (tests().size() - failures) << '/' << tests().size() << " tests passed\n";
    return failures == 0 ? 0 : 1;
}
