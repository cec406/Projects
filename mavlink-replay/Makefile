CXX = c++
CXXFLAGS ?= -O2 -std=c++20 -Wall -Wextra -Wpedantic -Werror
CPPFLAGS += -Iinclude
SOURCES = src/codec.cpp src/parser.cpp src/replay.cpp src/report.cpp
BUILD ?= build

.PHONY: all test fixtures clean
all: $(BUILD)/mavlink-replay $(BUILD)/replay-tests $(BUILD)/replay-benchmark
$(BUILD):
	mkdir -p $@
$(BUILD)/mavlink-replay: $(SOURCES) cli/main.cpp | $(BUILD)
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) $^ -o $@
$(BUILD)/replay-tests: $(SOURCES) tests/tests.cpp | $(BUILD)
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) $^ -o $@
$(BUILD)/replay-benchmark: $(SOURCES) tests/benchmark.cpp | $(BUILD)
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) $^ -o $@
test: $(BUILD)/replay-tests $(BUILD)/mavlink-replay
	$(BUILD)/replay-tests fixtures
	python3 tests/cli_tests.py $(BUILD)/mavlink-replay fixtures $(BUILD)
fixtures:
	python3 tools/generate_fixtures.py
clean:
	rm -rf $(BUILD)
