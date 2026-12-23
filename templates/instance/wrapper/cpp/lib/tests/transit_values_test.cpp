// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// The shared corpus of single values at the inline limit (templates/instance/wrapper/vectors/transit_values.json): this runtime
// must agree with the Python, Go and Rust ones. C++ hosted code writes JSON text itself, so each object is also emitted spaced out
// and with its non-ASCII characters written as \u escapes: the measure is the reference serialization, whatever the text looks
// like. Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/transit_values_test.cpp -lcurl -o transit_values_test
//   ./transit_values_test

#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <sstream>
#include <string>
#include <vector>

#include "../wrapper/json.hpp"
#include "../wrapper/runtime.hpp"
#include "test_platform.hpp"

namespace json = wrapper::json;

static int failures = 0;

static std::string repeat(const std::string& unit, long long times) {
    std::string out;
    out.reserve(unit.size() * static_cast<std::size_t>(times));
    for (long long i = 0; i < times; ++i) out += unit;
    return out;
}

// escaped writes every non-ASCII character of a JSON text as a \u escape (a three-byte UTF-8 character only, enough here).
static std::string escaped(const std::string& raw) {
    std::string out;
    for (std::size_t i = 0; i < raw.size(); ++i) {
        const unsigned char c = static_cast<unsigned char>(raw[i]);
        if ((c & 0xF0) == 0xE0 && i + 2 < raw.size()) {
            const unsigned code = ((c & 0x0FU) << 12) | ((static_cast<unsigned char>(raw[i + 1]) & 0x3FU) << 6) | (static_cast<unsigned char>(raw[i + 2]) & 0x3FU);
            char buffer[8];
            std::snprintf(buffer, sizeof(buffer), "\\u%04x", code);
            out += buffer;
            i += 2;
        } else {
            out += static_cast<char>(c);
        }
    }
    return out;
}

static std::string form_of(const std::string& out, const std::string& raw) {
    if (out == raw) return "inline";
    if (json::has_key(out, "@file")) return "file";
    return "other";
}

int main() {
    const char* override_path = std::getenv("BRIQUE_TRANSIT_VALUE_VECTORS");
    std::ifstream input(override_path != nullptr ? override_path : "../../vectors/transit_values.json");
    if (!input.good()) input.open("../../../vectors/transit_values.json");
    if (!input.good()) { std::cerr << "transit_values.json not found\n"; return 2; }
    std::stringstream buffer;
    buffer << input.rdbuf();
    const std::string corpus = buffer.str();
    if (json::integer_field(corpus, "inline_limit_bytes") != static_cast<long long>(wrapper::kInlineLimitBytes)) {
        std::cerr << "the corpus inline limit is not this runtime's\n";
        return 1;
    }

    const std::filesystem::path dir = std::filesystem::temp_directory_path() / ("brique_cpp_values_" + wrapper::new_id());
    std::filesystem::create_directories(dir);
    { std::ofstream(dir / "context.json") << "{}"; }
    test::set_env("BRIQUE_CTX_DIR", dir.string());
    test::set_env("BRIQUE_CTX_ID", "/root");
    test::set_env("BRIQUE_WRAPPER_NAME", "test");
    std::size_t count = 0;
    {
        wrapper::Runtime runtime;
        runtime.register_bindings(wrapper::BindingsFragment{});
        const wrapper::TransitTarget instance{"child", "elsewhere", "user"};   // a capacity of another wrapper of the instance
        for (const auto& item : json::array_items(json::array_field(corpus, "cases"))) {
            const std::string name = json::string_field(item, "name"), want = json::string_field(item, "form");
            const std::string value = json::object_field(item, "value");
            const bool text = json::has_key(value, "text");
            const std::string spec = json::object_field(value, text ? "text" : "object");
            const std::string content = json::quote(repeat(json::string_field(spec, "repeat"), json::integer_field(spec, "times")));
            std::vector<std::string> raws;
            if (text) {
                raws.push_back(content);
            } else {
                raws.push_back("{\"t\":" + content + "}");
                raws.push_back("{\n  \"t\" :   " + content + "\n}\n");      // spaced out as an author may write it
                raws.push_back("{\"t\":" + escaped(content) + "}");          // non-ASCII written as \u escapes
            }
            for (const std::string& raw : raws) {
                const std::string out = runtime.emit(raw, instance);
                const std::string form = form_of(out, raw);
                if (form != want) {
                    std::cerr << "FAIL " << name << ": " << form << ", want " << want << " (" << raw.size() << " bytes written)\n";
                    ++failures;
                }
                runtime.release(out, false);
                ++count;
            }
        }
    }
    std::error_code ec;
    std::filesystem::remove_all(dir, ec);
    if (failures != 0) return 1;
    std::cout << "transit values: " << count << " values agree with the corpus\n";
    return 0;
}
