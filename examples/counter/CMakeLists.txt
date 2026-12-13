cmake_minimum_required(VERSION 3.20)
project(SnesCounter LANGUAGES C CXX)

option(COMPACT_CODE "Use compact generation for the example" OFF)
find_program(GO_EXECUTABLE go REQUIRED)
get_filename_component(TOOLCHAIN_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../.." ABSOLUTE)
set(BUILD_TESTING OFF CACHE BOOL "Skip the runner's own tests")
add_subdirectory("${TOOLCHAIN_ROOT}/runtime" runtime EXCLUDE_FROM_ALL)

# Generate during configuration so the source list includes every bank and
# any shared compact helpers. All outputs stay under the build directory.
set(work "${CMAKE_CURRENT_BINARY_DIR}/game")
file(MAKE_DIRECTORY "${work}")
set_property(DIRECTORY APPEND PROPERTY CMAKE_CONFIGURE_DEPENDS
    "${CMAKE_CURRENT_SOURCE_DIR}/mkrom.go"
    "${CMAKE_CURRENT_SOURCE_DIR}/recomp/bank00.cfg")
execute_process(
    COMMAND "${GO_EXECUTABLE}" run ./examples/counter/mkrom.go "${work}/game.sfc"
    WORKING_DIRECTORY "${TOOLCHAIN_ROOT}" COMMAND_ERROR_IS_FATAL ANY)
if(COMPACT_CODE)
    set(compact --compact-code)
endif()
execute_process(
    COMMAND "${GO_EXECUTABLE}" run ./cmd/snesbuild regen
            --root "${work}" --cfg-dir "${CMAKE_CURRENT_SOURCE_DIR}/recomp"
            ${compact}
    WORKING_DIRECTORY "${TOOLCHAIN_ROOT}" COMMAND_ERROR_IS_FATAL ANY)

file(GLOB generated "${work}/src/gen/*.c")
set(adapter "${TOOLCHAIN_ROOT}/runtime/examples/minimal_game")
add_executable(counter main.c "${adapter}/game_module.c" ${generated})
target_include_directories(counter PRIVATE "${adapter}" "${work}/recomp")
target_link_libraries(counter PRIVATE snesrecomp::runtime)

enable_testing()
add_test(NAME counter COMMAND counter "${work}/game.sfc")
