cmake_minimum_required(VERSION 3.20)
project(sp_native LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

add_library(sp_native SHARED
    src/silver_cue.cpp
    src/spatial_locator.cpp
    src/wasapi_loopback_win.cpp
    src/c_api.cpp
)

target_include_directories(sp_native
    PUBLIC
        ${CMAKE_CURRENT_SOURCE_DIR}/include
    PRIVATE
        ${CMAKE_CURRENT_SOURCE_DIR}/src
)

target_compile_definitions(sp_native PRIVATE SP_NATIVE_BUILD=1)

if(MSVC)
    target_compile_options(sp_native PRIVATE /O2 /arch:AVX2 /W4 /WX /EHsc)
    target_link_libraries(sp_native PRIVATE ole32 mmdevapi)
    set_target_properties(sp_native PROPERTIES OUTPUT_NAME "sp_native" PREFIX "")
else()
    target_compile_options(sp_native PRIVATE -O3 -fPIC -Wall -Wextra -Werror -pthread)
    target_link_options(sp_native PRIVATE -pthread)
endif()
