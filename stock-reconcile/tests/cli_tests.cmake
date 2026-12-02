if(NOT DEFINED CLI OR NOT DEFINED SOURCE_DIR)
    message(FATAL_ERROR "CLI and SOURCE_DIR are required")
endif()

function(check_cli name expected_exit expected_file)
    execute_process(
        COMMAND "${CLI}" ${ARGN}
        RESULT_VARIABLE actual_exit
        OUTPUT_VARIABLE actual_output
        ERROR_VARIABLE actual_error
    )
    if(NOT actual_exit EQUAL expected_exit)
        message(FATAL_ERROR
            "${name}: expected exit ${expected_exit}, got ${actual_exit}\n${actual_error}")
    endif()
    if(NOT expected_file STREQUAL "")
        file(READ "${SOURCE_DIR}/${expected_file}" expected_output)
        if(NOT actual_output STREQUAL expected_output)
            message(FATAL_ERROR "${name}: stdout does not match ${expected_file}")
        endif()
    endif()
endfunction()

check_cli(passing_json 0 expected/passing/report.json
    --opening "${SOURCE_DIR}/fixtures/passing/opening.csv"
    --movements "${SOURCE_DIR}/fixtures/passing/movements.csv"
    --format json
)
check_cli(passing_text 0 expected/passing/report.txt
    --opening "${SOURCE_DIR}/fixtures/passing/opening.csv"
    --movements "${SOURCE_DIR}/fixtures/passing/movements.csv"
    --format text
)
check_cli(blocked_json 1 expected/blocked/report.json
    --opening "${SOURCE_DIR}/fixtures/blocked/opening.csv"
    --movements "${SOURCE_DIR}/fixtures/blocked/movements.csv"
    --format json --strict
)
check_cli(usage_error 2 "" --format yaml)
check_cli(missing_input 3 "" --opening does-not-exist.csv --movements also-missing.csv)

set(output_file "${CMAKE_CURRENT_BINARY_DIR}/cli-output-test.json")
execute_process(
    COMMAND "${CLI}"
        --opening "${SOURCE_DIR}/fixtures/passing/opening.csv"
        --movements "${SOURCE_DIR}/fixtures/passing/movements.csv"
        --format json --output "${output_file}"
    RESULT_VARIABLE output_exit
    OUTPUT_VARIABLE output_stdout
    ERROR_VARIABLE output_error
)
if(NOT output_exit EQUAL 0 OR NOT output_stdout STREQUAL "")
    message(FATAL_ERROR "--output failed: ${output_exit}: ${output_error}")
endif()
file(READ "${output_file}" actual_file)
file(READ "${SOURCE_DIR}/expected/passing/report.json" expected_file)
if(NOT actual_file STREQUAL expected_file)
    message(FATAL_ERROR "--output content mismatch")
endif()
file(REMOVE "${output_file}")

message(STATUS "CLI integration checks passed")
