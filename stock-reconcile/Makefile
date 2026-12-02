CXX ?= c++
BUILD_DIR ?= build
CXXFLAGS ?= -O2
WARNINGS := -Wall -Wextra -Wpedantic -Werror
CPPFLAGS := -Iinclude
COMMON_FLAGS := -std=c++20 $(WARNINGS) $(CXXFLAGS)
LIB_SOURCES := src/csv.cpp src/reconcile.cpp src/report.cpp
LIB_OBJECTS := $(LIB_SOURCES:src/%.cpp=$(BUILD_DIR)/%.o)
CLI := $(BUILD_DIR)/stock-reconcile
TESTS := $(BUILD_DIR)/stock_reconcile_tests

.PHONY: all test check samples clean

all: $(CLI)

$(BUILD_DIR):
	mkdir -p $(BUILD_DIR)

$(BUILD_DIR)/%.o: src/%.cpp | $(BUILD_DIR)
	$(CXX) $(CPPFLAGS) $(COMMON_FLAGS) -c $< -o $@

$(CLI): src/main.cpp $(LIB_OBJECTS)
	$(CXX) $(CPPFLAGS) $(COMMON_FLAGS) src/main.cpp $(LIB_OBJECTS) -o $@

$(TESTS): tests/test_main.cpp $(LIB_OBJECTS)
	$(CXX) $(CPPFLAGS) $(COMMON_FLAGS) \
		-DSTOCK_RECONCILE_SOURCE_DIR=\"$(CURDIR)\" \
		tests/test_main.cpp $(LIB_OBJECTS) -o $@

test: $(TESTS) $(CLI)
	$(TESTS)
	$(CLI) --opening fixtures/passing/opening.csv \
		--movements fixtures/passing/movements.csv --format json \
		--output $(BUILD_DIR)/passing.json
	diff -u expected/passing/report.json $(BUILD_DIR)/passing.json
	$(CLI) --opening fixtures/blocked/opening.csv \
		--movements fixtures/blocked/movements.csv --format json --strict \
		--output $(BUILD_DIR)/blocked.json; status=$$?; test $$status -eq 1
	diff -u expected/blocked/report.json $(BUILD_DIR)/blocked.json
	@echo "CLI and golden-file checks passed."

samples: $(CLI)
	$(CLI) --opening fixtures/passing/opening.csv --movements fixtures/passing/movements.csv
	$(CLI) --opening fixtures/passing/opening.csv --movements fixtures/passing/movements.csv --format json

check: test samples

clean:
	rm -rf $(BUILD_DIR)
