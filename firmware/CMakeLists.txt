cmake_minimum_required(VERSION 3.20)

# The Interstate 75 W (RP2350) is wired like a Pico 2 W: same flash, same
# pins to the WiFi chip.
set(PICO_BOARD pico2_w)
set(PICO_SDK_PATH ${CMAKE_CURRENT_LIST_DIR}/../third_party/pico-sdk)
include(${PICO_SDK_PATH}/external/pico_sdk_import.cmake)

project(i75 C CXX ASM)
set(CMAKE_C_STANDARD 11)
set(CMAKE_CXX_STANDARD 20)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)
if(NOT CMAKE_BUILD_TYPE)
    set(CMAKE_BUILD_TYPE Release)
endif()

pico_sdk_init()

# Reported to the server, which sends its own firmware to boards that differ.
set(FW_VERSION "dev" CACHE STRING "firmware version")

add_executable(i75
    src/main.cpp
    src/hub75.cpp
    src/client.cpp
    src/config.cpp
    src/console.cpp
    src/ota.cpp
)
pico_generate_pio_header(i75 ${CMAKE_CURRENT_LIST_DIR}/src/hub75.pio)
target_include_directories(i75 PRIVATE src)
target_compile_options(i75 PRIVATE -Wall -Wextra -O2)
target_compile_definitions(i75 PRIVATE
    FW_VERSION="${FW_VERSION}"
    PICO_STACK_SIZE=0x1000
    # Started once on trial after an update; see src/ota.hpp.
    PICO_CRT0_IMAGE_TYPE_TBYB=1
)
target_link_libraries(i75 PRIVATE
    pico_stdlib pico_multicore pico_flash
    hardware_pio hardware_dma hardware_flash hardware_watchdog
    pico_cyw43_arch_lwip_poll
)
# The default UART pins carry panel data.
pico_enable_stdio_usb(i75 1)
pico_enable_stdio_uart(i75 0)
pico_set_program_name(i75 "interstate75")
# The boot ROM will not start an image whose hash does not match, which is
# what catches an update that arrived damaged.
pico_hash_binary(i75)
pico_add_extra_outputs(i75)
