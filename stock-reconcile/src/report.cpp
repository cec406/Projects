#include "stock_reconcile/reconcile.hpp"

#include <iomanip>
#include <sstream>
#include <string>
#include <string_view>

namespace stock {
namespace {

std::string json_escape(std::string_view value) {
    std::ostringstream output;
    output << '"';
    for (const unsigned char character : value) {
        switch (character) {
        case '"':
            output << "\\\"";
            break;
        case '\\':
            output << "\\\\";
            break;
        case '\b':
            output << "\\b";
            break;
        case '\f':
            output << "\\f";
            break;
        case '\n':
            output << "\\n";
            break;
        case '\r':
            output << "\\r";
            break;
        case '\t':
            output << "\\t";
            break;
        default:
            if (character < 0x20U) {
                output << "\\u" << std::hex << std::setw(4) << std::setfill('0')
                       << static_cast<int>(character) << std::dec << std::setfill(' ');
            } else {
                output << static_cast<char>(character);
            }
        }
    }
    output << '"';
    return output.str();
}

std::string_view severity_name(Severity severity) {
    return severity == Severity::error ? "error" : "warning";
}

std::string_view status_name(const Report& report) {
    if (report.has_errors) {
        return report.strict ? "blocked" : "completed_with_errors";
    }
    return report.summary.low_stock == 0 ? "ok" : "low_stock";
}

std::string location_label(const Diagnostic& diagnostic) {
    std::string label = diagnostic.source;
    if (diagnostic.line != 0) {
        label += ':' + std::to_string(diagnostic.line);
    }
    return label;
}

} // namespace

std::string to_json(const Report& report) {
    std::ostringstream output;
    output << "{\n"
           << "  \"schema_version\": 1,\n"
           << "  \"status\": " << json_escape(status_name(report)) << ",\n"
           << "  \"strict\": " << (report.strict ? "true" : "false") << ",\n"
           << "  \"summary\": {\n"
           << "    \"opening_rows\": " << report.summary.opening_rows << ",\n"
           << "    \"locations\": " << report.summary.locations << ",\n"
           << "    \"movement_rows\": " << report.summary.movement_rows << ",\n"
           << "    \"applied_movements\": " << report.summary.applied_movements << ",\n"
           << "    \"replayed_movements\": " << report.summary.replayed_movements << ",\n"
           << "    \"errors\": " << report.summary.errors << ",\n"
           << "    \"warnings\": " << report.summary.warnings << ",\n"
           << "    \"low_stock\": " << report.summary.low_stock << "\n"
           << "  },\n"
           << "  \"diagnostics\": [";

    if (!report.diagnostics.empty()) {
        output << '\n';
    }
    for (std::size_t index = 0; index < report.diagnostics.size(); ++index) {
        const auto& diagnostic = report.diagnostics[index];
        output << "    {\n"
               << "      \"severity\": " << json_escape(severity_name(diagnostic.severity)) << ",\n"
               << "      \"code\": " << json_escape(diagnostic.code) << ",\n"
               << "      \"message\": " << json_escape(diagnostic.message) << ",\n"
               << "      \"source\": " << json_escape(diagnostic.source) << ",\n"
               << "      \"line\": ";
        if (diagnostic.line == 0) {
            output << "null";
        } else {
            output << diagnostic.line;
        }
        output << ",\n"
               << "      \"event_id\": " << json_escape(diagnostic.event_id) << ",\n"
               << "      \"sku\": " << json_escape(diagnostic.sku) << ",\n"
               << "      \"location\": " << json_escape(diagnostic.location) << "\n"
               << "    }";
        if (index + 1 != report.diagnostics.size()) {
            output << ',';
        }
        output << '\n';
    }
    if (report.diagnostics.empty()) {
        output << "],\n";
    } else {
        output << "  ],\n";
    }
    output << "  \"balances\": [";
    if (!report.balances.empty()) {
        output << '\n';
    }
    for (std::size_t index = 0; index < report.balances.size(); ++index) {
        const auto& balance = report.balances[index];
        output << "    {\n"
               << "      \"sku\": " << json_escape(balance.sku) << ",\n"
               << "      \"location\": " << json_escape(balance.location) << ",\n"
               << "      \"quantity\": " << balance.quantity << ",\n"
               << "      \"reorder_level\": " << balance.reorder_level << ",\n"
               << "      \"low_stock\": " << (balance.low_stock ? "true" : "false") << "\n"
               << "    }";
        if (index + 1 != report.balances.size()) {
            output << ',';
        }
        output << '\n';
    }
    if (report.balances.empty()) {
        output << "]\n";
    } else {
        output << "  ]\n";
    }
    output << "}\n";
    return output.str();
}

std::string to_text(const Report& report) {
    std::ostringstream output;
    output << "Stock Reconcile\n"
           << "Status: " << status_name(report) << '\n'
           << "Mode: " << (report.strict ? "strict (all-or-nothing balances)" : "non-strict") << '\n'
           << "Summary:\n"
           << "  Opening rows:       " << report.summary.opening_rows << '\n'
           << "  Locations:          " << report.summary.locations << '\n'
           << "  Movement rows:      " << report.summary.movement_rows << '\n'
           << "  Applied movements:  " << report.summary.applied_movements << '\n'
           << "  Identical replays:  " << report.summary.replayed_movements << '\n'
           << "  Errors:             " << report.summary.errors << '\n'
           << "  Warnings:           " << report.summary.warnings << '\n'
           << "  Low-stock balances: " << report.summary.low_stock << '\n';

    output << "Diagnostics:\n";
    if (report.diagnostics.empty()) {
        output << "  none\n";
    } else {
        for (const auto& diagnostic : report.diagnostics) {
            output << "  [" << (diagnostic.severity == Severity::error ? "ERROR" : "WARNING")
                   << "] " << diagnostic.code << " at " << location_label(diagnostic) << "\n"
                   << "      " << diagnostic.message << '\n';
            if (!diagnostic.event_id.empty()) {
                output << "      event_id: " << diagnostic.event_id << '\n';
            }
            if (!diagnostic.sku.empty() || !diagnostic.location.empty()) {
                output << "      sku: " << diagnostic.sku << "; location: " << diagnostic.location
                       << '\n';
            }
        }
    }

    output << "Balances:\n";
    if (report.balances.empty()) {
        output << (report.strict && report.has_errors
                       ? "  suppressed because strict mode encountered errors\n"
                       : "  none\n");
    } else {
        output << "  sku\tlocation\tquantity\treorder_level\tstatus\n";
        for (const auto& balance : report.balances) {
            output << "  " << balance.sku << '\t' << balance.location << '\t' << balance.quantity
                   << '\t' << balance.reorder_level << '\t'
                   << (balance.low_stock ? "LOW_STOCK" : "OK") << '\n';
        }
    }
    return output.str();
}

} // namespace stock
