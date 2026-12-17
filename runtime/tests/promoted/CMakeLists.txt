# Compare every promoted routine in a generated tree with its ordinary body.
#   cmake -S runtime/tests/promoted -B build/promoted -DGEN_DIR=... -DCMAKE_BUILD_TYPE=Release
#   cmake --build build/promoted -j && build/promoted/promoted_check game.sfc
cmake_minimum_required(VERSION 3.16)
project(promoted_check C CXX)
set(rt "${CMAKE_CURRENT_LIST_DIR}/../..")
if(NOT GEN_DIR)
    message(FATAL_ERROR "Set GEN_DIR to a tree generated with -fpromote-check")
endif()
# Compact shipping output and ordinary output need a runtime of their kind.
if(EXISTS "${GEN_DIR}/compact_v2.h")
    set(header compact_v2.h)
    add_compile_definitions(SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
        SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS=1 SNESRECOMP_FAST_BUS=2 SNESRECOMP_FAST_WRAM_CALLS=1)
else()
    set(header promoted_v2.h)
endif()
set(BUILD_TESTING OFF CACHE BOOL "")
# FULL adds what a build gets by default: block events and checkpoints.
set(BLOCK_TRACE LATEST CACHE STRING "LATEST or FULL")
add_compile_definitions(
    SR_CHECK_HEADER="${header}"
    SNESRECOMP_BLOCK_TRACE_MODE=SNESRECOMP_BLOCK_TRACE_${BLOCK_TRACE} SNESRECOMP_PROMOTED_STATS=1
    SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0 SNESRECOMP_REVERSE_DEBUG=0
    SNESRECOMP_WATCHDOG=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0)
add_subdirectory("${rt}" runtime EXCLUDE_FROM_ALL)
# The ordinary bodies count blocks, so an endless loop on random data ends
# the case before the promoted body ever runs.
file(GLOB generated "${GEN_DIR}/*.c")
set(sources)
foreach(file IN LISTS generated)
    get_filename_component(name "${file}" NAME)
    file(READ "${file}" text)
    string(REPLACE "#include \"${header}\"" "#include \"${header}\"\n#include \"tick.h\"" text "${text}")
    set(copy "${CMAKE_CURRENT_BINARY_DIR}/gen/${name}")
    file(WRITE "${copy}" "${text}")
    list(APPEND sources "${copy}")
endforeach()
file(GLOB headers "${GEN_DIR}/*.h")
file(COPY ${headers} DESTINATION "${CMAKE_CURRENT_BINARY_DIR}/gen")
add_executable(promoted_check check.c
    "${rt}/src/core/cpu_state.c" "${rt}/src/core/paired_tail.c" "${rt}/src/core/common_cpu_infra.c"
    "${rt}/src/core/call_boundary.c" "${rt}/src/core/return_boundary.c"
    "${rt}/examples/minimal_game/game_module.c" ${sources})
set_property(SOURCE "${rt}/src/core/cpu_state.c" APPEND PROPERTY COMPILE_DEFINITIONS
    ReadReg=check_read ReadRegWord=check_read_word WriteReg=check_write WriteRegWord=check_write_word
    SNESRECOMP_DISPATCH_LIMIT_HOOK=check_limit
    sr_runner_emit_event=check_event sr_runner_emit_memory_write=check_memory_event)
set_property(SOURCE "${rt}/src/core/common_cpu_infra.c" APPEND PROPERTY COMPILE_DEFINITIONS
    sr_runner_emit_event=check_event)
# So does a computed jump in the runtime that leads nowhere.
set_property(SOURCE "${rt}/src/core/paired_tail.c" APPEND PROPERTY COMPILE_DEFINITIONS
    sr_unresolved_indirect_jump=check_unresolved)
set_property(SOURCE "${rt}/src/core/return_boundary.c" APPEND PROPERTY COMPILE_DEFINITIONS
    cpu_resolve_ancestor_skip=check_ancestor)
if(HIROM)
    target_compile_definitions(promoted_check PRIVATE SR_CHECK_MAPPING=SR_CART_MAPPING_HIROM)
else()
    target_compile_definitions(promoted_check PRIVATE SR_CHECK_MAPPING=SR_CART_MAPPING_LOROM)
endif()
if(DSP1)
    target_compile_definitions(promoted_check PRIVATE SR_CHECK_DSP1=1)
endif()
# Extra C sources for a game, such as stubs for hook symbols.
if(EXTRA_SOURCES)
    target_sources(promoted_check PRIVATE ${EXTRA_SOURCES})
endif()
target_include_directories(promoted_check PRIVATE "${CMAKE_CURRENT_LIST_DIR}" "${rt}/src" "${rt}/src/core" "${rt}/src/runner" "${rt}/src/snes" "${rt}/src/support"
    "${rt}/examples/minimal_game" "${CMAKE_CURRENT_BINARY_DIR}/gen")
target_link_libraries(promoted_check PRIVATE snesrecomp::runtime)
