# Standalone build for the C++ kernels.
#
# The kernels are also compiled by Cargo (see crates/arena-kernels/build.rs),
# which is how the platform actually consumes them. This file exists so the C++
# can be built, tested and profiled without a Rust toolchain in the loop.
cmake_minimum_required(VERSION 3.20)
project(arena_kernels CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

add_library(arena_kernels STATIC src/fills.cpp src/metrics.cpp)
target_include_directories(arena_kernels PUBLIC include)
target_compile_options(arena_kernels PRIVATE -O2 -Wall -Wextra)

enable_testing()
add_executable(kernel_tests test/kernel_tests.cpp)
target_link_libraries(kernel_tests PRIVATE arena_kernels)
add_test(NAME kernel_tests COMMAND kernel_tests)
