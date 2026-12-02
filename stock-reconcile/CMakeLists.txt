cmake_minimum_required(VERSION 3.16)
project(stock_reconcile VERSION 1.0.0 LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

function(stock_reconcile_warnings target)
    target_compile_options(${target} PRIVATE -Wall -Wextra -Wpedantic -Werror)
endfunction()

add_library(stock_reconcile
    src/csv.cpp
    src/reconcile.cpp
    src/report.cpp
)
target_include_directories(stock_reconcile PUBLIC
    $<BUILD_INTERFACE:${CMAKE_CURRENT_SOURCE_DIR}/include>
)
stock_reconcile_warnings(stock_reconcile)

add_executable(stock-reconcile src/main.cpp)
target_link_libraries(stock-reconcile PRIVATE stock_reconcile)
stock_reconcile_warnings(stock-reconcile)

include(CTest)
if(BUILD_TESTING)
    add_executable(stock_reconcile_tests tests/test_main.cpp)
    target_link_libraries(stock_reconcile_tests PRIVATE stock_reconcile)
    target_compile_definitions(stock_reconcile_tests PRIVATE
        STOCK_RECONCILE_SOURCE_DIR="${CMAKE_CURRENT_SOURCE_DIR}"
    )
    stock_reconcile_warnings(stock_reconcile_tests)

    add_test(NAME unit_and_golden COMMAND stock_reconcile_tests)
    add_test(NAME cli_integration
        COMMAND ${CMAKE_COMMAND}
            -DCLI=$<TARGET_FILE:stock-reconcile>
            -DSOURCE_DIR=${CMAKE_CURRENT_SOURCE_DIR}
            -P ${CMAKE_CURRENT_SOURCE_DIR}/tests/cli_tests.cmake
    )
endif()
