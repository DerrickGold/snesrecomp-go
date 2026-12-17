cmake_minimum_required(VERSION 3.20)
project(AutoHook LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_compile_definitions(
  SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
  SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS=1 SNESRECOMP_FAST_BUS=2
  SNESRECOMP_FAST_WRAM_CALLS=1 SNESRECOMP_BLOCK_TRACE_MODE=2
  SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0 SNESRECOMP_WATCHDOG=0
  SNESRECOMP_COUNT_WATCHDOG_HEADERS=0)
add_subdirectory("${RUNTIME}" runtime)
enable_testing()
foreach(kind native packed entered_native entered_packed)
  add_executable(hook_${kind} fixture.c
      "${GEN}/${kind}/bank00_v2.c"
      "${GEN}/${kind}/compact_v2.c"
      "${GEN}/${kind}/dispatch_v2.c")
  target_link_libraries(hook_${kind} PRIVATE snesrecomp_runtime)
  # Exercise a C owner beside its hook definitions and the ordinary
  # compact_v2.c owner in the same test suite.
  if(kind STREQUAL "entered_native")
    target_compile_definitions(hook_${kind} PRIVATE SNESRECOMP_SCRIPT_OWNER_EXTERNAL=1)
    target_include_directories(hook_${kind} PRIVATE "${GEN}/${kind}")
  endif()
  set_property(TARGET hook_${kind} PROPERTY LINKER_LANGUAGE CXX)
  add_test(NAME ${kind} COMMAND hook_${kind})
endforeach()
