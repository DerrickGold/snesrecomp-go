cmake_minimum_required(VERSION 3.16)
project(snesrecomp_runtime VERSION 2.0.0 LANGUAGES C CXX)

include(GNUInstallDirs)
include(CMakePackageConfigHelpers)

option(SNESRECOMP_BUILD_DOCS
    "Generate the browsable public API reference with Doxygen" OFF)

set(CMAKE_C_STANDARD 11)
set(CMAKE_C_STANDARD_REQUIRED ON)
set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)
if(NOT MSVC)
    add_compile_options(-fno-common)
endif()

set(SNESRECOMP_RUNNER_ROOT ${CMAKE_CURRENT_LIST_DIR})
include(${SNESRECOMP_RUNNER_ROOT}/runner.cmake)
set(SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS
    ${SNESRECOMP_RUNNER_PRIVATE_INCLUDE_DIRS})

add_library(snesrecomp_runtime STATIC
    ${SNESRECOMP_RUNNER_SOURCES})
add_library(snesrecomp::runtime ALIAS snesrecomp_runtime)
set_target_properties(snesrecomp_runtime PROPERTIES
    EXPORT_NAME runtime)
snesrecomp_configure_runtime_target(snesrecomp_runtime)
if(SNESRECOMP_ENABLE_SIMD)
    message(STATUS "runtime SIMD: enabled when supported by build target")
else()
    message(STATUS "runtime SIMD: portable implementation forced")
endif()

configure_package_config_file(
    cmake/snesrecomp-runtime-config.cmake.in
    ${CMAKE_CURRENT_BINARY_DIR}/snesrecomp-runtime-config.cmake
    INSTALL_DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/snesrecomp-runtime)
write_basic_package_version_file(
    ${CMAKE_CURRENT_BINARY_DIR}/snesrecomp-runtime-config-version.cmake
    VERSION ${PROJECT_VERSION}
    COMPATIBILITY SameMajorVersion)
install(TARGETS snesrecomp_runtime
    EXPORT snesrecompRuntimeTargets
    ARCHIVE DESTINATION ${CMAKE_INSTALL_LIBDIR}
    LIBRARY DESTINATION ${CMAKE_INSTALL_LIBDIR}
    RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR})
install(DIRECTORY include/ DESTINATION ${CMAKE_INSTALL_INCLUDEDIR})
install(EXPORT snesrecompRuntimeTargets
    FILE snesrecomp-runtime-targets.cmake
    NAMESPACE snesrecomp::
    DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/snesrecomp-runtime)
install(FILES
    ${CMAKE_CURRENT_BINARY_DIR}/snesrecomp-runtime-config.cmake
    ${CMAKE_CURRENT_BINARY_DIR}/snesrecomp-runtime-config-version.cmake
    DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/snesrecomp-runtime)
install(FILES LICENSE NOTICE.md README.md PROVENANCE.md
    DESTINATION ${CMAKE_INSTALL_DATAROOTDIR}/doc/snesrecomp-runtime)
install(FILES licenses/Snaggletooth-LICENSE.txt
    DESTINATION ${CMAKE_INSTALL_DATAROOTDIR}/doc/snesrecomp-runtime/licenses
)
install(FILES
    docs/README.md
    docs/API_REFERENCE.md
    docs/GAME_ENHANCEMENT_INTEGRATION.md
    docs/INPUT_AND_BOOT.md
    DESTINATION ${CMAKE_INSTALL_DATAROOTDIR}/doc/snesrecomp-runtime/docs)
install(DIRECTORY examples/
    DESTINATION ${CMAKE_INSTALL_DATAROOTDIR}/doc/snesrecomp-runtime/examples
    FILES_MATCHING PATTERN "*.c" PATTERN "*.h" PATTERN "*.md"
                   PATTERN "CMakeLists.txt")

if(SNESRECOMP_BUILD_DOCS)
    find_package(Doxygen 1.8.13 REQUIRED)
    configure_file(Doxyfile.in ${CMAKE_CURRENT_BINARY_DIR}/Doxyfile @ONLY)
    file(GLOB_RECURSE SNESRECOMP_RUNTIME_DOCUMENTATION_INPUTS
        CONFIGURE_DEPENDS
        ${CMAKE_CURRENT_SOURCE_DIR}/include/snesrecomp/*.h
        ${CMAKE_CURRENT_SOURCE_DIR}/docs/*.md
        ${CMAKE_CURRENT_SOURCE_DIR}/docs/*.dox)
    add_custom_command(
        OUTPUT ${CMAKE_CURRENT_BINARY_DIR}/api-docs/html/index.html
        COMMAND ${DOXYGEN_EXECUTABLE} ${CMAKE_CURRENT_BINARY_DIR}/Doxyfile
        DEPENDS
            ${CMAKE_CURRENT_SOURCE_DIR}/Doxyfile.in
            ${SNESRECOMP_RUNTIME_DOCUMENTATION_INPUTS}
        COMMENT "Generating snesrecomp Runtime SDK API reference"
        VERBATIM)
    add_custom_target(snesrecomp_runtime_docs ALL
        DEPENDS ${CMAKE_CURRENT_BINARY_DIR}/api-docs/html/index.html)
    install(DIRECTORY ${CMAKE_CURRENT_BINARY_DIR}/api-docs/html
        DESTINATION ${CMAKE_INSTALL_DATAROOTDIR}/doc/snesrecomp-runtime/api
        OPTIONAL)
endif()

if(MSVC)
    target_compile_options(snesrecomp_runtime PRIVATE /W4)
else()
    target_compile_options(snesrecomp_runtime PRIVATE
        -Wall -Wextra -Wpedantic -Wmissing-prototypes -Wstrict-prototypes)
endif()

include(CTest)
if(BUILD_TESTING)
    enable_language(CXX)
    add_executable(snesrecomp_utf8_fs_test tests/utf8_fs_test.c)
    target_include_directories(snesrecomp_utf8_fs_test PRIVATE include)
    add_test(NAME snesrecomp_utf8_fs COMMAND snesrecomp_utf8_fs_test)
    add_library(snesrecomp_runtime_minimal_game_example OBJECT
        examples/minimal_game/game_module.c)
    target_include_directories(snesrecomp_runtime_minimal_game_example PRIVATE
        examples/minimal_game)
    target_link_libraries(snesrecomp_runtime_minimal_game_example PRIVATE
        snesrecomp::runtime)
    if(MSVC)
        target_compile_options(snesrecomp_runtime_minimal_game_example PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_minimal_game_example PRIVATE
            -Wall -Wextra -Wpedantic -Wmissing-prototypes -Wstrict-prototypes)
    endif()

    add_executable(snesrecomp_runtime_public_headers_test
        tests/public_headers_test.c)
    target_link_libraries(snesrecomp_runtime_public_headers_test PRIVATE
        snesrecomp::runtime)
    add_test(NAME snesrecomp_runtime_public_headers
        COMMAND snesrecomp_runtime_public_headers_test)

    # Each domain header must compile from a clean translation unit rather
    # than relying on the umbrella header's include order.
    add_library(snesrecomp_runtime_narrow_headers_test OBJECT
        tests/public_header_base_test.c
        tests/public_header_ppu_test.c
        tests/public_header_events_test.c
        tests/public_header_audio_test.c
        tests/public_header_determinism_test.c
        tests/public_header_input_test.c
        tests/public_header_input_replay_test.c
        tests/public_header_mutation_test.c
        tests/public_header_api_test.c)
    target_link_libraries(snesrecomp_runtime_narrow_headers_test PRIVATE
        snesrecomp::runtime)

    add_executable(snesrecomp_runtime_cpp_headers_test
        tests/public_headers_cpp_test.cpp)
    target_compile_features(snesrecomp_runtime_cpp_headers_test PRIVATE
        cxx_std_17)
    target_link_libraries(snesrecomp_runtime_cpp_headers_test PRIVATE
        snesrecomp::runtime)
    add_test(NAME snesrecomp_runtime_cpp_headers
        COMMAND snesrecomp_runtime_cpp_headers_test)

    # Runtime contract tests intentionally inspect private hardware state. Keep
    # that access target-local; consumers inherit only `include/`.
    add_executable(snesrecomp_runtime_saveload_test
        tests/saveload_test.c)
    target_link_libraries(snesrecomp_runtime_saveload_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_saveload
        COMMAND snesrecomp_runtime_saveload_test)

    add_executable(snesrecomp_runtime_contract_test
        tests/contract_test.c tests/apu_sync_stub.c)
    target_link_libraries(snesrecomp_runtime_contract_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_contract
        COMMAND snesrecomp_runtime_contract_test)

    # Links and runs the whole linked-game contract against a synthetic ROM:
    # registration, init, surface binding, the frame and draw callbacks, and
    # the input bit mapping. Every assertion is a mistake that previously cost
    # a build-run-diagnose cycle on a real port.
    add_executable(snesrecomp_runtime_conformance_test
        tests/conformance_test.c)
    target_link_libraries(snesrecomp_runtime_conformance_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_conformance
        COMMAND snesrecomp_runtime_conformance_test)

    add_executable(snesrecomp_runtime_abi_test tests/abi_test.c)
    target_link_libraries(snesrecomp_runtime_abi_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_abi
        COMMAND snesrecomp_runtime_abi_test)

    add_executable(snesrecomp_runtime_compact_video_test tests/compact_video_test.c)
    target_link_libraries(snesrecomp_runtime_compact_video_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_compact_video COMMAND snesrecomp_runtime_compact_video_test)

    add_executable(snesrecomp_runtime_audio_timing_test tests/audio_timing_test.c)
    target_link_libraries(snesrecomp_runtime_audio_timing_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_audio_timing COMMAND snesrecomp_runtime_audio_timing_test)

    add_executable(snesrecomp_runtime_snapshot_load_test tests/snapshot_load_test.c)
    target_link_libraries(snesrecomp_runtime_snapshot_load_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_snapshot_load COMMAND snesrecomp_runtime_snapshot_load_test)

    add_executable(snesrecomp_runtime_ppu_diagnostics_test
        tests/ppu_diagnostics_test.c)
    target_link_libraries(snesrecomp_runtime_ppu_diagnostics_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_ppu_diagnostics
        COMMAND snesrecomp_runtime_ppu_diagnostics_test)
    set_tests_properties(snesrecomp_runtime_abi PROPERTIES
        ENVIRONMENT "SNESRECOMP_APU_PROFILE=1")

    add_executable(snesrecomp_runtime_cart_test
        tests/cart_test.c tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_cart_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_cart
        COMMAND snesrecomp_runtime_cart_test)

    add_executable(snesrecomp_runtime_dsp1_test
        tests/dsp1_test.c tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_dsp1_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dsp1
        COMMAND snesrecomp_runtime_dsp1_test)

    add_executable(snesrecomp_runtime_dsp1_storage_test
        tests/dsp1_storage_test.cpp tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_dsp1_storage_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dsp1_storage
        COMMAND snesrecomp_runtime_dsp1_storage_test)

    # Direct projection is normally selected by the consuming port. Build
    # this device explicitly so its protocol is covered without a game image.
    add_executable(snesrecomp_runtime_dsp1_project06_test
        tests/dsp1_project06_test.c tests/runner_event_stub.c src/snes/dsp1_unit.cpp)
    target_compile_definitions(snesrecomp_runtime_dsp1_project06_test PRIVATE
        SNESRECOMP_DSP1_DIRECT_PROJECTION=1)
    target_link_libraries(snesrecomp_runtime_dsp1_project06_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dsp1_project06
        COMMAND snesrecomp_runtime_dsp1_project06_test)

    add_executable(snesrecomp_runtime_rom_test tests/rom_test.c)
    target_link_libraries(snesrecomp_runtime_rom_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_rom
        COMMAND snesrecomp_runtime_rom_test)

    add_executable(snesrecomp_runtime_dma_test
        tests/dma_test.c tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_dma_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dma
        COMMAND snesrecomp_runtime_dma_test)

    add_executable(snesrecomp_runtime_snes_test tests/snes_test.c)
    add_executable(snesrecomp_runtime_input_test tests/input_test.c)
    target_link_libraries(snesrecomp_runtime_input_test PRIVATE snesrecomp_runtime)
    target_include_directories(snesrecomp_runtime_input_test PRIVATE ${SNESRECOMP_RUNNER_PRIVATE_INCLUDE_DIRS})
    add_test(NAME snesrecomp_runtime_input COMMAND snesrecomp_runtime_input_test)
    add_executable(snesrecomp_runtime_boot_protocol_test tests/boot_protocol_test.c)
    target_link_libraries(snesrecomp_runtime_boot_protocol_test PRIVATE snesrecomp_runtime)
    target_include_directories(snesrecomp_runtime_boot_protocol_test PRIVATE ${SNESRECOMP_RUNNER_PRIVATE_INCLUDE_DIRS})
    add_test(NAME snesrecomp_runtime_boot_protocol COMMAND snesrecomp_runtime_boot_protocol_test)
    foreach(_device_test snesrecomp_runtime_input_test snesrecomp_runtime_boot_protocol_test)
        if(MSVC)
            target_compile_options(${_device_test} PRIVATE /W4)
        else()
            target_compile_options(${_device_test} PRIVATE
                -Wall -Wextra -Wpedantic -Wmissing-prototypes -Wstrict-prototypes)
        endif()
    endforeach()
    target_link_libraries(snesrecomp_runtime_snes_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_snes
        COMMAND snesrecomp_runtime_snes_test)

    add_executable(snesrecomp_runtime_apu_test
        tests/apu_test.c tests/apu_sync_stub.c)
    target_link_libraries(snesrecomp_runtime_apu_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_apu
        COMMAND snesrecomp_runtime_apu_test)

    add_executable(snesrecomp_runtime_apu_batch_test
        tests/apu_batch_test.c tests/apu_sync_stub.c)
    target_link_libraries(snesrecomp_runtime_apu_batch_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_apu_batch
        COMMAND snesrecomp_runtime_apu_batch_test)

    add_executable(snesrecomp_runtime_spc_test tests/spc_test.c)
    target_link_libraries(snesrecomp_runtime_spc_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_spc
        COMMAND snesrecomp_runtime_spc_test)

    add_executable(snesrecomp_runtime_dsp_test tests/dsp_test.c)
    target_link_libraries(snesrecomp_runtime_dsp_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dsp
        COMMAND snesrecomp_runtime_dsp_test)

    add_executable(snesrecomp_runtime_audio_shadow_test
        tests/audio_shadow_test.c)
    target_link_libraries(snesrecomp_runtime_audio_shadow_test PRIVATE
        snesrecomp_runtime)
    if(NOT MSVC)
        target_link_libraries(snesrecomp_runtime_audio_shadow_test PRIVATE m)
    endif()
    add_test(NAME snesrecomp_runtime_audio_shadow
        COMMAND snesrecomp_runtime_audio_shadow_test)

    add_executable(snesrecomp_runtime_msu1_test tests/msu1_test.c)
    target_compile_definitions(snesrecomp_runtime_msu1_test PRIVATE
        MSU1_TEST_BASE="${CMAKE_CURRENT_BINARY_DIR}/runtime-msu1-fixture")
    target_link_libraries(snesrecomp_runtime_msu1_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_msu1
        COMMAND snesrecomp_runtime_msu1_test)

    add_executable(snesrecomp_runtime_color_lut_test
        tests/color_lut_test.c)
    target_link_libraries(snesrecomp_runtime_color_lut_test PRIVATE
        snesrecomp_runtime)
    if(NOT MSVC)
        target_link_libraries(snesrecomp_runtime_color_lut_test PRIVATE m)
    endif()
    add_test(NAME snesrecomp_runtime_color_lut
        COMMAND snesrecomp_runtime_color_lut_test)

    add_executable(snesrecomp_runtime_audio_trace_test
        tests/audio_trace_test.c)
    target_compile_definitions(snesrecomp_runtime_audio_trace_test PRIVATE
        AUDIO_TRACE_TEST_WAV="${CMAKE_CURRENT_BINARY_DIR}/runtime-audio-trace.wav"
        AUDIO_TRACE_TEST_JSONL="${CMAKE_CURRENT_BINARY_DIR}/runtime-audio-trace.jsonl")
    target_link_libraries(snesrecomp_runtime_audio_trace_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_audio_trace
        COMMAND snesrecomp_runtime_audio_trace_test)

    add_executable(snesrecomp_runtime_runtime_trace_test
        tests/runtime_trace_test.c tests/apu_sync_stub.c
        src/core/runtime_trace.c)
    target_compile_definitions(snesrecomp_runtime_runtime_trace_test PRIVATE
        SNESRECOMP_TRACE=0
        SNESRECOMP_TRACE_RECORDER=1
        RUNTIME_TRACE_TEST_PATH="${CMAKE_CURRENT_BINARY_DIR}/runtime-trace.jsonl")
    target_link_libraries(snesrecomp_runtime_runtime_trace_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_runtime_trace
        COMMAND snesrecomp_runtime_runtime_trace_test)

    add_executable(snesrecomp_runtime_edge_digest_test
        tests/edge_digest_test.c tests/apu_sync_stub.c)
    target_compile_definitions(snesrecomp_runtime_edge_digest_test PRIVATE
        EDGE_DIGEST_TEST_DIR="${CMAKE_CURRENT_BINARY_DIR}")
    target_link_libraries(snesrecomp_runtime_edge_digest_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_edge_digest
        COMMAND snesrecomp_runtime_edge_digest_test)

    add_executable(snesrecomp_runtime_util_test tests/util_test.c)
    target_link_libraries(snesrecomp_runtime_util_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_util
        COMMAND snesrecomp_runtime_util_test)

    add_executable(snesrecomp_runtime_launcher_test tests/launcher_test.c)
    target_compile_definitions(snesrecomp_runtime_launcher_test PRIVATE
        LAUNCHER_TEST_ROM="${CMAKE_CURRENT_BINARY_DIR}/runtime-launcher.sfc")
    target_link_libraries(snesrecomp_runtime_launcher_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_launcher
        COMMAND snesrecomp_runtime_launcher_test)

    add_executable(snesrecomp_runtime_keybinds_test tests/keybinds_test.c)
    target_compile_definitions(snesrecomp_runtime_keybinds_test PRIVATE
        KEYBINDS_TEST_EXE="${CMAKE_CURRENT_BINARY_DIR}/runtime-test-runner"
        KEYBINDS_TEST_INI="${CMAKE_CURRENT_BINARY_DIR}/keybinds.ini")
    target_link_libraries(snesrecomp_runtime_keybinds_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_keybinds
        COMMAND snesrecomp_runtime_keybinds_test)

    add_executable(snesrecomp_runtime_cpu_state_test tests/cpu_state_test.c)
    target_link_libraries(snesrecomp_runtime_cpu_state_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_cpu_state
        COMMAND snesrecomp_runtime_cpu_state_test)

    # The same contract with the bus specialisation on: the test's own calls and
    # the unit under test both go through the bank-zero entry points and the
    # inline low-RAM reads (runtime_config.h, SNESRECOMP_FAST_BUS).
    add_executable(snesrecomp_runtime_cpu_state_fast_bus_test
        tests/cpu_state_test.c src/core/cpu_state.c)
    target_compile_definitions(snesrecomp_runtime_cpu_state_fast_bus_test PRIVATE
        SNESRECOMP_FAST_BUS=2)
    target_link_libraries(snesrecomp_runtime_cpu_state_fast_bus_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_cpu_state_fast_bus
        COMMAND snesrecomp_runtime_cpu_state_fast_bus_test)

    # Exercise the threaded handler guard with the unnamed activation ABI.
    add_executable(snesrecomp_runtime_threaded_test
        tests/cpu_state_test.c src/core/cpu_state.c)
    target_compile_definitions(snesrecomp_runtime_threaded_test PRIVATE
        SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
        SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0)
    target_link_libraries(snesrecomp_runtime_threaded_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_threaded COMMAND snesrecomp_runtime_threaded_test)

    # Link real entry, driver, registry, memory and RTS code with the
    # shipping ABI. A synthetic dispatch table supplies the generated bodies.
    add_executable(snesrecomp_runtime_indexed_guard_test
        tests/indexed_guard_test.c src/core/cpu_state.c src/core/paired_tail.c
        src/core/common_cpu_infra.c src/core/call_boundary.c src/core/return_boundary.c)
    target_compile_definitions(snesrecomp_runtime_indexed_guard_test PRIVATE
        SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
        SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS=1 SNESRECOMP_FAST_BUS=2
        SNESRECOMP_FAST_WRAM_CALLS=1 SNESRECOMP_BLOCK_TRACE_MODE=2
        SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0 SNESRECOMP_WATCHDOG=0
        SNESRECOMP_COUNT_WATCHDOG_HEADERS=0)
    target_link_libraries(snesrecomp_runtime_indexed_guard_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_indexed_guard COMMAND snesrecomp_runtime_indexed_guard_test)

    # Generated byte offers use LATEST, explicit byte checkpoints use FULL.
    foreach(stream ipl_stream ipl_checkpoint word_stream_paged)
        set(stream_target snesrecomp_runtime_${stream}_test)
        add_executable(${stream_target} tests/ipl_stream_test.c src/core/cpu_state.c
            src/core/common_cpu_infra.c src/core/common_rtl.c src/snes/apu.c src/snes/snes.c)
        target_compile_definitions(${stream_target} PRIVATE
            SNESRECOMP_PLATFORM_HOOKS=1 SNESRECOMP_APU_IPL_BYTES=1 SNESRECOMP_REMOTE_APU_POLLS=1
            SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
            SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS=1 SNESRECOMP_FAST_BUS=2
            SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0
            SNESRECOMP_WATCHDOG=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0)
        if(stream STREQUAL "ipl_checkpoint")
            target_sources(${stream_target} PRIVATE src/snes/cart.c)
            target_compile_definitions(${stream_target} PRIVATE SNESRECOMP_BLOCK_TRACE_MODE=0
                SNESRECOMP_BLOCK_TRACE_AUX=1 SNESRECOMP_BLOCK_TRACE_CAPACITY=64
                SNESRECOMP_ROM_PAGING=1 SNESRECOMP_ROM_PEEK=1)
        elseif(stream STREQUAL "word_stream_paged")
            target_sources(${stream_target} PRIVATE src/snes/cart.c)
            target_compile_definitions(${stream_target} PRIVATE SNESRECOMP_BLOCK_TRACE_MODE=1
                SNESRECOMP_ROM_PAGING=1 SNESRECOMP_ROM_PEEK=1)
        else()
            target_compile_definitions(${stream_target} PRIVATE SNESRECOMP_BLOCK_TRACE_MODE=2)
        endif()
        target_link_libraries(${stream_target} PRIVATE snesrecomp_runtime)
        add_test(NAME snesrecomp_runtime_${stream} COMMAND ${stream_target})
        set_tests_properties(snesrecomp_runtime_${stream} PROPERTIES ENVIRONMENT "SNESRECOMP_APU_PROFILE=0")
    endforeach()

    if(SNESRECOMP_SUPERFX)
        add_executable(snesrecomp_runtime_gsu_timing_test tests/gsu_timing_test.c)
        target_include_directories(snesrecomp_runtime_gsu_timing_test PRIVATE
            ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
        add_test(NAME snesrecomp_runtime_gsu_timing COMMAND snesrecomp_runtime_gsu_timing_test)

        add_executable(snesrecomp_runtime_gsu_pixel_test tests/gsu_pixel_test.c)
        target_include_directories(snesrecomp_runtime_gsu_pixel_test PRIVATE
            ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS} ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
        target_compile_definitions(snesrecomp_runtime_gsu_pixel_test PRIVATE SNESRECOMP_SUPERFX=1)
        add_test(NAME snesrecomp_runtime_gsu_pixel COMMAND snesrecomp_runtime_gsu_pixel_test)

        add_executable(snesrecomp_runtime_gsu_pixel_clipped_test tests/gsu_pixel_test.c)
        target_include_directories(snesrecomp_runtime_gsu_pixel_clipped_test PRIVATE
            ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS} ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
        target_compile_definitions(snesrecomp_runtime_gsu_pixel_clipped_test PRIVATE
            SNESRECOMP_SUPERFX=1 SNESRECOMP_GSU_CLIP_PLOT_HEIGHT=1)
        add_test(NAME snesrecomp_runtime_gsu_pixel_clipped COMMAND snesrecomp_runtime_gsu_pixel_clipped_test)

        foreach(storage IN ITEMS resident paged paged_no_peek paged_words shadow)
            set(bus_target snesrecomp_runtime_gsu_bus_${storage})
            # Compile the latch and mapper with the same storage hooks.
            add_executable(${bus_target} tests/gsu_bus_test.c src/snes/gsu.c
                src/core/cpu_state.c src/core/common_rtl.c
                src/snes/apu.c src/snes/cart.c src/snes/ppu.c src/snes/snes.c)
            target_include_directories(${bus_target} PRIVATE ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
            target_compile_definitions(${bus_target} PRIVATE
                SNESRECOMP_PLATFORM_HOOKS=1 SNESRECOMP_FAST_BUS_DSP1_WORDS=1)
            if(storage MATCHES "^paged")
                target_compile_definitions(${bus_target} PRIVATE
                    SNESRECOMP_FAST_BUS=2 SNESRECOMP_ROM_PAGING=1)
                if(NOT storage STREQUAL "paged_no_peek")
                    target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_PEEK=1)
                endif()
                if(storage STREQUAL "paged_words")
                    target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_WORD_ACCESS=1)
                endif()
            elseif(storage STREQUAL "shadow")
                target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_SHADOW=1)
            endif()
            target_link_libraries(${bus_target} PRIVATE snesrecomp_runtime)
            add_test(NAME ${bus_target} COMMAND ${bus_target})
        endforeach()
    endif()

    # Exercise row hints through the channel, runner mutations and video checkpoints.
    add_executable(snesrecomp_runtime_dma_rows_test tests/dma_rows_test.c
        src/runner/runner.c src/core/common_rtl.c src/snes/dma.c src/snes/ppu.c
        src/snes/snes.c src/snes/apu.c)
    target_include_directories(snesrecomp_runtime_dma_rows_test PRIVATE
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_dma_rows_test PRIVATE SNESRECOMP_PLATFORM_HOOKS=1)
    target_link_libraries(snesrecomp_runtime_dma_rows_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_dma_rows COMMAND snesrecomp_runtime_dma_rows_test)

    # Cross storage representations and observer paths without a game fixture.
    # Use the same byte-level oracles with the shortcuts enabled and disabled.
    foreach(storage IN ITEMS resident paged)
        if(storage STREQUAL "paged")
            set(paging 1)
        else()
            set(paging 0)
        endif()
        foreach(variant IN ITEMS 0 1 spans)
            set(hdma_target snesrecomp_runtime_hdma_storage_${storage}_${variant})
            if(variant STREQUAL "spans")
                set(pairs 1)
                set(spans 1)
            else()
                set(pairs ${variant})
                set(spans 0)
            endif()
            add_executable(${hdma_target} tests/hdma_storage_test.c src/snes/ppu.c)
            target_include_directories(${hdma_target} PRIVATE ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
            target_compile_definitions(${hdma_target} PRIVATE SNESRECOMP_PLATFORM_HOOKS=1
                SNESRECOMP_ROM_PAGING=${paging} SNESRECOMP_HDMA_WORD_WRITES=${pairs}
                SNESRECOMP_HDMA_REPEAT_FAST=1 SNESRECOMP_HDMA_MATRIX_PLAN=1
                SNESRECOMP_HDMA_MATRIX_SPANS=${spans})
            if(paging AND spans)
                target_compile_definitions(${hdma_target} PRIVATE SNESRECOMP_ROM_WORD_ACCESS=1)
            endif()
            target_link_libraries(${hdma_target} PRIVATE snesrecomp_runtime)
            add_test(NAME ${hdma_target} COMMAND ${hdma_target})
        endforeach()
    endforeach()

    foreach(storage IN ITEMS resident paged shadow paged_byte_dsp paged_words paged_words_shared paged_words_lorom)
        set(bus_target snesrecomp_runtime_cpu_paged_bus_${storage})
        add_executable(${bus_target} tests/cpu_paged_bus_test.c tests/cpu_paged_bus_cpp.cpp src/core/cpu_state.c)
        target_include_directories(${bus_target} PRIVATE ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
        target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_PLATFORM_HOOKS=1 SNESRECOMP_FAST_BUS=2)
        if(storage STREQUAL "paged_words_lorom")
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_FAST_BUS_DSP1_WORDS=1)
        else()
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_FAST_BUS_HIROM_SIZE=0x80000)
        endif()
        if(storage MATCHES "^paged")
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_PAGING=1)
        else()
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_PAGING=0)
        endif()
        if(storage STREQUAL "shadow")
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_ROM_SHADOW=1)
        endif()
        if(storage MATCHES "^paged_words")
            target_compile_definitions(${bus_target} PRIVATE
                SNESRECOMP_ROM_WORD_ACCESS=1 SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_ROM_PEEK=1)
        endif()
        if(storage STREQUAL "paged_words_shared")
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_SHARED_BUS=1)
        endif()
        if(storage STREQUAL "paged_byte_dsp")
            target_compile_definitions(${bus_target} PRIVATE SNESRECOMP_FAST_BUS_DSP1_WORDS=0)
        endif()
        target_link_libraries(${bus_target} PRIVATE snesrecomp_runtime)
        add_test(NAME ${bus_target} COMMAND ${bus_target})
    endforeach()

    add_executable(snesrecomp_runtime_cpu_boot_protocol_test tests/cpu_boot_protocol_test.c)
    target_link_libraries(snesrecomp_runtime_cpu_boot_protocol_test PRIVATE snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_cpu_boot_protocol COMMAND snesrecomp_runtime_cpu_boot_protocol_test)

    # Which accesses run a callback of the game module, and which of them the
    # bus functions of promoted bodies refuse.
    add_executable(snesrecomp_runtime_promoted_host_test tests/promoted_host_test.c)
    target_link_libraries(snesrecomp_runtime_promoted_host_test PRIVATE snesrecomp_runtime)
    target_include_directories(snesrecomp_runtime_promoted_host_test PRIVATE
        ${SNESRECOMP_RUNNER_PRIVATE_INCLUDE_DIRS} "${CMAKE_CURRENT_SOURCE_DIR}/src")
    add_test(NAME snesrecomp_runtime_promoted_host COMMAND snesrecomp_runtime_promoted_host_test)

    # Compare outlined call setup/cleanup against the former inline envelope,
    # both with probes compiled out and with deep/recorder probes enabled.
    foreach(call_mode IN ITEMS 0 1 fast_bus wram_calls)
        set(call_target snesrecomp_runtime_call_boundary_${call_mode}_test)
        add_executable(${call_target}
            tests/call_boundary_test.c src/core/call_boundary.c)
        target_include_directories(${call_target} PRIVATE
            ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
        target_compile_definitions(${call_target} PRIVATE SNESRECOMP_PROMOTED=0)
        if(call_mode STREQUAL "fast_bus" OR call_mode STREQUAL "wram_calls")
            target_compile_definitions(${call_target} PRIVATE
                SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0
                SNESRECOMP_FAST_BUS=2 SNESRECOMP_COMPACT_SHIPPING=1)
        else()
            target_compile_definitions(${call_target} PRIVATE
                SNESRECOMP_TRACE=${call_mode} SNESRECOMP_TRACE_RECORDER=${call_mode})
        endif()
        if(call_mode STREQUAL "wram_calls")
            target_compile_definitions(${call_target} PRIVATE SNESRECOMP_FAST_WRAM_CALLS=1)
        endif()
        if(MSVC)
            target_compile_options(${call_target} PRIVATE /W4)
        else()
            target_compile_options(${call_target} PRIVATE
                -Wall -Wextra -Wpedantic -Werror -Wmissing-prototypes -Wstrict-prototypes)
        endif()
        add_test(NAME snesrecomp_runtime_call_boundary_${call_mode}
            COMMAND ${call_target})
    endforeach()

    foreach(return_trace IN ITEMS 0 1)
        set(return_target snesrecomp_runtime_return_boundary_${return_trace}_test)
        add_executable(${return_target}
            tests/return_boundary_test.c src/core/return_boundary.c)
        target_include_directories(${return_target} PRIVATE
            ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
        target_compile_definitions(${return_target} PRIVATE SNESRECOMP_TRACE=${return_trace})
        if(MSVC)
            target_compile_options(${return_target} PRIVATE /W4)
        else()
            target_compile_options(${return_target} PRIVATE
                -Wall -Wextra -Wpedantic -Werror -Wmissing-prototypes -Wstrict-prototypes)
        endif()
        add_test(NAME snesrecomp_runtime_return_boundary_${return_trace}
            COMMAND ${return_target})
    endforeach()

    add_executable(snesrecomp_runtime_dispatch_diagnostics_test
        tests/dispatch_diagnostics_test.c)
    target_include_directories(snesrecomp_runtime_dispatch_diagnostics_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS})
    if(MSVC)
        target_compile_options(snesrecomp_runtime_dispatch_diagnostics_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_dispatch_diagnostics_test PRIVATE
            -Wall -Wextra -Wpedantic -Werror -Wmissing-prototypes -Wstrict-prototypes)
    endif()
    add_test(NAME snesrecomp_runtime_dispatch_diagnostics
        COMMAND snesrecomp_runtime_dispatch_diagnostics_test)

    add_executable(snesrecomp_runtime_cpu_infra_test
        tests/cpu_infra_test.c src/core/common_cpu_infra.c src/core/paired_tail.c
        src/core/call_boundary.c src/core/return_boundary.c
        src/runner/runner_game_module.c src/snes/saveload.c)
    target_include_directories(snesrecomp_runtime_cpu_infra_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_cpu_infra_test PRIVATE
        SNESRECOMP_PROMOTED=0
        SNESRECOMP_WATCHDOG=0 SNESRECOMP_TRACE=0 SNESRECOMP_REVERSE_DEBUG=0)
    if(MSVC)
        target_compile_options(snesrecomp_runtime_cpu_infra_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_cpu_infra_test PRIVATE
            -Wall -Wextra -Wpedantic)
    endif()
    add_test(NAME snesrecomp_runtime_cpu_infra
        COMMAND snesrecomp_runtime_cpu_infra_test)

    # Exercise indexed-call fallbacks with real paired-tail ownership.
    get_target_property(_cpu_infra_sources snesrecomp_runtime_cpu_infra_test SOURCES)
    add_executable(snesrecomp_runtime_cpu_infra_compact_test ${_cpu_infra_sources})
    target_include_directories(snesrecomp_runtime_cpu_infra_compact_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_cpu_infra_compact_test PRIVATE
        SNESRECOMP_PROMOTED=0
        SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_WATCHDOG=0 SNESRECOMP_TRACE=0
        SNESRECOMP_TRACE_RECORDER=0 SNESRECOMP_REVERSE_DEBUG=0)
    add_test(NAME snesrecomp_runtime_cpu_infra_compact
        COMMAND snesrecomp_runtime_cpu_infra_compact_test)

    # Keep the auxiliary-register contract alongside PC-only loop history.
    foreach(_clock IN ITEMS clock clock_coarse clock_coarse_owned clock_loop)
        set(_clock_target snesrecomp_runtime_cpu_infra_${_clock}_test)
        add_executable(${_clock_target} ${_cpu_infra_sources})
        target_include_directories(${_clock_target} PRIVATE
            ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
            ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
        target_compile_definitions(${_clock_target} PRIVATE
            SNESRECOMP_PROMOTED=0 SNESRECOMP_WATCHDOG=0 SNESRECOMP_TRACE=0
            SNESRECOMP_REVERSE_DEBUG=0 SNESRECOMP_BLOCK_CLOCK_HINTS=1
            SNESRECOMP_NESTED_BLOCK_OBSERVER=1 SNESRECOMP_BLOCK_CLOCK_INLINE=1)
        add_test(NAME snesrecomp_runtime_cpu_infra_${_clock} COMMAND ${_clock_target})
    endforeach()
    target_compile_definitions(snesrecomp_runtime_cpu_infra_clock_coarse_test PRIVATE
        TEST_COARSE_CLOCK=1)
    target_compile_definitions(snesrecomp_runtime_cpu_infra_clock_coarse_owned_test PRIVATE
        TEST_COARSE_CLOCK=1 TEST_OWNED_COARSE_CLOCK=1)
    target_compile_definitions(snesrecomp_runtime_cpu_infra_clock_loop_test PRIVATE
        SNESRECOMP_BLOCK_CLOCK_LOOPS=1 SNESRECOMP_BLOCK_TRACE_AUX=0
        SNESRECOMP_BLOCK_CLOCK_WINDOWS=1 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0
        SNESRECOMP_BLOCK_TRACE_CAPACITY=64)

    # The same contract with the diagnostic watchdog compiled in, and a small
    # loop-header budget so its trip is exercised.
    add_executable(snesrecomp_runtime_cpu_infra_watchdog_test
        tests/cpu_infra_test.c src/core/common_cpu_infra.c src/core/paired_tail.c
        src/core/call_boundary.c src/core/return_boundary.c
        src/runner/runner_game_module.c src/snes/saveload.c)
    target_include_directories(snesrecomp_runtime_cpu_infra_watchdog_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_cpu_infra_watchdog_test PRIVATE
        SNESRECOMP_PROMOTED=0
        SNESRECOMP_WATCHDOG=1 SNESRECOMP_WATCHDOG_LOOP_HEADER_LIMIT=64
        SNESRECOMP_TRACE=0 SNESRECOMP_REVERSE_DEBUG=0)
    if(MSVC)
        target_compile_options(snesrecomp_runtime_cpu_infra_watchdog_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_cpu_infra_watchdog_test PRIVATE
            -Wall -Wextra -Wpedantic)
    endif()
    add_test(NAME snesrecomp_runtime_cpu_infra_watchdog
        COMMAND snesrecomp_runtime_cpu_infra_watchdog_test)

    add_executable(snesrecomp_runtime_diagnostic_test
        tests/diagnostic_test.c src/core/diagnostic.c)
    target_include_directories(snesrecomp_runtime_diagnostic_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_diagnostic_test PRIVATE
        SNESRECOMP_TRACE=0 SNESRECOMP_REVERSE_DEBUG=0)
    if(MSVC)
        target_compile_options(snesrecomp_runtime_diagnostic_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_diagnostic_test PRIVATE
            -Wall -Wextra -Wpedantic)
    endif()
    add_test(NAME snesrecomp_runtime_diagnostic
        COMMAND snesrecomp_runtime_diagnostic_test)

    add_executable(snesrecomp_runtime_cpu_trace_test
        tests/cpu_trace_test.c src/core/cpu_trace.c)
    target_include_directories(snesrecomp_runtime_cpu_trace_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    target_compile_definitions(snesrecomp_runtime_cpu_trace_test PRIVATE
        SNESRECOMP_TRACE=1 SNESRECOMP_REVERSE_DEBUG=0)
    if(MSVC)
        target_compile_options(snesrecomp_runtime_cpu_trace_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_cpu_trace_test PRIVATE
            -Wall -Wextra -Wpedantic)
    endif()
    add_test(NAME snesrecomp_runtime_cpu_trace
        COMMAND snesrecomp_runtime_cpu_trace_test)

    add_executable(snesrecomp_runtime_spc_upload_test
        tests/spc_upload_test.c src/support/spc_upload.c)
    target_include_directories(snesrecomp_runtime_spc_upload_test PRIVATE
        ${SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS}
        ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
    if(MSVC)
        target_compile_options(snesrecomp_runtime_spc_upload_test PRIVATE /W4)
    else()
        target_compile_options(snesrecomp_runtime_spc_upload_test PRIVATE
            -Wall -Wextra -Wpedantic)
    endif()
    add_test(NAME snesrecomp_runtime_spc_upload
        COMMAND snesrecomp_runtime_spc_upload_test)

    add_executable(snesrecomp_runtime_support_test tests/support_test.c)
    target_link_libraries(snesrecomp_runtime_support_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_support
        COMMAND snesrecomp_runtime_support_test)

    add_executable(snesrecomp_runtime_sha256_test tests/sha256_test.c)
    target_link_libraries(snesrecomp_runtime_sha256_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_sha256
        COMMAND snesrecomp_runtime_sha256_test)

    add_executable(snesrecomp_runtime_input_replay_test
        tests/input_replay_test.c)
    target_link_libraries(snesrecomp_runtime_input_replay_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_input_replay
        COMMAND snesrecomp_runtime_input_replay_test)

    add_executable(snesrecomp_runtime_ppu_test
        tests/ppu_test.c tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_ppu_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_ppu
        COMMAND snesrecomp_runtime_ppu_test)
    add_test(NAME snesrecomp_runtime_capture_tiles
        COMMAND snesrecomp_runtime_ppu_test --capture-tiles)

    add_executable(snesrecomp_runtime_mode7_override_test
        tests/mode7_override_test.c tests/runner_event_stub.c)
    target_link_libraries(snesrecomp_runtime_mode7_override_test PRIVATE
        snesrecomp_runtime)
    add_test(NAME snesrecomp_runtime_mode7_override
        COMMAND snesrecomp_runtime_mode7_override_test)

    set(_SNESRECOMP_PRIVATE_CONTRACT_TESTS
        snesrecomp_runtime_saveload_test
        snesrecomp_runtime_contract_test
        snesrecomp_runtime_abi_test
        snesrecomp_runtime_audio_timing_test
        snesrecomp_runtime_compact_video_test
        snesrecomp_runtime_snapshot_load_test
        snesrecomp_runtime_cart_test
        snesrecomp_runtime_dsp1_test
        snesrecomp_runtime_dsp1_storage_test
        snesrecomp_runtime_dsp1_project06_test
        snesrecomp_runtime_rom_test
        snesrecomp_runtime_dma_test
        snesrecomp_runtime_snes_test
        snesrecomp_runtime_apu_test
        snesrecomp_runtime_apu_batch_test
        snesrecomp_runtime_spc_test
        snesrecomp_runtime_dsp_test
        snesrecomp_runtime_audio_shadow_test
        snesrecomp_runtime_msu1_test
        snesrecomp_runtime_color_lut_test
        snesrecomp_runtime_audio_trace_test
        snesrecomp_runtime_runtime_trace_test
        snesrecomp_runtime_edge_digest_test
        snesrecomp_runtime_util_test
        snesrecomp_runtime_launcher_test
        snesrecomp_runtime_keybinds_test
        snesrecomp_runtime_cpu_state_test
        snesrecomp_runtime_cpu_state_fast_bus_test
        snesrecomp_runtime_threaded_test
        snesrecomp_runtime_indexed_guard_test
        snesrecomp_runtime_ipl_stream_test
        snesrecomp_runtime_ipl_checkpoint_test
        snesrecomp_runtime_word_stream_paged_test
        snesrecomp_runtime_support_test
        snesrecomp_runtime_sha256_test
        snesrecomp_runtime_ppu_test
        snesrecomp_runtime_mode7_override_test)
    foreach(_target IN LISTS _SNESRECOMP_PRIVATE_CONTRACT_TESTS)
        target_include_directories(${_target} PRIVATE
            ${SNESRECOMP_RUNTIME_PRIVATE_INCLUDE_DIRS})
        if(NOT SNESRECOMP_PPU_BIT_WORD_BITS STREQUAL "auto")
            target_compile_definitions(${_target} PRIVATE
                SNESRECOMP_PPU_BIT_WORD_BITS=${SNESRECOMP_PPU_BIT_WORD_BITS})
        endif()
    endforeach()

    # These focused tests compile selected private implementation units instead
    # of linking the complete archive and must use the same private layout.
    if(NOT SNESRECOMP_PPU_BIT_WORD_BITS STREQUAL "auto")
        foreach(_target
                snesrecomp_runtime_cpu_infra_test
                snesrecomp_runtime_cpu_infra_watchdog_test
                snesrecomp_runtime_cpu_infra_compact_test
                snesrecomp_runtime_cpu_infra_clock_test
                snesrecomp_runtime_cpu_infra_clock_coarse_test
                snesrecomp_runtime_cpu_infra_clock_coarse_owned_test
                snesrecomp_runtime_cpu_infra_clock_loop_test
                snesrecomp_runtime_diagnostic_test
                snesrecomp_runtime_cpu_trace_test
                snesrecomp_runtime_spc_upload_test)
            target_compile_definitions(${_target} PRIVATE
                SNESRECOMP_PPU_BIT_WORD_BITS=${SNESRECOMP_PPU_BIT_WORD_BITS})
        endforeach()
    endif()

    add_test(NAME snesrecomp_runtime_installed_consumer
        COMMAND ${CMAKE_COMMAND}
            -DRUNTIME_BUILD_DIR=${CMAKE_CURRENT_BINARY_DIR}
            -DRUNTIME_SOURCE_DIR=${CMAKE_CURRENT_SOURCE_DIR}
            -DRUNTIME_TEST_CONFIG=$<CONFIG>
            -P ${CMAKE_CURRENT_SOURCE_DIR}/tests/install_consumer_test.cmake)

    add_test(NAME snesrecomp_runtime_cxx_language_guard
        COMMAND ${CMAKE_COMMAND}
            -DTEST_ROOT=${CMAKE_CURRENT_BINARY_DIR}/c-only-guard-test
            -DRUNNER_CMAKE=${CMAKE_CURRENT_SOURCE_DIR}/runner.cmake
            -P ${CMAKE_CURRENT_SOURCE_DIR}/tests/cxx_language_guard_test.cmake)
endif()
