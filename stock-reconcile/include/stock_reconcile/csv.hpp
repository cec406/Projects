#ifndef STOCK_RECONCILE_CSV_HPP
#define STOCK_RECONCILE_CSV_HPP

#include <cstddef>
#include <optional>
#include <string>
#include <string_view>
#include <vector>

namespace stock::csv {

struct Row {
    std::size_t line{0};
    std::vector<std::string> fields;
};

struct Document {
    std::vector<std::string> header;
    std::vector<Row> rows;
};

struct Error {
    std::size_t line{0};
    std::string message;
};

struct Result {
    std::optional<Document> document;
    std::optional<Error> error;
};

// Parses RFC 4180-style CSV, including quoted commas, escaped quotes, CRLF,
// and quoted newlines. Blank physical records are ignored.
Result parse(std::string_view input);

} // namespace stock::csv

#endif
