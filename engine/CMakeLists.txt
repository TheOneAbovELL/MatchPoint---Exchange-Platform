cmake_minimum_required(VERSION 3.22)
project(matchpoint_engine LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS ON)  # __int128 in the cost-basis arithmetic
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)
if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Release)
endif()

option(MP_SANITIZE "Build with AddressSanitizer and UndefinedBehaviorSanitizer" OFF)
option(MP_TSAN "Build with ThreadSanitizer" OFF)
option(MP_FAULT_INJECTION "Compile in crash points for the recovery tests" OFF)
option(MP_BUILD_TESTS "Build the unit tests" ON)
option(MP_BUILD_BENCHMARKS "Build the benchmark harness" ON)

find_package(Threads REQUIRED)
find_package(Protobuf REQUIRED)
find_package(gRPC CONFIG REQUIRED)

# ---- generated contract ---------------------------------------------------
set(PROTO_ROOT ${CMAKE_CURRENT_SOURCE_DIR}/../proto)
set(GENERATED ${CMAKE_CURRENT_BINARY_DIR}/generated)
set(PROTO_FILE ${PROTO_ROOT}/engine/v1/engine.proto)
set(PROTO_OUTPUT
    ${GENERATED}/engine/v1/engine.pb.cc ${GENERATED}/engine/v1/engine.grpc.pb.cc)
file(MAKE_DIRECTORY ${GENERATED})
add_custom_command(
  OUTPUT ${PROTO_OUTPUT}
  COMMAND $<TARGET_FILE:protobuf::protoc>
          -I ${PROTO_ROOT}
          --cpp_out=${GENERATED}
          --grpc_out=${GENERATED}
          --plugin=protoc-gen-grpc=$<TARGET_FILE:gRPC::grpc_cpp_plugin>
          ${PROTO_FILE}
  DEPENDS ${PROTO_FILE}
  COMMENT "Generating the engine contract")

add_library(mp_contract STATIC ${PROTO_OUTPUT})
target_include_directories(mp_contract SYSTEM PUBLIC ${GENERATED})
target_link_libraries(mp_contract PUBLIC protobuf::libprotobuf gRPC::grpc++)

# ---- flags ----------------------------------------------------------------
add_library(mp_flags INTERFACE)
target_compile_options(mp_flags INTERFACE -Wall -Wextra -Wshadow -Wnon-virtual-dtor -Wno-unused-parameter)
if(MP_SANITIZE)
  target_compile_options(mp_flags INTERFACE -fsanitize=address,undefined -fno-omit-frame-pointer -fno-sanitize-recover=all)
  target_link_options(mp_flags INTERFACE -fsanitize=address,undefined)
endif()
if(MP_TSAN)
  target_compile_options(mp_flags INTERFACE -fsanitize=thread -fno-omit-frame-pointer)
  target_link_options(mp_flags INTERFACE -fsanitize=thread)
endif()
if(MP_FAULT_INJECTION)
  target_compile_definitions(mp_flags INTERFACE MP_FAULT_INJECTION)
endif()

# ---- engine ---------------------------------------------------------------
add_library(mp_core STATIC
  src/orderbook/order_book.cpp
  src/ledger/ledger.cpp
  src/ledger/invariants.cpp
  src/domain/state.cpp
  src/domain/state_snapshot.cpp
  src/matching/planner.cpp
  src/persistence/wal.cpp
  src/persistence/snapshot_store.cpp
  src/engine.cpp)
target_include_directories(mp_core PUBLIC include)
target_link_libraries(mp_core PUBLIC mp_contract Threads::Threads PRIVATE mp_flags)
if(MP_FAULT_INJECTION)
  target_compile_definitions(mp_core PUBLIC MP_FAULT_INJECTION)
endif()

add_executable(matchpoint-engine src/rpc/main.cpp src/rpc/service.cpp)
target_link_libraries(matchpoint-engine PRIVATE mp_core mp_flags)

add_executable(matchpoint-walctl tools/walctl.cpp)
target_link_libraries(matchpoint-walctl PRIVATE mp_core mp_flags)

if(MP_BUILD_BENCHMARKS)
  add_executable(matchpoint-bench benchmarks/bench.cpp)
  target_link_libraries(matchpoint-bench PRIVATE mp_core mp_flags)
endif()

if(MP_BUILD_TESTS)
  enable_testing()
  find_package(GTest REQUIRED)
  include(GoogleTest)
  add_executable(engine_tests
    tests/matching_test.cpp
    tests/ledger_test.cpp
    tests/persistence_test.cpp
    tests/concurrency_test.cpp
    tests/random_test.cpp)
  target_link_libraries(engine_tests PRIVATE mp_core mp_flags GTest::gtest GTest::gtest_main)
  gtest_discover_tests(engine_tests DISCOVERY_TIMEOUT 60)
endif()
