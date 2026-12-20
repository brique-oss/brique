// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// Files a wrapper writes are readable by their owner only (Wrapper.md section 14.1.5, vector V9). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/file_modes_test.cpp -lcurl -o file_modes_test
//   ./file_modes_test

#include <sys/stat.h>

#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <string>

#include "../wrapper/files.hpp"
#include "../wrapper/json.hpp"
#include "../wrapper/runtime.hpp"

static int failures = 0;

static void expect_private(const std::string& what, const std::filesystem::path& path) {
    struct stat info {};
    if (::stat(path.c_str(), &info) != 0) { std::cerr << "FAIL " << what << ": missing\n"; ++failures; return; }
    const unsigned mode = static_cast<unsigned>(info.st_mode) & 0777U;
    if (mode != 0600U) { std::cerr << "FAIL " << what << ": mode " << std::oct << mode << std::dec << "\n"; ++failures; }
}

int main() {
    ::umask(022);
    const std::filesystem::path dir = std::filesystem::temp_directory_path() / ("brique_cpp_modes_" + wrapper::new_id());
    std::filesystem::create_directories(dir);

    wrapper::write_atomic(dir / "state.json", "{\"a\":1}");
    expect_private("an atomic write", dir / "state.json");

    { std::ofstream(dir / "context.json") << "{}"; }
    setenv("BRIQUE_CTX_DIR", dir.c_str(), 1);
    setenv("BRIQUE_CTX_ID", "/root", 1);
    setenv("BRIQUE_WRAPPER_NAME", "test", 1);
    {
        wrapper::Runtime runtime;
        runtime.register_bindings(wrapper::BindingsFragment{});
        const std::string reference = runtime.post_file("{\"large\":true}");
        expect_private("a transit file", wrapper::json::string_field(reference, "@file"));
    }

    std::error_code ec;
    std::filesystem::remove_all(dir, ec);
    if (failures != 0) return 1;
    std::cout << "file modes: an atomic write and a transit file are private to their owner\n";
    return 0;
}
