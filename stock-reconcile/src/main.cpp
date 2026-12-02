#include "stock_reconcile/reconcile.hpp"

#include <exception>
#include <fstream>
#include <iostream>
#include <optional>
#include <sstream>
#include <string>
#include <string_view>
#include <utility>

namespace {

constexpr int exit_success = 0;
constexpr int exit_validation = 1;
constexpr int exit_usage = 2;
constexpr int exit_input = 3;
constexpr int exit_output_or_internal = 4;

enum class Format { text, json };

struct Arguments {
    std::string opening_path;
    std::string movements_path;
    std::optional<std::string> output_path;
    Format format{Format::text};
    bool strict{false};
};

void usage(std::ostream& output) {
    output << "Stock Reconcile 1.0.0\n"
           << "Usage:\n"
           << "  stock-reconcile --opening FILE --movements FILE [OPTIONS]\n\n"
           << "Options:\n"
           << "  --format text|json  Report format (default: text)\n"
           << "  --strict            Suppress all balances when any error is present\n"
           << "  --output FILE       Write the report to FILE instead of stdout; '-' means stdout\n"
           << "  -h, --help          Show this help\n"
           << "  --version           Show the version\n\n"
           << "Exit codes: 0 success; 1 validation errors; 2 usage; 3 input I/O; 4 output/internal.\n";
}

bool assign_once(std::string& destination, std::string value, std::string& error) {
    if (!destination.empty()) {
        error = "an input path was specified more than once";
        return false;
    }
    destination = std::move(value);
    return true;
}

bool parse_arguments(int argc, char* argv[], Arguments& arguments, std::string& error) {
    for (int index = 1; index < argc; ++index) {
        const std::string_view option = argv[index];
        const auto value = [&]() -> std::optional<std::string> {
            if (index + 1 >= argc) {
                error = "missing value after " + std::string(option);
                return std::nullopt;
            }
            ++index;
            return std::string(argv[index]);
        };

        if (option == "--opening" || option == "--movements" || option == "--format" ||
            option == "--output") {
            auto argument = value();
            if (!argument) {
                return false;
            }
            if (option == "--opening") {
                if (!assign_once(arguments.opening_path, std::move(*argument), error)) {
                    return false;
                }
            } else if (option == "--movements") {
                if (!assign_once(arguments.movements_path, std::move(*argument), error)) {
                    return false;
                }
            } else if (option == "--output") {
                if (arguments.output_path) {
                    error = "--output was specified more than once";
                    return false;
                }
                arguments.output_path = std::move(*argument);
            } else if (*argument == "text") {
                arguments.format = Format::text;
            } else if (*argument == "json") {
                arguments.format = Format::json;
            } else {
                error = "--format must be 'text' or 'json'";
                return false;
            }
        } else if (option == "--strict") {
            arguments.strict = true;
        } else {
            error = "unknown option: " + std::string(option);
            return false;
        }
    }
    if (arguments.opening_path.empty() || arguments.movements_path.empty()) {
        error = "both --opening and --movements are required";
        return false;
    }
    return true;
}

bool read_file(const std::string& path, std::string& contents, std::string& error) {
    std::ifstream input(path, std::ios::binary);
    if (!input) {
        error = "cannot open input file: " + path;
        return false;
    }
    std::ostringstream buffer;
    buffer << input.rdbuf();
    if (input.bad()) {
        error = "failed while reading input file: " + path;
        return false;
    }
    contents = buffer.str();
    return true;
}

bool write_file(const std::string& path, std::string_view contents, std::string& error) {
    std::ofstream output(path, std::ios::binary | std::ios::trunc);
    if (!output) {
        error = "cannot open output file: " + path;
        return false;
    }
    output.write(contents.data(), static_cast<std::streamsize>(contents.size()));
    output.close();
    if (!output) {
        error = "failed while writing output file: " + path;
        return false;
    }
    return true;
}

} // namespace

int main(int argc, char* argv[]) {
    try {
        for (int index = 1; index < argc; ++index) {
            const std::string_view option = argv[index];
            if (option == "-h" || option == "--help") {
                usage(std::cout);
                return exit_success;
            }
            if (option == "--version") {
                std::cout << "stock-reconcile 1.0.0\n";
                return exit_success;
            }
        }

        Arguments arguments;
        std::string error;
        if (!parse_arguments(argc, argv, arguments, error)) {
            std::cerr << "stock-reconcile: " << error << "\n\n";
            usage(std::cerr);
            return exit_usage;
        }

        std::string opening_csv;
        std::string movements_csv;
        if (!read_file(arguments.opening_path, opening_csv, error) ||
            !read_file(arguments.movements_path, movements_csv, error)) {
            std::cerr << "stock-reconcile: " << error << '\n';
            return exit_input;
        }

        const stock::Report report = stock::reconcile(
            opening_csv, movements_csv, stock::Options{.strict = arguments.strict});
        const std::string rendered = arguments.format == Format::json ? stock::to_json(report)
                                                                       : stock::to_text(report);
        if (arguments.output_path && *arguments.output_path != "-") {
            if (!write_file(*arguments.output_path, rendered, error)) {
                std::cerr << "stock-reconcile: " << error << '\n';
                return exit_output_or_internal;
            }
        } else {
            std::cout << rendered;
            if (!std::cout) {
                std::cerr << "stock-reconcile: failed while writing stdout\n";
                return exit_output_or_internal;
            }
        }
        return report.has_errors ? exit_validation : exit_success;
    } catch (const std::exception& exception) {
        std::cerr << "stock-reconcile: internal error: " << exception.what() << '\n';
        return exit_output_or_internal;
    } catch (...) {
        std::cerr << "stock-reconcile: unknown internal error\n";
        return exit_output_or_internal;
    }
}
