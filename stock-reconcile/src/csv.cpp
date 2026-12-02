#include "stock_reconcile/csv.hpp"

#include <iterator>
#include <utility>

namespace stock::csv {
namespace {

enum class State { field_start, unquoted, quoted, quote_closed };

bool is_newline(char value) {
    return value == '\n' || value == '\r';
}

} // namespace

Result parse(std::string_view input) {
    std::vector<Row> records;
    std::vector<std::string> fields;
    std::string field;
    State state = State::field_start;
    std::size_t index = 0;
    std::size_t line = 1;
    std::size_t row_line = 1;
    bool touched = false;

    const auto fail = [](std::size_t error_line, std::string message) -> Result {
        return {std::nullopt, Error{error_line, std::move(message)}};
    };

    const auto finish_record = [&]() {
        fields.push_back(std::move(field));
        field.clear();
        if (touched || fields.size() != 1 || !fields.front().empty()) {
            records.push_back(Row{row_line, std::move(fields)});
        }
        fields.clear();
        touched = false;
        state = State::field_start;
    };

    while (index < input.size()) {
        const char value = input[index];

        if (state == State::quoted) {
            if (value == '"') {
                if (index + 1 < input.size() && input[index + 1] == '"') {
                    field.push_back('"');
                    index += 2;
                } else {
                    state = State::quote_closed;
                    ++index;
                }
                continue;
            }
            if (is_newline(value)) {
                field.push_back('\n');
                if (value == '\r' && index + 1 < input.size() && input[index + 1] == '\n') {
                    ++index;
                }
                ++line;
                ++index;
                continue;
            }
            field.push_back(value);
            ++index;
            continue;
        }

        if (is_newline(value)) {
            if (value == '\r' && index + 1 < input.size() && input[index + 1] == '\n') {
                ++index;
            }
            finish_record();
            ++line;
            ++index;
            row_line = line;
            continue;
        }

        if (value == ',') {
            if (state == State::unquoted || state == State::field_start ||
                state == State::quote_closed) {
                fields.push_back(std::move(field));
                field.clear();
                state = State::field_start;
                touched = true;
                ++index;
                continue;
            }
        }

        if (value == '"') {
            if (state == State::field_start) {
                state = State::quoted;
                touched = true;
                ++index;
                continue;
            }
            return fail(line, "unexpected quote in an unquoted field");
        }

        if (state == State::quote_closed) {
            return fail(line, "unexpected character after a closing quote");
        }

        field.push_back(value);
        state = State::unquoted;
        touched = true;
        ++index;
    }

    if (state == State::quoted) {
        return fail(row_line, "unterminated quoted field");
    }
    if (touched || !fields.empty() || !field.empty() || state == State::quote_closed) {
        finish_record();
    }

    if (records.empty()) {
        return {Document{}, std::nullopt};
    }

    Document document;
    document.header = std::move(records.front().fields);
    document.rows.assign(std::make_move_iterator(records.begin() + 1),
                         std::make_move_iterator(records.end()));
    return {std::move(document), std::nullopt};
}

} // namespace stock::csv
